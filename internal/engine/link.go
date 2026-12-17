package engine

import (
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Link is one outbound path with its live state.
type Link struct {
	Out    Outbound
	key    string
	weight float64 // manual weight, 1 by default

	active  atomic.Int64
	rx, tx  atomic.Uint64
	healthy atomic.Bool
	removed atomic.Bool
	blocked atomic.Bool // the network needs a web login first; carries nothing
	login   []string    // hosts of its login page while blocked; guarded by Scheduler.mu
	conns   atomic.Uint64
	errs    atomic.Uint64 // connections that ended with a network error

	errMu       sync.Mutex
	lastErr     string // the most recent such error
	loggedErrs  uint64 // errs when last logged
	loggedErrAt time.Time

	mu             sync.Mutex // guards the fields below
	lastRx, lastTx uint64
	rxRate, txRate float64
	capacity       float64 // decaying peak of measured bytes/s; 0 = not measured yet
	probeFails     int
	probationUntil time.Time
	rtt            time.Duration
	open           map[stallable]struct{} // TCP and UDP sockets not yet closed
}

// stallable is an open socket on a link: it can be closed, and says when
// it last received data.
type stallable interface {
	Close() error
	lastData() int64
}

// track remembers c until it is closed, so that connections stuck on a
// link that went down can be closed (see closeStalled).
func (l *Link) track(c stallable, last *atomic.Int64) {
	last.Store(time.Now().UnixNano())
	l.mu.Lock()
	if l.open == nil {
		l.open = map[stallable]struct{}{}
	}
	l.open[c] = struct{}{}
	l.mu.Unlock()
}

// closeStalled closes the connections on l that have received nothing for
// at least idle, and returns how many. On a link that is down they would
// otherwise hang until the program using them gives up, often minutes;
// closed, the program retries at once and gets a working link.
func (l *Link) closeStalled(idle time.Duration, now time.Time, keep func(stallable) bool) int {
	cut := now.Add(-idle).UnixNano()
	var stalled []stallable
	l.mu.Lock()
	for c := range l.open {
		if c.lastData() < cut && !keep(c) {
			stalled = append(stalled, c)
		}
	}
	l.mu.Unlock()
	for _, c := range stalled {
		c.Close()
	}
	return len(stalled)
}

// LinkStats is a snapshot of one link.
type LinkStats struct {
	Name           string
	Healthy        bool
	Active         int64
	Conns          uint64
	RxBytes        uint64
	TxBytes        uint64
	RxRate, TxRate float64 // bytes per second over the last tick
	Capacity       float64 // estimated bytes per second the link can carry
	Weight         float64 // manual weight
	RTT            time.Duration
	Errors         uint64 // connections that ended with a network error
	LastError      string `json:",omitempty"`
}

func (l *Link) stats() LinkStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return LinkStats{
		Name:      l.Out.Name(),
		Healthy:   l.healthy.Load(),
		Active:    l.active.Load(),
		Conns:     l.conns.Load(),
		RxBytes:   l.rx.Load(),
		TxBytes:   l.tx.Load(),
		RxRate:    l.rxRate,
		TxRate:    l.txRate,
		Capacity:  l.capacity,
		RTT:       l.rtt,
		Errors:    l.errs.Load(),
		LastError: l.lastError(),
	}
}

// noteErr records a connection on l that ended with a network error (not
// EOF, and not a close by this side), so the log can say why downloads
// over a link broke.
func (l *Link) noteErr(err error) {
	if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, os.ErrDeadlineExceeded) {
		return
	}
	l.errs.Add(1)
	l.errMu.Lock()
	l.lastErr = err.Error()
	l.errMu.Unlock()
}

func (l *Link) lastError() string {
	l.errMu.Lock()
	defer l.errMu.Unlock()
	return l.lastErr
}

// errsToLog returns how many connections broke since the last report and
// the latest error, at most once every 10 s.
func (l *Link) errsToLog(now time.Time) (uint64, string) {
	n := l.errs.Load()
	l.errMu.Lock()
	defer l.errMu.Unlock()
	if n == l.loggedErrs || now.Sub(l.loggedErrAt) < 10*time.Second {
		return 0, ""
	}
	d := n - l.loggedErrs
	l.loggedErrs, l.loggedErrAt = n, now
	return d, l.lastErr
}

func (l *Link) release() { l.active.Add(-1) }

// countingConn adds the bytes it moves to its link and releases the link's
// active count once on Close.
type countingConn struct {
	net.Conn
	l        *Link
	once     sync.Once
	lastRead atomic.Int64 // UnixNano of the last read that returned data
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.l.rx.Add(uint64(n))
		c.lastRead.Store(time.Now().UnixNano())
	}
	if err != nil {
		c.l.noteErr(err)
	}
	return n, err
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.l.tx.Add(uint64(n))
		// An upload moving data is alive even if nothing comes back.
		c.lastRead.Store(time.Now().UnixNano())
	}
	if err != nil {
		c.l.noteErr(err)
	}
	return n, err
}

func (c *countingConn) Close() error {
	c.once.Do(func() {
		c.l.release()
		c.l.untrack(c)
	})
	return c.Conn.Close()
}

func (c *countingConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

func (c *countingConn) lastData() int64 { return c.lastRead.Load() }

func (c *countingConn) localAddr() net.Addr       { return c.Conn.LocalAddr() }
func (c *countingPacketConn) localAddr() net.Addr { return c.PacketConn.LocalAddr() }

// localIP is the source address of a tracked socket, or "".
func localIP(c stallable) string {
	la, ok := c.(interface{ localAddr() net.Addr })
	if !ok {
		return ""
	}
	switch a := la.localAddr().(type) {
	case *net.TCPAddr:
		return a.IP.String()
	case *net.UDPAddr:
		return a.IP.String()
	}
	return ""
}

// localAddrs lists the addresses on the machine's interfaces now.
func localAddrs() map[string]bool {
	m := map[string]bool{}
	as, _ := net.InterfaceAddrs()
	for _, a := range as {
		if n, ok := a.(*net.IPNet); ok {
			m[n.IP.String()] = true
		}
	}
	return m
}

func (l *Link) untrack(c stallable) {
	l.mu.Lock()
	delete(l.open, c)
	l.mu.Unlock()
}

// Link returns the name of the link this connection uses.
func (c *countingConn) Link() string { return c.l.Out.Name() }

// LinkOf returns the link name of a connection opened by a Scheduler, or "".
func LinkOf(c net.Conn) string {
	if lc, ok := c.(interface{ Link() string }); ok {
		return lc.Link()
	}
	return ""
}

// countingPacketConn is countingConn for UDP.
type countingPacketConn struct {
	net.PacketConn
	l        *Link
	once     sync.Once
	lastRead atomic.Int64
}

func (c *countingPacketConn) lastData() int64 { return c.lastRead.Load() }

func (c *countingPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, a, err := c.PacketConn.ReadFrom(p)
	if n > 0 {
		c.l.rx.Add(uint64(n))
		c.lastRead.Store(time.Now().UnixNano())
	}
	return n, a, err
}

func (c *countingPacketConn) WriteTo(p []byte, a net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, a)
	c.l.tx.Add(uint64(n))
	return n, err
}

func (c *countingPacketConn) Close() error {
	c.once.Do(func() {
		c.l.release()
		c.l.untrack(c)
	})
	return c.PacketConn.Close()
}

func (c *countingPacketConn) Link() string { return c.l.Out.Name() }

package engine

import (
	"net"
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
	conns   atomic.Uint64

	mu             sync.Mutex // guards the fields below
	lastRx, lastTx uint64
	rxRate, txRate float64
	capacity       float64 // decaying peak of measured bytes/s; 0 = not measured yet
	probeFails     int
	probationUntil time.Time
	rtt            time.Duration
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
}

func (l *Link) stats() LinkStats {
	l.mu.Lock()
	defer l.mu.Unlock()
	return LinkStats{
		Name:     l.Out.Name(),
		Healthy:  l.healthy.Load(),
		Active:   l.active.Load(),
		Conns:    l.conns.Load(),
		RxBytes:  l.rx.Load(),
		TxBytes:  l.tx.Load(),
		RxRate:   l.rxRate,
		TxRate:   l.txRate,
		Capacity: l.capacity,
		RTT:      l.rtt,
	}
}

func (l *Link) release() { l.active.Add(-1) }

// countingConn adds the bytes it moves to its link and releases the link's
// active count once on Close.
type countingConn struct {
	net.Conn
	l    *Link
	once sync.Once
}

func (c *countingConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.l.rx.Add(uint64(n))
	return n, err
}

func (c *countingConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.l.tx.Add(uint64(n))
	return n, err
}

func (c *countingConn) Close() error {
	c.once.Do(c.l.release)
	return c.Conn.Close()
}

func (c *countingConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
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
	l    *Link
	once sync.Once
}

func (c *countingPacketConn) ReadFrom(p []byte) (int, net.Addr, error) {
	n, a, err := c.PacketConn.ReadFrom(p)
	c.l.rx.Add(uint64(n))
	return n, a, err
}

func (c *countingPacketConn) WriteTo(p []byte, a net.Addr) (int, error) {
	n, err := c.PacketConn.WriteTo(p, a)
	c.l.tx.Add(uint64(n))
	return n, err
}

func (c *countingPacketConn) Close() error {
	c.once.Do(c.l.release)
	return c.PacketConn.Close()
}

func (c *countingPacketConn) Link() string { return c.l.Out.Name() }

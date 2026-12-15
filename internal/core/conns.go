package core

import (
	"net"
	"net/netip"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"linkfusion/internal/proxy"
)

// ConnInfo describes one open connection, for the connections page.
type ConnInfo struct {
	ID      uint64    `json:"id"`
	Network string    `json:"network"` // tcp | udp
	Process string    `json:"process"`
	Target  string    `json:"target"`
	Link    string    `json:"link"` // interface name or "direct"
	Rule    string    `json:"rule"` // the rule that chose the route, or "default"
	Started time.Time `json:"started"`
	Rx      uint64    `json:"rx"`
	Tx      uint64    `json:"tx"`
}

// Tracker keeps the set of open connections.
type Tracker struct {
	next  atomic.Uint64
	mu    sync.Mutex
	conns map[uint64]*tracked
}

type tracked struct {
	info   ConnInfo
	rx, tx atomic.Uint64
}

// NewTracker returns an empty tracker.
func NewTracker() *Tracker { return &Tracker{conns: map[uint64]*tracked{}} }

func (t *Tracker) add(info ConnInfo) *tracked {
	info.ID = t.next.Add(1)
	info.Started = time.Now()
	e := &tracked{info: info}
	t.mu.Lock()
	t.conns[info.ID] = e
	t.mu.Unlock()
	return e
}

func (t *Tracker) remove(id uint64) {
	t.mu.Lock()
	delete(t.conns, id)
	t.mu.Unlock()
}

// Snapshot returns the open connections, newest first.
func (t *Tracker) Snapshot() []ConnInfo {
	t.mu.Lock()
	out := make([]ConnInfo, 0, len(t.conns))
	for _, e := range t.conns {
		i := e.info
		i.Rx, i.Tx = e.rx.Load(), e.tx.Load()
		out = append(out, i)
	}
	t.mu.Unlock()
	sort.Slice(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out
}

// Len is the number of open connections.
func (t *Tracker) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.conns)
}

// trackedConn counts bytes for the tracker and leaves it on Close. It keeps
// CloseWrite so half-close still works through it.
type trackedConn struct {
	net.Conn
	t    *Tracker
	e    *tracked
	once sync.Once
}

func (c *trackedConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.e.rx.Add(uint64(n))
	return n, err
}

func (c *trackedConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	c.e.tx.Add(uint64(n))
	return n, err
}

func (c *trackedConn) Close() error {
	c.once.Do(func() { c.t.remove(c.e.info.ID) })
	return c.Conn.Close()
}

func (c *trackedConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Close()
}

// trackedUDP counts a UDP session's bytes.
type trackedUDP struct {
	proxy.UDPSession
	t    *Tracker
	e    *tracked
	once sync.Once
}

func (u *trackedUDP) WriteTo(p []byte, host string, port int) (int, error) {
	n, err := u.UDPSession.WriteTo(p, host, port)
	u.e.tx.Add(uint64(n))
	return n, err
}

func (u *trackedUDP) ReadFrom(p []byte) (int, netip.AddrPort, error) {
	n, a, err := u.UDPSession.ReadFrom(p)
	u.e.rx.Add(uint64(n))
	return n, a, err
}

func (u *trackedUDP) Close() error {
	u.once.Do(func() { u.t.remove(u.e.info.ID) })
	return u.UDPSession.Close()
}

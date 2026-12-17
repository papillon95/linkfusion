package tunstack

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/waiter"
)

// Limits on UDP flows. Every flow (one per application socket and
// destination) costs a gVisor endpoint, a handler goroutine and usually an
// outgoing socket, so a program like BitTorrent talking to thousands of
// peers must not grow memory without bound. They are read when a Stack is
// created; tests shorten them.
var (
	// MaxUDPFlows caps concurrent UDP flows. A new flow beyond it closes
	// the least recently active one, so new flows (DNS, QUIC) always work.
	MaxUDPFlows = 2048
	// UDPIdleTimeout closes a flow that moved no datagram either way for
	// this long.
	UDPIdleTimeout = 2 * time.Minute
	// DNSIdleTimeout is the same for flows to port 53, which carry a
	// query and its answer and are then done.
	DNSIdleTimeout = 30 * time.Second // longer than a slow forward over several dead servers
)

// flowTable tracks a stack's open UDP flows.
type flowTable struct {
	mu    sync.Mutex
	max   int
	flows map[*udpFlow]struct{}
}

// add registers f, closing the least recently active flows while the table
// is over its cap.
func (t *flowTable) add(f *udpFlow) {
	var evict []*udpFlow
	t.mu.Lock()
	if t.flows == nil {
		t.flows = map[*udpFlow]struct{}{}
	}
	for t.max > 0 && len(t.flows) >= t.max {
		var oldest *udpFlow
		var oldestAt int64
		for g := range t.flows {
			if at := g.seq.Load(); oldest == nil || at < oldestAt {
				oldest, oldestAt = g, at
			}
		}
		delete(t.flows, oldest)
		evict = append(evict, oldest)
	}
	t.flows[f] = struct{}{}
	t.mu.Unlock()
	for _, g := range evict {
		go g.Close() // not inside the stack's packet path: closing there could deadlock
	}
}

func (t *flowTable) remove(f *udpFlow) {
	t.mu.Lock()
	delete(t.flows, f)
	t.mu.Unlock()
}

func (t *flowTable) len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.flows)
}

// idle returns the flows quiet for longer than their timeout.
func (t *flowTable) idle(now int64, udpIdle, dnsIdle time.Duration) []*udpFlow {
	var out []*udpFlow
	t.mu.Lock()
	for f := range t.flows {
		limit := udpIdle
		if f.port == 53 {
			limit = dnsIdle
		}
		if now-f.last.Load() > int64(limit) {
			out = append(out, f)
		}
	}
	t.mu.Unlock()
	return out
}

func (t *flowTable) closeAll() {
	t.mu.Lock()
	all := make([]*udpFlow, 0, len(t.flows))
	for f := range t.flows {
		all = append(all, f)
	}
	t.mu.Unlock()
	for _, f := range all {
		f.Close()
	}
}

// UDPFlows reports how many UDP flows are open.
func (st *Stack) UDPFlows() int { return st.udp.len() }

// reapUDP closes idle UDP flows until ctx ends.
func (st *Stack) reapUDP(ctx context.Context) {
	defer st.wg.Done()
	udpIdle, dnsIdle := UDPIdleTimeout, DNSIdleTimeout
	every := min(udpIdle, dnsIdle) / 4
	every = max(every, 5*time.Millisecond)
	every = min(every, 5*time.Second)
	tk := time.NewTicker(every)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
		for _, f := range st.udp.idle(time.Now().UnixNano(), udpIdle, dnsIdle) {
			limit := udpIdle
			if f.port == 53 {
				limit = dnsIdle
			}
			if time.Now().UnixNano()-f.last.Load() > int64(limit) { // still idle
				f.Close()
			}
		}
	}
}

// udpFlow is the net.Conn a Handler gets for a UDP flow. It records when a
// datagram last passed either way, and it can wait for a datagram without
// holding a buffer (WaitRead), so an idle flow costs little memory.
type udpFlow struct {
	*gonet.UDPConn
	ep   tcpip.Endpoint
	wq   *waiter.Queue
	t    *flowTable
	port uint16 // destination port

	last   atomic.Int64 // UnixNano of the last datagram
	seq    atomic.Int64 // activity order: higher is more recent (clocks can be coarse)
	once   sync.Once
	closed chan struct{}
}

func newUDPFlow(t *flowTable, c *gonet.UDPConn, wq *waiter.Queue, ep tcpip.Endpoint, port uint16) *udpFlow {
	f := &udpFlow{UDPConn: c, ep: ep, wq: wq, t: t, port: port, closed: make(chan struct{})}
	f.last.Store(time.Now().UnixNano())
	f.seq.Store(activity.Add(1))
	return f
}

func (f *udpFlow) touch() {
	f.last.Store(time.Now().UnixNano())
	f.seq.Store(activity.Add(1))
}

// activity orders flows by their latest datagram. Timestamps alone tie on
// systems with a coarse clock (Windows), which would make "least recently
// active" arbitrary.
var activity atomic.Int64

func (f *udpFlow) Read(b []byte) (int, error) {
	n, err := f.UDPConn.Read(b)
	if err == nil {
		f.touch()
	}
	return n, err
}

func (f *udpFlow) ReadFrom(b []byte) (int, net.Addr, error) {
	n, a, err := f.UDPConn.ReadFrom(b)
	if err == nil {
		f.touch()
	}
	return n, a, err
}

func (f *udpFlow) Write(b []byte) (int, error) {
	n, err := f.UDPConn.Write(b)
	if err == nil {
		f.touch()
	}
	return n, err
}

func (f *udpFlow) WriteTo(b []byte, a net.Addr) (int, error) {
	n, err := f.UDPConn.WriteTo(b, a)
	if err == nil {
		f.touch()
	}
	return n, err
}

// WaitRead blocks until a datagram is ready to read or the flow is closed
// (by its handler, for being idle, or to make room for newer flows). It
// ignores read deadlines: idle flows are closed by the stack. Handlers use
// it to take a buffer only when there is something to read.
func (f *udpFlow) WaitRead() error {
	if f.ep.Readiness(waiter.ReadableEvents) != 0 {
		return f.readyOrClosed()
	}
	entry, ch := waiter.NewChannelEntry(waiter.ReadableEvents)
	f.wq.EventRegister(&entry)
	defer f.wq.EventUnregister(&entry)
	for f.ep.Readiness(waiter.ReadableEvents) == 0 {
		select {
		case <-ch:
		case <-f.closed:
			return net.ErrClosed
		}
	}
	return f.readyOrClosed()
}

func (f *udpFlow) readyOrClosed() error {
	select {
	case <-f.closed:
		return net.ErrClosed
	default:
		return nil
	}
}

// Close closes the flow; it is safe to call more than once.
func (f *udpFlow) Close() error {
	f.once.Do(func() {
		close(f.closed)
		f.t.remove(f)
		f.UDPConn.SetReadDeadline(time.Now()) // wake a blocked Read
		f.UDPConn.Close()
	})
	return nil
}

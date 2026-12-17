package tunstack

import (
	"io"
	"log/slog"
	"net"
	"net/netip"
	"runtime"
	"sync"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun/netstack"
)

// flowRecorder is a Handler that echoes UDP and records which flows are
// open, by destination.
type flowRecorder struct {
	seen chan netip.AddrPort

	mu     sync.Mutex
	open   map[netip.AddrPort]int
	closed map[netip.AddrPort]int
	// style picks how the handler waits: "wait" uses WaitRead and takes a
	// buffer per datagram, "old" holds a 64 KiB buffer like before.
	style string
}

func newRecorder(style string) *flowRecorder {
	return &flowRecorder{seen: make(chan netip.AddrPort, 8192), open: map[netip.AddrPort]int{}, closed: map[netip.AddrPort]int{}, style: style}
}

func (r *flowRecorder) HandleTCP(c net.Conn, src, dst netip.AddrPort) { c.Close() }

func (r *flowRecorder) HandleUDP(c net.Conn, src, dst netip.AddrPort) {
	defer c.Close()
	r.mu.Lock()
	r.open[dst]++
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.open[dst]--
		r.closed[dst]++
		r.mu.Unlock()
	}()
	first := true
	var held []byte
	if r.style == "old" {
		held = make([]byte, 65535)
	}
	for {
		var b []byte
		if r.style == "old" {
			b = held
		} else {
			if err := c.(interface{ WaitRead() error }).WaitRead(); err != nil {
				return
			}
			b = make([]byte, 2048)
		}
		n, err := c.Read(b)
		if err != nil {
			return
		}
		if first {
			r.seen <- dst
			first = false
		}
		c.Write(append([]byte("re:"), b[:n]...))
	}
}

func (r *flowRecorder) state(dst netip.AddrPort) (open, closed int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.open[dst], r.closed[dst]
}

func setupWith(t *testing.T, h Handler) (*netstack.Net, *Stack) {
	appDev, appNet, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("198.18.0.1")}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	ours, theirs := pipePair()
	st, err := New(ours, h, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(ours.done); appDev.Close(); st.Close() })
	cable(t, appDev, ours, theirs)
	return appNet, st
}

func setLimits(t *testing.T, maxFlows int, udpIdle, dnsIdle time.Duration) {
	m, u, d := MaxUDPFlows, UDPIdleTimeout, DNSIdleTimeout
	MaxUDPFlows, UDPIdleTimeout, DNSIdleTimeout = maxFlows, udpIdle, dnsIdle
	t.Cleanup(func() { MaxUDPFlows, UDPIdleTimeout, DNSIdleTimeout = m, u, d })
}

func flowDst(i int) netip.AddrPort {
	return netip.AddrPortFrom(netip.AddrFrom4([4]byte{10, 9, byte(i >> 8), byte(i)}), 9000)
}

// openFlows sends one datagram to each of n destinations from sock and
// waits until each flow reached the handler, so their activity is ordered.
func openFlows(t *testing.T, sock net.PacketConn, r *flowRecorder, from, n int) {
	for i := from; i < from+n; i++ {
		if _, err := sock.WriteTo([]byte("x"), net.UDPAddrFromAddrPort(flowDst(i))); err != nil {
			t.Fatal(err)
		}
		select {
		case <-r.seen:
		case <-time.After(5 * time.Second):
			t.Fatalf("flow %d never reached the handler", i)
		}
	}
}

func pingFrom(t *testing.T, appNet *netstack.Net, dst netip.AddrPort) {
	t.Helper()
	c, err := appNet.DialUDPAddrPort(netip.AddrPort{}, dst)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("ping"))
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	b := make([]byte, 64)
	n, err := c.Read(b)
	if err != nil || string(b[:n]) != "re:ping" {
		t.Fatalf("%v: reply %q %v", dst, b[:n], err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUDPFlowCapEvictsLeastRecent(t *testing.T) {
	capN, total := 4096, 5000
	if raceEnabled { // the race detector makes gVisor ~50x slower
		capN, total = 400, 500
	}
	setLimits(t, capN, time.Hour, time.Hour)
	r := newRecorder("wait")
	appNet, st := setupWith(t, r)
	sock, err := appNet.ListenUDPAddrPort(netip.MustParseAddrPort("198.18.0.1:0"))
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	openFlows(t, sock, r, 0, total)

	if n := st.UDPFlows(); n > capN {
		t.Fatalf("%d flows open, cap %d", n, capN)
	}
	evicted := total - capN
	waitFor(t, "evicted handlers to return", func() bool {
		for i := 0; i < evicted; i++ {
			if open, closed := r.state(flowDst(i)); open != 0 || closed != 1 {
				return false
			}
		}
		return true
	})
	for i := evicted; i < total; i++ {
		if open, _ := r.state(flowDst(i)); open != 1 {
			t.Fatalf("flow %d (newer than the evicted ones) is not open", i)
		}
	}
	// The newest flow still works, and so does a fresh flow to a
	// destination whose old flow was evicted.
	pingFrom(t, appNet, flowDst(total-1))
	pingFrom(t, appNet, flowDst(0))
	if n := st.UDPFlows(); n > capN {
		t.Fatalf("%d flows open, cap %d", n, capN)
	}
}

func TestUDPIdleFlowsAreReaped(t *testing.T) {
	setLimits(t, 4096, 200*time.Millisecond, 50*time.Millisecond)
	r := newRecorder("wait")
	appNet, st := setupWith(t, r)
	pingFrom(t, appNet, flowDst(1))
	dns := netip.MustParseAddrPort("10.9.9.9:53")
	pingFrom(t, appNet, dns)

	start := time.Now()
	waitFor(t, "the DNS flow to be reaped", func() bool { _, c := r.state(dns); return c == 1 })
	if open, _ := r.state(flowDst(1)); open != 1 && time.Since(start) < 150*time.Millisecond {
		t.Fatal("the ordinary flow was reaped on the DNS timeout")
	}
	waitFor(t, "the idle flow to be reaped", func() bool { _, c := r.state(flowDst(1)); return c == 1 })
	waitFor(t, "an empty table", func() bool { return st.UDPFlows() == 0 })

	// A busy flow is not reaped.
	c, err := appNet.DialUDPAddrPort(netip.AddrPort{}, flowDst(2))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for i := 0; i < 10; i++ {
		c.Write([]byte("hi"))
		time.Sleep(50 * time.Millisecond)
	}
	if open, closed := r.state(flowDst(2)); open != 1 || closed != 0 {
		t.Fatalf("busy flow open=%d closed=%d", open, closed)
	}
}

// TestUDPIdleFlowMemory reports roughly what an idle flow costs, for a
// handler that holds a 64 KiB buffer (the old way) and one that waits with
// WaitRead and takes a buffer only per datagram.
func TestUDPIdleFlowMemory(t *testing.T) {
	if testing.Short() || raceEnabled {
		t.Skip("measurement")
	}
	const n = 500
	for _, style := range []string{"old", "wait"} {
		setLimits(t, 4096, time.Hour, time.Hour)
		r := newRecorder(style)
		appNet, st := setupWith(t, r)
		sock, err := appNet.ListenUDPAddrPort(netip.MustParseAddrPort("198.18.0.1:0"))
		if err != nil {
			t.Fatal(err)
		}
		openFlows(t, sock, r, 0, 1) // warm up
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		openFlows(t, sock, r, 1, n)
		time.Sleep(50 * time.Millisecond)
		runtime.GC()
		runtime.ReadMemStats(&after)
		per := (int64(after.HeapInuse+after.StackInuse) - int64(before.HeapInuse+before.StackInuse)) / n
		t.Logf("%s handler: about %d KiB per idle flow (%d flows open)", style, per/1024, st.UDPFlows())
		sock.Close()
	}
}

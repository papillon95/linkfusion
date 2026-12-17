package engine

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeOut struct {
	name     string
	failHost string // dials to this host fail
	down     bool   // every dial fails
	hang     bool   // dials never answer, like a network that drops packets
	dials    atomic.Int64
}

func (f *fakeOut) Name() string { return f.name }

func (f *fakeOut) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	f.dials.Add(1)
	host, _, _ := net.SplitHostPort(address)
	if f.hang {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if f.down || host == f.failHost {
		return nil, errors.New("refused")
	}
	a, b := net.Pipe()
	go func() { io.Copy(io.Discard, b); b.Close() }()
	return a, nil
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func newSched(opts Options, outs ...*fakeOut) *Scheduler {
	opts.Log = quiet()
	var os []Outbound
	for _, o := range outs {
		os = append(os, o)
	}
	return New(os, opts)
}

func perLink(s *Scheduler) map[string]int64 {
	m := map[string]int64{}
	for _, st := range s.Stats() {
		m[st.Name] = st.Active
	}
	return m
}

func TestLeastConnectionsSpreadsEvenly(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{}, a, b)
	for i := 0; i < 10; i++ {
		if _, err := s.DialContext(context.Background(), "tcp", "cdn.example:443"); err != nil {
			t.Fatal(err)
		}
	}
	if got := perLink(s); got["a"] != 5 || got["b"] != 5 {
		t.Fatalf("want 5/5, got %v", got)
	}
}

func TestWeights(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{Weights: map[string]float64{"a": 2}}, a, b)
	for i := 0; i < 9; i++ {
		s.DialContext(context.Background(), "tcp", "cdn.example:443")
	}
	if got := perLink(s); got["a"] != 6 || got["b"] != 3 {
		t.Fatalf("want 6/3, got %v", got)
	}
}

func TestConcurrentDialsSpread(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{}, a, b)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); s.DialContext(context.Background(), "tcp", "cdn.example:443") }()
	}
	wg.Wait()
	if got := perLink(s); got["a"] != 8 || got["b"] != 8 {
		t.Fatalf("want 8/8, got %v", got)
	}
}

func TestCloseReleasesActive(t *testing.T) {
	a := &fakeOut{name: "a"}
	s := newSched(Options{}, a)
	c, _ := s.DialContext(context.Background(), "tcp", "x:1")
	c.Close()
	c.Close() // twice must not go negative
	if got := perLink(s)["a"]; got != 0 {
		t.Fatalf("active = %d after close", got)
	}
}

func TestFailoverThenRestrict(t *testing.T) {
	a := &fakeOut{name: "a", failHost: "blocked.example"}
	b := &fakeOut{name: "b"}
	s := newSched(Options{RestrictAfter: 3}, a, b)
	for i := 0; i < 10; i++ {
		c, err := s.DialContext(context.Background(), "tcp", "blocked.example:443")
		if err != nil {
			t.Fatalf("dial %d: %v", i, err)
		}
		if name := c.(*countingConn).Link(); name != "b" {
			t.Fatalf("dial %d went over %s", i, name)
		}
	}
	if n := a.dials.Load(); n != 3 {
		t.Fatalf("link a tried %d times; want 3 before the host is restricted", n)
	}
}

func TestRestrictionExpires(t *testing.T) {
	now := time.Unix(1000, 0)
	a := &fakeOut{name: "a", failHost: "blocked.example"}
	b := &fakeOut{name: "b"}
	s := newSched(Options{RestrictAfter: 1, RestrictFor: time.Hour}, a, b)
	s.opts.now = func() time.Time { return now }
	s.DialContext(context.Background(), "tcp", "blocked.example:443")
	s.DialContext(context.Background(), "tcp", "blocked.example:443")
	if n := a.dials.Load(); n != 1 {
		t.Fatalf("a dialed %d times while restricted", n)
	}
	now = now.Add(2 * time.Hour)
	for i := 0; i < 4; i++ {
		s.DialContext(context.Background(), "tcp", "blocked.example:443")
	}
	if n := a.dials.Load(); n < 2 {
		t.Fatal("a never tried again after the restriction expired")
	}
}

func TestUnhealthyLinkSkipped(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{}, a, b)
	s.links[0].healthy.Store(false)
	for i := 0; i < 5; i++ {
		s.DialContext(context.Background(), "tcp", "x:1")
	}
	if a.dials.Load() != 0 {
		t.Fatal("dialed over an unhealthy link")
	}
}

func TestAllUnhealthyStillTries(t *testing.T) {
	a := &fakeOut{name: "a"}
	s := newSched(Options{}, a)
	s.links[0].healthy.Store(false)
	if _, err := s.DialContext(context.Background(), "tcp", "x:1"); err != nil {
		t.Fatal("a stale health check must not block traffic when no link is healthy")
	}
}

func TestAllLinksFail(t *testing.T) {
	a, b := &fakeOut{name: "a", down: true}, &fakeOut{name: "b", down: true}
	s := newSched(Options{}, a, b)
	if _, err := s.DialContext(context.Background(), "tcp", "x:1"); err == nil {
		t.Fatal("want an error")
	}
	if a.dials.Load() != 1 || b.dials.Load() != 1 {
		t.Fatal("each link should be tried exactly once")
	}
}

func TestSticky(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{StickyTTL: time.Minute}, a, b)
	first, _ := s.DialContext(context.Background(), "tcp", "bank.example:443")
	for i := 0; i < 5; i++ {
		c, _ := s.DialContext(context.Background(), "tcp", "bank.example:443")
		if c.(*countingConn).Link() != first.(*countingConn).Link() {
			t.Fatal("sticky host moved links")
		}
	}
}

func TestProbeMarksDownAndUp(t *testing.T) {
	a := &fakeOut{name: "a", down: true}
	s := newSched(Options{ProbeFailures: 2}, a)
	l := s.links[0]
	s.probeAll(context.Background())
	if !l.healthy.Load() {
		t.Fatal("one failed probe must not mark the link down")
	}
	s.probeAll(context.Background())
	if l.healthy.Load() {
		t.Fatal("two failed probes should mark the link down")
	}
	a.down = false
	s.probeAll(context.Background())
	if !l.healthy.Load() {
		t.Fatal("a good probe should bring the link back")
	}
	if w := s.weightOf(l, time.Now(), 1); w != 0.5 {
		t.Fatalf("recovered link weight = %v, want 0.5 during probation", w)
	}
}

func TestRateMeasure(t *testing.T) {
	a := &fakeOut{name: "a"}
	s := newSched(Options{}, a)
	c, _ := s.DialContext(context.Background(), "tcp", "x:1")
	c.Write(make([]byte, 1000))
	s.measure(0.5)
	if st := s.Stats()[0]; st.TxRate != 2000 || st.TxBytes != 1000 {
		t.Fatalf("got rate %v bytes %v", st.TxRate, st.TxBytes)
	}
}

func TestAdaptiveFollowsCapacity(t *testing.T) {
	a, b := &fakeOut{name: "fast"}, &fakeOut{name: "slow"}
	s := newSched(Options{Adaptive: true}, a, b)
	s.links[0].capacity = 3 << 20
	s.links[1].capacity = 1 << 20
	for i := 0; i < 8; i++ {
		s.DialContext(context.Background(), "tcp", "cdn.example:443")
	}
	if got := perLink(s); got["fast"] != 6 || got["slow"] != 2 {
		t.Fatalf("want 6/2 for a 3:1 capacity, got %v", got)
	}
}

func TestAdaptiveKeepsSlowLinkAlive(t *testing.T) {
	a, b := &fakeOut{name: "fast"}, &fakeOut{name: "slow"}
	s := newSched(Options{Adaptive: true}, a, b)
	s.links[0].capacity = 100 << 20
	s.links[1].capacity = 1 << 10 // far below minShare of the best
	for i := 0; i < 12; i++ {
		s.DialContext(context.Background(), "tcp", "cdn.example:443")
	}
	if got := perLink(s); got["slow"] != 2 {
		t.Fatalf("slow link should keep a 1:5 share, got %v", got)
	}
}

func TestAdaptiveUnmeasuredGetsMean(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "new"}
	s := newSched(Options{Adaptive: true}, a, b)
	s.links[0].capacity = 2 << 20
	for i := 0; i < 6; i++ {
		s.DialContext(context.Background(), "tcp", "cdn.example:443")
	}
	if got := perLink(s); got["a"] != 3 || got["new"] != 3 {
		t.Fatalf("an unmeasured link should be treated as average, got %v", got)
	}
}

func TestCapacityPeakAndDecay(t *testing.T) {
	a := &fakeOut{name: "a"}
	s := newSched(Options{Adaptive: true}, a)
	c, _ := s.DialContext(context.Background(), "tcp", "x:1")
	c.Write(make([]byte, 1000))
	s.measure(1)
	if got := s.Stats()[0].Capacity; got != 1000 {
		t.Fatalf("capacity %v, want the measured peak 1000", got)
	}
	s.measure(1) // idle second while the connection stays open
	if got := s.Stats()[0].Capacity; got != 970 {
		t.Fatalf("capacity %v, want 970 after one second of decay", got)
	}
	c.Close()
	s.measure(1) // no active connection: estimate is kept
	if got := s.Stats()[0].Capacity; got != 970 {
		t.Fatalf("capacity %v changed while the link was unused", got)
	}
}

func TestSyncAddsAndRemoves(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{}, a)
	old, _ := s.DialContext(context.Background(), "tcp", "x:1")
	added, removed := s.Sync(context.Background(), []Outbound{b})
	if len(added) != 1 || added[0] != "b" || len(removed) != 1 || removed[0] != "a" {
		t.Fatalf("added %v removed %v", added, removed)
	}
	for i := 0; i < 3; i++ {
		c, err := s.DialContext(context.Background(), "tcp", "x:1")
		if err != nil || LinkOf(c) != "b" {
			t.Fatalf("dial after sync: %v %v", LinkOf(c), err)
		}
	}
	if _, err := old.Write([]byte("still open")); err != nil {
		t.Fatal("a connection on a removed link must keep working")
	}
	if names := s.Stats(); len(names) != 1 || names[0].Name != "b" {
		t.Fatalf("stats %v", names)
	}
}

func TestSyncNewLinkMustPassProbe(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b", down: true}
	s := newSched(Options{}, a)
	s.Sync(context.Background(), []Outbound{a, b})
	probes := b.dials.Load()
	for i := 0; i < 4; i++ {
		s.DialContext(context.Background(), "tcp", "x:1")
	}
	if n := b.dials.Load() - probes; n != 0 {
		t.Fatalf("a new link that failed its probe got %d dials of traffic", n)
	}
}

func TestDialOn(t *testing.T) {
	a, b := &fakeOut{name: "a"}, &fakeOut{name: "b"}
	s := newSched(Options{}, a, b)
	for i := 0; i < 3; i++ {
		c, err := s.DialOn(context.Background(), "b", "tcp", "x:1")
		if err != nil || LinkOf(c) != "b" {
			t.Fatal(err)
		}
	}
	if _, err := s.DialOn(context.Background(), "zz", "tcp", "x:1"); !errors.Is(err, ErrNoSuchLink) {
		t.Fatalf("err %v", err)
	}
}

// A saturated phone link can be slow to answer a probe; while data is
// flowing over it, that must not take it out of use.
func TestBusyLinkNotMarkedDownBySlowProbes(t *testing.T) {
	a := &fakeOut{name: "phone"}
	s := newSched(Options{}, a)
	l := s.all()[0]
	l.mu.Lock()
	l.rxRate = 2 << 20
	l.mu.Unlock()
	for i := 0; i < 5; i++ {
		s.applyProbe(l, false, 0)
	}
	if !l.healthy.Load() {
		t.Fatal("a link receiving 2 MB/s was marked down by slow probes")
	}
	l.mu.Lock()
	l.rxRate = 0
	l.mu.Unlock()
	s.applyProbe(l, false, 0)
	s.applyProbe(l, false, 0)
	if l.healthy.Load() {
		t.Fatal("an idle link that fails its probes should be marked down")
	}
}

// A link that silently drops the connection attempt must not use up the
// time a program waits: the next link gets its turn after attemptTimeout.
func TestHangingLinkFailsOverInTime(t *testing.T) {
	a, b := &fakeOut{name: "a", hang: true}, &fakeOut{name: "b"}
	s := newSched(Options{}, a, b)
	s.pick("warm", nil).release() // the next pick starts with a
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		t0 := time.Now()
		c, err := s.DialContext(ctx, "tcp", "cdn.example:443")
		cancel()
		if err != nil {
			t.Fatalf("dial failed although link b works: %v", err)
		}
		c.Close()
		if d := time.Since(t0); d > attemptTimeout+2*time.Second {
			t.Fatalf("took %v to fail over", d)
		}
	}
	if a.dials.Load() == 0 {
		t.Skip("link a was never tried first")
	}
}

type fakePacketOut struct {
	fakeOut
	pc net.PacketConn
}

func (f *fakePacketOut) ListenPacket(ctx context.Context) (net.PacketConn, error) { return f.pc, nil }

// UDP flows (games, QUIC) stuck on a link that went down are closed too, so
// the next packet opens a new flow over a working link.
func TestStalledUDPClosedWhenLinkDown(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakePacketOut{fakeOut: fakeOut{name: "phone"}, pc: pc}
	s := New([]Outbound{f}, Options{Log: quiet()})
	u, err := s.ListenPacket(context.Background(), "", "game.example")
	if err != nil {
		t.Fatal(err)
	}
	l := s.all()[0]
	l.healthy.Store(false)
	s.unstick(time.Now().Add(stallDown + time.Second))
	if a := perLink(s)["phone"]; a != 0 {
		t.Fatalf("UDP socket still open on the dead link (active %d)", a)
	}
	if _, _, err := u.ReadFrom(make([]byte, 10)); err == nil {
		t.Fatal("read from a closed UDP socket succeeded")
	}
}

// tcpOut connects every dial to a local listener over real TCP, so the
// connections have real source addresses.
type tcpOut struct {
	name string
	addr string
}

func (o *tcpOut) Name() string { return o.name }
func (o *tcpOut) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", o.addr)
}

func sink(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(io.Discard, c); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

// A server that is down fails on every link; that says nothing about the
// links and must not keep the host off them once it is back.
func TestHostDownIsNotBlockedAfterwards(t *testing.T) {
	a := &fakeOut{name: "a", failHost: "srv"}
	b := &fakeOut{name: "b", failHost: "srv"}
	s := newSched(Options{}, a, b)
	for i := 0; i < 5; i++ {
		if _, err := s.DialContext(context.Background(), "tcp", "srv:22"); err == nil {
			t.Fatal("expected the dial to fail")
		}
	}
	a.failHost, b.failHost = "", ""
	if _, err := s.DialContext(context.Background(), "tcp", "srv:443"); err != nil {
		t.Fatalf("server is back but still refused: %v", err)
	}
}

// A link with its address still in place but taken out and put back (its
// IPv6 or DNS changed) keeps its idle connections, e.g. SSH sessions.
func TestIdleConnSurvivesLinkReplacement(t *testing.T) {
	s := New([]Outbound{&tcpOut{name: "wifi", addr: sink(t)}}, Options{Log: quiet()})
	c, err := s.DialContext(context.Background(), "tcp", "ssh:22")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l := s.all()[0]
	l.removed.Store(true)
	s.mu.Lock()
	s.gone = append(s.gone, l)
	s.mu.Unlock()
	s.unstick(time.Now().Add(stallDown + time.Second))
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatalf("idle connection with a valid address was closed: %v", err)
	}
	// On a link that is down, the same idle connection is closed.
	l.healthy.Store(false)
	s.unstick(time.Now().Add(stallDown + time.Second))
	if _, err := c.Write([]byte("x")); err == nil {
		t.Fatal("stalled connection on a dead link was kept")
	}
}

// A link busy uploading answers probes slowly; it stays in use, and the
// uploading connection is not closed.
func TestUploadKeepsLinkAndConnection(t *testing.T) {
	s := New([]Outbound{&tcpOut{name: "phone", addr: sink(t)}}, Options{Log: quiet()})
	c, err := s.DialContext(context.Background(), "tcp", "upload:443")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	l := s.all()[0]
	l.mu.Lock()
	l.txRate = 5 << 20
	l.mu.Unlock()
	s.applyProbe(l, false, 0)
	s.applyProbe(l, false, 0)
	if !l.healthy.Load() {
		t.Fatal("link uploading 5 MB/s was marked down")
	}
	time.Sleep(10 * time.Millisecond)
	c.Write(make([]byte, 1024)) // the upload moves on
	s.unstick(time.Now().Add(stallDown - time.Second))
	if _, err := c.Write([]byte("x")); err != nil {
		t.Fatalf("uploading connection was closed: %v", err)
	}
}

// A newly found link gets no traffic until its first probe succeeds.
func TestNewLinkWaitsForProbe(t *testing.T) {
	a := &fakeOut{name: "a"}
	s := newSched(Options{}, a)
	portal := &fakeOut{name: "portal", down: true}
	s.Sync(context.Background(), []Outbound{a, portal})
	for i := 0; i < 6; i++ {
		c, err := s.DialContext(context.Background(), "tcp", "x:443")
		if err != nil {
			t.Fatal(err)
		}
		if LinkOf(c) != "a" {
			t.Fatalf("connection went to %s before it was proven", LinkOf(c))
		}
	}
}

func TestBlockedLinkGetsNothing(t *testing.T) {
	a, b := &fakeOut{name: "home"}, &fakeOut{name: "hotel"}
	s := newSched(DefaultOptions(), a, b)
	s.SetBlocked("hotel", true) // needs a web login first
	for i := 0; i < 20; i++ {
		c, err := s.DialContext(context.Background(), "tcp", "x.example:443")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
	}
	if b.dials.Load() != 0 {
		t.Fatalf("a link waiting for its login got %d connections", b.dials.Load())
	}
	s.SetBlocked("hotel", false)
	for i := 0; i < 4; i++ {
		c, _ := s.DialContext(context.Background(), "tcp", "x.example:443")
		defer c.Close()
	}
	if b.dials.Load() == 0 {
		t.Fatal("after the login the link is still unused")
	}
}

// While a network waits for its login, its login page still opens over it:
// otherwise the browser reaches it over another network and never sees it.
func TestLoginPageGoesOverBlockedLink(t *testing.T) {
	a, b := &fakeOut{name: "home"}, &fakeOut{name: "hotel"}
	s := newSched(DefaultOptions(), a, b)
	s.SetBlocked("hotel", true, "captive.apple.com", "portal.hotel.example")
	for _, h := range []string{"captive.apple.com:80", "portal.hotel.example:443"} {
		c, err := s.DialContext(context.Background(), "tcp", h)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if b.dials.Load() != 2 {
		t.Fatalf("login page went over %d/2 times via the hotel network", b.dials.Load())
	}
	s.SetBlocked("hotel", false)
	if s.loginLink("captive.apple.com") != "" {
		t.Fatal("login routing kept after the login")
	}
}

package engine

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"
)

// TestSoak runs the scheduler for a long time under constant downloads
// while links die, come back, disappear and reappear, and checks that
// nothing leaks: connections, tracked sockets, goroutines, memory. It runs
// only when LF_SOAK is set to a duration, e.g. LF_SOAK=10m.
func TestSoak(t *testing.T) {
	d, err := time.ParseDuration(os.Getenv("LF_SOAK"))
	if err != nil || d <= 0 {
		t.Skip("set LF_SOAK=10m to run")
	}
	server := source(t, 1*mb)
	a := &slowLink{name: "broadband", server: server, lim: &limiter{rate: 8 * mb}}
	b := &slowLink{name: "phone", server: server, lim: &limiter{rate: 4 * mb}}
	c := &slowLink{name: "usb", server: server, lim: &limiter{rate: 2 * mb}}
	opts := DefaultOptions()
	opts.Log = quiet()
	opts.ProbeTargets = []string{server}
	s := New([]Outbound{a, b, c}, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	baseG := runtime.NumGoroutine()
	var ms runtime.MemStats
	heap := func() uint64 { runtime.GC(); runtime.ReadMemStats(&ms); return ms.HeapAlloc }

	end := time.Now().Add(d)
	var firstHeap uint64
	round := 0
	for time.Now().Before(end) {
		round++
		// 10 s of downloading with 16 workers, like Steam.
		got := fetch(s.DialContext, 16, 10*time.Second)
		alive := 0.0
		for _, l := range []*slowLink{a, b, c} {
			if !l.dead.Load() {
				alive += l.lim.rate
			}
		}
		t.Logf("round %d: %.1f MB/s (alive links %.0f MB/s), goroutines %d, heap %.1f MB",
			round, got/mb, alive/mb, runtime.NumGoroutine(), float64(heap())/mb)
		if got < 0.6*alive {
			t.Errorf("round %d: only %.1f MB/s with %.0f MB/s of links alive", round, got/mb, alive/mb)
		}
		if round == 3 {
			firstHeap = heap()
		}
		// Then something happens to the networks.
		switch round % 4 {
		case 0:
			b.dead.Store(true) // phone signal lost
		case 1:
			b.dead.Store(false)
		case 2:
			s.Sync(ctx, []Outbound{a, b}) // the USB adapter is unplugged
		case 3:
			s.Sync(ctx, []Outbound{a, b, c}) // and plugged back in
		}
		time.Sleep(4 * time.Second) // let probes notice
	}
	b.dead.Store(false)
	time.Sleep(3 * time.Second)
	for _, st := range s.Stats() {
		if st.Active != 0 {
			t.Errorf("%s still counts %d active connections after all closed", st.Name, st.Active)
		}
	}
	for _, l := range s.all() {
		l.mu.Lock()
		n := len(l.open)
		l.mu.Unlock()
		if n != 0 {
			t.Errorf("%s still tracks %d sockets after all closed", l.Out.Name(), n)
		}
	}
	if g := runtime.NumGoroutine(); g > baseG+20 {
		t.Errorf("goroutines grew from %d to %d", baseG, g)
	}
	if h := heap(); firstHeap > 0 && h > firstHeap+32*mb {
		t.Errorf("heap grew from %.1f MB to %.1f MB", float64(firstHeap)/mb, float64(h)/mb)
	}
}

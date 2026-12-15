package core

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"testing"

	"linkfusion/internal/config"
	"linkfusion/internal/engine"
	"linkfusion/internal/proxy"
	"linkfusion/internal/rules"
)

// fakeOut dials for real but records that it was used.
type fakeOut struct {
	name string
	mu   sync.Mutex
	used int
}

func (f *fakeOut) Name() string { return f.name }
func (f *fakeOut) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	f.mu.Lock()
	f.used++
	f.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}
func (f *fakeOut) count() int { f.mu.Lock(); defer f.mu.Unlock(); return f.used }

func listener(t *testing.T) string {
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
			c.Close()
		}
	}()
	return ln.Addr().String()
}

func setup(t *testing.T, rs []rules.Rule) (*Router, *fakeOut, *fakeOut) {
	a, b := &fakeOut{name: "en0"}, &fakeOut{name: "en4"}
	s := engine.New([]engine.Outbound{a, b}, engine.Options{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return NewRouter(s, rules.NewSet(rs, false), log), a, b
}

func must(t *testing.T, match, action string) rules.Rule {
	r, err := rules.Parse(match, action)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRouterActions(t *testing.T) {
	target := listener(t)
	_, port, _ := net.SplitHostPort(target)
	r, a, b := setup(t, nil)
	ctx := context.Background()

	// aggregate (default): goes through the scheduler
	for i := 0; i < 4; i++ {
		c, err := r.DialContext(ctx, "tcp", target)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if a.count()+b.count() != 4 || a.count() == 0 || b.count() == 0 {
		t.Fatalf("aggregate spread %d/%d", a.count(), b.count())
	}

	// interface: always the named link
	r.SetRules(rules.NewSet([]rules.Rule{must(t, "port:"+port, "interface:en4")}, false))
	a0, b0 := a.count(), b.count()
	for i := 0; i < 3; i++ {
		c, err := r.DialContext(ctx, "tcp", target)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if a.count() != a0 || b.count() != b0+3 {
		t.Fatalf("interface rule used en0 %d en4 %d", a.count()-a0, b.count()-b0)
	}

	// direct: neither link
	r.SetRules(rules.NewSet([]rules.Rule{must(t, "ip-cidr:127.0.0.0/8", "direct")}, false))
	a0, b0 = a.count(), b.count()
	c, err := r.DialContext(ctx, "tcp", target)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if a.count() != a0 || b.count() != b0 {
		t.Fatal("direct went through a link")
	}

	// reject
	r.SetRules(rules.NewSet([]rules.Rule{must(t, "domain-suffix:ads.test", "reject")}, false))
	if _, err := r.DialContext(ctx, "tcp", "x.ads.test:443"); !errors.Is(err, proxy.ErrRejected) {
		t.Fatalf("want rejection, got %v", err)
	}

	// interface rule naming a missing link fails instead of leaking elsewhere
	r.SetRules(rules.NewSet([]rules.Rule{must(t, "port:"+port, "interface:en9")}, false))
	if _, err := r.DialContext(ctx, "tcp", target); !errors.Is(err, engine.ErrNoSuchLink) {
		t.Fatalf("want ErrNoSuchLink, got %v", err)
	}
}

// TestProcessRule routes by the program that opened the connection: this
// test binary itself.
func TestProcessRule(t *testing.T) {
	target := listener(t)
	r, a, b := setup(t, nil)
	if !r.procs.Supported() {
		t.Skip("no process lookup in this build")
	}
	self := rules.NormProcess(selfName(t))
	r.SetRules(rules.NewSet([]rules.Rule{must(t, "process:"+self, "interface:en0")}, false))

	// A proxy-like accepted connection whose client is us.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	cl, _ := net.Dial("tcp", ln.Addr().String())
	defer cl.Close()
	srv, _ := ln.Accept()
	defer srv.Close()
	ctx := proxy.WithSource(context.Background(), srv.RemoteAddr(), srv.LocalAddr())
	for i := 0; i < 3; i++ {
		c, err := r.DialContext(ctx, "tcp", target)
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if a.count() != 3 || b.count() != 0 {
		t.Fatalf("process rule: en0 %d en4 %d", a.count(), b.count())
	}
}

func selfName(t *testing.T) string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestNeedsRestartIgnoresNilVsEmpty(t *testing.T) {
	a := config.Default()
	b := a
	b.Interfaces = []string{}
	b.Rules = []config.Rule{{Match: "port:22", Action: "direct"}}
	b.Weights = map[string]float64{"en0": 2}
	if needsRestart(a, b) {
		t.Fatal("rules, weights or an empty interface list must not restart")
	}
	b.Interfaces = []string{"en0"}
	if !needsRestart(a, b) {
		t.Fatal("choosing interfaces must restart")
	}
}

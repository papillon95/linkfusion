package engine

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// These tests check the promise of the whole program with real sockets:
// downloads spread over two links of different speeds really get about the
// sum of both, which neither link reaches alone. Each fake link is a local
// connection slowed to a fixed rate shared by all its connections, like a
// broadband line or a phone hotspot.

// limiter lets rate bytes per second through, shared by every connection
// of one link.
type limiter struct {
	mu    sync.Mutex
	rate  float64
	start time.Time
	used  float64
}

func (l *limiter) take(n int) {
	l.mu.Lock()
	if l.start.IsZero() {
		l.start = time.Now()
	}
	now := time.Now()
	// Unused allowance does not pile up beyond a tenth of a second.
	if floor := now.Sub(l.start).Seconds()*l.rate - l.rate/10; l.used < floor {
		l.used = floor
	}
	l.used += float64(n)
	due := l.start.Add(time.Duration(l.used / l.rate * float64(time.Second)))
	l.mu.Unlock()
	time.Sleep(time.Until(due))
}

type slowConn struct {
	net.Conn
	lim    *limiter
	link   *slowLink
	closed atomic.Bool
}

func (c *slowConn) Close() error {
	c.closed.Store(true)
	return c.Conn.Close()
}

func (c *slowConn) Read(p []byte) (int, error) {
	// A link that went down delivers nothing; the connection just hangs,
	// as a real one does when the phone hotspot drops.
	for c.link.dead.Load() {
		if c.closed.Load() {
			return 0, net.ErrClosed
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(p) > 16<<10 {
		p = p[:16<<10]
	}
	n, err := c.Conn.Read(p)
	c.lim.take(n)
	return n, err
}

// slowLink is an Outbound that connects every address to one local server
// through a link limited to rate bytes per second.
type slowLink struct {
	name   string
	server string
	lim    *limiter
	dead   atomic.Bool
}

func (s *slowLink) Name() string { return s.name }

func (s *slowLink) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if s.dead.Load() {
		<-ctx.Done() // like a dial into a dead network: no answer
		return nil, ctx.Err()
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", s.server)
	if err != nil {
		return nil, err
	}
	return &slowConn{Conn: c, lim: s.lim, link: s}, nil
}

// source serves data: each connection gets chunk bytes and is closed, or
// data until the client leaves when chunk is 0.
func source(t *testing.T, chunk int) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	buf := make([]byte, 64<<10)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				left := chunk
				for chunk == 0 || left > 0 {
					n := len(buf)
					if chunk > 0 && left < n {
						n = left
					}
					if _, err := c.Write(buf[:n]); err != nil {
						return
					}
					left -= n
				}
			}()
		}
	}()
	return ln.Addr().String()
}

const mb = 1 << 20

// fetch downloads with workers connections at once for d, the way Steam or a
// download manager does, and returns bytes per second.
func fetch(dial func(ctx context.Context, network, address string) (net.Conn, error), workers int, d time.Duration) float64 {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var total atomic.Int64
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64<<10)
			for ctx.Err() == nil {
				c, err := dial(ctx, "tcp", "cdn.example:443")
				if err != nil {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				stop := context.AfterFunc(ctx, func() { c.Close() })
				for {
					n, err := c.Read(buf)
					total.Add(int64(n))
					if err != nil {
						break
					}
				}
				stop()
				c.Close()
			}
		}()
	}
	wg.Wait()
	return float64(total.Load()) / time.Since(start).Seconds()
}

func throughput(t *testing.T, chunk, workers int) {
	if testing.Short() {
		t.Skip("takes a few seconds")
	}
	server := source(t, chunk)
	fast := &slowLink{name: "broadband", server: server, lim: &limiter{rate: 8 * mb}}

	alone := fetch(fast.DialContext, workers, 2*time.Second)

	opts := DefaultOptions()
	opts.Log = quiet()
	opts.ProbeTargets = []string{server}
	s := New([]Outbound{&slowLink{name: "broadband", server: server, lim: &limiter{rate: 8 * mb}},
		&slowLink{name: "phone", server: server, lim: &limiter{rate: 4 * mb}}}, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)
	both := fetch(s.DialContext, workers, 3*time.Second)

	t.Logf("fastest link alone %.1f MB/s, both through the scheduler %.1f MB/s (%.2f×)", alone/mb, both/mb, both/alone)
	if alone > 8.8*mb {
		t.Fatalf("the test link is not limited: %.1f MB/s", alone/mb)
	}
	if both < 0.85*12*mb {
		t.Fatalf("two links of 8 and 4 MB/s gave only %.1f MB/s together", both/mb)
	}
	if both < 1.3*alone {
		t.Fatalf("together %.1f MB/s is not clearly faster than the fastest link alone %.1f MB/s", both/mb, alone/mb)
	}
}

// Steam and most download managers fetch many pieces of about 1 MB, each on
// a new connection.
func TestThroughputManyPieces(t *testing.T) { throughput(t, 1*mb, 8) }

// Some tools keep a few long connections open for the whole download.
func TestThroughputLongConnections(t *testing.T) { throughput(t, 0, 6) }

// When one link dies in the middle of a download, the connections on it
// must not hang: they are closed within seconds and the download carries on
// over the other link at its full speed.
func TestLinkDiesDuringDownload(t *testing.T) {
	if testing.Short() {
		t.Skip("takes a few seconds")
	}
	server := source(t, 0)
	broadband := &slowLink{name: "broadband", server: server, lim: &limiter{rate: 4 * mb}}
	phone := &slowLink{name: "phone", server: server, lim: &limiter{rate: 4 * mb}}
	opts := DefaultOptions()
	opts.Log = quiet()
	opts.ProbeTargets = []string{server}
	opts.ProbeInterval = 500 * time.Millisecond
	opts.ProbeTimeout = 300 * time.Millisecond
	s := New([]Outbound{broadband, phone}, opts)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx)

	// Each worker dials with a short timeout, as programs do.
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return s.DialContext(c, network, address)
	}
	done := make(chan float64)
	go func() { done <- fetch(dial, 6, 9*time.Second) }()
	time.Sleep(2 * time.Second)
	if a := perLink(s)["phone"]; a == 0 {
		t.Fatal("the phone link carried nothing before it died")
	}
	phone.dead.Store(true)
	died := time.Now()
	for perLink(s)["phone"] > 0 {
		if time.Since(died) > 6*time.Second {
			t.Fatalf("connections still stuck on the dead link after %v: %v", time.Since(died).Round(time.Second), perLink(s))
		}
		time.Sleep(100 * time.Millisecond)
	}
	moved := time.Since(died)
	before := s.Stats()[0].RxBytes
	time.Sleep(2 * time.Second)
	rate := float64(s.Stats()[0].RxBytes-before) / 2
	<-done
	t.Logf("stuck connections closed %v after the link died; broadband then carried %.1f MB/s with %d connections",
		moved.Round(100*time.Millisecond), rate/mb, perLink(s)["broadband"])
	if rate < 0.8*4*mb {
		t.Fatalf("after the phone link died the download ran at only %.1f MB/s", rate/mb)
	}
}

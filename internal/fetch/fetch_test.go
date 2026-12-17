package fetch

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const mib = 1 << 20

// bucket is a simple shared token bucket (bytes/s), debt style.
type bucket struct {
	mu     sync.Mutex
	rate   float64
	tokens float64
	last   time.Time
}

func newBucket(rate float64) *bucket { return &bucket{rate: rate, last: time.Now()} }

func (b *bucket) take(n int) {
	b.mu.Lock()
	now := time.Now()
	b.tokens += now.Sub(b.last).Seconds() * b.rate
	if burst := b.rate / 20; b.tokens > burst { // ~50ms burst
		b.tokens = burst
	}
	b.last = now
	b.tokens -= float64(n)
	var wait time.Duration
	if b.tokens < 0 {
		wait = time.Duration(-b.tokens / b.rate * float64(time.Second))
	}
	b.mu.Unlock()
	if wait > 0 {
		time.Sleep(wait)
	}
}

type limitedConn struct {
	net.Conn
	b *bucket
}

func (c *limitedConn) Read(p []byte) (int, error) {
	if len(p) > 32<<10 {
		p = p[:32<<10]
	}
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.b.take(n)
	}
	return n, err
}

func limitedPath(name string, rate float64) Path {
	b := newBucket(rate)
	return Path{Name: name, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		c, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &limitedConn{Conn: c, b: b}, nil
	}}
}

func failingPath(name string) Path {
	return Path{Name: name, Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
		return nil, errors.New("simulated: network unreachable")
	}}
}

func randomData(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func serveFile(data []byte, etag string) http.HandlerFunc {
	mod := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, "file.bin", mod, bytes.NewReader(data))
	}
}

func checkFile(t *testing.T, path string, want []byte) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(got) != sha256.Sum256(want) {
		t.Fatalf("content mismatch: got %d bytes, want %d", len(got), len(want))
	}
	if _, err := os.Stat(path + ".part"); !os.IsNotExist(err) {
		t.Fatalf(".part file left behind: %v", err)
	}
}

func pathByName(p Progress, name string) PathProgress {
	for _, pp := range p.Paths {
		if pp.Name == name {
			return pp
		}
	}
	return PathProgress{}
}

func TestAggregation(t *testing.T) {
	data := randomData(t, 24*mib)
	srv := httptest.NewServer(serveFile(data, `"v1"`))
	defer srv.Close()

	const rateA, rateB = 8 * mib, 4 * mib
	paths := []Path{limitedPath("A", rateA), limitedPath("B", rateB)}
	dest := filepath.Join(t.TempDir(), "out.bin")
	// Pre-existing destination must be overwritten.
	os.WriteFile(dest, []byte("old"), 0o644)

	var calls atomic.Int32
	start := time.Now()
	p, err := Download(context.Background(), srv.URL+"/file.bin", dest, paths,
		Options{ChunkSize: 1 * mib, PerPath: 4}, func(Progress) { calls.Add(1) })
	el := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
	a, b := pathByName(p, "A"), pathByName(p, "B")
	fastOnly := time.Duration(float64(len(data)) / rateA * float64(time.Second))
	ideal := time.Duration(float64(len(data)) / (rateA + rateB) * float64(time.Second))
	t.Logf("elapsed %v (fast path alone ≈ %v, ideal ≈ %v); A=%d B=%d bytes; split=%v; progress calls=%d",
		el.Round(time.Millisecond), fastOnly, ideal, a.Bytes, b.Bytes, p.Split, calls.Load())
	if !p.Split || p.Total != int64(len(data)) || p.Done != p.Total {
		t.Fatalf("bad progress: %+v", p)
	}
	if a.Bytes == 0 || b.Bytes == 0 {
		t.Fatalf("both paths should carry bytes: A=%d B=%d", a.Bytes, b.Bytes)
	}
	if a.Bytes+b.Bytes != int64(len(data)) {
		t.Fatalf("path bytes %d != size %d (duplicate work?)", a.Bytes+b.Bytes, len(data))
	}
	// The slow path must carry a fair share (ideal: rateB/(rateA+rateB)).
	// Time is only a loose check: shared CI machines add overhead.
	if share, want := float64(b.Bytes)/float64(len(data)), float64(rateB)/float64(rateA+rateB); share < 0.6*want {
		t.Fatalf("slow path carried %.0f%%, want about %.0f%%", share*100, want*100)
	}
	if el > time.Duration(1.1*float64(fastOnly)) {
		t.Fatalf("no aggregation: took %v, fast path alone would take %v", el, fastOnly)
	}
	if calls.Load() < 2 {
		t.Fatalf("progress called %d times", calls.Load())
	}
}

func TestNoRangeSupport(t *testing.T) {
	data := randomData(t, 3*mib)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		w.Write(data)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	p, err := Download(context.Background(), srv.URL, dest,
		[]Path{limitedPath("A", 64*mib), limitedPath("B", 64*mib)}, Options{ChunkSize: 256 << 10}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
	if p.Split {
		t.Fatal("expected Split=false")
	}
	if p.Done != int64(len(data)) || p.Total != int64(len(data)) {
		t.Fatalf("bad progress %+v", p)
	}
}

func TestSmallFileSingleStream(t *testing.T) {
	data := randomData(t, 300<<10)
	srv := httptest.NewServer(serveFile(data, `"s"`))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "small.bin")
	p, err := Download(context.Background(), srv.URL, dest, []Path{limitedPath("A", 64*mib)}, Options{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
	if p.Split {
		t.Fatal("expected Split=false for small file")
	}
}

func TestFailingPath(t *testing.T) {
	data := randomData(t, 8*mib)
	srv := httptest.NewServer(serveFile(data, `"v1"`))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	// B first so the probe has to fall back too.
	p, err := Download(context.Background(), srv.URL, dest,
		[]Path{failingPath("B"), limitedPath("A", 32*mib)}, Options{ChunkSize: 1 * mib, PerPath: 4}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
	a, b := pathByName(p, "A"), pathByName(p, "B")
	if !b.Failed || b.Bytes != 0 {
		t.Fatalf("B should be failed with 0 bytes: %+v", b)
	}
	if a.Failed || a.Bytes != int64(len(data)) {
		t.Fatalf("A should carry everything: %+v", a)
	}
}

func TestAllPathsFail(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "out.bin")
	_, err := Download(context.Background(), "http://127.0.0.1:1/x", dest,
		[]Path{failingPath("A"), failingPath("B")}, Options{}, nil)
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestFileChanges(t *testing.T) {
	v1 := randomData(t, 8*mib)
	v2 := randomData(t, 8*mib)
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reqs.Add(1) <= 3 {
			serveFile(v1, `"v1"`)(w, r)
		} else {
			serveFile(v2, `"v2"`)(w, r)
		}
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	_, err := Download(context.Background(), srv.URL, dest,
		[]Path{limitedPath("A", 8*mib), limitedPath("B", 8*mib)}, Options{ChunkSize: 1 * mib, PerPath: 2}, nil)
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("expected file-changed error, got %v", err)
	}
	if _, serr := os.Stat(dest); !os.IsNotExist(serr) {
		t.Fatal("dest must not be created on error")
	}
}

func TestRedirect(t *testing.T) {
	data := randomData(t, 6*mib)
	mux := http.NewServeMux()
	mux.Handle("/real.bin", serveFile(data, `"r"`))
	mux.HandleFunc("/go", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/real.bin", http.StatusFound)
	})
	var redirects atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/go" {
			redirects.Add(1)
		}
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	p, err := Download(context.Background(), srv.URL+"/go", dest,
		[]Path{limitedPath("A", 64*mib), limitedPath("B", 64*mib)}, Options{ChunkSize: 1 * mib}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
	if !strings.HasSuffix(p.URL, "/real.bin") {
		t.Fatalf("final URL not used: %s", p.URL)
	}
	if n := redirects.Load(); n != 1 {
		t.Fatalf("redirect followed %d times; range requests should use the final URL", n)
	}
}

func TestCancel(t *testing.T) {
	data := randomData(t, 16*mib)
	srv := httptest.NewServer(serveFile(data, `"c"`))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(400*time.Millisecond, cancel)
	start := time.Now()
	_, err := Download(ctx, srv.URL, dest,
		[]Path{limitedPath("A", 1*mib), limitedPath("B", 1*mib)}, Options{ChunkSize: 1 * mib}, nil)
	el := time.Since(start)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if el > 2*time.Second {
		t.Fatalf("cancel took %v", el)
	}
	if _, serr := os.Stat(dest); !os.IsNotExist(serr) {
		t.Fatal("dest must not exist after cancel")
	}
}

func TestStall(t *testing.T) {
	old := stallTimeout
	stallTimeout = 300 * time.Millisecond
	defer func() { stallTimeout = old }()
	data := randomData(t, 4*mib)
	var stalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The first range request after the probe hangs after its headers.
		if r.Header.Get("Range") != "bytes=0-0" && stalls.Add(1) == 1 {
			var a, z int
			if _, err := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &z); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, z, len(data)))
			w.Header().Set("Content-Length", strconv.Itoa(z-a+1))
			w.WriteHeader(http.StatusPartialContent)
			w.Write(data[a : a+1000]) // some data, then silence
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		serveFile(data, `"st"`)(w, r)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	_, err := Download(context.Background(), srv.URL, dest,
		[]Path{limitedPath("A", 64*mib)}, Options{ChunkSize: 1 * mib, PerPath: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
}

func TestParseContentRange(t *testing.T) {
	f, l, tot, ok := parseContentRange("bytes 0-0/1234")
	if !ok || f != 0 || l != 0 || tot != 1234 {
		t.Fatal(f, l, tot, ok)
	}
	if _, _, tot, ok = parseContentRange("bytes 0-9/*"); !ok || tot != -1 {
		t.Fatal(tot, ok)
	}
	if _, _, _, ok = parseContentRange("bytes x-9/10"); ok {
		t.Fatal("should fail")
	}
}

func TestFileName(t *testing.T) {
	cases := []struct {
		url, cd, want string
	}{
		{"https://x.com/a/b/file.zip?x=1", "", "file.zip"},
		{"https://x.com/a/my%20file.iso", "", "my file.iso"},
		{"https://x.com/", "", "download"},
		{"https://x.com/dl", `attachment; filename="report.pdf"`, "report.pdf"},
		{"https://x.com/dl", `attachment; filename*=UTF-8''%E6%96%87%E4%BB%B6.txt`, "文件.txt"},
		{"https://x.com/dl", `attachment; filename="../../etc/passwd"`, "passwd"},
		{"https://x.com/dl", `attachment; filename="a<b>:c?.txt"`, "a_b__c_.txt"},
		{"https://x.com/CON.txt", "", "_CON.txt"},
		{"https://x.com/..", "", "download"},
	}
	for _, c := range cases {
		h := http.Header{}
		if c.cd != "" {
			h.Set("Content-Disposition", c.cd)
		}
		if got := FileName(c.url, h); got != c.want {
			t.Errorf("FileName(%q, %q) = %q, want %q", c.url, c.cd, got, c.want)
		}
	}
}

// With the default 4 MiB chunks the 48 MiB file is only 12 chunks for 8
// workers, so finishing fast relies on tail stealing.
func TestAggregationTailStealing(t *testing.T) {
	data := randomData(t, 48*mib)
	srv := httptest.NewServer(serveFile(data, `"v1"`))
	defer srv.Close()
	const rateA, rateB = 8 * mib, 2 * mib
	dest := filepath.Join(t.TempDir(), "out.bin")
	start := time.Now()
	p, err := Download(context.Background(), srv.URL, dest,
		[]Path{limitedPath("A", rateA), limitedPath("B", rateB)}, Options{}, nil)
	el := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
	a, b := pathByName(p, "A"), pathByName(p, "B")
	fastOnly := time.Duration(float64(len(data)) / rateA * float64(time.Second))
	ideal := time.Duration(float64(len(data)) / (rateA + rateB) * float64(time.Second))
	t.Logf("elapsed %v (fast path alone ≈ %v, ideal ≈ %v); A=%d B=%d bytes",
		el.Round(time.Millisecond), fastOnly, ideal, a.Bytes, b.Bytes)
	if a.Bytes == 0 || b.Bytes == 0 || a.Bytes+b.Bytes != int64(len(data)) {
		t.Fatalf("bad path bytes A=%d B=%d", a.Bytes, b.Bytes)
	}
	if el <= fastOnly {
		return
	}
	// Slower than the fast path alone should be: measure that on this
	// machine (shared CI machines add overhead to both) and compare.
	start = time.Now()
	if _, err := Download(context.Background(), srv.URL, filepath.Join(t.TempDir(), "fast.bin"),
		[]Path{limitedPath("A", rateA)}, Options{}, nil); err != nil {
		t.Fatal(err)
	}
	alone := time.Since(start)
	t.Logf("fast path alone, measured: %v", alone.Round(time.Millisecond))
	if el > alone {
		t.Fatalf("slow path held back the download: %v, fast path alone %v", el, alone)
	}
}

// pathVia sends every connection of this path to srv, whatever host the URL
// names: like a second network that reaches a different CDN edge or a
// login page.
func pathVia(name string, srv *httptest.Server) Path {
	addr := srv.Listener.Addr().String()
	return Path{Name: name, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}}
}

// A second network reaches a copy with another ETag: that network stops
// being used, the download still finishes on the first.
func TestOtherCopyOnOnePath(t *testing.T) {
	data := randomData(t, 8*mib)
	a := httptest.NewServer(serveFile(data, `"edge-a"`))
	defer a.Close()
	b := httptest.NewServer(serveFile(data, `"edge-b"`))
	defer b.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	_, err := Download(context.Background(), a.URL+"/f.bin", dest,
		[]Path{pathVia("A", a), pathVia("B", b)}, Options{ChunkSize: mib, PerPath: 2}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
}

// A login page on the first network (511, or a 200 HTML page) must neither
// fail the download nor end up saved as the file.
func TestLoginPageOnOnePath(t *testing.T) {
	data := randomData(t, 4*mib)
	good := httptest.NewServer(serveFile(data, `"v1"`))
	defer good.Close()
	for _, code := range []int{http.StatusNetworkAuthenticationRequired, http.StatusOK} {
		portal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(code)
			w.Write([]byte("<html>login</html>"))
		}))
		dest := filepath.Join(t.TempDir(), "out.bin")
		_, err := Download(context.Background(), good.URL+"/f.zip", dest,
			[]Path{pathVia("hotel", portal), pathVia("home", good)}, Options{ChunkSize: mib}, nil)
		portal.Close()
		if err != nil {
			t.Fatalf("portal answering %d: %v", code, err)
		}
		checkFile(t, dest, data)
	}
}

// A link that drops every 512 KiB still finishes: attempts that made
// progress are not failures.
func TestFlakyButProgressing(t *testing.T) {
	data := randomData(t, 6*mib)
	inner := serveFile(data, `"v1"`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner(&cutWriter{ResponseWriter: w, left: 512 << 10}, r)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	_, err := Download(context.Background(), srv.URL+"/f.bin", dest,
		[]Path{pathVia("A", srv)}, Options{ChunkSize: 4 * mib, PerPath: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
}

type cutWriter struct {
	http.ResponseWriter
	left int
}

func (c *cutWriter) Write(p []byte) (int, error) {
	if c.left <= 0 {
		panic(http.ErrAbortHandler) // drop the connection
	}
	if len(p) > c.left {
		p = p[:c.left]
	}
	c.left -= len(p)
	return c.ResponseWriter.Write(p)
}

// A signed link that expires mid-download is followed again.
func TestExpiredLinkIsRenewed(t *testing.T) {
	data := randomData(t, 6*mib)
	inner := serveFile(data, `"v1"`)
	var sig atomic.Int32
	var served atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, fmt.Sprintf("/file?sig=%d", sig.Load()), http.StatusFound)
			return
		}
		if r.URL.Query().Get("sig") != strconv.Itoa(int(sig.Load())) {
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		if served.Add(1) == 3 {
			sig.Add(1) // the link expires after a couple of chunks
		}
		inner(w, r)
	}))
	defer srv.Close()
	dest := filepath.Join(t.TempDir(), "out.bin")
	_, err := Download(context.Background(), srv.URL+"/start", dest,
		[]Path{pathVia("A", srv)}, Options{ChunkSize: mib, PerPath: 1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, dest, data)
}

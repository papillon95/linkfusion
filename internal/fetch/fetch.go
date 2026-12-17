// Package fetch downloads a single HTTP(S) URL over several network paths at
// once (one path = one physical interface) by splitting the file into byte
// ranges, so one download gets the combined bandwidth of all networks.
package fetch

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Path is one network path (normally one physical interface).
type Path struct {
	Name string
	Dial func(ctx context.Context, network, addr string) (net.Conn, error)
}

// Options tunes a download. Zero values mean defaults.
type Options struct {
	ChunkSize int64 // default 4 MiB
	PerPath   int   // concurrent connections per path, default 4
	Retries   int   // per chunk, default 5
	UserAgent string
}

// PathProgress is the per-path part of Progress.
type PathProgress struct {
	Name   string
	Bytes  int64
	Rate   float64 // bytes/s, ~1s window
	Conns  int
	Failed bool
}

// Progress describes the state of a download.
type Progress struct {
	URL, File string
	Total     int64 // -1 unknown
	Done      int64
	Rate      float64
	Paths     []PathProgress
	Split     bool // false = server cannot do ranges, single stream
}

const (
	defaultChunk   = 4 << 20
	defaultPerPath = 4
	defaultRetries = 5
	minSteal       = 512 << 10 // only steal from ranges with more than this left
	minStealShare  = 256 << 10 // never hand a thief less than this
	pathFailLimit  = 3         // consecutive failures that kill a path
	readBuf        = 64 << 10
)

// Tunables (variables so tests can shorten them).
var (
	stallTimeout   = 15 * time.Second
	probeStagger   = 1500 * time.Millisecond
	progressPeriod = 500 * time.Millisecond
	// probeHold is how long a 200 (no range support) waits for another
	// path to answer 206 before the download goes single-stream.
	probeHold = 3 * time.Second
	// refreshEvery limits how often an expired signed URL is re-resolved.
	refreshEvery = 30 * time.Second
)

var (
	errChanged = errors.New("fetch: remote file changed during download (validator mismatch)")
	errStalled = errors.New("fetch: no data received for too long")
	errShort   = errors.New("fetch: response ended before range was complete")
	errExpired = errors.New("fetch: the download link expired")
)

type pathState struct {
	p      Path
	client *http.Client
	tr     *http.Transport

	bytes  atomic.Int64
	conns  atomic.Int32
	rate   atomic.Uint64 // float64 bits, updated by the progress ticker
	failed atomic.Bool
	consec int // consecutive failures, guarded by dl.mu
}

func (ps *pathState) rateVal() float64 { return math.Float64frombits(ps.rate.Load()) }

// connRate estimates the speed of one connection on this path.
func (ps *pathState) connRate() float64 {
	c := ps.conns.Load()
	if c < 1 {
		c = 1
	}
	return ps.rateVal() / float64(c)
}

type chunk struct {
	pos, end int64 // pos = next byte to write, end exclusive; guarded by dl.mu
	fails    int
	owner    int // path index while in flight
	pref     int // preferred path for the first attempt (-1 = any)
}

type dl struct {
	ctx    context.Context
	cancel context.CancelCauseFunc
	o      Options

	orig    string    // URL as given; re-resolved when a signed link expires
	url     string    // final URL after redirects; guarded by mu once ranged starts
	probePi int       // path that answered the probe
	refresh time.Time // last re-resolve, guarded by mu
	dest    string
	f       *os.File
	paths   []*pathState
	total   int64
	valid   string // If-Range validator ("" = none usable)
	split   bool
	started time.Time

	done atomic.Int64

	mu       sync.Mutex
	cond     *sync.Cond
	queue    []*chunk
	inflight map[*chunk]struct{}
	pending  int // chunks not finished (queued + in flight)
	steal    bool
	err      error
}

// Download saves url to dest (writes dest+".part" then renames). progress is
// called about every 500ms and once at the end (may be nil).
func Download(ctx context.Context, url, dest string, paths []Path, o Options, progress func(Progress)) (Progress, error) {
	if o.ChunkSize <= 0 {
		o.ChunkSize = defaultChunk
	}
	if o.PerPath <= 0 {
		o.PerPath = defaultPerPath
	}
	if o.Retries <= 0 {
		o.Retries = defaultRetries
	}
	if o.UserAgent == "" {
		o.UserAgent = "LinkFusion-fetch/1.0"
	}
	d := &dl{o: o, orig: url, url: url, dest: dest, total: -1, started: time.Now(), inflight: map[*chunk]struct{}{}}
	d.cond = sync.NewCond(&d.mu)
	d.ctx, d.cancel = context.WithCancelCause(ctx)
	defer d.cancel(nil)
	if len(paths) == 0 {
		return d.snapshot(nil), errors.New("fetch: no network paths")
	}
	for _, p := range paths {
		d.paths = append(d.paths, newPathState(p, o.PerPath))
	}
	defer func() {
		for _, ps := range d.paths {
			ps.tr.CloseIdleConnections()
		}
	}()

	// Progress ticker.
	var tickWG sync.WaitGroup
	tickStop := make(chan struct{})
	tickWG.Add(1)
	go func() {
		defer tickWG.Done()
		d.ticker(tickStop, progress)
	}()

	err := d.run()

	close(tickStop)
	tickWG.Wait()
	final := d.snapshot(nil)
	if el := time.Since(d.started).Seconds(); el > 0 {
		final.Rate = float64(final.Done) / el
	}
	if progress != nil {
		progress(final)
	}
	return final, err
}

func newPathState(p Path, perPath int) *pathState {
	dial := p.Dial
	if dial == nil {
		dial = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dial,
		ForceAttemptHTTP2:     false,
		TLSNextProto:          map[string]func(string, *tls.Conn) http.RoundTripper{},
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		ExpectContinueTimeout: time.Second,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          perPath * 4,
		MaxIdleConnsPerHost:   perPath * 2,
		MaxConnsPerHost:       perPath*2 + 4,
		DisableCompression:    true,
	}
	return &pathState{p: p, tr: tr, client: &http.Client{Transport: tr}}
}

func (d *dl) newRequest(ctx context.Context, url string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", d.o.UserAgent)
	req.Header.Set("Accept-Encoding", "identity")
	return req, nil
}

type probeResult struct {
	pi     int
	resp   *http.Response
	cancel context.CancelCauseFunc
	err    error
}

// probe sends "Range: bytes=0-0" on the first path, starting the next path
// in parallel whenever one fails or is slow to answer. The first usable
// response wins; its path is the preferred path for single-stream mode.
func (d *dl) probe() (probeResult, error) {
	n := len(d.paths)
	ch := make(chan probeResult, n)
	cancels := make([]context.CancelCauseFunc, n)
	launch := func(i int) {
		pctx, cancel := context.WithCancelCause(d.ctx)
		cancels[i] = cancel
		go func() {
			req, err := d.newRequest(pctx, d.url)
			if err != nil {
				ch <- probeResult{pi: i, cancel: cancel, err: err}
				return
			}
			req.Header.Set("Range", "bytes=0-0")
			resp, err := d.paths[i].client.Do(req)
			ch <- probeResult{pi: i, resp: resp, cancel: cancel, err: err}
		}()
	}
	next, outstanding := 1, 1
	launch(0)
	timer := time.NewTimer(probeStagger)
	defer timer.Stop()
	var lastErr error
	var held probeResult // a 200 kept while other paths still may answer 206
	closeProbe := func(r probeResult) {
		r.resp.Body.Close()
		r.cancel(nil)
	}
	for {
		select {
		case r := <-ch:
			outstanding--
			if r.err == nil {
				switch r.resp.StatusCode {
				case http.StatusPartialContent, http.StatusRequestedRangeNotSatisfiable:
					if held.resp != nil {
						closeProbe(held)
					}
					d.drainProbes(ch, outstanding, cancels, r.pi)
					return r, nil
				case http.StatusOK:
					// No range support, or a login page or proxy on this
					// path. Ask the other paths too: a 206 from one of
					// them wins.
					if held.resp == nil {
						held = r
						for next < n {
							launch(next)
							next++
							outstanding++
						}
						timer.Reset(probeHold)
					} else {
						closeProbe(r)
					}
				default:
					// One path's answer: on another network the same URL
					// may work (a login page answers 511, a proxy 403).
					lastErr = fmt.Errorf("fetch: server answered %s", r.resp.Status)
					closeProbe(r)
					r.err = lastErr
				}
			} else {
				r.cancel(nil)
				lastErr = r.err
			}
			if r.err != nil {
				d.mu.Lock()
				d.paths[r.pi].consec++
				d.mu.Unlock()
				if next < n {
					launch(next)
					next++
					outstanding++
					if held.resp == nil {
						timer.Reset(probeStagger)
					}
				}
			}
			if outstanding == 0 {
				if held.resp != nil {
					d.drainProbes(ch, 0, cancels, held.pi)
					return held, nil
				}
				if ctxErr := d.ctxErr(); ctxErr != nil {
					return probeResult{}, ctxErr
				}
				return probeResult{}, fmt.Errorf("fetch: no path could reach the server: %w", lastErr)
			}
		case <-timer.C:
			if held.resp != nil {
				d.drainProbes(ch, outstanding, cancels, held.pi)
				return held, nil
			}
			if next < n {
				launch(next)
				next++
				outstanding++
				timer.Reset(probeStagger)
			}
		case <-d.ctx.Done():
			if held.resp != nil {
				closeProbe(held)
			}
			d.drainProbes(ch, outstanding, cancels, -1)
			return probeResult{}, d.ctxErr()
		}
	}
}

// drainProbes cancels and cleans up the probes other than the winner.
func (d *dl) drainProbes(ch chan probeResult, outstanding int, cancels []context.CancelCauseFunc, winner int) {
	for i, c := range cancels {
		if c != nil && i != winner {
			c(nil)
		}
	}
	go func() {
		for ; outstanding > 0; outstanding-- {
			r := <-ch
			if r.resp != nil {
				r.resp.Body.Close()
			}
			r.cancel(nil)
		}
	}()
}

func (d *dl) ctxErr() error {
	if d.ctx.Err() == nil {
		return nil
	}
	return context.Cause(d.ctx)
}

func (d *dl) run() error {
	pr, err := d.probe()
	if err != nil {
		return err
	}
	resp := pr.resp
	d.mu.Lock()
	d.url = resp.Request.URL.String() // final URL after redirects
	d.probePi = pr.pi
	d.mu.Unlock()

	f, err := os.OpenFile(d.dest+".part", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		resp.Body.Close()
		pr.cancel(nil)
		return err
	}
	d.f = f
	closed := false
	defer func() {
		if !closed {
			f.Close()
		}
	}()

	switch resp.StatusCode {
	case http.StatusOK:
		// No range support: keep streaming the probe body.
		d.setTotal(resp.ContentLength)
		err = d.plain(pr)
	case http.StatusRequestedRangeNotSatisfiable:
		resp.Body.Close()
		pr.cancel(nil)
		if _, _, tot, ok := parseContentRange(resp.Header.Get("Content-Range")); ok && tot == 0 {
			d.setTotal(0) // empty file
		} else {
			err = fmt.Errorf("fetch: server answered %s", resp.Status)
		}
	case http.StatusPartialContent:
		first, _, tot, ok := parseContentRange(resp.Header.Get("Content-Range"))
		d.valid = validator(resp.Header)
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		pr.cancel(nil)
		if !ok || first != 0 || tot < 0 {
			// Size unknown: fall back to one plain stream.
			err = d.plain(probeResult{pi: pr.pi})
			break
		}
		d.setTotal(tot)
		err = d.ranged(pr.pi)
	}
	if err != nil {
		return err
	}

	if got := d.done.Load(); d.total >= 0 && got != d.total {
		return fmt.Errorf("fetch: size mismatch: got %d bytes, want %d", got, d.total)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closed = true
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(d.dest+".part", d.dest); err != nil {
		// Some platforms refuse to replace an existing file.
		os.Remove(d.dest)
		if err2 := os.Rename(d.dest+".part", d.dest); err2 != nil {
			return err2
		}
	}
	return nil
}

// validator picks a strong validator usable with If-Range.
func validator(h http.Header) string {
	if et := h.Get("ETag"); et != "" && !strings.HasPrefix(et, "W/") {
		return et
	}
	return h.Get("Last-Modified")
}

// parseContentRange parses "bytes a-b/total" (total -1 when "*").
func parseContentRange(s string) (first, last, total int64, ok bool) {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "bytes ") {
		return 0, 0, 0, false
	}
	s = strings.TrimSpace(s[len("bytes "):])
	rng, tot, found := strings.Cut(s, "/")
	if !found {
		return 0, 0, 0, false
	}
	total = -1
	if tot != "*" {
		t, err := strconv.ParseInt(tot, 10, 64)
		if err != nil || t < 0 {
			return 0, 0, 0, false
		}
		total = t
	}
	if rng == "*" {
		return -1, -1, total, true
	}
	a, b, found := strings.Cut(rng, "-")
	if !found {
		return 0, 0, 0, false
	}
	fa, err1 := strconv.ParseInt(a, 10, 64)
	lb, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil || fa < 0 || lb < fa {
		return 0, 0, 0, false
	}
	return fa, lb, total, true
}

// ranged downloads with range requests. Large files are split across all
// paths; small ones use a single stream on the preferred path with failover.
func (d *dl) ranged(pref int) error {
	if d.total == 0 {
		return nil
	}
	if err := d.f.Truncate(d.total); err != nil {
		return err
	}
	perPath := d.o.PerPath
	d.mu.Lock()
	if d.total < 2*d.o.ChunkSize {
		d.split = false
		perPath = 1
		d.queue = []*chunk{{pos: 0, end: d.total, pref: pref}}
	} else {
		d.split = true
		d.steal = true
		for off := int64(0); off < d.total; off += d.o.ChunkSize {
			d.queue = append(d.queue, &chunk{pos: off, end: min(off+d.o.ChunkSize, d.total), pref: -1})
		}
	}
	d.pending = len(d.queue)
	d.mu.Unlock()

	// Wake waiting workers when the download is aborted or cancelled.
	stopWake := context.AfterFunc(d.ctx, func() {
		d.mu.Lock()
		d.cond.Broadcast()
		d.mu.Unlock()
	})
	defer stopWake()

	var wg sync.WaitGroup
	for pi := range d.paths {
		for w := 0; w < perPath; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				d.worker(pi)
			}()
		}
	}
	wg.Wait()

	d.mu.Lock()
	defer d.mu.Unlock()
	if d.err != nil {
		return d.err
	}
	if err := d.ctxErr(); err != nil {
		return err
	}
	if d.pending != 0 {
		return errors.New("fetch: download incomplete")
	}
	return nil
}

func (d *dl) fail(err error) {
	// d.mu held.
	if d.err == nil {
		d.err = err
		d.cancel(err)
	}
	d.cond.Broadcast()
}

// next returns the next piece of work for a worker on path pi, or nil when
// the worker should exit.
func (d *dl) next(pi int) *chunk {
	d.mu.Lock()
	defer d.mu.Unlock()
	ps := d.paths[pi]
	for {
		if d.err != nil || d.ctx.Err() != nil || d.pending == 0 || ps.failed.Load() {
			return nil
		}
		for i, c := range d.queue {
			if c.pref >= 0 && c.pref != pi && c.fails == 0 && !d.paths[c.pref].failed.Load() {
				continue // reserved for the preferred path's first attempt
			}
			d.queue = append(d.queue[:i], d.queue[i+1:]...)
			c.owner = pi
			d.inflight[c] = struct{}{}
			return c
		}
		if d.steal {
			if c := d.stealLocked(pi); c != nil {
				return c
			}
		}
		d.cond.Wait()
	}
}

// stealLocked splits the in-flight range expected to finish last and hands
// its tail to the idle worker. The share is proportional to the speeds of
// the two connections so both halves finish at about the same time.
func (d *dl) stealLocked(pi int) *chunk {
	// Compare by time-to-finish when every owner's speed is known, else by
	// bytes left.
	byTime := true
	for c := range d.inflight {
		if d.paths[c.owner].connRate() <= 0 {
			byTime = false
		}
	}
	var victim *chunk
	var worst float64
	for c := range d.inflight {
		rem := c.end - c.pos
		if rem <= minSteal {
			continue
		}
		eta := float64(rem)
		if byTime {
			eta /= d.paths[c.owner].connRate()
		}
		if victim == nil || eta > worst {
			victim, worst = c, eta
		}
	}
	if victim == nil {
		return nil
	}
	rem := victim.end - victim.pos
	frac := 0.5
	ro, rt := d.paths[victim.owner].connRate(), d.paths[pi].connRate()
	if ro > 0 && rt > 0 {
		frac = rt / (ro + rt)
	}
	frac = min(max(frac, 0.1), 0.9)
	share := int64(float64(rem) * frac)
	if share < minStealShare {
		if rem/2 < minStealShare {
			return nil
		}
		share = minStealShare
	}
	mid := victim.end - share
	nc := &chunk{pos: mid, end: victim.end, owner: pi, pref: -1}
	victim.end = mid
	d.inflight[nc] = struct{}{}
	d.pending++
	return nc
}

func (d *dl) worker(pi int) {
	ps := d.paths[pi]
	for {
		c := d.next(pi)
		if c == nil {
			return
		}
		got, err := d.fetchChunk(ps, c)

		d.mu.Lock()
		delete(d.inflight, c)
		if c.pos >= c.end {
			d.pending--
			ps.consec = 0
			d.cond.Broadcast()
			d.mu.Unlock()
			continue
		}
		if d.err != nil || d.ctx.Err() != nil {
			d.cond.Broadcast()
			d.mu.Unlock()
			return
		}
		if errors.Is(err, errChanged) {
			if pi == d.probePi {
				d.fail(err) // the file itself changed
				d.mu.Unlock()
				return
			}
			// Another network reached a different copy (CDN edge, mirror,
			// proxy). Stop using this path; the others finish the file.
			ps.failed.Store(true)
			d.queue = append([]*chunk{c}, d.queue...)
			if d.allFailedLocked() {
				d.fail(err)
			}
			d.cond.Broadcast()
			d.mu.Unlock()
			return
		}
		if errors.Is(err, errExpired) && time.Since(d.refresh) > refreshEvery {
			d.refresh = time.Now()
			d.queue = append([]*chunk{c}, d.queue...)
			d.mu.Unlock()
			if rerr := d.reresolve(ps); rerr != nil {
				err = fmt.Errorf("%w (%v)", err, rerr)
				d.mu.Lock()
				d.fail(err)
				d.cond.Broadcast()
				d.mu.Unlock()
				return
			}
			d.mu.Lock()
			d.cond.Broadcast()
			d.mu.Unlock()
			continue
		}
		if err == nil {
			err = errShort
		}
		if got > 0 {
			ps.consec = 0
		}
		ps.consec++
		if got == 0 { // an attempt that made progress is not a failure
			c.fails++
		}
		if c.fails >= d.o.Retries {
			d.fail(fmt.Errorf("fetch: range %d-%d failed %d times: %w", c.pos, c.end-1, c.fails, err))
			d.mu.Unlock()
			return
		}
		d.queue = append([]*chunk{c}, d.queue...) // retry the remainder first
		if ps.consec >= pathFailLimit {
			ps.failed.Store(true)
			if d.allFailedLocked() {
				d.fail(fmt.Errorf("fetch: all network paths failed: %w", err))
			}
		}
		consec := ps.consec
		d.cond.Broadcast()
		d.mu.Unlock()
		if ps.failed.Load() {
			return
		}
		// Back off a little before this worker retries.
		select {
		case <-time.After(time.Duration(consec) * 200 * time.Millisecond):
		case <-d.ctx.Done():
			return
		}
	}
}

func (d *dl) allFailedLocked() bool {
	for _, p := range d.paths {
		if !p.failed.Load() {
			return false
		}
	}
	return true
}

// stallReader cancels the request when no data arrives for stallTimeout.
type stallReader struct {
	r     io.Reader
	timer *time.Timer
}

func (s *stallReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if n > 0 {
		s.timer.Reset(stallTimeout)
	}
	return n, err
}

// fetchChunk downloads c from c.pos up to c.end (which may shrink while it
// runs because of stealing). It returns the bytes written in this attempt.
func (d *dl) fetchChunk(ps *pathState, c *chunk) (int64, error) {
	d.mu.Lock()
	start, end := c.pos, c.end
	d.mu.Unlock()
	if start >= end {
		return 0, nil
	}
	rctx, cancel := context.WithCancelCause(d.ctx)
	defer cancel(nil)
	timer := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	defer timer.Stop()

	d.mu.Lock()
	u := d.url
	d.mu.Unlock()
	req, err := d.newRequest(rctx, u)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end-1))
	if d.valid != "" {
		req.Header.Set("If-Range", d.valid)
	}
	ps.conns.Add(1)
	defer ps.conns.Add(-1)
	resp, err := ps.client.Do(req)
	if err != nil {
		return 0, causeOr(rctx, err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusPartialContent:
	case http.StatusOK:
		return 0, errChanged
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusGone:
		return 0, fmt.Errorf("%w: range request answered %s", errExpired, resp.Status)
	default:
		return 0, fmt.Errorf("fetch: range request answered %s", resp.Status)
	}
	first, last, tot, ok := parseContentRange(resp.Header.Get("Content-Range"))
	if !ok || first != start {
		return 0, fmt.Errorf("fetch: unexpected Content-Range %q", resp.Header.Get("Content-Range"))
	}
	if tot >= 0 && tot != d.total {
		return 0, errChanged
	}
	if et := resp.Header.Get("ETag"); d.valid != "" && strings.HasPrefix(d.valid, "\"") && et != "" && et != d.valid {
		return 0, errChanged
	}
	limit := last + 1 // the server may send less than asked; the rest is requeued
	body := &stallReader{r: resp.Body, timer: timer}
	buf := make([]byte, readBuf)
	var got int64
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			d.mu.Lock()
			off := c.pos
			allowed := min(int64(n), c.end-off, limit-off)
			if allowed > 0 {
				c.pos += allowed
			}
			stop := c.pos >= c.end || c.pos >= limit
			d.mu.Unlock()
			if allowed > 0 {
				if _, werr := d.f.WriteAt(buf[:allowed], off); werr != nil {
					d.mu.Lock()
					d.fail(fmt.Errorf("fetch: write: %w", werr))
					d.mu.Unlock()
					return got, werr
				}
				got += allowed
				ps.bytes.Add(allowed)
				d.done.Add(allowed)
			}
			if stop {
				return got, nil
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return got, errShort
			}
			return got, causeOr(rctx, rerr)
		}
	}
}

func causeOr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		if c := context.Cause(ctx); c != nil {
			return c
		}
	}
	return err
}

// plain streams the whole file over one connection (no range support or
// unknown size). On failure it restarts from zero on the next live path.
func (d *dl) plain(pr probeResult) error {
	pi := pr.pi
	resp, cancel := pr.resp, pr.cancel
	var lastErr error
	for attempt := 0; attempt < d.o.Retries; attempt++ {
		if err := d.ctxErr(); err != nil {
			return err
		}
		if attempt > 0 {
			// Pick the next path that has not failed.
			for k := 0; k < len(d.paths); k++ {
				pi = (pi + 1) % len(d.paths)
				if !d.paths[pi].failed.Load() {
					break
				}
			}
		}
		err := d.plainOnce(pi, resp, cancel)
		resp, cancel = nil, nil
		if err == nil {
			return nil
		}
		if cerr := d.ctxErr(); cerr != nil {
			return cerr
		}
		lastErr = err
		d.mu.Lock()
		ps := d.paths[pi]
		ps.consec++
		if ps.consec >= pathFailLimit {
			ps.failed.Store(true)
		}
		all := d.allFailedLocked()
		d.mu.Unlock()
		if all {
			return fmt.Errorf("fetch: all network paths failed: %w", err)
		}
	}
	return fmt.Errorf("fetch: download failed after %d attempts: %w", d.o.Retries, lastErr)
}

func (d *dl) plainOnce(pi int, resp *http.Response, cancel context.CancelCauseFunc) error {
	ps := d.paths[pi]
	// Restart from zero: forget what an earlier attempt wrote.
	d.done.Store(0)
	if err := d.f.Truncate(0); err != nil {
		return err
	}
	if resp == nil {
		var rctx context.Context
		rctx, cancel = context.WithCancelCause(d.ctx)
		req, err := d.newRequest(rctx, d.url)
		if err != nil {
			cancel(nil)
			return err
		}
		ps.conns.Add(1)
		resp, err = ps.client.Do(req)
		ps.conns.Add(-1)
		if err != nil {
			cancel(nil)
			return err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			cancel(nil)
			return fmt.Errorf("fetch: server answered %s", resp.Status)
		}
		if d.total >= 0 && resp.ContentLength >= 0 && resp.ContentLength != d.total {
			resp.Body.Close()
			cancel(nil)
			return errChanged
		}
		if d.total < 0 {
			d.setTotal(resp.ContentLength)
		}
	}
	defer cancel(nil)
	defer resp.Body.Close()
	ps.conns.Add(1)
	defer ps.conns.Add(-1)

	timer := time.AfterFunc(stallTimeout, func() { cancel(errStalled) })
	defer timer.Stop()
	body := &stallReader{r: resp.Body, timer: timer}
	buf := make([]byte, readBuf)
	var off int64
	for {
		n, rerr := body.Read(buf)
		if n > 0 {
			if _, err := d.f.WriteAt(buf[:n], off); err != nil {
				return err
			}
			off += int64(n)
			ps.bytes.Add(int64(n))
			d.done.Add(int64(n))
		}
		if rerr == io.EOF {
			if d.total >= 0 && off != d.total {
				return errShort
			}
			if d.total < 0 {
				d.setTotal(off)
			}
			d.mu.Lock()
			ps.consec = 0
			d.mu.Unlock()
			return nil
		}
		if rerr != nil {
			if c := context.Cause(resp.Request.Context()); c != nil && resp.Request.Context().Err() != nil {
				return c
			}
			return rerr
		}
	}
}

// setTotal records the file size (guarded for the progress ticker).
func (d *dl) setTotal(n int64) {
	d.mu.Lock()
	d.total = n
	d.mu.Unlock()
}

// snapshot builds a Progress. hist, when given, supplies the ~1s-old sample
// used for rates.
func (d *dl) snapshot(old *sample) Progress {
	d.mu.Lock()
	p := Progress{URL: d.url, File: d.dest, Total: d.total, Done: d.done.Load(), Split: d.split}
	d.mu.Unlock()
	now := time.Now()
	var dt float64
	if old != nil {
		dt = now.Sub(old.t).Seconds()
	}
	for i, ps := range d.paths {
		pp := PathProgress{Name: ps.p.Name, Bytes: ps.bytes.Load(), Conns: int(ps.conns.Load()), Failed: ps.failed.Load()}
		if dt > 0 {
			pp.Rate = float64(pp.Bytes-old.paths[i]) / dt
		} else if el := now.Sub(d.started).Seconds(); el > 0 {
			pp.Rate = float64(pp.Bytes) / el
		}
		p.Paths = append(p.Paths, pp)
	}
	if dt > 0 {
		p.Rate = float64(p.Done-old.done) / dt
	}
	return p
}

type sample struct {
	t     time.Time
	done  int64
	paths []int64
}

func (d *dl) takeSample() sample {
	s := sample{t: time.Now(), done: d.done.Load()}
	for _, ps := range d.paths {
		s.paths = append(s.paths, ps.bytes.Load())
	}
	return s
}

func (d *dl) ticker(stop <-chan struct{}, progress func(Progress)) {
	t := time.NewTicker(progressPeriod)
	defer t.Stop()
	// Keep ~1s of history (3 samples at 500ms).
	hist := []sample{d.takeSample()}
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		old := hist[0]
		p := d.snapshot(&old)
		for i, ps := range d.paths {
			ps.rate.Store(math.Float64bits(p.Paths[i].Rate))
		}
		hist = append(hist, d.takeSample())
		if len(hist) > 2 {
			hist = hist[len(hist)-2:]
		}
		if progress != nil {
			progress(p)
		}
	}
}

// reresolve follows the original URL again, for signed links (GitHub
// releases, S3, OSS) that expire before a long download ends. The new final
// URL must serve the same file.
func (d *dl) reresolve(ps *pathState) error {
	ctx, cancel := context.WithTimeout(d.ctx, 30*time.Second)
	defer cancel()
	req, err := d.newRequest(ctx, d.orig)
	if err != nil {
		return err
	}
	req.Header.Set("Range", "bytes=0-0")
	if d.valid != "" {
		req.Header.Set("If-Range", d.valid)
	}
	resp, err := ps.client.Do(req)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("the link answered %s", resp.Status)
	}
	if _, _, tot, ok := parseContentRange(resp.Header.Get("Content-Range")); !ok || tot != d.total {
		return errChanged
	}
	d.mu.Lock()
	d.url = resp.Request.URL.String()
	d.mu.Unlock()
	return nil
}

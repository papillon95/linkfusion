package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
)

// Options tunes the scheduler. Zero values fall back to DefaultOptions.
type Options struct {
	// Weights gives a link more (or fewer) connections than the others,
	// keyed by link name; a missing name weighs 1.
	Weights map[string]float64
	// Adaptive multiplies each weight by the link's measured capacity, so a
	// faster link gets proportionally more new connections.
	Adaptive bool
	// StickyTTL keeps connections to one host on the same link for this
	// long. 0 turns it off, which multi-connection downloads from a single
	// host need to be spread at all.
	StickyTTL time.Duration
	// RestrictAfter consecutive failed dials to one host over a healthy link
	// keep that host off that link for RestrictFor.
	RestrictAfter int
	RestrictFor   time.Duration
	ProbeTargets  []string
	ProbeInterval time.Duration
	ProbeTimeout  time.Duration
	// ProbeFailures consecutive failed probes mark a link down.
	ProbeFailures int
	// Probation halves a recovered link's weight for this long.
	Probation time.Duration
	Log       *slog.Logger
	now       func() time.Time
}

// DefaultOptions returns the values described in the design document.
func DefaultOptions() Options {
	return Options{
		Adaptive:      true,
		RestrictAfter: 3,
		RestrictFor:   30 * time.Minute,
		// IPv4 first; the IPv6 ones let an IPv6-only link prove itself
		// (a link without that address family fails them at once).
		ProbeTargets:  []string{"1.1.1.1:443", "223.5.5.5:443", "[2400:3200::1]:443", "[2606:4700:4700::1111]:443"},
		ProbeInterval: 2 * time.Second,
		ProbeTimeout:  1500 * time.Millisecond,
		ProbeFailures: 2,
		Probation:     30 * time.Second,
	}
}

func (o *Options) fill() {
	d := DefaultOptions()
	if o.RestrictAfter == 0 {
		o.RestrictAfter = d.RestrictAfter
	}
	if o.RestrictFor == 0 {
		o.RestrictFor = d.RestrictFor
	}
	if len(o.ProbeTargets) == 0 {
		o.ProbeTargets = d.ProbeTargets
	}
	if o.ProbeInterval == 0 {
		o.ProbeInterval = d.ProbeInterval
	}
	if o.ProbeTimeout == 0 {
		o.ProbeTimeout = d.ProbeTimeout
	}
	if o.ProbeFailures == 0 {
		o.ProbeFailures = d.ProbeFailures
	}
	if o.Probation == 0 {
		o.Probation = d.Probation
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.now == nil {
		o.now = time.Now
	}
}

const (
	// capacityDecay is applied every second while a link carries traffic,
	// so the estimate follows a link that gets slower within ~30 s.
	capacityDecay = 0.97
	// stallDown closes a connection on a link that is down, or gone, once
	// it has received nothing for this long, so the program using it
	// reconnects over a working link instead of waiting minutes.
	stallDown = 3 * time.Second
	// busyRate: a link receiving at least this much (bytes/s) is clearly
	// working, so a probe that times out on it (a saturated phone link can
	// be slow to answer) does not count against it.
	busyRate = 32 << 10
	// attemptTimeout is the most one link may take to connect before the
	// next link is tried. A working link connects in well under a second.
	attemptTimeout = 6 * time.Second
	// minShare keeps every link at no less than this fraction of the best
	// link's capacity, so a slow link still gets some connections and its
	// estimate can recover.
	minShare = 0.2
)

// Scheduler picks a link for every new connection.
type Scheduler struct {
	opts Options

	mu     sync.Mutex // guards the fields below
	links  []*Link
	rr     int
	sticky map[string]stickyEntry
	fails  map[failKey]*failEntry
	gone   []*Link // removed by Sync, kept until their connections close
}

type stickyEntry struct {
	l     *Link
	until time.Time
}

type failKey struct {
	host string
	l    *Link
}

type failEntry struct {
	count int
	last  time.Time
	until time.Time // restricted until; zero while under the threshold
}

// New builds a scheduler over outs. All links start healthy; Start probes
// them before traffic is accepted.
func New(outs []Outbound, opts Options) *Scheduler {
	opts.fill()
	s := &Scheduler{opts: opts, sticky: map[string]stickyEntry{}, fails: map[failKey]*failEntry{}}
	for _, o := range outs {
		s.links = append(s.links, s.newLink(o))
	}
	return s
}

func (s *Scheduler) newLink(o Outbound) *Link {
	w := 1.0
	if v, ok := s.opts.Weights[o.Name()]; ok && v > 0 {
		w = v
	}
	l := &Link{Out: o, key: keyOf(o), weight: w}
	l.healthy.Store(true)
	return l
}

func keyOf(o Outbound) string {
	if k, ok := o.(interface{ Key() string }); ok {
		return k.Key()
	}
	return o.Name()
}

func (s *Scheduler) all() []*Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*Link(nil), s.links...)
}

// Sync replaces the link set with outs, matched by name. A link whose
// outbound changed (for example a new IP address) is replaced; connections
// already open on it keep running. New links are probed before use.
func (s *Scheduler) Sync(ctx context.Context, outs []Outbound) (added, removed []string) {
	s.mu.Lock()
	old := map[string]*Link{}
	for _, l := range s.links {
		old[l.Out.Name()] = l
	}
	var next, fresh []*Link
	seen := map[string]bool{}
	for _, o := range outs {
		seen[o.Name()] = true
		if l, ok := old[o.Name()]; ok && l.key == keyOf(o) {
			next = append(next, l)
			continue
		}
		if l, ok := old[o.Name()]; ok {
			l.removed.Store(true)
			s.gone = append(s.gone, l)
		}
		l := s.newLink(o)
		l.healthy.Store(false) // no traffic until its first probe succeeds
		next = append(next, l)
		fresh = append(fresh, l)
		added = append(added, o.Name())
	}
	for name, l := range old {
		if !seen[name] {
			l.removed.Store(true)
			s.gone = append(s.gone, l)
			removed = append(removed, name)
		}
	}
	s.links = next
	s.mu.Unlock()
	for _, l := range fresh {
		rtt, ok := s.probe(ctx, l)
		s.applyProbe(l, ok, rtt)
	}
	return added, removed
}

// SetBlocked keeps the named link out of use (true) or lets it carry
// traffic again (false): for a network that answers but needs a login in
// the browser first (hotel or airport Wi-Fi), where every connection would
// fail after it opens.
//
// While blocked, connections to loginHosts (the OS's captive-portal check
// pages and the login page they redirect to) still go over this link only:
// otherwise the browser would reach them over another network and never
// see the login page.
func (s *Scheduler) SetBlocked(name string, on bool, loginHosts ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.links {
		if l.Out.Name() == name {
			l.blocked.Store(on)
			l.login = nil
			if on {
				for _, h := range loginHosts {
					l.login = append(l.login, strings.ToLower(h))
				}
			}
		}
	}
}

// loginLink is the blocked link whose login page host is, if any.
func (s *Scheduler) loginLink(host string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.links {
		if l.blocked.Load() && slices.Contains(l.login, host) {
			return l.Out.Name()
		}
	}
	return ""
}

func hostOf(address string) string {
	host := address
	if h, _, err := net.SplitHostPort(address); err == nil {
		host = h
	}
	return strings.ToLower(host)
}

// DialContext opens a connection to address over the best link, and tries
// up to two more links if that fails.
func (s *Scheduler) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host := hostOf(address)
	if name := s.loginLink(host); name != "" {
		return s.DialOn(ctx, name, network, address)
	}
	tried := map[*Link]bool{}
	var failed []*Link
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		l := s.pick(host, tried)
		if l == nil {
			break
		}
		// Not all the time there is on one link: a link that cannot reach
		// this host must leave time to try the next before the program
		// gives up.
		actx, cancel := context.WithTimeout(ctx, attemptTimeout)
		c, err := l.Out.DialContext(actx, network, address)
		cancel()
		if err == nil {
			l.conns.Add(1)
			s.noteSuccess(host, l)
			// Only now is it clear the host was reachable and the earlier
			// links were the problem (a host that is down, or a name that
			// does not exist, fails on every link and counts nowhere).
			for _, f := range failed {
				s.noteFailure(host, f)
			}
			cc := &countingConn{Conn: c, l: l}
			l.track(cc, &cc.lastRead)
			return cc, nil
		}
		l.release()
		tried[l] = true
		lastErr = fmt.Errorf("%s: %w", l.Out.Name(), err)
		if ctx.Err() != nil {
			break
		}
		failed = append(failed, l)
		s.opts.Log.Debug("dial failed, trying another link", "host", host, "link", l.Out.Name(), "err", err)
	}
	if lastErr == nil {
		lastErr = errors.New("no link available")
	}
	return nil, lastErr
}

// ErrNoSuchLink is returned when a rule names a link that is not present.
var ErrNoSuchLink = errors.New("no such link")

// DialOn opens a connection over the named link only.
func (s *Scheduler) DialOn(ctx context.Context, name, network, address string) (net.Conn, error) {
	l := s.byName(name)
	if l == nil {
		return nil, fmt.Errorf("%w: %s", ErrNoSuchLink, name)
	}
	l.active.Add(1)
	c, err := l.Out.DialContext(ctx, network, address)
	if err != nil {
		l.release()
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	l.conns.Add(1)
	cc := &countingConn{Conn: c, l: l}
	l.track(cc, &cc.lastRead)
	return cc, nil
}

func (s *Scheduler) byName(name string) *Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.links {
		if l.Out.Name() == name {
			return l
		}
	}
	return nil
}

// PacketOutbound is an Outbound that can also send UDP.
type PacketOutbound interface {
	ListenPacket(ctx context.Context) (net.PacketConn, error)
}

// ResolvingOutbound is an Outbound that resolves names over its own link.
type ResolvingOutbound interface {
	LookupIP(ctx context.Context, host string) ([]net.IP, error)
}

// UDPLink is a UDP socket on one link, with name resolution over that link.
type UDPLink struct {
	net.PacketConn
	out Outbound
}

// Name returns the link's name.
func (u *UDPLink) Name() string { return u.out.Name() }

// LookupIP resolves host over this link (or the system resolver).
func (u *UDPLink) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	if r, ok := u.out.(ResolvingOutbound); ok {
		return r.LookupIP(ctx, host)
	}
	return net.DefaultResolver.LookupIP(ctx, "ip", host)
}

// ListenPacket opens a UDP socket on the named link, or on the best link
// for host when name is empty.
func (s *Scheduler) ListenPacket(ctx context.Context, name, host string) (*UDPLink, error) {
	var l *Link
	if name != "" {
		if l = s.byName(name); l == nil {
			return nil, fmt.Errorf("%w: %s", ErrNoSuchLink, name)
		}
		l.active.Add(1)
	} else if l = s.pick(strings.ToLower(host), nil); l == nil {
		return nil, errors.New("no link available")
	}
	po, ok := l.Out.(PacketOutbound)
	if !ok {
		l.release()
		return nil, fmt.Errorf("%s: UDP not supported", l.Out.Name())
	}
	pc, err := po.ListenPacket(ctx)
	if err != nil {
		l.release()
		return nil, fmt.Errorf("%s: %w", l.Out.Name(), err)
	}
	l.conns.Add(1)
	cp := &countingPacketConn{PacketConn: pc, l: l}
	l.track(cp, &cp.lastRead)
	return &UDPLink{PacketConn: cp, out: l.Out}, nil
}

// pick returns the untried, unrestricted link with the fewest active
// connections per unit of weight, preferring healthy links, and counts one
// more active connection on it; the caller gives it back if the dial fails.
func (s *Scheduler) pick(host string, tried map[*Link]bool) *Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.now()
	var cands, healthy []*Link
	for _, ignore := range []bool{false, true} {
		for _, l := range s.links {
			if tried[l] || l.removed.Load() || (!ignore && s.restrictedLocked(host, l, now)) {
				continue
			}
			cands = append(cands, l)
			if l.healthy.Load() && !l.blocked.Load() {
				healthy = append(healthy, l)
			}
		}
		if len(cands) > 0 {
			break // restrictions only steer; they never leave a host with no link
		}
	}
	if len(healthy) > 0 {
		cands = healthy
	}
	if len(cands) == 0 {
		return nil
	}
	if s.opts.StickyTTL > 0 {
		if e, ok := s.sticky[host]; ok && now.Before(e.until) && contains(cands, e.l) {
			s.sticky[host] = stickyEntry{e.l, now.Add(s.opts.StickyTTL)}
			e.l.active.Add(1)
			return e.l
		}
	}
	caps := s.capacitiesLocked(cands)
	n := len(cands)
	start := s.rr % n
	s.rr++
	var best *Link
	bestScore := 0.0
	for k := 0; k < n; k++ {
		i := (start + k) % n
		l := cands[i]
		score := float64(l.active.Load()+1) / s.weightOf(l, now, caps[i])
		if best == nil || score < bestScore {
			best, bestScore = l, score
		}
	}
	if s.opts.StickyTTL > 0 {
		s.sticky[host] = stickyEntry{best, now.Add(s.opts.StickyTTL)}
	}
	best.active.Add(1) // counted under the lock so concurrent picks spread out
	return best
}

// capacitiesLocked returns the capacity factor of each candidate: 1 each
// when not adaptive; otherwise the measured capacity, with unmeasured links
// given the mean of the measured ones and every link at least minShare of
// the best.
func (s *Scheduler) capacitiesLocked(cands []*Link) []float64 {
	out := make([]float64, len(cands))
	if !s.opts.Adaptive {
		for i := range out {
			out[i] = 1
		}
		return out
	}
	var sum, max float64
	known := 0
	for i, l := range cands {
		l.mu.Lock()
		out[i] = l.capacity
		l.mu.Unlock()
		if out[i] > 0 {
			sum += out[i]
			known++
			if out[i] > max {
				max = out[i]
			}
		}
	}
	if known == 0 {
		for i := range out {
			out[i] = 1
		}
		return out
	}
	mean := sum / float64(known)
	for i := range out {
		if out[i] == 0 {
			out[i] = mean
		}
		if out[i] < minShare*max {
			out[i] = minShare * max
		}
	}
	return out
}

func (s *Scheduler) weightOf(l *Link, now time.Time, capacity float64) float64 {
	l.mu.Lock()
	onProbation := now.Before(l.probationUntil)
	l.mu.Unlock()
	w := l.weight * capacity
	if onProbation {
		w /= 2
	}
	return w
}

func contains(ls []*Link, l *Link) bool {
	for _, x := range ls {
		if x == l {
			return true
		}
	}
	return false
}

func (s *Scheduler) restrictedLocked(host string, l *Link, now time.Time) bool {
	e := s.fails[failKey{host, l}]
	if e == nil || e.until.IsZero() {
		return false
	}
	if now.Before(e.until) {
		return true
	}
	delete(s.fails, failKey{host, l})
	return false
}

func (s *Scheduler) noteSuccess(host string, l *Link) {
	s.mu.Lock()
	delete(s.fails, failKey{host, l})
	s.mu.Unlock()
}

// noteFailure counts a failed dial against host on l. Failures while the
// link itself is down say nothing about the host and are not counted.
func (s *Scheduler) noteFailure(host string, l *Link) {
	if !l.healthy.Load() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.now()
	k := failKey{host, l}
	e := s.fails[k]
	if e == nil {
		e = &failEntry{}
		s.fails[k] = e
	}
	e.count++
	e.last = now
	if e.count >= s.opts.RestrictAfter && e.until.IsZero() {
		e.until = now.Add(s.opts.RestrictFor)
		s.opts.Log.Info("host restricted on link", "host", host, "link", l.Out.Name(), "for", s.opts.RestrictFor)
	}
	if st, ok := s.sticky[host]; ok && st.l == l {
		delete(s.sticky, host)
	}
}

// Start probes every link once, then keeps probing and measuring rates until
// ctx ends.
func (s *Scheduler) Start(ctx context.Context) {
	s.probeAll(ctx)
	go s.loop(ctx)
}

func (s *Scheduler) loop(ctx context.Context) {
	rate := time.NewTicker(time.Second)
	probe := time.NewTicker(s.opts.ProbeInterval)
	defer rate.Stop()
	defer probe.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-rate.C:
			s.measure(t.Sub(last).Seconds())
			last = t
			s.gc()
			s.unstick(t)
		case <-probe.C:
			s.probeAll(ctx)
		}
	}
}

// measure updates each link's rates and, while it carries traffic, its
// capacity estimate (a peak that decays by capacityDecay per second).
func (s *Scheduler) measure(dt float64) {
	if dt <= 0 {
		return
	}
	for _, l := range s.all() {
		rx, tx := l.rx.Load(), l.tx.Load()
		l.mu.Lock()
		l.rxRate = float64(rx-l.lastRx) / dt
		l.txRate = float64(tx-l.lastTx) / dt
		l.lastRx, l.lastTx = rx, tx
		if l.active.Load() > 0 {
			r := l.rxRate + l.txRate
			decayed := l.capacity * math.Pow(capacityDecay, dt)
			if r > decayed {
				l.capacity = r
			} else {
				l.capacity = decayed
			}
		}
		l.mu.Unlock()
	}
}

// unstick closes stalled connections on links that are down or gone.
func (s *Scheduler) unstick(now time.Time) {
	s.mu.Lock()
	links := append([]*Link(nil), s.links...)
	s.mu.Unlock()
	for _, l := range links {
		if n, last := l.errsToLog(now); n > 0 {
			s.opts.Log.Info("connections over this link broke", "link", l.Out.Name(), "conns", n, "last error", last)
		}
	}
	var addrs map[string]bool // addresses the machine still has, read once
	for _, l := range append(links, s.dropped()...) {
		if l.healthy.Load() && !l.removed.Load() {
			continue
		}
		keep := func(stallable) bool { return false }
		if l.healthy.Load() {
			// Removed (its addresses or DNS changed, or it vanished for a
			// moment) but not known to be down: a socket whose source
			// address still exists works, idle or not (SSH, long polls).
			if addrs == nil {
				addrs = localAddrs()
			}
			keep = func(c stallable) bool { return addrs[localIP(c)] }
		}
		if n := l.closeStalled(stallDown, now, keep); n > 0 {
			s.opts.Log.Info("closed stalled connections so they reconnect over a working link", "link", l.Out.Name(), "conns", n)
		}
	}
}

// dropped returns links taken out by Sync that still have connections open.
func (s *Scheduler) dropped() []*Link {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out, keep []*Link
	for _, l := range s.gone {
		l.mu.Lock()
		n := len(l.open)
		l.mu.Unlock()
		if n > 0 {
			out = append(out, l)
			keep = append(keep, l)
		}
	}
	s.gone = keep
	return out
}

// gc drops expired sticky entries and stale failure counts.
func (s *Scheduler) gc() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.opts.now()
	for h, e := range s.sticky {
		if !now.Before(e.until) || e.l.removed.Load() {
			delete(s.sticky, h)
		}
	}
	for k, e := range s.fails {
		if k.l.removed.Load() || (!e.until.IsZero() && !now.Before(e.until)) || (e.until.IsZero() && now.Sub(e.last) > 10*time.Minute) {
			delete(s.fails, k)
		}
	}
}

func (s *Scheduler) probeAll(ctx context.Context) {
	var wg sync.WaitGroup
	for _, l := range s.all() {
		wg.Add(1)
		go func(l *Link) {
			defer wg.Done()
			rtt, ok := s.probe(ctx, l)
			s.applyProbe(l, ok, rtt)
		}(l)
	}
	wg.Wait()
}

// probe reports whether a TCP handshake to any probe target succeeds over l,
// trying them all at once so a dead link is known within one timeout.
func (s *Scheduler) probe(ctx context.Context, l *Link) (time.Duration, bool) {
	pctx, cancel := context.WithTimeout(ctx, s.opts.ProbeTimeout)
	defer cancel()
	type result struct {
		rtt time.Duration
		ok  bool
	}
	ch := make(chan result, len(s.opts.ProbeTargets))
	t0 := time.Now()
	for _, target := range s.opts.ProbeTargets {
		go func(target string) {
			c, err := l.Out.DialContext(pctx, "tcp", target)
			if err != nil {
				ch <- result{}
				return
			}
			c.Close()
			ch <- result{time.Since(t0), true}
		}(target)
	}
	for range s.opts.ProbeTargets {
		if r := <-ch; r.ok {
			return r.rtt, true
		}
	}
	return 0, false
}

func (s *Scheduler) applyProbe(l *Link, ok bool, rtt time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	name := l.Out.Name()
	if ok {
		l.rtt = rtt
		l.probeFails = 0
		if !l.healthy.Load() {
			l.healthy.Store(true)
			l.probationUntil = s.opts.now().Add(s.opts.Probation)
			s.opts.Log.Info("link up", "link", name, "rtt", rtt.Round(time.Millisecond))
		}
		return
	}
	if l.rxRate+l.txRate >= busyRate {
		return // data is flowing: the probe was only slow
	}
	l.probeFails++
	if l.probeFails >= s.opts.ProbeFailures && l.healthy.Load() {
		l.healthy.Store(false)
		s.opts.Log.Warn("link down", "link", name)
	}
}

// Stats returns a snapshot of every link, in order.
func (s *Scheduler) Stats() []LinkStats {
	s.mu.Lock()
	ls := append([]*Link(nil), s.links...)
	ws := make([]float64, len(ls))
	for i, l := range ls {
		ws[i] = l.weight
	}
	s.mu.Unlock()
	out := make([]LinkStats, len(ls))
	for i, l := range ls {
		out[i] = l.stats()
		out[i].Weight = ws[i]
	}
	return out
}

// SetWeights replaces the manual weights; new connections use them at once.
// A name missing from w weighs 1.
func (s *Scheduler) SetWeights(w map[string]float64) {
	cp := map[string]float64{}
	for k, v := range w {
		cp[k] = v
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Weights = cp
	for _, l := range s.links {
		l.weight = 1
		if v, ok := cp[l.Out.Name()]; ok && v > 0 {
			l.weight = v
		}
	}
}

// SetSticky changes how long a host stays on one link; 0 turns it off.
func (s *Scheduler) SetSticky(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.StickyTTL = d
	if d == 0 {
		s.sticky = map[string]stickyEntry{}
	}
}

// SetAdaptive turns speed-based weighting on or off.
func (s *Scheduler) SetAdaptive(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Adaptive = on
}

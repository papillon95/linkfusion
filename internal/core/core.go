package core

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/engine"
	"linkfusion/internal/nic"
	"linkfusion/internal/proxy"
	"linkfusion/internal/sysproxy"
	"linkfusion/internal/tunmode"
)

// Options starts a Core.
type Options struct {
	Config   config.Config
	StateDir string // where the system proxy state file lives
	Log      *slog.Logger
	// Service is true when running as a launchd daemon or Windows service.
	Service bool
	// Conns, if set, records connections (shared across restarts).
	Conns *Tracker
	// WatchEvery is how often interfaces are re-scanned (default 3 s).
	WatchEvery time.Duration
}

// Core is a running LinkFusion.
type Core struct {
	Sched  *engine.Scheduler
	Router *Router

	o         Options
	log       *slog.Logger
	dns       engine.DNSOptions
	listeners []net.Listener
	SocksAddr string
	HTTPAddr  string
	sp        *sysproxy.Manager
	spOn      bool
	tun       atomic.Pointer[tunRuntime]

	mu   sync.Mutex
	outs map[string]*engine.NICOutbound // by interface name

	checks checker // public address and login checks per link
}

// LinkChecks reports what the per-link checks found, by link name.
func (c *Core) LinkChecks() map[string]LinkCheck {
	c.mu.Lock()
	outs := make(map[string]*engine.NICOutbound, len(c.outs))
	for n, o := range c.outs {
		outs[n] = o
	}
	c.mu.Unlock()
	return c.checks.snapshot(outs)
}

// Start brings LinkFusion up: it undoes system proxy changes a crashed run
// left behind, finds the interfaces, starts the scheduler and proxies, and
// takes over the system proxy if configured. Call Close to stop.
func Start(ctx context.Context, o Options) (*Core, error) {
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if o.WatchEvery == 0 {
		o.WatchEvery = 3 * time.Second
	}
	cfg := o.Config
	c := &Core{o: o, log: o.Log, outs: map[string]*engine.NICOutbound{}, sp: sysproxy.New(o.StateDir)}

	if c.sp.Pending() {
		if _, err := c.sp.Recover(); err != nil {
			c.log.Warn("could not restore the system proxy left by an earlier run", "err", err, "state", c.sp.StatePath())
		} else {
			c.log.Info("restored the system proxy settings an earlier run left behind")
		}
	}
	tm := tunmode.New(o.StateDir)
	if tm.Pending() {
		if _, err := tm.Recover(); err != nil {
			c.log.Warn("could not restore routes and DNS left by an earlier run", "err", err, "state", tm.StatePath())
		} else {
			c.log.Info("restored the routes and DNS settings an earlier run left behind")
		}
	}

	c.dns = engine.DefaultDNS()
	if cfg.DNS.Mode != "" {
		c.dns.Mode = cfg.DNS.Mode
	}
	if len(cfg.DNS.DoH) > 0 {
		c.dns.DoH = cfg.DNS.DoH
	}
	if len(cfg.DNS.Fallback) > 0 {
		c.dns.Fallback = cfg.DNS.Fallback
	}
	if cfg.TUN && c.dns.Mode == "system" {
		// The system resolver is LinkFusion's own fake DNS while TUN mode
		// is on: its answers cannot be reached over a physical link.
		c.dns.Mode = "link"
	}

	nics, err := nic.Discover(cfg.Interfaces)
	if err != nil {
		c.log.Warn("interfaces", "err", err) // may appear later, e.g. a phone plugged in
	}
	var outs []engine.Outbound
	for _, n := range nics {
		ob := engine.NewNICOutbound(n, c.dns)
		c.outs[n.Name] = ob
		outs = append(outs, ob)
	}
	eo := engine.DefaultOptions()
	eo.Weights = cfg.Weights
	eo.Adaptive = cfg.IsAdaptive()
	eo.StickyTTL = time.Duration(cfg.Sticky)
	eo.Log = c.log
	c.Sched = engine.New(outs, eo)
	c.Sched.Start(ctx)
	for _, st := range c.Sched.Stats() {
		state := "up"
		if !st.Healthy {
			state = "DOWN (no internet through it)"
		}
		c.log.Info("link", "name", st.Name, "state", state, "rtt", st.RTT.Round(time.Millisecond), "dns", c.outs[st.Name].DNS())
	}
	if len(outs) == 0 {
		c.log.Warn("no usable interface yet; traffic goes out the default route until one appears")
	}

	rs, err := cfg.RuleSet()
	if err != nil {
		return nil, err
	}
	c.Router = NewRouter(c.Sched, rs, c.log)
	if o.Conns != nil {
		c.Router.Conns = o.Conns
	}

	if cfg.Socks != "" {
		ln, err := net.Listen("tcp", cfg.Socks)
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("SOCKS5 listen on %s: %w", cfg.Socks, err)
		}
		c.listeners = append(c.listeners, ln)
		c.SocksAddr = ln.Addr().String()
		go (&proxy.SOCKS5{Dialer: c.Router, UDP: c.Router, Log: c.log}).Serve(ln)
		c.log.Info("SOCKS5 proxy ready", "addr", c.SocksAddr)
	}
	if cfg.HTTP != "" {
		ln, err := net.Listen("tcp", cfg.HTTP)
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("HTTP proxy listen on %s: %w", cfg.HTTP, err)
		}
		c.listeners = append(c.listeners, ln)
		c.HTTPAddr = ln.Addr().String()
		go (&proxy.HTTP{Dialer: c.Router, Log: c.log}).Serve(ln)
		c.log.Info("HTTP proxy ready", "addr", c.HTTPAddr)
	}
	if len(c.listeners) == 0 && !cfg.TUN {
		return nil, fmt.Errorf("the SOCKS5 proxy, the HTTP proxy and virtual network interface mode are all off")
	}

	if cfg.SystemProxy {
		if err := c.enableSystemProxy(); err != nil {
			c.Close()
			return nil, err
		}
	}
	if cfg.TUN {
		if err := c.startTUN(ctx, tm); err != nil {
			c.Close()
			return nil, fmt.Errorf("virtual network interface mode: %w", err)
		}
	}
	c.checkLinks(ctx)
	go c.watch(ctx)
	return c, nil
}

func loopback(addr string) string {
	if addr == "" {
		return ""
	}
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if ip := net.ParseIP(h); ip == nil || ip.IsUnspecified() {
		h = "127.0.0.1"
	}
	return net.JoinHostPort(h, p)
}

func (c *Core) enableSystemProxy() error {
	if c.o.Service && runtime.GOOS == "windows" {
		// The service runs as SYSTEM and cannot reach the user's settings;
		// the desktop app (phase 3) sets them instead.
		c.log.Warn("systemProxy is ignored when running as a Windows service")
		return nil
	}
	s := sysproxy.Settings{HTTP: loopback(c.HTTPAddr), SOCKS: loopback(c.SocksAddr), Bypass: c.o.Config.ProxyBypass}
	if err := c.sp.Enable(s); err != nil {
		return fmt.Errorf("take over the system proxy: %w (run `linkfusion restore` if anything looks wrong)", err)
	}
	c.spOn = true
	c.log.Info("system proxy now points at LinkFusion", "http", s.HTTP, "socks", s.SOCKS)
	return nil
}

// SystemProxyOn reports whether this core changed the system proxy.
func (c *Core) SystemProxyOn() bool { return c.spOn }

// SetSystemProxy takes over or gives back the system proxy.
func (c *Core) SetSystemProxy(on bool) error {
	if on == c.spOn {
		return nil
	}
	if on {
		return c.enableSystemProxy()
	}
	c.spOn = false
	return c.sp.Disable()
}

// watch adds and removes links as interfaces come and go, and notices when
// another program takes the system proxy over.
func (c *Core) watch(ctx context.Context) {
	t := time.NewTicker(c.o.WatchEvery)
	defer t.Stop()
	changes := nic.Changes()
	warnedProxy := false
	var lastChange time.Time
	for i := 0; ; i++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-changes:
			// A burst of changes (address, then DNS, then routes) settles
			// quickly; scan once after it, then again on the next tick.
			select {
			case <-ctx.Done():
				return
			case <-time.After(max(500*time.Millisecond, 2*time.Second-time.Since(lastChange))):
				// at least 2s between change-driven scans: a flapping
				// adapter must not keep LinkFusion busy
			}
			lastChange = time.Now()
			select {
			case <-changes:
			default:
			}
		}
		c.rescan(ctx)
		c.checkLinks(ctx)
		if rt := c.tun.Load(); rt != nil {
			if err := rt.mode.Maintain(); err != nil && i%20 == 0 {
				c.log.Warn("virtual network interface: adapting to the network change failed", "err", err)
			}
			if err := rt.refreshDirect(); err != nil && i%20 == 0 {
				c.log.Warn("direct traffic: cannot find the physical default interface", "err", err)
			}
		}
		if c.spOn && !warnedProxy && i%4 == 3 {
			if ok, err := c.sp.StillOurs(); err == nil && !ok {
				c.log.Warn("another program changed the system proxy; LinkFusion will still restore the original settings when it stops")
				warnedProxy = true
			}
		}
	}
}

func (c *Core) rescan(ctx context.Context) {
	nics, err := nic.Discover(c.o.Config.Interfaces)
	if err != nil && len(nics) == 0 && len(c.o.Config.Interfaces) == 0 {
		return
	}
	c.mu.Lock()
	changed := len(nics) != len(c.outs)
	next := map[string]*engine.NICOutbound{}
	for _, n := range nics {
		if ob, ok := c.outs[n.Name]; ok && ob.Key() == engine.KeyFor(n) {
			next[n.Name] = ob
			if ob.RefreshDNS(15 * time.Second) {
				c.log.Info("link DNS changed", "name", n.Name, "dns", ob.DNS())
			}
			continue
		}
		changed = true
		next[n.Name] = engine.NewNICOutbound(n, c.dns)
	}
	if !changed {
		c.mu.Unlock()
		return
	}
	c.outs = next
	var outs []engine.Outbound
	for _, n := range nics {
		outs = append(outs, next[n.Name])
	}
	c.mu.Unlock()
	added, removed := c.Sched.Sync(ctx, outs)
	for _, n := range added {
		c.log.Info("link added", "name", n, "dns", next[n].DNS())
	}
	for _, n := range removed {
		c.log.Info("link removed", "name", n)
	}
}

// Close stops the proxies and restores the system proxy, routes and DNS.
func (c *Core) Close() error {
	tunErr := c.stopTUN()
	for _, ln := range c.listeners {
		ln.Close()
	}
	if c.spOn {
		c.spOn = false
		if err := c.sp.Disable(); err != nil {
			c.log.Error("could not restore the system proxy; run `linkfusion restore`", "err", err)
			return err
		}
		c.log.Info("system proxy restored")
	}
	return tunErr
}

// Package core wires interfaces, scheduler, rules and proxies into one
// running LinkFusion instance.
package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"

	"linkfusion/internal/engine"
	"linkfusion/internal/procinfo"
	"linkfusion/internal/proxy"
	"linkfusion/internal/rules"
)

// Router applies the rules to each new connection and hands it to the
// scheduler, a single link, or the system's default route.
type Router struct {
	sched  *engine.Scheduler
	direct atomic.Pointer[directHolder]
	rules  atomic.Pointer[rules.Set]
	procs  *procinfo.Finder
	log    *slog.Logger
	// Conns lists the open connections.
	Conns *Tracker
}

// NewRouter returns a router over sched with the given rules.
func NewRouter(sched *engine.Scheduler, rs *rules.Set, log *slog.Logger) *Router {
	r := &Router{sched: sched, procs: procinfo.NewFinder(), log: log, Conns: NewTracker()}
	r.rules.Store(rs)
	r.SetDirect(nil)
	return r
}

// DirectOutbound carries "direct" traffic.
type DirectOutbound interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	ListenPacket(ctx context.Context) (net.PacketConn, error)
}

type directHolder struct{ DirectOutbound }

// SetDirect chooses what "direct" means: nil is the system's normal
// routing. While the virtual interface captures all traffic, direct
// traffic must be pinned to the physical default interface instead, or it
// would loop back into the TUN.
func (r *Router) SetDirect(d DirectOutbound) {
	if d == nil {
		d = &engine.DirectOutbound{}
	}
	r.direct.Store(&directHolder{d})
}

func (r *Router) directOut() DirectOutbound { return r.direct.Load().DirectOutbound }

// SetRules swaps the rule set; new connections use it at once.
func (r *Router) SetRules(rs *rules.Set) { r.rules.Store(rs) }

// decide returns the action for a connection to address from ctx's client.
func (r *Router) decide(ctx context.Context, address string) (rules.Action, rules.Meta, string) {
	host, portStr, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	port, _ := strconv.Atoi(portStr)
	m := rules.Meta{Host: host, Port: port, ViaTUN: ctx.Value(viaTUNKey{}) != nil}
	rs := r.rules.Load()
	{ // always identify the program: the connections page shows it
		if src, ok := proxy.SourceFrom(ctx); ok && src.Client != nil && src.Server != nil {
			if p, err := r.procs.Lookup(src.Client, src.Server); err == nil {
				m.Process = p.Name
			}
		}
	}
	act, rule := rs.Match(m)
	why := "default"
	if rule != nil {
		why = rule.Kind + ":" + rule.Value
	}
	r.log.Debug("route", "target", address, "process", m.Process, "action", act.String(), "rule", why)
	return act, m, why
}

type viaTUNKey struct{}

// withTUN marks a connection captured by the virtual interface.
func withTUN(ctx context.Context) context.Context { return context.WithValue(ctx, viaTUNKey{}, true) }

// DialContext opens a TCP connection according to the rules.
func (r *Router) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	act, m, why := r.decide(ctx, address)
	c, err := r.dial(ctx, act, network, address)
	if err != nil {
		return nil, err
	}
	link := engine.LinkOf(c)
	if link == "" {
		link = "direct"
	}
	e := r.Conns.add(ConnInfo{Network: "tcp", Process: m.Process, Target: address, Link: link, Rule: why})
	return &trackedConn{Conn: c, t: r.Conns, e: e}, nil
}

func (r *Router) dial(ctx context.Context, act rules.Action, network, address string) (net.Conn, error) {
	switch act.Kind {
	case rules.Reject:
		return nil, fmt.Errorf("%s: %w", address, proxy.ErrRejected)
	case rules.Direct:
		return r.directOut().DialContext(ctx, network, address)
	case rules.Interface:
		return r.sched.DialOn(ctx, act.Link, network, address)
	}
	if len(r.sched.Stats()) == 0 {
		return r.directOut().DialContext(ctx, network, address) // no usable link right now
	}
	return r.sched.DialContext(ctx, network, address)
}

// OpenUDP opens a UDP session according to the rules for its first target.
func (r *Router) OpenUDP(ctx context.Context, first string) (proxy.UDPSession, error) {
	act, m, why := r.decide(ctx, first)
	s, link, err := r.openUDP(ctx, act, m, first)
	if err != nil {
		return nil, err
	}
	e := r.Conns.add(ConnInfo{Network: "udp", Process: m.Process, Target: first, Link: link, Rule: why})
	return &trackedUDP{UDPSession: s, t: r.Conns, e: e}, nil
}

func (r *Router) openUDP(ctx context.Context, act rules.Action, m rules.Meta, first string) (proxy.UDPSession, string, error) {
	switch act.Kind {
	case rules.Reject:
		return nil, "", fmt.Errorf("%s: %w", first, proxy.ErrRejected)
	case rules.Direct:
		s, err := r.OpenUDPDirect(ctx)
		return s, "direct", err
	}
	name := ""
	if act.Kind == rules.Interface {
		name = act.Link
	} else if len(r.sched.Stats()) == 0 {
		s, err := r.OpenUDPDirect(ctx)
		return s, "direct", err
	}
	ul, err := r.sched.ListenPacket(ctx, name, m.Host)
	if err != nil {
		return nil, "", err
	}
	return &udpSession{pc: ul, lookup: ul.LookupIP}, ul.Name(), nil
}

// OpenUDPDirect opens a UDP session on the system's default route.
func (r *Router) OpenUDPDirect(ctx context.Context) (proxy.UDPSession, error) {
	d := r.directOut()
	pc, err := d.ListenPacket(ctx)
	if err != nil {
		return nil, err
	}
	lookup := func(ctx context.Context, h string) ([]net.IP, error) {
		return net.DefaultResolver.LookupIP(ctx, "ip", h)
	}
	if l, ok := d.(interface {
		LookupIP(context.Context, string) ([]net.IP, error)
	}); ok {
		lookup = l.LookupIP
	}
	return &udpSession{pc: pc, lookup: lookup}, nil
}

// udpSession sends to host:port targets, resolving names over its link and
// using only addresses of the socket's family.
type udpSession struct {
	pc     net.PacketConn
	lookup func(ctx context.Context, host string) ([]net.IP, error)

	mu     sync.Mutex
	pinned map[string]net.IP // host → the address this session talks to
}

// WriteTo sends to host:port. A name is resolved once per session and the
// address kept: a QUIC or game session must not jump to another server of a
// CDN when the DNS answer changes, and later packets skip the lookup.
func (u *udpSession) WriteTo(p []byte, host string, port int) (int, error) {
	u.mu.Lock()
	ip := u.pinned[host]
	u.mu.Unlock()
	if ip != nil {
		return u.pc.WriteTo(p, &net.UDPAddr{IP: ip, Port: port})
	}
	ips, err := u.lookup(context.Background(), host)
	if err != nil {
		return 0, err
	}
	only4, only6 := false, false
	if la, ok := u.pc.LocalAddr().(*net.UDPAddr); ok && !la.IP.IsUnspecified() {
		only4 = la.IP.To4() != nil
		only6 = !only4
	}
	for _, ip := range ips {
		if (only4 && ip.To4() == nil) || (only6 && ip.To4() != nil) {
			continue
		}
		u.mu.Lock()
		if u.pinned == nil {
			u.pinned = map[string]net.IP{}
		}
		if len(u.pinned) < 256 {
			u.pinned[host] = ip
		}
		u.mu.Unlock()
		return u.pc.WriteTo(p, &net.UDPAddr{IP: ip, Port: port})
	}
	return 0, errors.New("no address of a usable family for " + host)
}

func (u *udpSession) ReadFrom(p []byte) (int, netip.AddrPort, error) {
	n, a, err := u.pc.ReadFrom(p)
	if err != nil {
		return 0, netip.AddrPort{}, err
	}
	return n, proxy.AddrPortOf(a), nil
}

func (u *udpSession) Close() error { return u.pc.Close() }

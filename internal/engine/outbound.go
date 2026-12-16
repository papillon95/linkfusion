// Package engine spreads outgoing connections across several network links.
package engine

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"linkfusion/internal/dns"
	"linkfusion/internal/nic"
)

// Outbound opens connections through one link.
type Outbound interface {
	Name() string
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// DNSOptions chooses how links resolve names.
type DNSOptions struct {
	// Mode is "link" (each link's own DNS servers, over that link; the
	// default), "doh" (DNS over HTTPS over each link) or "system".
	Mode string
	// DoH URLs for mode "doh". Use IP hosts so no bootstrap lookup is needed.
	DoH []string
	// Fallback servers for a link whose own DNS servers are unknown.
	Fallback []string
}

// DefaultDNS is the configuration used when none is given.
func DefaultDNS() DNSOptions {
	return DNSOptions{
		Mode:     "link",
		DoH:      []string{"https://223.5.5.5/dns-query", "https://1.1.1.1/dns-query"},
		Fallback: []string{"223.5.5.5", "1.1.1.1"},
	}
}

// NICOutbound dials TCP and UDP through one physical interface and resolves
// names over it.
type NICOutbound struct {
	nic      nic.Interface
	d4, d6   *net.Dialer // TCP
	u4, u6   *net.Dialer // UDP
	resolver *dns.Resolver
	dnsDesc  string
}

// NewNICOutbound returns an Outbound whose sockets are pinned to i and bound
// to its source address.
func NewNICOutbound(i nic.Interface, opts DNSOptions) *NICOutbound {
	o := &NICOutbound{nic: i}
	tcp := func(ip net.IP) *net.Dialer {
		// Up to three addresses are tried within the scheduler's attempt
		// time, so one that does not answer must not use it all.
		return &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second,
			LocalAddr: &net.TCPAddr{IP: ip}, Control: i.Control()}
	}
	udp := func(ip net.IP) *net.Dialer {
		return &net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.UDPAddr{IP: ip}, Control: i.Control()}
	}
	if i.IPv4 != nil {
		o.d4, o.u4 = tcp(i.IPv4), udp(i.IPv4)
	}
	if i.IPv6 != nil {
		o.d6, o.u6 = tcp(i.IPv6), udp(i.IPv6)
	}
	switch opts.Mode {
	case "system":
		o.dnsDesc = "system resolver"
	case "doh":
		o.resolver = dns.New(dns.Config{DoH: opts.DoH, WantIPv6: o.d6 != nil}, o.rawDial)
	default:
		var servers []string
		for _, ip := range i.DNSServers() {
			if (ip.To4() != nil && o.u4 != nil) || (ip.To4() == nil && o.u6 != nil) {
				servers = append(servers, ip.String())
			}
		}
		if len(servers) == 0 {
			servers = append(servers, opts.Fallback...)
		}
		o.resolver = dns.New(dns.Config{Servers: servers, WantIPv6: o.d6 != nil}, o.rawDial)
	}
	if o.resolver != nil {
		o.dnsDesc = o.resolver.Mode()
	}
	return o
}

func (o *NICOutbound) Name() string             { return o.nic.Name }
func (o *NICOutbound) Interface() nic.Interface { return o.nic }

// DNS describes how this link resolves names, for logs.
func (o *NICOutbound) DNS() string { return o.dnsDesc }

// Key changes when the interface's addresses change, which makes the
// scheduler replace the link.
func (o *NICOutbound) Key() string { return KeyFor(o.nic) }

// KeyFor identifies an interface together with its addresses.
func KeyFor(i nic.Interface) string {
	return fmt.Sprintf("%s|%d|%v|%v", i.Name, i.Index, i.IPv4, i.IPv6)
}

// rawDial connects to an IP:port over this interface without resolving.
func (o *NICOutbound) rawDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil, fmt.Errorf("%s: %q is not an IP address", o.Name(), host)
	}
	v4 := ip.To4() != nil
	var d *net.Dialer
	switch {
	case strings.HasPrefix(network, "udp") && v4:
		d, network = o.u4, "udp4"
	case strings.HasPrefix(network, "udp"):
		d, network = o.u6, "udp6"
	case v4:
		d, network = o.d4, "tcp4"
	default:
		d, network = o.d6, "tcp6"
	}
	if d == nil {
		return nil, fmt.Errorf("%s has no %s address", o.Name(), map[bool]string{true: "IPv4", false: "IPv6"}[v4])
	}
	return d.DialContext(ctx, network, address)
}

// LookupIP resolves host over this interface.
func (o *NICOutbound) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	if o.resolver == nil {
		return net.DefaultResolver.LookupIP(ctx, "ip", host)
	}
	return o.resolver.LookupIP(ctx, host)
}

// DialContext resolves address over this interface and connects through it,
// trying IPv4 addresses before IPv6 and at most three addresses in all.
func (o *NICOutbound) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("%s: network %q not supported", o.Name(), network)
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := o.LookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	var v4, v6 []net.IP
	for _, ip := range ips {
		if ip.To4() != nil {
			if o.d4 != nil && network != "tcp6" {
				v4 = append(v4, ip)
			}
		} else if o.d6 != nil && network != "tcp4" {
			v6 = append(v6, ip)
		}
	}
	order := append(v4, v6...)
	if len(order) > 3 {
		order = order[:3]
	}
	var lastErr error
	for _, ip := range order {
		c, err := o.rawDial(ctx, "tcp", net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no address of %s is reachable over %s", host, o.Name())
	}
	return nil, lastErr
}

// ListenPacket opens an unconnected UDP socket pinned to this interface,
// IPv4 when the interface has an IPv4 address.
func (o *NICOutbound) ListenPacket(ctx context.Context) (net.PacketConn, error) {
	network, ip := "udp4", o.nic.IPv4
	if ip == nil {
		network, ip = "udp6", o.nic.IPv6
	}
	lc := net.ListenConfig{Control: o.nic.Control()}
	return lc.ListenPacket(ctx, network, net.JoinHostPort(ip.String(), "0"))
}

// DirectOutbound uses the operating system's normal routing: the "direct"
// action of a rule.
type DirectOutbound struct{ d net.Dialer }

func (DirectOutbound) Name() string { return "direct" }

func (o *DirectOutbound) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return o.d.DialContext(ctx, network, address)
}

func (o *DirectOutbound) ListenPacket(ctx context.Context) (net.PacketConn, error) {
	var lc net.ListenConfig
	return lc.ListenPacket(ctx, "udp", ":0")
}

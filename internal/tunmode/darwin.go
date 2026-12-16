package tunmode

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// macOS: ifconfig and route for the interface and routes, networksetup for
// DNS. This file has no build tag so its logic is tested everywhere.
type darwin struct {
	run func(name string, args ...string) (string, error)
}

func execRun(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

const (
	ifconfig     = "/sbin/ifconfig"
	routeCmd     = "/sbin/route"
	netstat      = "/usr/sbin/netstat"
	networksetup = "/usr/sbin/networksetup"
)

// vpnPrefixes are interfaces other VPNs and TUN apps use.
var vpnPrefixes = []string{"utun", "ipsec", "ppp", "tun", "tap", "wg"}

func isVPN(netif string) bool {
	for _, p := range vpnPrefixes {
		if strings.HasPrefix(netif, p) {
			return true
		}
	}
	return false
}

// parseNetstatConflict finds routes in `netstat -rn -f inet` output that
// send all traffic to a VPN interface: a default route, or the 0/1 +
// 128.0/1 pair, on utun/ipsec/ppp/….
func parseNetstatConflict(out string) string {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 4 {
			continue
		}
		dst, netif := f[0], f[3]
		switch dst {
		case "default", "0/1", "128.0/1", "0.0.0.0/1", "128.0.0.0/1":
			if isVPN(netif) {
				return fmt.Sprintf("route %s via %s", dst, netif)
			}
		}
	}
	return ""
}

func (d darwin) Conflict() (string, error) {
	out, err := d.run(netstat, "-rn", "-f", "inet")
	if err != nil {
		return "", err
	}
	return parseNetstatConflict(out), nil
}

func routeGetField(out, field string) string {
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok && k == field {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// hasScopedDefault reports whether `netstat -rn -f inet` lists a default
// route scoped to ifname (flag I). The primary interface usually has none:
// its plain default route serves scoped lookups only while nothing more
// specific, like our 0/1 routes, exists.
func hasScopedDefault(table, ifname string) bool {
	for _, l := range strings.Split(table, "\n") {
		f := strings.Fields(l)
		if len(f) >= 4 && f[0] == "default" && f[3] == ifname && strings.Contains(f[2], "I") {
			return true
		}
	}
	return false
}

func parseRouteGetInterface(out string) string { return routeGetField(out, "interface") }

func (d darwin) DefaultInterface() (string, error) {
	out, err := d.run(routeCmd, "-n", "get", "default")
	if err != nil {
		return "", errors.New("no default route: is the network connected?")
	}
	name := parseRouteGetInterface(out)
	if name == "" || isVPN(name) {
		return "", fmt.Errorf("the default route uses %q, not a physical interface", name)
	}
	return name, nil
}

func (d darwin) HasIPv6() bool {
	_, err := d.run(routeCmd, "-n", "get", "-inet6", "default")
	return err == nil
}

// darwinSnap is what Up changes.
type darwinSnap struct {
	DNS []dnsSnap `json:"dns"`
	// The primary interface's default route is not scoped to it, so once
	// the 0/1 routes exist, sockets pinned to that interface (LinkFusion's
	// own) find no route. Up adds a scoped copy; Restore removes it.
	ScopedIf string `json:"scopedIf,omitempty"`
	ScopedGW string `json:"scopedGw,omitempty"`
	// Added are scoped default routes Maintain added later, after the
	// primary interface or its gateway changed; Restore removes them.
	Added []scopedRoute `json:"added,omitempty"`
}

type scopedRoute struct {
	If string `json:"if"`
	GW string `json:"gw"`
	V6 bool   `json:"v6,omitempty"`
}

// primaryDefault finds the primary default route in `netstat -rn` output:
// the default that is not scoped (no flag I) and not on a VPN interface.
func primaryDefault(table string) (ifn, gw string) {
	for _, l := range strings.Split(table, "\n") {
		f := strings.Fields(l)
		if len(f) < 4 || f[0] != "default" || strings.Contains(f[2], "I") || isVPN(f[3]) {
			continue
		}
		host, _, _ := strings.Cut(f[1], "%")
		if net.ParseIP(host) == nil {
			continue // a link# gateway: point-to-point, nothing to copy
		}
		return f[3], f[1]
	}
	return "", ""
}

func parseSnap(raw json.RawMessage) (darwinSnap, error) {
	var snap darwinSnap
	if len(raw) > 0 && raw[0] == '[' { // written by 0.4.0 before the scoped route was added
		return snap, json.Unmarshal(raw, &snap.DNS)
	}
	return snap, json.Unmarshal(raw, &snap)
}

// Maintain keeps TUN mode working as the network changes: a new primary
// interface (cable unplugged, another Wi-Fi) gets the scoped default route
// LinkFusion's pinned sockets need, and a network service that appeared
// since Up (an iPhone over USB) gets LinkFusion's DNS. What it changes is
// added to the snapshot so Restore undoes it.
func (d darwin) Maintain(raw json.RawMessage, ipv6 bool) (json.RawMessage, bool, error) {
	snap, err := parseSnap(raw)
	if err != nil {
		return nil, false, err
	}
	changed := false
	fams := []bool{false}
	if ipv6 {
		fams = append(fams, true)
	}
	for _, v6 := range fams {
		fam := "inet"
		if v6 {
			fam = "inet6"
		}
		table, err := d.run(netstat, "-rn", "-f", fam)
		if err != nil {
			continue
		}
		ifn, gw := primaryDefault(table)
		if ifn == "" || hasScopedDefault(table, ifn) {
			continue
		}
		args := []string{"-n", "add"}
		if v6 {
			args = append(args, "-inet6")
		}
		args = append(args, "-ifscope", ifn, "default", gw)
		if _, err := d.run(routeCmd, args...); err != nil {
			continue
		}
		r := scopedRoute{If: ifn, GW: gw, V6: v6}
		if !slices.Contains(snap.Added, r) && !(r.If == snap.ScopedIf && r.GW == snap.ScopedGW && !v6) {
			snap.Added = append(snap.Added, r)
		}
		changed = true
	}
	if svcs, err := d.services(); err == nil {
		dnsChanged := false
		for _, s := range svcs {
			if slices.ContainsFunc(snap.DNS, func(x dnsSnap) bool { return x.Service == s }) {
				continue
			}
			out, err := d.run(networksetup, "-getdnsservers", s)
			if err != nil {
				continue
			}
			snap.DNS = append(snap.DNS, dnsSnap{Service: s, Servers: parseDNSServers(out)})
			if _, err := d.run(networksetup, "-setdnsservers", s, DNSIP); err == nil {
				dnsChanged = true
			}
			changed = true
		}
		if dnsChanged {
			d.flushDNS()
		}
	}
	if !changed {
		return raw, false, nil
	}
	out, err := json.Marshal(snap)
	return out, true, err
}

type dnsSnap struct {
	Service string   `json:"service"`
	Servers []string `json:"servers"` // empty: from DHCP
}

func (d darwin) services() ([]string, error) {
	out, err := d.run(networksetup, "-listallnetworkservices")
	if err != nil {
		return nil, err
	}
	var svcs []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "An asterisk") || strings.HasPrefix(l, "*") {
			continue
		}
		svcs = append(svcs, l)
	}
	return svcs, nil
}

func parseDNSServers(out string) []string {
	if strings.Contains(out, "aren't any DNS Servers") {
		return nil
	}
	var s []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			s = append(s, l)
		}
	}
	return s
}

func (d darwin) Snapshot() (json.RawMessage, error) {
	svcs, err := d.services()
	if err != nil {
		return nil, err
	}
	var snaps []dnsSnap
	for _, s := range svcs {
		out, err := d.run(networksetup, "-getdnsservers", s)
		if err != nil {
			return nil, err
		}
		snaps = append(snaps, dnsSnap{Service: s, Servers: parseDNSServers(out)})
	}
	snap := darwinSnap{DNS: snaps}
	if out, err := d.run(routeCmd, "-n", "get", "default"); err == nil {
		ifn, gw := routeGetField(out, "interface"), routeGetField(out, "gateway")
		// Only when the interface has no scoped default yet: then the
		// lookup scoped to it fails.
		if ifn != "" && gw != "" && !isVPN(ifn) {
			if table, err := d.run(netstat, "-rn", "-f", "inet"); err == nil && !hasScopedDefault(table, ifn) {
				snap.ScopedIf, snap.ScopedGW = ifn, gw
			}
		}
	}
	return json.Marshal(snap)
}

func (d darwin) Up(raw json.RawMessage, ifname string, ipv6 bool) error {
	var snap darwinSnap
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	return d.up(&snap, ifname, ipv6)
}

func (d darwin) up(snap *darwinSnap, ifname string, ipv6 bool) error {
	var steps [][]string
	if snap != nil && snap.ScopedIf != "" {
		steps = append(steps, []string{routeCmd, "-n", "add", "-ifscope", snap.ScopedIf, "default", snap.ScopedGW})
	}
	steps = append(steps, [][]string{
		{ifconfig, ifname, "inet", TunIP, TunIP, "netmask", "255.254.0.0", "up"},
		{routeCmd, "-n", "add", "-net", TunNet, "-interface", ifname},
		{routeCmd, "-n", "add", "-net", "0.0.0.0/1", "-interface", ifname},
		{routeCmd, "-n", "add", "-net", "128.0.0.0/1", "-interface", ifname},
	}...)
	if ipv6 {
		steps = append(steps,
			[]string{ifconfig, ifname, "inet6", TunIPv6, "prefixlen", "64"},
			[]string{routeCmd, "-n", "add", "-inet6", "::/1", "-interface", ifname},
			[]string{routeCmd, "-n", "add", "-inet6", "8000::/1", "-interface", ifname})
	}
	for _, s := range steps {
		if _, err := d.run(s[0], s[1:]...); err != nil {
			return err
		}
	}
	svcs, err := d.services()
	if err != nil {
		return err
	}
	for _, s := range svcs {
		if _, err := d.run(networksetup, "-setdnsservers", s, DNSIP); err != nil {
			return err
		}
	}
	d.flushDNS()
	return nil
}

func (d darwin) flushDNS() {
	d.run("/usr/bin/dscacheutil", "-flushcache")
	d.run("/usr/bin/killall", "-HUP", "mDNSResponder")
}

func (d darwin) Restore(raw json.RawMessage, ifname string) error {
	var errs []error
	snap, err := parseSnap(raw)
	if err != nil {
		return err
	}
	// A service removed or renamed since cannot be restored and needs no
	// restoring; it must not leave the state file stuck forever.
	current, _ := d.services()
	for _, s := range snap.DNS {
		if current != nil && !slices.Contains(current, s.Service) {
			continue
		}
		args := []string{"-setdnsservers", s.Service}
		if len(s.Servers) == 0 {
			args = append(args, "Empty")
		} else {
			args = append(args, s.Servers...)
		}
		if _, err := d.run(networksetup, args...); err != nil {
			errs = append(errs, err)
		}
	}
	// The routes disappear with the interface; delete them anyway in case
	// it is still up. Failures here mean they are already gone.
	for _, r := range [][]string{
		{"-n", "delete", "-net", "0.0.0.0/1", "-interface", ifname},
		{"-n", "delete", "-net", "128.0.0.0/1", "-interface", ifname},
		{"-n", "delete", "-net", TunNet, "-interface", ifname},
		{"-n", "delete", "-inet6", "::/1", "-interface", ifname},
		{"-n", "delete", "-inet6", "8000::/1", "-interface", ifname},
	} {
		d.run(routeCmd, r...)
	}
	if snap.ScopedIf != "" {
		d.run(routeCmd, "-n", "delete", "-ifscope", snap.ScopedIf, "default")
	}
	for _, r := range snap.Added {
		args := []string{"-n", "delete"}
		if r.V6 {
			args = append(args, "-inet6")
		}
		d.run(routeCmd, append(args, "-ifscope", r.If, "default", r.GW)...)
	}
	d.flushDNS()
	return errors.Join(errs...)
}

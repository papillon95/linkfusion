package tunmode

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Windows: netsh for address, routes and DNS, `route print` to find
// conflicts and the default interface. Everything is set with
// store=active, so a reboot clears it even if LinkFusion cannot. This file
// has no build tag so its logic is tested everywhere.
type winNetsh struct {
	run func(name string, args ...string) (string, error)
}

const netsh = "netsh"

// parseRoutePrint reads the IPv4 route table of `route print -4`: it
// returns a conflict description (another program's 0.0.0.0/1 or
// 128.0.0.0/1) and the interface address of the best default route.
func parseRoutePrint(out string, ours string) (conflict, defaultIf string) {
	best := 1 << 30
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 5 {
			continue
		}
		dst, mask, gw, iface := f[0], f[1], f[2], f[3]
		var metric int
		if _, err := fmt.Sscan(f[4], &metric); err != nil {
			continue
		}
		switch {
		case dst == "0.0.0.0" && mask == "0.0.0.0":
			if metric < best {
				best, defaultIf = metric, iface
			}
		case (dst == "0.0.0.0" || dst == "128.0.0.0") && mask == "128.0.0.0":
			if iface != ours && conflict == "" {
				conflict = fmt.Sprintf("route %s/1 via %s (gateway %s)", dst, iface, gw)
			}
		}
	}
	return conflict, defaultIf
}

func (w winNetsh) Conflict() (string, error) {
	out, err := w.run("route", "print", "-4")
	if err != nil {
		return "", err
	}
	c, _ := parseRoutePrint(out, TunIP)
	return c, nil
}

func (w winNetsh) DefaultInterface() (string, error) {
	out, err := w.run("route", "print", "-4")
	if err != nil {
		return "", err
	}
	_, d := parseRoutePrint(out, TunIP)
	if d == "" {
		return "", errors.New("no default route: is the network connected?")
	}
	return d, nil
}

// HasIPv6 reports an IPv6 default route (::/0) among the active routes.
func (w winNetsh) HasIPv6() bool {
	out, err := w.run("route", "print", "-6")
	return err == nil && hasIPv6Default(out)
}

// hasIPv6Default reads `route print -6`: its active routes have the
// columns If, Metric, Network Destination, Gateway.
func hasIPv6Default(out string) bool {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "Persistent") || strings.Contains(line, "永久") {
			return false // only active routes count
		}
		if f := strings.Fields(line); len(f) >= 4 && f[2] == "::/0" {
			return true
		}
	}
	return false
}

// Windows keeps no per-adapter DNS change: DNS is set on the TUN adapter,
// which disappears with it.
func (w winNetsh) Snapshot() (json.RawMessage, error) { return json.RawMessage(`{}`), nil }

// Maintain has nothing to do on Windows: routes use the TUN's own next hop
// and LinkFusion's sockets choose their interface explicitly.
func (w winNetsh) Maintain(snap json.RawMessage, _ bool) (json.RawMessage, bool, error) {
	return snap, false, nil
}

func (w winNetsh) Up(_ json.RawMessage, ifname string, ipv6 bool) error {
	q := `name="` + ifname + `"`
	iface := `interface="` + ifname + `"`
	steps := [][]string{
		// Duplicate address detection off first: on a Wintun adapter it can
		// leave the address "tentative" for good, and then nothing can use
		// it ("host unreachable"). WireGuard for Windows does the same.
		{"interface", "ipv4", "set", "interface", `interface="` + ifname + `"`, "metric=1", "dadtransmits=0", "routerdiscovery=disabled", "store=active"},
		{"interface", "ipv4", "set", "address", q, "source=static", "address=" + TunIP, "mask=255.254.0.0", "store=active"},
		{"interface", "ipv4", "add", "route", "prefix=0.0.0.0/1", `interface="` + ifname + `"`, "nexthop=" + DNSIP, "metric=1", "store=active"},
		{"interface", "ipv4", "add", "route", "prefix=128.0.0.0/1", `interface="` + ifname + `"`, "nexthop=" + DNSIP, "metric=1", "store=active"},
		{"interface", "ipv4", "set", "dnsservers", q, "source=static", "address=" + DNSIP, "register=none", "validate=no"},
	}
	if ipv6 {
		// IPv6 goes through LinkFusion too, so nothing bypasses it.
		steps = append(steps,
			[]string{"interface", "ipv6", "set", "interface", iface, "metric=1", "dadtransmits=0", "routerdiscovery=disabled", "store=active"},
			[]string{"interface", "ipv6", "add", "address", iface, "address=" + TunIPv6 + "/64", "store=active"},
			[]string{"interface", "ipv6", "add", "route", "prefix=::/1", iface, "metric=1", "store=active"},
			[]string{"interface", "ipv6", "add", "route", "prefix=8000::/1", iface, "metric=1", "store=active"})
	}
	for _, s := range steps {
		if _, err := w.run(netsh, s...); err != nil {
			return err
		}
	}
	// Wintun accepts packets up to 64 KB, but LinkFusion reads 1500 at a
	// time: say so, or larger packets would be cut off and lost. Not fatal:
	// TCP stays within the MTU it negotiates anyway.
	w.run(netsh, "interface", "ipv4", "set", "subinterface", `"`+ifname+`"`, "mtu=1500", "store=active")
	if ipv6 {
		w.run(netsh, "interface", "ipv6", "set", "subinterface", `"`+ifname+`"`, "mtu=1500", "store=active")
	}
	w.run("ipconfig", "/flushdns")
	return nil
}

func (w winNetsh) Restore(_ json.RawMessage, ifname string) error {
	for _, p := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		w.run(netsh, "interface", "ipv4", "delete", "route", "prefix="+p, `interface="`+ifname+`"`, "store=active")
	}
	for _, p := range []string{"::/1", "8000::/1"} {
		w.run(netsh, "interface", "ipv6", "delete", "route", "prefix="+p, `interface="`+ifname+`"`, "store=active")
	}
	w.run("ipconfig", "/flushdns")
	return nil
}

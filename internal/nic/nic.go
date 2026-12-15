// Package nic finds the physical network interfaces that can carry traffic
// and pins sockets to one of them.
package nic

import (
	"fmt"
	"net"
	"sort"
	"strings"
)

// Interface is one usable network interface.
type Interface struct {
	Name  string
	Index int
	IPv4  net.IP // first usable IPv4 address, or nil
	IPv6  net.IP // first global IPv6 address, or nil
}

func (i Interface) String() string {
	s := fmt.Sprintf("%s (#%d", i.Name, i.Index)
	if i.IPv4 != nil {
		s += " " + i.IPv4.String()
	}
	if i.IPv6 != nil {
		s += " " + i.IPv6.String()
	}
	return s + ")"
}

// Discover lists interfaces that are up, not loopback or point-to-point
// (VPN tunnels), and have at least one routable address.
// When only is non-empty, exactly those interfaces are returned, and a name
// that is missing or unusable is an error.
func Discover(only []string) ([]Interface, error) {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, n := range only {
		if n = strings.TrimSpace(n); n != "" {
			want[n] = true
		}
	}
	var out []Interface
	for _, ifi := range ifs {
		if len(want) > 0 {
			if !want[ifi.Name] {
				continue
			}
		} else if skipName(ifi.Name) {
			continue
		}
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagPointToPoint != 0 {
			continue
		}
		it, ok := usable(ifi)
		if ok {
			out = append(out, it)
		}
	}
	if len(want) > 0 {
		found := map[string]bool{}
		for _, it := range out {
			found[it.Name] = true
		}
		var missing []string
		for n := range want {
			if !found[n] {
				missing = append(missing, n)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			return out, fmt.Errorf("interface not found or has no usable address: %s", strings.Join(missing, ", "))
		}
	}
	return out, nil
}

func usable(ifi net.Interface) (Interface, bool) {
	addrs, err := ifi.Addrs()
	if err != nil {
		return Interface{}, false
	}
	it := Interface{Name: ifi.Name, Index: ifi.Index}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || !ipn.IP.IsGlobalUnicast() { // drops link-local and loopback
			continue
		}
		if v4 := ipn.IP.To4(); v4 != nil {
			if it.IPv4 == nil {
				it.IPv4 = v4
			}
		} else if it.IPv6 == nil && !ipn.IP.IsPrivate() { // skip ULA fd00::/8
			it.IPv6 = ipn.IP
		}
	}
	return it, it.IPv4 != nil || it.IPv6 != nil
}

// isV6 reports whether a dial to address on network is IPv6.
func isV6(network, address string) bool {
	switch {
	case strings.HasSuffix(network, "6"):
		return true
	case strings.HasSuffix(network, "4"):
		return false
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.To4() == nil
}

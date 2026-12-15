package nic

import (
	"bufio"
	"net"
	"regexp"
	"strings"
)

// parseScutilDNS reads `scutil --dns` output and returns the name servers
// of each interface, keyed by interface name, in the order listed.
func parseScutilDNS(out string) map[string][]net.IP {
	res := map[string][]net.IP{}
	seen := map[string]map[string]bool{}
	var servers []net.IP
	iface := ""
	flush := func() {
		if iface != "" {
			for _, ip := range servers {
				if seen[iface] == nil {
					seen[iface] = map[string]bool{}
				}
				if !seen[iface][ip.String()] {
					seen[iface][ip.String()] = true
					res[iface] = append(res[iface], ip)
				}
			}
		}
		servers, iface = nil, ""
	}
	ns := regexp.MustCompile(`^\s*nameserver\[\d+\]\s*:\s*(\S+)`)
	ifx := regexp.MustCompile(`^\s*if_index\s*:\s*\d+\s*\(([^)]+)\)`)
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "resolver #") {
			flush()
			continue
		}
		if m := ns.FindStringSubmatch(line); m != nil {
			if ip := net.ParseIP(m[1]); ip != nil {
				servers = append(servers, ip)
			}
		} else if m := ifx.FindStringSubmatch(line); m != nil {
			iface = m[1]
		}
	}
	flush()
	return res
}

// parseResolvConf returns the nameserver lines of an /etc/resolv.conf.
func parseResolvConf(out string) []net.IP {
	var ips []net.IP
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) >= 2 && f[0] == "nameserver" {
			if ip := net.ParseIP(f[1]); ip != nil {
				ips = append(ips, ip)
			}
		}
	}
	return ips
}

// fakeNet is the range fake-IP DNS servers (LinkFusion's own included)
// answer from; such a server is never reachable over a physical interface.
var fakeNet = &net.IPNet{IP: net.IPv4(198, 18, 0, 0), Mask: net.CIDRMask(15, 32)}

// usableDNS drops loopback and fake-IP servers (a local stub such as a
// proxy's fake DNS cannot be reached over a pinned interface).
func usableDNS(ips []net.IP) []net.IP {
	var out []net.IP
	for _, ip := range ips {
		if !ip.IsLoopback() && !ip.IsUnspecified() && !fakeNet.Contains(ip) {
			out = append(out, ip)
		}
	}
	return out
}

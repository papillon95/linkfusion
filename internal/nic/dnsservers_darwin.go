//go:build darwin

package nic

import (
	"context"
	"net"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// DNSServers returns the name servers macOS uses for this interface, from
// its scoped resolver configuration. While LinkFusion's TUN mode has set
// every service's DNS to its own fake server, that configuration shows only
// the fake server: then the servers last seen are used, or the ones DHCP
// handed out (for an interface that appeared since).
func (i Interface) DNSServers() []net.IP {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output()
	if err == nil {
		if ips := usableDNS(parseScutilDNS(string(out))[i.Name]); len(ips) > 0 {
			lastReal.Store(i.Name, ips)
			return ips
		}
	}
	if v, ok := lastReal.Load(i.Name); ok {
		return v.([]net.IP)
	}
	out, err = exec.CommandContext(ctx, "/usr/sbin/ipconfig", "getoption", i.Name, "domain_name_server").Output()
	if err != nil {
		return nil
	}
	var ips []net.IP
	for _, f := range strings.Fields(string(out)) {
		if ip := net.ParseIP(f); ip != nil {
			ips = append(ips, ip)
		}
	}
	return usableDNS(ips)
}

// lastReal remembers each interface's real DNS servers (name → []net.IP).
var lastReal sync.Map

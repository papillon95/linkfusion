//go:build darwin

package nic

import (
	"context"
	"net"
	"os/exec"
	"time"
)

// DNSServers returns the name servers macOS uses for this interface, from
// its scoped resolver configuration.
func (i Interface) DNSServers() []net.IP {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--dns").Output()
	if err != nil {
		return nil
	}
	return usableDNS(parseScutilDNS(string(out))[i.Name])
}

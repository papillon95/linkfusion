//go:build !darwin && !windows

package nic

import (
	"net"
	"os"
)

// DNSServers returns the system-wide name servers; other platforms have no
// per-interface list in phase 2.
func (i Interface) DNSServers() []net.IP {
	b, err := os.ReadFile("/etc/resolv.conf")
	if err != nil {
		return nil
	}
	return usableDNS(parseResolvConf(string(b)))
}

//go:build windows

package nic

import (
	"strings"
	"syscall"
)

// From <ws2ipdef.h>.
const (
	ipUnicastIf   = 31 // IP_UNICAST_IF
	ipv6UnicastIf = 31 // IPV6_UNICAST_IF
)

// Control returns a net.Dialer Control function that pins the socket to this
// interface before connect. The dialer also binds the interface's source
// address (see engine.NewNICOutbound), which Windows needs as well.
func (i Interface) Control() func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		v6 := isV6(network, address)
		var serr error
		err := c.Control(func(fd uintptr) {
			h := syscall.Handle(fd)
			if v6 {
				serr = syscall.SetsockoptInt(h, syscall.IPPROTO_IPV6, ipv6UnicastIf, i.Index)
			} else {
				// IPv4 takes the index in network byte order.
				serr = syscall.SetsockoptInt(h, syscall.IPPROTO_IP, ipUnicastIf, int(htonl(uint32(i.Index))))
			}
		})
		if err != nil {
			return err
		}
		return serr
	}
}

func htonl(x uint32) uint32 {
	return x>>24 | x>>8&0xff00 | x<<8&0xff0000 | x<<24
}

func skipName(name string) bool {
	n := strings.ToLower(name)
	for _, s := range []string{"loopback", "vethernet", "vmware", "virtualbox", "hyper-v", "bluetooth", "teredo", "isatap",
		"wireguard", "wintun", "tap-", "tailscale", "zerotier", "linkfusion", "clash", "meta", "singbox", "sing-box"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return false
}

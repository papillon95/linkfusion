//go:build darwin

package nic

import "syscall"

// From <netinet/in.h> and <netinet6/in6.h>.
const (
	ipBoundIf   = 25  // IP_BOUND_IF
	ipv6BoundIf = 125 // IPV6_BOUND_IF
)

// Control returns a net.Dialer Control function that pins the socket to this
// interface before connect. macOS keeps a scoped default route per interface,
// so a bound socket leaves through this interface's own gateway.
func (i Interface) Control() func(network, address string, c syscall.RawConn) error {
	return func(network, address string, c syscall.RawConn) error {
		v6 := isV6(network, address)
		var serr error
		err := c.Control(func(fd uintptr) {
			if v6 {
				serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IPV6, ipv6BoundIf, i.Index)
			} else {
				serr = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, ipBoundIf, i.Index)
			}
		})
		if err != nil {
			return err
		}
		return serr
	}
}

func skipName(name string) bool {
	for _, p := range []string{"lo", "utun", "awdl", "llw", "bridge", "anpi", "ap", "gif", "stf", "nan", "ipsec", "vmenet", "feth"} {
		if len(name) > len(p) && name[:len(p)] == p && name[len(p)] >= '0' && name[len(p)] <= '9' {
			return true
		}
	}
	return false
}

//go:build !darwin && !windows

package nic

import (
	"strings"
	"syscall"
)

// Control is a no-op on platforms other than macOS and Windows: only the
// source address is bound, which needs policy routing to pick the interface.
func (i Interface) Control() func(network, address string, c syscall.RawConn) error {
	return nil
}

func skipName(name string) bool {
	for _, p := range []string{"lo", "docker", "br-", "veth", "virbr", "tun", "tap", "wg"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

//go:build !windows

package dnsguard

import "net/netip"

func block(netip.Addr, []string) (Guard, error) { return nop{}, nil }

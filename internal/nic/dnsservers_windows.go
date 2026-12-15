//go:build windows

package nic

import (
	"net"
	"unsafe"

	"golang.org/x/sys/windows"
)

// DNSServers returns the name servers configured on this adapter.
func (i Interface) DNSServers() []net.IP {
	size := uint32(15000)
	var buf []byte
	var first *windows.IpAdapterAddresses
	for tries := 0; tries < 3; tries++ {
		buf = make([]byte, size)
		first = (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_FRIENDLY_NAME, 0, first, &size)
		if err == nil {
			break
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil
		}
		first = nil
	}
	var ips []net.IP
	for a := first; a != nil; a = a.Next {
		if int(a.IfIndex) != i.Index && int(a.Ipv6IfIndex) != i.Index {
			continue
		}
		for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
			if ip := d.Address.IP(); ip != nil && !ip.IsLinkLocalUnicast() {
				ips = append(ips, ip)
			}
		}
	}
	return usableDNS(ips)
}

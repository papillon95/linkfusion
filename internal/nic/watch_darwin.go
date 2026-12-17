package nic

import (
	"net"
	"syscall"
)

// startWatch reads the routing socket and signals on interface and address
// messages. Route additions are ignored: they happen with ordinary traffic.
func startWatch() {
	fd, err := syscall.Socket(syscall.AF_ROUTE, syscall.SOCK_RAW, syscall.AF_UNSPEC)
	if err != nil {
		return
	}
	go func() {
		buf := make([]byte, 8192)
		for {
			n, err := syscall.Read(fd, buf)
			if err != nil {
				if err == syscall.EINTR {
					continue
				}
				return
			}
			for b := buf[:n]; len(b) >= 4; {
				l := int(b[0]) | int(b[1])<<8
				if l < 4 || l > len(b) {
					break
				}
				switch b[3] {
				case syscall.RTM_NEWADDR, syscall.RTM_DELADDR, syscall.RTM_IFINFO:
					// if_msghdr and ifa_msghdr both carry the interface
					// index at offset 12. AirDrop (awdl), Continuity (llw)
					// and tunnels change all the time and are never links.
					if l >= 14 {
						idx := int(b[12]) | int(b[13])<<8
						if ifi, err := net.InterfaceByIndex(idx); err == nil && skipName(ifi.Name) {
							break
						}
					}
					notify()
				}
				b = b[l:]
			}
		}
	}()
}

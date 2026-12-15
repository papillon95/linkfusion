//go:build windows

package nic

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// On Windows interface names are already the friendly ones ("以太网",
// "WLAN"); the adapter description ("Remote NDIS based Internet Sharing
// Device", "Intel(R) Wi-Fi 6 AX201") tells what kind each is.
func platformLabels() (map[string]string, map[string]string) {
	size := uint32(15000)
	var first *windows.IpAdapterAddresses
	for tries := 0; tries < 3; tries++ {
		buf := make([]byte, size)
		first = (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, first, &size)
		if err == nil {
			break
		}
		first = nil
		if err != windows.ERROR_BUFFER_OVERFLOW {
			break
		}
	}
	hints := map[string]string{}
	for a := first; a != nil; a = a.Next {
		name := windows.UTF16PtrToString(a.FriendlyName)
		hints[name] = windows.UTF16PtrToString(a.Description)
		if a.IfType == windows.IF_TYPE_IEEE80211 {
			hints[name] += " wifi"
		}
	}
	return nil, hints
}

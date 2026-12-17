package nic

import (
	"golang.org/x/sys/windows"
)

// startWatch registers for interface and address changes. The callbacks
// run on system threads and only signal.
func startWatch() {
	cb := windows.NewCallback(func(ctx, row uintptr, kind uint32) uintptr {
		notify()
		return 0
	})
	var h1, h2 windows.Handle
	windows.NotifyIpInterfaceChange(windows.AF_UNSPEC, cb, nil, false, &h1)
	windows.NotifyUnicastIpAddressChange(windows.AF_UNSPEC, cb, nil, false, &h2)
	// Kept for the life of the process.
}

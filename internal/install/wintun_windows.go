//go:build windows

package install

import "golang.zx2c4.com/wintun"

// removeWintunDriver deletes the Wintun driver from the driver store when
// no adapter uses it any more. wintun.dll must sit next to this program.
func removeWintunDriver(o Options) {
	if err := wintun.Uninstall(); err == nil {
		o.log("removed the Wintun driver")
	} else {
		o.log("Wintun driver: %v", err)
	}
}

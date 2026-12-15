//go:build !windows

package install

import (
	"errors"
	"runtime"
)

// Uninstall removes LinkFusion from this computer.
func Uninstall(o Options) error {
	if runtime.GOOS == "darwin" {
		return UninstallMac(o)
	}
	return errors.New("uninstall is supported on macOS and Windows")
}

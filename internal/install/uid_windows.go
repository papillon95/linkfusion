//go:build windows

package install

import "os"

func statUID(os.FileInfo) uint32 { return 0 }

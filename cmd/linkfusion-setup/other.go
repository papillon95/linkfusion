//go:build !windows

package main

import (
	"fmt"
	"os"
)

func run() {
	fmt.Fprintln(os.Stderr, "LinkFusion-Setup is the Windows installer; on macOS use the .pkg")
	os.Exit(1)
}

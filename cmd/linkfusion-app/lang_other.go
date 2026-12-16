//go:build !windows

package main

import (
	"os/exec"
	"runtime"
	"strings"
)

// systemLanguage is the user's first preferred language on macOS, e.g.
// "zh-Hans-CN", read from `defaults read -g AppleLanguages`. Elsewhere it
// is empty and the LANG environment variables decide.
func systemLanguage() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return ""
	}
	// The output looks like: (\n    "zh-Hans-CN",\n    "en-US"\n)
	for _, f := range strings.FieldsFunc(string(out), func(r rune) bool {
		return strings.ContainsRune("()\",\n\t ", r)
	}) {
		return f
	}
	return ""
}

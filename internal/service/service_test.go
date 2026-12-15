package service

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPlist(t *testing.T) {
	p := Plist(Spec{Exe: "/usr/local/bin/linkfusion", Args: []string{"run", "-service", "-config", "/Library/Application Support/LinkFusion/a&b.json"}})
	for _, want := range []string{
		"<string>" + Label + "</string>",
		"<string>/usr/local/bin/linkfusion</string>",
		"<string>-service</string>",
		"a&amp;b.json",
		"<key>KeepAlive</key>",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("plist lacks %q", want)
		}
	}
	if runtime.GOOS == "darwin" { // let the system's own parser check it
		f := filepath.Join(t.TempDir(), "x.plist")
		os.WriteFile(f, []byte(p), 0o644)
		if out, err := exec.Command("/usr/bin/plutil", "-lint", f).CombinedOutput(); err != nil {
			t.Fatalf("plutil: %v %s", err, out)
		}
	}
}

package install

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func touch(t *testing.T, p string) {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestUninstallMacRemovesEverything(t *testing.T) {
	root := t.TempDir()
	at := func(p string) string { return filepath.Join(root, p) }
	l := Layout{
		App:        at("Applications/LinkFusion.app"),
		Links:      []string{at("usr/local/bin/linkfusion"), at("usr/local/bin/other")},
		Files:      []string{at("Library/LaunchDaemons/com.linkfusion.daemon.plist"), at("Library/Logs/LinkFusion.log"), at("var/run/linkfusion.sock")},
		ConfigDirs: []string{at("Library/Application Support/LinkFusion"), at("Users/a/Library/Application Support/LinkFusion")},
		Receipt:    "com.linkfusion.pkg",
	}
	touch(t, filepath.Join(l.App, "Contents/Helpers/linkfusion"))
	os.MkdirAll(at("usr/local/bin"), 0o755)
	if err := os.Symlink(filepath.Join(l.App, "Contents/Helpers/linkfusion"), l.Links[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(at("opt/someone-else"), l.Links[1]); err != nil { // not ours: must stay
		t.Fatal(err)
	}
	for _, f := range l.Files {
		touch(t, f)
	}
	touch(t, filepath.Join(l.ConfigDirs[0], "config.json"))
	touch(t, filepath.Join(l.ConfigDirs[1], "config.json"))
	touch(t, at("Library/LaunchDaemons/com.other.plist")) // neighbours stay

	var calls []string
	run := func(name string, args ...string) (string, error) {
		calls = append(calls, name+" "+strings.Join(args, " "))
		if strings.HasSuffix(name, "pgrep") {
			return "", errors.New("no process")
		}
		return "", nil
	}
	var log []string
	if err := uninstallMac(l, Options{Log: func(s string) { log = append(log, s) }}, run); err != nil {
		t.Fatal(err)
	}
	for _, p := range append(append([]string{l.App, l.Links[0]}, l.Files...), l.ConfigDirs...) {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("left behind: %s", p)
		}
	}
	if _, err := os.Lstat(l.Links[1]); err != nil {
		t.Error("removed a link that is not ours")
	}
	if _, err := os.Stat(at("Library/LaunchDaemons/com.other.plist")); err != nil {
		t.Error("removed another program's file")
	}
	all := strings.Join(calls, "\n")
	for _, want := range []string{"pkill -TERM -x LinkFusion", "launchctl bootout system/com.linkfusion.daemon", "pkgutil --forget com.linkfusion.pkg"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing step %q in\n%s", want, all)
		}
	}
	if len(log) == 0 {
		t.Error("no log lines")
	}
}

func TestKeepConfig(t *testing.T) {
	root := t.TempDir()
	cfg := filepath.Join(root, "cfg")
	touch(t, filepath.Join(cfg, "config.json"))
	l := Layout{App: filepath.Join(root, "app"), ConfigDirs: []string{cfg}, Files: []string{filepath.Join(root, "none.plist")}}
	run := func(string, ...string) (string, error) { return "", errors.New("x") }
	if err := uninstallMac(l, Options{KeepConfig: true}, run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "config.json")); err != nil {
		t.Fatal("config removed despite KeepConfig")
	}
}

func TestWithin(t *testing.T) {
	if !within("/Applications/LinkFusion.app/Contents/x", "/Applications/LinkFusion.app") ||
		within("/Applications/LinkFusion.app2/x", "/Applications/LinkFusion.app") {
		t.Fatal("within")
	}
}

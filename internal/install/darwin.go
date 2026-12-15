package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"time"
)

// Paths the macOS package installs. Kept in one place so the package
// scripts, the uninstaller and the tests agree.
const (
	MacApp       = "/Applications/LinkFusion.app"
	MacCLI       = MacApp + "/Contents/Helpers/linkfusion"
	MacCLILink   = "/usr/local/bin/linkfusion"
	MacReceipt   = "com.linkfusion.pkg"
	MacPlist     = "/Library/LaunchDaemons/com.linkfusion.daemon.plist"
	MacLog       = "/Library/Logs/LinkFusion.log"
	MacSocket    = "/var/run/linkfusion.sock"
	MacConfigDir = "/Library/Application Support/LinkFusion"
	macAppName   = "LinkFusion" // process name of the menu bar app
)

// MacLayout lists what LinkFusion puts on a Mac. users are the home
// folders whose per-user config folder should go too.
func MacLayout(homes []string) Layout {
	l := Layout{
		App:        MacApp,
		Links:      []string{MacCLILink},
		Files:      []string{MacPlist, MacLog, MacSocket},
		ConfigDirs: []string{MacConfigDir},
		Receipt:    MacReceipt,
	}
	for _, h := range homes {
		l.ConfigDirs = append(l.ConfigDirs, filepath.Join(h, "Library", "Application Support", "LinkFusion"))
	}
	return l
}

// MacHomes returns the home folders of the people who use this Mac: the
// one running sudo and the one logged in at the console.
func MacHomes() []string {
	seen := map[string]bool{}
	var homes []string
	add := func(name string) {
		if name == "" || name == "root" {
			return
		}
		u, err := user.Lookup(name)
		if err != nil || seen[u.HomeDir] {
			return
		}
		seen[u.HomeDir] = true
		homes = append(homes, u.HomeDir)
	}
	add(os.Getenv("SUDO_USER"))
	if fi, err := os.Stat("/dev/console"); err == nil {
		if u, err := user.LookupId(fmt.Sprint(statUID(fi))); err == nil {
			add(u.Username)
		}
	}
	return homes
}

type runner func(name string, args ...string) (string, error)

func execRun(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// UninstallMac removes LinkFusion from this Mac. It must run as root.
func UninstallMac(o Options) error {
	if os.Geteuid() != 0 {
		return errors.New("run it with sudo: sudo linkfusion uninstall")
	}
	return uninstallMac(MacLayout(MacHomes()), o, execRun)
}

func uninstallMac(l Layout, o Options, run runner) error {
	var errs []error
	// 1. The menu bar app restores what it changed when it quits.
	if _, err := run("/usr/bin/pkill", "-TERM", "-x", macAppName); err == nil {
		o.log("asked the LinkFusion app to quit")
		for i := 0; i < 50; i++ {
			if _, err := run("/usr/bin/pgrep", "-x", macAppName); err != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	// 2. The service restores what it changed when launchd stops it.
	if _, err := os.Stat(l.Files[0]); err == nil {
		run("/bin/launchctl", "bootout", "system/com.linkfusion.daemon")
		o.log("stopped the LinkFusion service")
	}
	// 3. Anything still recorded was left by a crash.
	if err := restoreState(l, o); err != nil {
		errs = append(errs, err)
	}
	// 4. Files.
	if err := removeFiles(l, o); err != nil {
		errs = append(errs, err)
	}
	if l.Receipt != "" {
		if _, err := run("/usr/sbin/pkgutil", "--pkg-info", l.Receipt); err == nil {
			if _, err := run("/usr/sbin/pkgutil", "--forget", l.Receipt); err != nil {
				errs = append(errs, err)
			} else {
				o.log("removed the installer receipt %s", l.Receipt)
			}
		}
	}
	return errors.Join(errs...)
}

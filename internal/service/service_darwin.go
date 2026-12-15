//go:build darwin

package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func launchctl(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("launchctl %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

// Install writes the launchd daemon and starts it. An existing one is
// replaced.
func Install(s Spec) error {
	if os.Geteuid() != 0 {
		return ErrNeedAdmin
	}
	if _, err := os.Stat(PlistPath); err == nil {
		launchctl("bootout", "system/"+Label) // may already be stopped
	}
	if err := os.WriteFile(PlistPath, []byte(Plist(s)), 0o644); err != nil {
		return err
	}
	if err := os.Chown(PlistPath, 0, 0); err != nil {
		return err
	}
	_, err := launchctl("bootstrap", "system", PlistPath)
	return err
}

// Uninstall stops the daemon and removes it. LinkFusion restores the
// system proxy when launchd stops it.
func Uninstall() error {
	if os.Geteuid() != 0 {
		return ErrNeedAdmin
	}
	if _, err := os.Stat(PlistPath); os.IsNotExist(err) {
		return fmt.Errorf("not installed")
	}
	launchctl("bootout", "system/"+Label)
	return os.Remove(PlistPath)
}

// Query reports whether the daemon is installed and running.
func Query() (Status, error) {
	var st Status
	if _, err := os.Stat(PlistPath); err != nil {
		return st, nil
	}
	st.Installed = true
	out, err := launchctl("print", "system/"+Label)
	if err != nil {
		st.Detail = "installed but not loaded"
		return st, nil
	}
	st.Running, st.Detail = parsePrint(out)
	st.Detail += ", log " + MacLogPath
	return st, nil
}

// parsePrint reads the service's own state and pid from `launchctl print`.
// Only the first of each counts: nested sections (endpoints, spawn
// information) have state lines of their own, such as "state = active".
func parsePrint(out string) (running bool, detail string) {
	var state, pid string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if state == "" && strings.HasPrefix(l, "state = ") {
			state = l
		}
		if pid == "" && strings.HasPrefix(l, "pid = ") {
			pid = l
		}
	}
	detail = state
	if pid != "" {
		detail += ", " + pid
	}
	return state == "state = running", detail
}

// RunIfService is false on macOS: launchd runs the program directly and
// stops it with SIGTERM, which the run command already handles.
func RunIfService(run Runner) (bool, error) { return false, nil }

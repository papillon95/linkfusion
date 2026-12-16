//go:build windows

package install

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"linkfusion/internal/config"
	"linkfusion/internal/service"
)

// Windows file names inside the install folder.
const (
	WinAppExe   = "LinkFusion.exe"
	WinCLIExe   = "linkfusion-cli.exe" // not linkfusion.exe: Windows names ignore case, it would replace LinkFusion.exe
	WinSetupExe = "LinkFusion-Setup.exe"
	WinDLL      = "wintun.dll"
	uninstKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\LinkFusion`
)

// WinDir is where LinkFusion is installed.
func WinDir() string {
	pf := os.Getenv("ProgramFiles")
	if pf == "" {
		pf = `C:\Program Files`
	}
	return filepath.Join(pf, "LinkFusion")
}

func winShortcut() string {
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	return filepath.Join(pd, `Microsoft\Windows\Start Menu\Programs\LinkFusion.lnk`)
}

// WinLayout lists what LinkFusion puts on a Windows computer.
func WinLayout() Layout {
	l := Layout{App: WinDir(), Files: []string{winShortcut()}, ConfigDirs: []string{config.Dir(true)}}
	if d, err := os.UserConfigDir(); err == nil {
		l.ConfigDirs = append(l.ConfigDirs, filepath.Join(d, "LinkFusion"))
		// WebView2's cache from earlier builds, when Wails chose the place.
		l.CacheDirs = append(l.CacheDirs, filepath.Join(d, WinAppExe))
	}
	if d, err := os.UserCacheDir(); err == nil {
		l.CacheDirs = append(l.CacheDirs, filepath.Join(d, "LinkFusion"))
	}
	return l
}

// IsAdmin reports whether this process runs elevated.
func IsAdmin() bool { return windows.GetCurrentProcessToken().IsElevated() }

func hidden(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return c
}

// stopApp closes the LinkFusion window app: politely first, so it can
// restore the system proxy, then by force.
func stopApp(o Options) {
	if hidden("tasklist", "/FI", "IMAGENAME eq "+WinAppExe, "/NH").Run() != nil {
		return
	}
	out, _ := hidden("tasklist", "/FI", "IMAGENAME eq "+WinAppExe, "/NH").Output()
	if !strings.Contains(strings.ToLower(string(out)), strings.ToLower(WinAppExe)) {
		return
	}
	hidden("taskkill", "/IM", WinAppExe).Run()
	for i := 0; i < 30; i++ {
		time.Sleep(200 * time.Millisecond)
		out, _ := hidden("tasklist", "/FI", "IMAGENAME eq "+WinAppExe, "/NH").Output()
		if !strings.Contains(strings.ToLower(string(out)), strings.ToLower(WinAppExe)) {
			o.log("closed the LinkFusion app")
			return
		}
	}
	hidden("taskkill", "/F", "/IM", WinAppExe).Run()
	o.log("closed the LinkFusion app (forced)")
}

// Payload is a file the Setup program carries.
type Payload struct {
	Name string
	Data []byte
}

// InstallWindows puts LinkFusion in Program Files, installs and starts the
// service, adds a Start menu shortcut and an entry in "Apps & features".
// It replaces an earlier installation, keeping its configuration.
func InstallWindows(files []Payload, version string, o Options) error {
	if !IsAdmin() {
		return service.ErrNeedAdmin
	}
	dir := WinDir()
	stopApp(o)
	if st, _ := service.Query(); st.Installed {
		service.Uninstall()
		o.log("stopped the previous LinkFusion service")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		p := filepath.Join(dir, f.Name)
		if err := writeReplacing(p, f.Data); err != nil {
			return fmt.Errorf("write %s: %w", p, err)
		}
		o.log("installed %s", p)
	}
	// The setup program itself becomes the uninstaller.
	if self, err := os.Executable(); err == nil {
		if data, err := os.ReadFile(self); err == nil {
			writeReplacing(filepath.Join(dir, WinSetupExe), data)
		}
	}
	cfgPath := filepath.Join(config.Dir(true), "config.json")
	if _, err := os.Stat(cfgPath); errors.Is(err, os.ErrNotExist) {
		if err := config.Save(cfgPath, config.Default()); err != nil {
			return err
		}
		o.log("wrote the default configuration %s", cfgPath)
	}
	if err := service.Install(service.Spec{Exe: filepath.Join(dir, WinCLIExe), Args: []string{"run", "-service", "-stats", "0"}}); err != nil {
		return fmt.Errorf("install the service: %w", err)
	}
	o.log("installed and started the LinkFusion service")
	if err := shortcut(winShortcut(), filepath.Join(dir, WinAppExe)); err != nil {
		o.log("could not create the Start menu shortcut: %v", err)
	}
	if err := register(dir, version); err != nil {
		return fmt.Errorf("register in Apps & features: %w", err)
	}
	return nil
}

// writeReplacing writes p; a file in use is renamed aside first.
func writeReplacing(p string, data []byte) error {
	if err := os.WriteFile(p, data, 0o755); err == nil {
		return nil
	}
	old := p + ".old"
	os.Remove(old)
	if err := os.Rename(p, old); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o755)
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func shortcut(lnk, target string) error {
	script := "$s=(New-Object -ComObject WScript.Shell).CreateShortcut(" + psQuote(lnk) + ");" +
		"$s.TargetPath=" + psQuote(target) + ";$s.WorkingDirectory=" + psQuote(filepath.Dir(target)) + ";$s.Save()"
	out, err := hidden("powershell", "-NoProfile", "-NonInteractive", "-Command", script).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func register(dir, version string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, uninstKey, registry.ALL_ACCESS)
	if err != nil {
		return err
	}
	defer k.Close()
	setup := filepath.Join(dir, WinSetupExe)
	var size uint32
	filepath.Walk(dir, func(_ string, fi os.FileInfo, err error) error {
		if err == nil && !fi.IsDir() {
			size += uint32(fi.Size() / 1024)
		}
		return nil
	})
	for _, v := range []struct{ k, v string }{
		{"DisplayName", "LinkFusion"},
		{"DisplayVersion", version},
		{"Publisher", "LinkFusion"},
		{"InstallLocation", dir},
		{"DisplayIcon", filepath.Join(dir, WinAppExe)},
		{"UninstallString", `"` + setup + `" /uninstall`},
		{"QuietUninstallString", `"` + setup + `" /uninstall /quiet`},
	} {
		if err := k.SetStringValue(v.k, v.v); err != nil {
			return err
		}
	}
	k.SetDWordValue("NoModify", 1)
	k.SetDWordValue("NoRepair", 1)
	k.SetDWordValue("EstimatedSize", size)
	return nil
}

// UninstallWindows removes LinkFusion: app, service, saved settings, the
// Wintun driver, shortcut, registry entry and files. The install folder
// holds the running program, so it is deleted a moment after this process
// exits.
func UninstallWindows(o Options) error {
	if !IsAdmin() {
		return service.ErrNeedAdmin
	}
	l := WinLayout()
	var errs []error
	stopApp(o)
	if st, _ := service.Query(); st.Installed {
		if err := service.Uninstall(); err != nil {
			errs = append(errs, err)
		} else {
			o.log("stopped and removed the LinkFusion service")
		}
	}
	if err := restoreState(l, o); err != nil {
		errs = append(errs, err)
	}
	removeWintunDriver(o)
	if err := registry.DeleteKey(registry.LOCAL_MACHINE, uninstKey); err == nil {
		o.log("removed the Apps & features entry")
	}
	dir := l.App
	l.App = "" // deleted below, after this process exits
	if err := removeFiles(l, o); err != nil {
		errs = append(errs, err)
	}
	// Delete every file that is not running now; schedule the rest.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		os.RemoveAll(filepath.Join(dir, e.Name()))
	}
	// If the folder outlives the minute, say why in %TEMP%\LinkFusion-uninstall.log.
	script := "for($i=0;$i -lt 120;$i++){Start-Sleep -Milliseconds 500;" +
		"Remove-Item -Recurse -Force -LiteralPath " + psQuote(dir) + " -ErrorAction SilentlyContinue;" +
		"if(-not (Test-Path -LiteralPath " + psQuote(dir) + ")){break}};" +
		"if(Test-Path -LiteralPath " + psQuote(dir) + "){$l=Join-Path $env:TEMP 'LinkFusion-uninstall.log';" +
		"(Get-Date).ToString('s')+' could not remove '+" + psQuote(dir) + "|Out-File -Encoding utf8 $l;" +
		"Get-ChildItem -Recurse -Force -LiteralPath " + psQuote(dir) + "|ForEach-Object{$_.FullName}|Out-File -Append -Encoding utf8 $l;" +
		"$Error|Select-Object -First 5|ForEach-Object{$_.ToString()}|Out-File -Append -Encoding utf8 $l}"
	c := hidden("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	c.SysProcAttr.CreationFlags |= 0x00000008 // DETACHED_PROCESS
	if err := c.Start(); err != nil {
		errs = append(errs, fmt.Errorf("schedule removal of %s: %w", dir, err))
	} else {
		o.log("removing %s", dir)
	}
	return errors.Join(errs...)
}

// Uninstall removes LinkFusion from this computer.
func Uninstall(o Options) error { return UninstallWindows(o) }

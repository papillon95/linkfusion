// Package service installs LinkFusion as a background service that starts
// at boot: a launchd daemon on macOS, a Windows service on Windows.
package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
)

const (
	// Label is the launchd label and the Windows service name.
	Label       = "com.linkfusion.daemon"
	WinName     = "LinkFusion"
	DisplayName = "LinkFusion multi-link aggregation"
	PlistPath   = "/Library/LaunchDaemons/" + Label + ".plist"
	MacLogPath  = "/Library/Logs/LinkFusion.log"
)

// LogPath is where the background service writes its log: the macOS
// launchd log, or service.log next to the Windows machine configuration
// (a Windows service has no console). Empty elsewhere.
func LogPath(goos, programData string) string {
	switch goos {
	case "darwin":
		return MacLogPath
	case "windows":
		if programData == "" {
			programData = `C:\ProgramData`
		}
		return programData + `\LinkFusion\service.log`
	}
	return ""
}

// ErrUnsupported means this platform has no service support.
var ErrUnsupported = errors.New("running as a service is supported on macOS and Windows only")

// ErrNeedAdmin means the command must be run as root / Administrator.
var ErrNeedAdmin = errors.New("this needs administrator rights: on macOS run it with sudo, on Windows from an Administrator terminal")

// Spec describes the service to install.
type Spec struct {
	Exe  string   // absolute path of the linkfusion executable
	Args []string // arguments, e.g. run -service -config ...
}

// Status describes an installed service.
type Status struct {
	Installed bool
	Running   bool
	Detail    string
}

// Runner is the body of the service; it returns when ctx is cancelled.
type Runner func(ctx context.Context) error

// Plist returns the launchd property list for s. It is here rather than in
// a darwin-only file so it can be tested everywhere.
func Plist(s Spec) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + Label + `</string>
	<key>ProgramArguments</key>
	<array>
`)
	for _, a := range append([]string{s.Exe}, s.Args...) {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", html.EscapeString(a))
	}
	b.WriteString(`	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ThrottleInterval</key>
	<integer>5</integer>
	<key>ExitTimeOut</key>
	<integer>20</integer>
	<key>ProcessType</key>
	<string>Interactive</string>
	<key>StandardOutPath</key>
	<string>` + MacLogPath + `</string>
	<key>StandardErrorPath</key>
	<string>` + MacLogPath + `</string>
</dict>
</plist>
`)
	return b.String()
}

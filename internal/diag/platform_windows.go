//go:build windows

package diag

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func psQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// ifaceCounter asks PowerShell for the adapter's received bytes.
func ifaceCounter(name string) (uint64, error) {
	out, err := run("powershell", "-NoProfile", "-NonInteractive", "-Command",
		"(Get-NetAdapterStatistics -Name "+psQuote(name)+").ReceivedBytes")
	if err != nil {
		return 0, errors.New(strings.TrimSpace(out))
	}
	return strconv.ParseUint(strings.TrimSpace(out), 10, 64)
}

func gatewayOf(name string) string {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return ""
	}
	addrs, _ := ifi.Addrs()
	out, err := run("route", "print", "-4")
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil {
			if g := parseRoutePrintGateway(out, ipn.IP.String()); g != "" {
				return g
			}
		}
	}
	return ""
}

func systemCommands() []sysCmd {
	return []sysCmd{
		{"os.txt", []string{"cmd", "/c", "ver"}},
		{"interfaces.txt", []string{"ipconfig", "/all"}},
		{"routes.txt", []string{"route", "print"}},
		{"proxy.txt", []string{"reg", "query", `HKCU\Software\Microsoft\Windows\CurrentVersion\Internet Settings`}},
		{"winhttp-proxy.txt", []string{"netsh", "winhttp", "show", "proxy"}},
		{"adapters.txt", []string{"powershell", "-NoProfile", "-NonInteractive", "-Command", "Get-NetAdapter | Format-Table -AutoSize Name,InterfaceDescription,Status,LinkSpeed,MacAddress | Out-String -Width 200"}},
		{"service.txt", []string{"sc", "query", "LinkFusion"}},
	}
}

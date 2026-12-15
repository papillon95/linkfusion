//go:build !darwin && !windows

package diag

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

func ifaceCounter(name string) (uint64, error) {
	b, err := os.ReadFile("/sys/class/net/" + name + "/statistics/rx_bytes")
	if err != nil {
		return 0, errors.New("interface counters unavailable")
	}
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

func gatewayOf(name string) string {
	out, err := run("ip", "-4", "route", "show", "default", "dev", name)
	if err != nil {
		return ""
	}
	f := strings.Fields(out)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "via" {
			return f[i+1]
		}
	}
	return ""
}

func systemCommands() []sysCmd {
	return []sysCmd{
		{"os.txt", []string{"uname", "-a"}},
		{"interfaces.txt", []string{"ip", "addr"}},
		{"routes.txt", []string{"ip", "route"}},
		{"dns.txt", []string{"cat", "/etc/resolv.conf"}},
	}
}

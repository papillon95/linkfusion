//go:build darwin

package diag

import (
	"context"
	"os/exec"
	"time"
)

func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// ifaceCounter reads the interface's received bytes from the <Link#> row
// of `netstat -ibn -I name`.
func ifaceCounter(name string) (uint64, error) {
	out, err := run("/usr/sbin/netstat", "-ibn", "-I", name)
	if err != nil {
		return 0, err
	}
	return parseNetstatIbytes(out, name)
}

func gatewayOf(name string) string {
	out, err := run("/usr/sbin/netstat", "-rn", "-f", "inet")
	if err != nil {
		return ""
	}
	return parseDefaultGateway(out, name)
}

func systemCommands() []sysCmd {
	return []sysCmd{
		{"os.txt", []string{"/usr/bin/sw_vers"}},
		{"interfaces.txt", []string{"/sbin/ifconfig", "-a"}},
		{"routes.txt", []string{"/usr/sbin/netstat", "-rn"}},
		{"dns.txt", []string{"/usr/sbin/scutil", "--dns"}},
		{"proxy.txt", []string{"/usr/sbin/scutil", "--proxy"}},
		{"services.txt", []string{"/usr/sbin/networksetup", "-listallnetworkservices"}},
		{"interface-counters.txt", []string{"/usr/sbin/netstat", "-ibn"}},
	}
}

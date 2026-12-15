package nic

import (
	"context"
	"os/exec"
	"time"
)

func platformLabels() (map[string]string, map[string]string) { return hardwarePorts(), nil }

func hardwarePorts() map[string]string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/networksetup", "-listallhardwareports").Output()
	if err != nil {
		return map[string]string{}
	}
	return parseHardwarePorts(string(out))
}

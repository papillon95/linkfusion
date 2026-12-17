package nic

import (
	"context"
	"net"
	"os/exec"
	"sort"
	"strings"
	"time"
)

func platformInactive() []Inactive {
	var out []Inactive
	ports := hardwarePorts()
	devs := make([]string, 0, len(ports))
	for d := range ports {
		devs = append(devs, d)
	}
	sort.Strings(devs)
	for _, dev := range devs {
		port := ports[dev]
		lp := strings.ToLower(port)
		// Thunderbolt ports and the bridge over them are always listed and
		// rarely a network.
		if strings.HasPrefix(lp, "thunderbolt") || strings.Contains(lp, "bridge") || skipName(dev) {
			continue
		}
		ifi, err := net.InterfaceByName(dev)
		if err != nil {
			continue
		}
		if _, ok := usable(*ifi); ok && ifi.Flags&net.FlagUp != 0 {
			continue // in use
		}
		lab := Label{Name: port, Kind: kindOf(port + " " + dev)}
		if lab.Kind == "wifi" {
			if ifi.Flags&net.FlagUp != 0 {
				out = append(out, Inactive{Name: dev, Label: lab, Reason: "not-connected"})
			}
			continue
		}
		if ifi.Flags&net.FlagUp != 0 && linkActive(dev) {
			out = append(out, Inactive{Name: dev, Label: lab, Reason: "no-address"})
		}
	}
	return out
}

// linkActive reports whether ifconfig shows the cable (or phone) connected.
func linkActive(dev string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "/sbin/ifconfig", dev).Output()
	return err == nil && strings.Contains(string(b), "status: active")
}

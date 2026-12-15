package nic

import (
	"strings"
	"sync"
	"time"
)

// Kind is what sort of connection an interface is, for the window's icons
// and wording: "wifi", "wired", "phone" (USB tethering) or "other".
type Kind string

// Label is how people know an interface: "Wi-Fi" rather than en0.
type Label struct {
	Name string `json:"label"`
	Kind Kind   `json:"kind"`
}

var labels struct {
	sync.Mutex
	at    time.Time
	byN   map[string]string // interface → friendly name
	hints map[string]string // interface → extra text that tells its kind
}

// LabelOf returns the friendly name and kind of interface name.
func LabelOf(name string) Label {
	labels.Lock()
	if labels.byN == nil || time.Since(labels.at) > 30*time.Second {
		labels.byN, labels.hints = platformLabels()
		labels.at = time.Now()
	}
	friendly, hint := labels.byN[name], labels.hints[name]
	labels.Unlock()
	if friendly == "" {
		friendly = name
	}
	return Label{Name: friendly, Kind: kindOf(friendly + " " + name + " " + hint)}
}

func kindOf(s string) Kind {
	l := strings.ToLower(s)
	switch {
	case strings.Contains(l, "iphone"), strings.Contains(l, "ipad"), strings.Contains(l, "android"),
		strings.Contains(l, "rndis"), strings.Contains(l, "remote ndis"),
		strings.Contains(l, "mobile device"), strings.Contains(l, "ncm"), strings.Contains(l, "手机"), strings.Contains(l, "tether"):
		return "phone"
	case strings.Contains(l, "wi-fi"), strings.Contains(l, "wifi"), strings.Contains(l, "wlan"),
		strings.Contains(l, "wireless"), strings.Contains(l, "无线"), strings.Contains(l, "airport"),
		strings.Contains(l, "802.11"):
		return "wifi"
	case strings.Contains(l, "ethernet"), strings.Contains(l, "lan"), strings.Contains(l, "以太网"),
		strings.Contains(l, "thunderbolt"), strings.Contains(l, "usb"):
		return "wired"
	}
	return "other"
}

// parseHardwarePorts reads `networksetup -listallhardwareports`.
func parseHardwarePorts(out string) map[string]string {
	m := map[string]string{}
	port := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "Hardware Port: "); ok {
			port = v
		} else if v, ok := strings.CutPrefix(line, "Device: "); ok && port != "" {
			m[v] = port
			port = ""
		}
	}
	return m
}

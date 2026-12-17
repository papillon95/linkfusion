package nic

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	ifTypeEthernet = 6
	ifTypeWWANPP   = 243
	ifTypeWWANPP2  = 244
)

func adapters() *windows.IpAdapterAddresses {
	size := uint32(15000)
	for tries := 0; tries < 3; tries++ {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC,
			windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, first, &size)
		if err == nil {
			return first
		}
		if err != windows.ERROR_BUFFER_OVERFLOW {
			return nil
		}
	}
	return nil
}

// virtualAdapter tells software adapters (VMs, VPNs, Wi-Fi Direct) apart
// from network cards by their description.
func virtualAdapter(desc string) bool {
	d := strings.ToLower(desc)
	for _, s := range []string{"virtual", "hyper-v", "vmware", "virtualbox", "miniport", "wi-fi direct", "bluetooth",
		"tap-", "loopback", "wintun", "wireguard", "tailscale", "zerotier", "kernel debug", "npcap"} {
		if strings.Contains(d, s) {
			return true
		}
	}
	return false
}

func platformInactive() []Inactive {
	var out []Inactive
	for a := adapters(); a != nil; a = a.Next {
		name := windows.UTF16PtrToString(a.FriendlyName)
		desc := windows.UTF16PtrToString(a.Description)
		wifi := a.IfType == windows.IF_TYPE_IEEE80211
		if !wifi && a.IfType != ifTypeEthernet && a.IfType != ifTypeWWANPP && a.IfType != ifTypeWWANPP2 {
			continue
		}
		if skipName(name) || virtualAdapter(desc) {
			continue
		}
		hint := desc
		if wifi {
			hint += " wifi"
		}
		lab := Label{Name: name, Kind: kindOf(name + " " + hint)}
		switch a.OperStatus {
		case windows.IfOperStatusUp:
			if !hasUsableAddr(a) {
				out = append(out, Inactive{Name: name, Label: lab, Reason: "no-address"})
			}
		case windows.IfOperStatusDown, windows.IfOperStatusDormant, windows.IfOperStatusLowerLayerDown:
			if wifi { // an unplugged cable is normal; Wi-Fi not joined is worth saying
				out = append(out, Inactive{Name: name, Label: lab, Reason: "not-connected"})
			}
		}
	}
	return out
}

func hasUsableAddr(a *windows.IpAdapterAddresses) bool {
	for u := a.FirstUnicastAddress; u != nil; u = u.Next {
		ip := u.Address.IP()
		if ip != nil && ip.IsGlobalUnicast() {
			return true
		}
	}
	return false
}

// HasWiredAndWiFi reports whether the machine has a connected wired
// adapter and a Wi-Fi adapter that is not connected: the case where
// Windows, by default, drops the Wi-Fi connection (see WCM).
func HasWiredAndWiFi() bool {
	wired, wifi := false, false
	for a := adapters(); a != nil; a = a.Next {
		name := windows.UTF16PtrToString(a.FriendlyName)
		if skipName(name) || virtualAdapter(windows.UTF16PtrToString(a.Description)) {
			continue
		}
		switch a.IfType {
		case windows.IF_TYPE_IEEE80211:
			if a.OperStatus != windows.IfOperStatusUp || !hasUsableAddr(a) {
				wifi = true // present but not connected: maybe dropped by Windows
			}
		case ifTypeEthernet:
			if a.OperStatus == windows.IfOperStatusUp {
				wired = true
			}
		}
	}
	return wired && wifi
}

package nic

import "testing"

func TestHardwarePortsAndKinds(t *testing.T) {
	m := parseHardwarePorts("Hardware Port: USB 10/100/1000 LAN\nDevice: en4\nEthernet Address: x\n\nHardware Port: Wi-Fi\nDevice: en0\n\nHardware Port: iPhone USB\nDevice: en8\n")
	if m["en4"] != "USB 10/100/1000 LAN" || m["en0"] != "Wi-Fi" || m["en8"] != "iPhone USB" {
		t.Fatal(m)
	}
	for s, want := range map[string]Kind{"Wi-Fi en0": "wifi", "USB 10/100/1000 LAN en4": "wired", "iPhone USB en8": "phone",
		"WLAN": "wifi", "以太网 3 Apple Mobile Device Ethernet": "phone", "WLAN Intel(R) Wi-Fi 6 AX201 160MHz": "wifi",
		"以太网 Realtek PCIe GbE Family Controller": "wired", "以太网": "wired", "以太网 2 Remote NDIS": "phone", "utun3": "other"} {
		if got := kindOf(s); got != want {
			t.Errorf("%q: got %s want %s", s, got, want)
		}
	}
}

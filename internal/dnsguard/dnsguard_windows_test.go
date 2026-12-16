package dnsguard

import (
	"testing"
	"unsafe"
)

// The structs must match the Windows SDK layout (64-bit), as published with
// WireGuard for Windows' firewall code.
func TestLayout(t *testing.T) {
	var f fwpmFilter0
	var c fwpmFilterCondition0
	var s fwpmSession0
	var l fwpmSublayer0
	checks := []struct {
		what      string
		got, want uintptr
	}{
		{"FWPM_FILTER0 size", unsafe.Sizeof(f), 200},
		{"filter.displayData", unsafe.Offsetof(f.displayData), 16},
		{"filter.flags", unsafe.Offsetof(f.flags), 32},
		{"filter.providerKey", unsafe.Offsetof(f.providerKey), 40},
		{"filter.providerData", unsafe.Offsetof(f.providerData), 48},
		{"filter.layerKey", unsafe.Offsetof(f.layerKey), 64},
		{"filter.subLayerKey", unsafe.Offsetof(f.subLayerKey), 80},
		{"filter.weight", unsafe.Offsetof(f.weight), 96},
		{"filter.numFilterConditions", unsafe.Offsetof(f.numFilterConditions), 112},
		{"filter.filterCondition", unsafe.Offsetof(f.filterCondition), 120},
		{"filter.action", unsafe.Offsetof(f.action), 128},
		{"filter.providerContextKey", unsafe.Offsetof(f.providerContextKey), 152},
		{"filter.reserved", unsafe.Offsetof(f.reserved), 168},
		{"filter.filterID", unsafe.Offsetof(f.filterID), 176},
		{"filter.effectiveWeight", unsafe.Offsetof(f.effectiveWeight), 184},
		{"FWPM_FILTER_CONDITION0 size", unsafe.Sizeof(c), 40},
		{"condition.matchType", unsafe.Offsetof(c.matchType), 16},
		{"condition.conditionValue", unsafe.Offsetof(c.conditionValue), 24},
		{"FWPM_SESSION0.flags", unsafe.Offsetof(s.flags), 32},
		{"session.processId", unsafe.Offsetof(s.processID), 40},
		{"session.sid", unsafe.Offsetof(s.sid), 48},
		{"session.kernelMode", unsafe.Offsetof(s.kernelMode), 64},
		{"FWPM_SUBLAYER0 size", unsafe.Sizeof(l), 72},
		{"sublayer.flags", unsafe.Offsetof(l.flags), 32},
		{"sublayer.providerData", unsafe.Offsetof(l.providerData), 48},
		{"sublayer.weight", unsafe.Offsetof(l.weight), 64},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.what, c.got, c.want)
		}
	}
}

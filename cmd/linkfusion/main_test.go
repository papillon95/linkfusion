package main

import "testing"

func TestParseWeights(t *testing.T) {
	m, err := parseWeights(" en0=2, en4=0.5 ")
	if err != nil || m["en0"] != 2 || m["en4"] != 0.5 {
		t.Fatalf("got %v %v", m, err)
	}
	for _, bad := range []string{"en0", "en0=x", "en0=0", "en0=-1"} {
		if _, err := parseWeights(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestSize(t *testing.T) {
	for in, want := range map[uint64]string{0: "0B", 1023: "1023B", 1536: "1.5KB", 5 << 20: "5.0MB"} {
		if got := size(in); got != want {
			t.Errorf("size(%d) = %q, want %q", in, got, want)
		}
	}
}

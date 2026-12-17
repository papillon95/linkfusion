package nic

import "testing"

func TestInactiveAdaptersRuns(t *testing.T) {
	l := InactiveAdapters()
	t.Logf("inactive adapters: %+v", l)
	for _, a := range l {
		if a.Reason != "not-connected" && a.Reason != "no-address" {
			t.Fatalf("bad reason %+v", a)
		}
	}
}

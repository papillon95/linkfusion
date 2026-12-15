package service

import "testing"

func TestParsePrintFirstStateWins(t *testing.T) {
	out := `system/com.linkfusion.daemon = {
	active count = 1
	state = running
	program = /Applications/LinkFusion.app/Contents/Helpers/linkfusion
	pid = 20996
	endpoints = {
		"x" = {
			state = active
		}
	}
	spawn type = daemon (3)
}`
	running, detail := parsePrint(out)
	if !running || detail != "state = running, pid = 20996" {
		t.Fatalf("got %v %q", running, detail)
	}
	if running, _ := parsePrint("state = not running\n"); running {
		t.Fatal("not running reported as running")
	}
}

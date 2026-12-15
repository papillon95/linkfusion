package procinfo

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCacheAndLoopbackOnly(t *testing.T) {
	calls := 0
	f := &Finder{cache: map[cacheKey]cacheEntry{}, ttl: time.Minute,
		look: func(c, s *net.TCPAddr) (Process, error) { calls++; return Process{PID: 7, Name: "x"}, nil }}
	cl := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 50000}
	sv := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 10800}
	f.Lookup(cl, sv)
	p, _ := f.Lookup(cl, sv)
	if calls != 1 || p.PID != 7 {
		t.Fatalf("calls %d pid %d", calls, p.PID)
	}
	if _, err := f.Lookup(&net.TCPAddr{IP: net.IPv4(192, 168, 1, 5), Port: 1}, sv); !errors.Is(err, ErrNotFound) {
		t.Fatal("non-loopback clients must not be looked up")
	}
}

// TestFindsChildProcess opens a connection from a child process (curl) to a
// local listener and checks that the real lookup names it.
func TestFindsChildProcess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("no process lookup on this platform")
	}
	curl, err := exec.LookPath("curl")
	if err != nil {
		t.Skip("curl not installed")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cmd := exec.Command(curl, "-s", "--max-time", "5", "http://"+ln.Addr().String()+"/")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Process.Kill()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	p, err := NewFinder().Lookup(c.RemoteAddr(), c.LocalAddr())
	if errors.Is(err, ErrUnsupported) {
		t.Skip("built without process lookup (cgo disabled)")
	}
	if err != nil {
		t.Fatal(err)
	}
	if p.PID != cmd.Process.Pid || !strings.HasPrefix(strings.ToLower(p.Name), "curl") {
		t.Fatalf("got %+v, want curl pid %d", p, cmd.Process.Pid)
	}
}

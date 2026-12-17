package core

import (
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"linkfusion/internal/fakeip"
)

// A fake address handed out before a restart still leads to its name.
func TestTUNFakeIPsSurviveRestart(t *testing.T) {
	rt, link, _ := tunSetup(t, nil)
	rt.c.o.StateDir = t.TempDir()
	old := fakeIPSaveEvery
	fakeIPSaveEvery = 20 * time.Millisecond
	t.Cleanup(func() { fakeIPSaveEvery = old })

	// First run.
	rt.poolPath, rt.pool = rt.c.loadFakeIPs()
	rt.dns = &fakeip.Server{Pool: rt.pool}
	rt.startSaving()
	ip := resolve(t, rt, "cdn.example.test.", false)
	path := filepath.Join(rt.c.o.StateDir, fakeIPFile)
	waitUntil(t, "the periodic save", func() bool { _, err := os.Stat(path); return err == nil })
	ip2 := resolve(t, rt, "late.example.test.", false) // only the final save has it
	rt.stopSaving()

	// Second run: a new runtime, as startTUN builds it.
	rt2 := &tunRuntime{c: rt.c}
	rt2.poolPath, rt2.pool = rt.c.loadFakeIPs()
	rt2.dns = &fakeip.Server{Pool: rt2.pool}
	if err := roundTrip(t, rt2, netip.AddrPortFrom(ip, 443)); err != nil {
		t.Fatal(err)
	}
	if got := link.got(); len(got) != 1 || got[0] != "cdn.example.test:443" {
		t.Fatalf("after a restart the link was asked for %v", got)
	}
	if n, ok := rt2.pool.Name(ip2); !ok || n != "late.example.test" {
		t.Fatalf("name saved at stop: %q %v", n, ok)
	}
	if again := resolve(t, rt2, "cdn.example.test.", true); again != ip {
		t.Fatalf("same name got %v after restart, %v before", again, ip)
	}
	if other := resolve(t, rt2, "new.example.test.", false); other == ip || other == ip2 {
		t.Fatal("a new name got an address still in use")
	}
}

func TestTUNNoStateDirMeansFreshPool(t *testing.T) {
	c := &Core{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	path, pool := c.loadFakeIPs()
	if path != "" || pool == nil {
		t.Fatalf("path %q pool %v", path, pool)
	}
	rt := &tunRuntime{c: c, pool: pool}
	rt.startSaving()
	pool.IPFor("x.test")
	rt.stopSaving() // writes nothing, panics on nothing
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// A UDP flow that falls silent ends, freeing its upstream socket.
func TestTUNUDPIdleFlowEnds(t *testing.T) {
	old := udpIdle
	udpIdle = 150 * time.Millisecond
	t.Cleanup(func() { udpIdle = old })

	echo, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, a, err := echo.ReadFrom(b)
			if err != nil {
				return
			}
			echo.WriteTo(append([]byte("re:"), b[:n]...), a)
		}
	}()
	rt, _, _ := tunSetup(t, nil)
	app, ours := net.Pipe()
	defer app.Close()
	done := make(chan struct{})
	go func() {
		rt.HandleUDP(ours, netip.MustParseAddrPort("198.18.0.1:5000"), echo.LocalAddr().(*net.UDPAddr).AddrPort())
		close(done)
	}()
	app.SetDeadline(time.Now().Add(3 * time.Second))
	for i := 0; i < 3; i++ { // buffers come from the pool and go back
		if _, err := app.Write([]byte("ping")); err != nil {
			t.Fatal(err)
		}
		b := make([]byte, 64)
		n, err := app.Read(b)
		if err != nil || string(b[:n]) != "re:ping" {
			t.Fatalf("reply %q %v", b[:n], err)
		}
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("idle UDP flow never ended")
	}
	if n := rt.c.Router.Conns.Len(); n != 0 {
		t.Fatalf("%d connections still listed", n)
	}
}

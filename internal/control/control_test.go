package control

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/core"
)

func setup(t *testing.T) (*Client, *core.Manager, string) {
	dir, err := os.MkdirTemp("", "lf") // short: socket paths are limited to ~100 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	cfg := config.Default()
	cfg.Socks, cfg.HTTP = "127.0.0.1:0", "127.0.0.1:0"
	cfg.Interfaces = []string{"no-such-nic0"} // hermetic: no real link, traffic goes direct
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfgPath := filepath.Join(dir, "config.json")
	m := core.NewManagerWith(cfg, cfgPath, dir, false, "test", log)
	sock := filepath.Join(dir, "c.sock")
	ln, err := Listen(sock, false)
	if err != nil {
		t.Fatal(err)
	}
	go Serve(ln, m)
	t.Cleanup(func() { ln.Close(); m.Stop() })
	return NewClient(sock), m, cfgPath
}

func echo(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

// connect makes an HTTP CONNECT through the proxy at px and returns the
// first status line.
func connect(t *testing.T, px, target string) (net.Conn, string) {
	c, err := net.Dial("tcp", px)
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "CONNECT "+target+" HTTP/1.1\r\nHost: "+target+"\r\n\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	b := make([]byte, 512)
	n, _ := c.Read(b)
	c.SetReadDeadline(time.Time{})
	line, _, _ := strings.Cut(string(b[:n]), "\r\n")
	return c, line
}

func TestLifecycleAndHotConfig(t *testing.T) {
	cl, _, cfgPath := setup(t)
	ctx := context.Background()

	st, err := cl.Status(ctx)
	if err != nil || st.Running {
		t.Fatalf("before start: %+v %v", st, err)
	}
	if err := cl.Start(ctx); err != nil {
		t.Fatal(err)
	}
	st, _ = cl.Status(ctx)
	if !st.Running || st.HTTP == "" {
		t.Fatalf("after start: %+v", st)
	}
	started := st.Started

	// A connection shows on the connections page while open.
	target := echo(t)
	c, line := connect(t, st.HTTP, target)
	if !strings.Contains(line, "200") {
		t.Fatalf("CONNECT: %q", line)
	}
	conns, _ := cl.Connections(ctx)
	if len(conns) != 1 || conns[0].Target != target || conns[0].Link != "direct" {
		t.Fatalf("connections %+v", conns)
	}
	io.WriteString(c, "ping")
	io.ReadFull(c, make([]byte, 4))
	c.Close()
	time.Sleep(100 * time.Millisecond)
	if conns, _ := cl.Connections(ctx); len(conns) != 0 {
		t.Fatalf("closed connection still listed: %+v", conns)
	}

	// Rules change in place: no restart, the file is saved.
	cfg, _ := cl.Config(ctx)
	_, port, _ := net.SplitHostPort(target)
	cfg.Rules = []config.Rule{{Match: "port:" + port, Action: "reject"}}
	if err := cl.SetConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	st, _ = cl.Status(ctx)
	if !st.Started.Equal(started) {
		t.Fatal("a rule change restarted the core")
	}
	if _, line := connect(t, st.HTTP, target); !strings.Contains(line, "403") {
		t.Fatalf("rule not applied: %q", line)
	}
	if saved, err := config.Load(cfgPath); err != nil || len(saved.Rules) != 1 {
		t.Fatalf("not saved: %+v %v", saved.Rules, err)
	}

	// A bad rule is refused and changes nothing.
	bad := cfg
	bad.Rules = []config.Rule{{Match: "port:x", Action: "direct"}}
	if err := cl.SetConfig(ctx, bad); err == nil || !strings.Contains(err.Error(), "rule 1") {
		t.Fatalf("bad rule: %v", err)
	}

	// Turning a port off restarts the core.
	cfg.Socks = ""
	if err := cl.SetConfig(ctx, cfg); err != nil {
		t.Fatal(err)
	}
	st, _ = cl.Status(ctx)
	if !st.Running || st.Socks != "" || st.Started.Equal(started) {
		t.Fatalf("restart: %+v", st)
	}

	if err := cl.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ = cl.Status(ctx); st.Running {
		t.Fatal("still running")
	}
}

func TestSecondInstanceRefused(t *testing.T) {
	cl, _, _ := setup(t)
	if _, err := Listen(cl.Path, false); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("want refusal, got %v", err)
	}
	if runtime.GOOS == "windows" {
		return // access is set by the socket's ACL, not by mode bits
	}
	fi, err := os.Stat(cl.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket mode %v %v", fi.Mode(), err)
	}
}

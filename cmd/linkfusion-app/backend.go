package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/control"
	"linkfusion/internal/core"
)

// backend is the LinkFusion the window controls: the background service
// when one is running, otherwise a core inside this app ("built-in").
type backend struct {
	Mode string // "service" or "builtin"
	m    *core.Manager
	cl   *control.Client
	ln   net.Listener
	api  http.Handler

	log *slog.Logger
	dl  downloads // accelerated downloads

	mu         sync.Mutex
	lastReport string // the only path /app/reveal will show
}

// newBackend picks what to control. dir, when set, forces a built-in core
// with its config and state there (for testing).
func newBackend(log *slog.Logger, dir string) *backend {
	if dir != "" {
		return builtin(log, dir, filepath.Join(dir, "control.sock"))
	}
	if cl, ok := control.Find(); ok {
		mode := "service"
		if cl.Path == control.SocketPath(false) {
			mode = "cli" // a `linkfusion run` in a terminal
		}
		log.Info("controlling a running LinkFusion", "socket", cl.Path)
		return &backend{Mode: mode, cl: cl, api: cl.Proxy(), log: log}
	}
	return builtin(log, config.Dir(false), control.SocketPath(false))
}

func builtin(log *slog.Logger, dir, sock string) *backend {
	path := filepath.Join(dir, "config.json")
	m, err := core.NewManager(path, dir, false, version, log)
	if err != nil {
		// A broken file must not stop the app: show it, run on defaults.
		log.Error("config", "err", err)
		m = core.NewManagerWith(config.Default(), path, dir, false, version, log)
	}
	b := &backend{Mode: "builtin", m: m, api: control.Handler(m), log: log}
	if ln, err := control.Listen(sock, false); err == nil {
		b.ln = ln // lets `linkfusion` commands and other tools reach this core
		go control.Serve(ln, m)
	} else {
		log.Warn("control socket", "err", err)
	}
	if err := m.Start(); err != nil {
		log.Error("start", "err", err)
	}
	return b
}

func ctx2s() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Second)
}

func (b *backend) Status() (core.Status, error) {
	if b.m != nil {
		return b.m.Status(), nil
	}
	ctx, cancel := ctx2s()
	defer cancel()
	return b.cl.Status(ctx)
}

func (b *backend) SetRunning(on bool) error {
	if b.m != nil {
		if on {
			return b.m.Start()
		}
		return b.m.Stop()
	}
	ctx, cancel := ctx2s()
	defer cancel()
	if on {
		return b.cl.Start(ctx)
	}
	return b.cl.Stop(ctx)
}

func (b *backend) SetSystemProxy(on bool) error {
	if b.m != nil {
		return b.m.SetSystemProxy(on)
	}
	ctx, cancel := ctx2s()
	defer cancel()
	return b.cl.SetSystemProxy(ctx, on)
}

func (b *backend) SetTUN(on bool) error {
	if b.m != nil {
		return b.m.SetTUN(on)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return b.cl.SetTUN(ctx, on)
}

// Close stops a built-in core, which restores the system proxy. A
// service keeps running.
func (b *backend) Close() {
	b.dl.cancelAll()
	if b.m != nil {
		b.m.Stop()
	}
	if b.ln != nil {
		b.ln.Close()
	}
}

// handler serves the page, the API under /api, and /app/info.
func (b *backend) handler(assets http.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", b.api))
	mux.HandleFunc("GET /app/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"mode": b.Mode, "version": version, "os": runtime.GOOS})
	})
	mux.HandleFunc("POST /app/report", func(w http.ResponseWriter, r *http.Request) {
		path, err := b.saveReport(r.Context())
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"path": path})
	})
	mux.HandleFunc("POST /app/speedtest", func(w http.ResponseWriter, r *http.Request) {
		// The page says which language it shows; without that, the system's.
		zh := zhUI()
		switch r.URL.Query().Get("lang") {
		case "zh":
			zh = true
		case "en":
			zh = false
		}
		res, err := b.speedTest(r.Context(), 10*time.Second, zh)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(res)
	})
	upd := newUpdater()
	mux.HandleFunc("GET /app/update", func(w http.ResponseWriter, r *http.Request) {
		info, err := upd.Check(r.Context())
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		json.NewEncoder(w).Encode(info)
	})
	// Opens a link in the browser: only our download host and GitHub.
	mux.HandleFunc("POST /app/open", func(w http.ResponseWriter, r *http.Request) {
		u := r.URL.Query().Get("url")
		if !safeLink(u) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		openURL(u)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/open-steam", func(w http.ResponseWriter, r *http.Request) {
		openURL("steam://open/downloads")
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/reveal", func(w http.ResponseWriter, r *http.Request) {
		b.mu.Lock()
		path := b.lastReport
		b.mu.Unlock()
		if path != "" {
			reveal(path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	b.downloadRoutes(mux)
	mux.Handle("/", assets)
	return mux
}

// saveReport writes a diagnostic report to the Desktop (or the home
// folder) and returns its path.
func (b *backend) saveReport(ctx context.Context) (string, error) {
	var data []byte
	if b.m != nil {
		var buf bytes.Buffer
		if err := b.m.WriteReport(ctx, &buf); err != nil {
			return "", err
		}
		data = buf.Bytes()
	} else {
		var err error
		if data, err = b.cl.Report(ctx); err != nil {
			return "", err
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Desktop")
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		dir = home
	}
	path := filepath.Join(dir, control.ReportName(time.Now()))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	b.mu.Lock()
	b.lastReport = path
	b.mu.Unlock()
	return path, nil
}

// reveal shows path selected in Finder / Explorer.
func reveal(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", "-R", path).Start()
	case "windows":
		return exec.Command("explorer", "/select,"+path).Start()
	}
	return errors.New("not supported")
}

// openURL hands a URL to the system (steam:// opens the Steam client).
func openURL(u string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", u).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", u).Start()
	}
	return errors.New("not supported")
}

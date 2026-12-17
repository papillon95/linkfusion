// Package control is the local API through which the desktop app (or any
// other tool) drives a running LinkFusion: JSON over HTTP on a Unix socket
// that only the machine's administrators, or the user, can open.
//
//	GET  /v1/status          core.Status
//	GET  /v1/connections     []core.ConnInfo
//	GET  /v1/interfaces      []core.InterfaceInfo
//	GET  /v1/config          config.Config
//	PUT  /v1/config          config.Config → applied and saved
//	POST /v1/start           start the proxies
//	POST /v1/stop            stop them and restore the system proxy
//	POST /v1/system-proxy    {"enabled": bool}
//	GET  /v1/diagnose[?bind=0] network health check (5–20 s)
//	GET  /v1/report          diagnostic report, a zip file (10–20 s)
//	GET  /v1/clash           Clash / Mihomo configuration lines
//	POST /v1/tun             {"enabled": bool}  virtual network interface mode
package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/core"
)

// Handler serves the API for m.
func Handler(m *core.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) { reply(w, m.Status(), nil) })
	mux.HandleFunc("GET /v1/connections", func(w http.ResponseWriter, r *http.Request) { reply(w, m.Connections(), nil) })
	mux.HandleFunc("GET /v1/interfaces", func(w http.ResponseWriter, r *http.Request) {
		is, err := m.Interfaces()
		reply(w, is, err)
	})
	mux.HandleFunc("GET /v1/config", func(w http.ResponseWriter, r *http.Request) { reply(w, m.Config(), nil) })
	mux.HandleFunc("PUT /v1/config", func(w http.ResponseWriter, r *http.Request) {
		var cfg config.Config
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&cfg); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		if err := m.SetConfig(cfg); err != nil {
			fail(w, http.StatusUnprocessableEntity, err)
			return
		}
		reply(w, m.Status(), nil)
	})
	mux.HandleFunc("GET /v1/diagnose", func(w http.ResponseWriter, r *http.Request) {
		reply(w, m.Diagnose(r.Context(), r.URL.Query().Get("bind") != "0"), nil)
	})
	mux.HandleFunc("GET /v1/report", func(w http.ResponseWriter, r *http.Request) {
		var buf bytes.Buffer
		if err := m.WriteReport(r.Context(), &buf); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="`+ReportName(time.Now())+`"`)
		w.Write(buf.Bytes())
	})
	mux.HandleFunc("GET /v1/clash", func(w http.ResponseWriter, r *http.Request) {
		text, err := m.ClashConfig()
		if err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		w.Header().Set("Content-Type", "text/yaml; charset=utf-8")
		w.Write([]byte(text))
	})
	mux.HandleFunc("POST /v1/start", func(w http.ResponseWriter, r *http.Request) { reply(w, m.Status(), m.Start()) })
	mux.HandleFunc("POST /v1/stop", func(w http.ResponseWriter, r *http.Request) { reply(w, m.Status(), m.Stop()) })
	mux.HandleFunc("POST /v1/system-proxy", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Enabled bool }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		reply(w, m.Status(), m.SetSystemProxy(body.Enabled))
	})
	mux.HandleFunc("POST /v1/tun", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Enabled bool }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		err := m.SetTUN(body.Enabled)
		reply(w, m.Status(), err)
	})
	mux.HandleFunc("POST /v1/keep-networks", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Enabled bool }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		err := m.SetKeepNetworks(body.Enabled)
		reply(w, m.Status(), err)
	})
	return mux
}

// apiError is the body of every failed call.
type apiError struct {
	Error string `json:"error"`
}

func reply(w http.ResponseWriter, v any, err error) {
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(apiError{err.Error()})
}

// SocketPath is where the API listens: machine-wide for the service,
// in the user's config directory otherwise.
func SocketPath(machine bool) string {
	if machine && runtime.GOOS != "windows" {
		return "/var/run/linkfusion.sock"
	}
	return filepath.Join(config.Dir(machine), "control.sock")
}

// Listen opens the API socket at path, replacing a stale one. For the
// machine-wide socket on macOS only root and the admin group may connect;
// on Windows administrators and signed-in users may.
func Listen(path string, machine bool) (net.Listener, error) {
	if c, err := net.DialTimeout("unix", path, 500*time.Millisecond); err == nil {
		c.Close()
		return nil, errors.New("another LinkFusion is already running (" + path + ")")
	}
	os.Remove(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" {
		mode := os.FileMode(0o600)
		if machine {
			mode = 0o660
			os.Chown(path, 0, adminGID)
		}
		if err := os.Chmod(path, mode); err != nil {
			ln.Close()
			return nil, err
		}
	} else if machine {
		if err := secureMachineSocket(path); err != nil {
			ln.Close()
			return nil, err
		}
	}
	return ln, nil
}

// adminGID is the "admin" group on macOS; on Linux gid 80 is unused by
// default, so only root can connect there.
const adminGID = 80

// Serve runs the API on ln until it is closed.
func Serve(ln net.Listener, m *core.Manager) error {
	srv := &http.Server{Handler: Handler(m), ReadHeaderTimeout: 5 * time.Second}
	err := srv.Serve(ln)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// ReportName is the file name for a diagnostic report made at t.
func ReportName(t time.Time) string {
	return "linkfusion-report-" + t.Format("20060102-150405") + ".zip"
}

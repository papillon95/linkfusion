package core

import (
	"context"
	"errors"
	"io"
	"os"
	"runtime"

	"linkfusion/internal/config"
	"linkfusion/internal/diag"
	"linkfusion/internal/engine"
	"linkfusion/internal/service"
	"linkfusion/internal/sysproxy"
	"linkfusion/internal/tunmode"
)

// DNSOptions turns the config's DNS section into resolver options.
func DNSOptions(cfg config.Config) engine.DNSOptions {
	d := engine.DefaultDNS()
	if cfg.DNS.Mode != "" {
		d.Mode = cfg.DNS.Mode
	}
	if len(cfg.DNS.DoH) > 0 {
		d.DoH = cfg.DNS.DoH
	}
	if len(cfg.DNS.Fallback) > 0 {
		d.Fallback = cfg.DNS.Fallback
	}
	return d
}

// Diagnose runs the network health check with LinkFusion's own findings
// added: settings a crashed run left behind, and another VPN that would
// stop virtual network interface mode. running says whether a LinkFusion
// core is up (then its state files are expected, not leftovers).
func Diagnose(ctx context.Context, cfg config.Config, stateDir string, running, bind bool) diag.Report {
	return diag.Run(ctx, diag.Options{
		Interfaces: cfg.Interfaces,
		DNS:        DNSOptions(cfg),
		Bind:       bind,
		Extra: func(r *diag.Report) {
			if !running {
				if sysproxy.New(stateDir).Pending() {
					r.AddCheck("leftover-sysproxy", "bad", "system proxy settings from a run that did not stop cleanly are still applied: run `linkfusion restore`")
				}
				if tunmode.New(stateDir).Pending() {
					r.AddCheck("leftover-tun", "bad", "DNS settings from a virtual interface run that did not stop cleanly are still applied: run `linkfusion restore`")
				}
				r.AddCheck("not-running", "info", "LinkFusion is not running")
			}
			if !running || !cfg.TUN {
				if err := tunmode.New(stateDir).Check(); err != nil {
					level := "info"
					if cfg.TUN {
						level = "warn"
					}
					if errors.Is(err, tunmode.ErrConflict) {
						r.AddCheck("tun-conflict", level, err.Error())
					}
				}
			}
		},
	})
}

// Diagnose runs the health check for this manager's configuration.
func (m *Manager) Diagnose(ctx context.Context, bind bool) diag.Report {
	m.mu.Lock()
	cfg, running := m.cfg, m.core != nil
	m.mu.Unlock()
	return Diagnose(ctx, cfg, m.StateDir, running, bind)
}

// WriteReport runs the health check and writes a diagnostic report (a zip
// file) to w.
func (m *Manager) WriteReport(ctx context.Context, w io.Writer) error {
	h := m.Diagnose(ctx, true)
	var st any
	if m.Running() {
		st = m.Status()
	}
	logPath := ""
	if m.Service {
		logPath = service.LogPath(runtime.GOOS, os.Getenv("ProgramData"))
	}
	return diag.WriteZip(w, diag.Bundle{Version: m.Version, Health: h, ConfigPath: m.ConfigPath,
		StateDir: m.StateDir, Status: st, LogPath: logPath})
}

// ClashConfig returns Clash / Mihomo lines for the current configuration.
func (m *Manager) ClashConfig() (string, error) { return ClashConfig(m.Config()) }

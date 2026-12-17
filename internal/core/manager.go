package core

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/engine"
	"linkfusion/internal/nic"
	"linkfusion/internal/wcm"
)

// Manager owns the running Core: it starts and stops it, applies new
// configuration (in place when it can, by restarting when it must) and
// reports status. The control API and the desktop app drive it.
type Manager struct {
	ConfigPath string
	StateDir   string
	Service    bool
	Version    string
	Log        *slog.Logger

	conns *Tracker // survives restarts, so open connections stay listed

	mu      sync.Mutex
	cfg     config.Config
	core    *Core
	cancel  context.CancelFunc
	started time.Time
	lastErr string

	// rate sampling for Status
	sampleAt time.Time
	sampleRx uint64
	sampleTx uint64
	rxRate   float64
	txRate   float64
	totalRx  uint64 // bytes moved by cores that have since stopped
	totalTx  uint64

	wcm   wcm.State // Windows network policy, cached
	wcmAt time.Time
}

// NewManager loads the configuration but starts nothing.
func NewManager(configPath, stateDir string, service bool, version string, log *slog.Logger) (*Manager, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	if log == nil {
		log = slog.Default()
	}
	return &Manager{ConfigPath: configPath, StateDir: stateDir, Service: service, Version: version, Log: log, cfg: cfg, conns: NewTracker()}, nil
}

// NewManagerWith uses cfg as given, without reading or writing a file
// until SetConfig is called.
func NewManagerWith(cfg config.Config, configPath, stateDir string, service bool, version string, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{ConfigPath: configPath, StateDir: stateDir, Service: service, Version: version, Log: log, cfg: cfg, conns: NewTracker()}
}

// ErrNotRunning is returned by calls that need a running core.
var ErrNotRunning = errors.New("LinkFusion is stopped")

// Start brings the core up. Starting a running core does nothing.
func (m *Manager) Start() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.startLocked()
}

func (m *Manager) startLocked() error {
	if m.core != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	c, err := Start(ctx, Options{Config: m.cfg, StateDir: m.StateDir, Log: m.Log, Service: m.Service, Conns: m.conns})
	if err != nil {
		cancel()
		m.lastErr = err.Error()
		return err
	}
	m.core, m.cancel, m.started, m.lastErr = c, cancel, time.Now(), ""
	m.sampleAt, m.sampleRx, m.sampleTx = time.Now(), 0, 0
	return nil
}

// Stop shuts the core down and restores the system proxy.
func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stopLocked()
}

func (m *Manager) stopLocked() error {
	if m.core == nil {
		return nil
	}
	for _, st := range m.core.Sched.Stats() {
		m.totalRx += st.RxBytes
		m.totalTx += st.TxBytes
	}
	err := m.core.Close()
	m.cancel()
	m.core, m.cancel = nil, nil
	m.rxRate, m.txRate = 0, 0
	return err
}

// Running reports whether the core is up.
func (m *Manager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.core != nil
}

// Config returns the current configuration.
func (m *Manager) Config() config.Config {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cfg
}

// SetConfig validates cfg, saves it, and applies it to the running core:
// rules, weights, stickiness, adaptivity and the system proxy switch change
// in place; listen addresses, interfaces and DNS restart the core.
func (m *Manager) SetConfig(cfg config.Config) error {
	rs, err := cfg.RuleSet()
	if err != nil {
		return err
	}
	if cfg.Socks == "" && cfg.HTTP == "" && !cfg.TUN {
		return errors.New("turn on the SOCKS5 proxy, the HTTP proxy or virtual network interface mode")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ConfigPath != "" {
		if err := config.Save(m.ConfigPath, cfg); err != nil {
			return fmt.Errorf("save config: %w", err)
		}
	}
	old := m.cfg
	m.cfg = cfg
	if m.core == nil {
		return nil
	}
	if needsRestart(old, cfg) {
		m.Log.Info("configuration changed; restarting")
		if err := m.stopLocked(); err != nil {
			m.Log.Warn("stop", "err", err)
		}
		return m.startLocked()
	}
	c := m.core
	c.o.Config = cfg
	c.Router.SetRules(rs)
	c.Sched.SetWeights(cfg.Weights)
	c.Sched.SetSticky(time.Duration(cfg.Sticky))
	c.Sched.SetAdaptive(cfg.IsAdaptive())
	if err := c.SetSystemProxy(cfg.SystemProxy); err != nil {
		return err
	}
	m.Log.Info("configuration applied", "rules", len(cfg.Rules))
	return nil
}

// needsRestart reports whether going from a to b needs a new core. Lists
// compare by content: a missing list and an empty one are the same.
func needsRestart(a, b config.Config) bool {
	return a.Socks != b.Socks || a.HTTP != b.HTTP || a.TUN != b.TUN ||
		!slices.Equal(a.Interfaces, b.Interfaces) ||
		a.DNS.Mode != b.DNS.Mode || !slices.Equal(a.DNS.DoH, b.DNS.DoH) || !slices.Equal(a.DNS.Fallback, b.DNS.Fallback) ||
		(b.SystemProxy && !slices.Equal(a.ProxyBypass, b.ProxyBypass))
}

// SetSystemProxy turns system proxy takeover on or off and remembers it.
func (m *Manager) SetSystemProxy(on bool) error {
	cfg := m.Config()
	cfg.SystemProxy = on
	return m.SetConfig(cfg)
}

// SetTUN turns virtual network interface mode on or off; the core
// restarts. If it cannot be turned on (no administrator rights, another
// VPN), LinkFusion goes back to proxy mode and keeps running.
func (m *Manager) SetTUN(on bool) error {
	cfg := m.Config()
	if cfg.TUN == on {
		return nil
	}
	cfg.TUN = on
	err := m.SetConfig(cfg)
	if err != nil && on {
		cfg.TUN = false
		if err2 := m.SetConfig(cfg); err2 != nil {
			m.Log.Warn("could not go back to proxy mode", "err", err2)
		}
	}
	return err
}

// Status is a snapshot for the UI.
type Status struct {
	Version     string               `json:"version"`
	Running     bool                 `json:"running"`
	Service     bool                 `json:"service"`
	Started     time.Time            `json:"started,omitzero"`
	Error       string               `json:"error,omitempty"`
	ConfigPath  string               `json:"configPath"`
	Socks       string               `json:"socks"`
	HTTP        string               `json:"http"`
	SystemProxy bool                 `json:"systemProxy"`   // actually applied
	TUN         string               `json:"tun,omitempty"` // virtual interface name while TUN mode is on
	Links       []engine.LinkStats   `json:"links"`
	Checks      map[string]LinkCheck `json:"checks,omitempty"` // by link name
	Inactive    []nic.Inactive       `json:"inactive"`         // adapters present but not usable
	WCM         *wcm.State           `json:"wcm,omitempty"`    // Windows: does it drop a second network?
	Conns       int                  `json:"conns"`
	RxRate      float64              `json:"rxRate"`
	TxRate      float64              `json:"txRate"`
	RxBytes     uint64               `json:"rxBytes"`
	TxBytes     uint64               `json:"txBytes"`
}

// Status reports the current state. Calling it about once a second keeps
// the total rate fresh.
func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := Status{Version: m.Version, Service: m.Service, Error: m.lastErr, ConfigPath: m.ConfigPath,
		RxBytes: m.totalRx, TxBytes: m.totalTx, Links: []engine.LinkStats{}}
	s.Inactive = nic.InactiveAdapters()
	if w := m.wcmState(); w.Applies {
		s.WCM = &w
	}
	if m.core == nil {
		return s
	}
	c := m.core
	s.Running, s.Started = true, m.started
	s.Socks, s.HTTP, s.SystemProxy = c.SocksAddr, c.HTTPAddr, c.SystemProxyOn()
	s.TUN = c.TUNInterface()
	s.Links = c.Sched.Stats()
	s.Checks = c.LinkChecks()
	s.Conns = m.conns.Len()
	var rx, tx uint64
	for _, l := range s.Links {
		rx += l.RxBytes
		tx += l.TxBytes
	}
	now := time.Now()
	if dt := now.Sub(m.sampleAt).Seconds(); dt >= 0.5 {
		m.rxRate = float64(rx-min(rx, m.sampleRx)) / dt
		m.txRate = float64(tx-min(tx, m.sampleTx)) / dt
		m.sampleAt, m.sampleRx, m.sampleTx = now, rx, tx
	}
	s.RxRate, s.TxRate = m.rxRate, m.txRate
	s.RxBytes += rx
	s.TxBytes += tx
	return s
}

// wcmState is wcm.Get, kept for a few seconds (Status runs every second).
// Called with m.mu held.
func (m *Manager) wcmState() wcm.State {
	if time.Since(m.wcmAt) > 5*time.Second {
		m.wcm, m.wcmAt = wcm.Get(m.StateDir), time.Now()
	}
	return m.wcm
}

// SetKeepNetworks lets Windows keep a cable and Wi-Fi connected together
// (true), or puts its own setting back (false).
func (m *Manager) SetKeepNetworks(on bool) error {
	var err error
	if on {
		err = wcm.Allow(m.StateDir)
		if err == nil {
			m.Log.Info("Windows may now keep several networks connected at once")
		}
	} else {
		_, err = wcm.Restore(m.StateDir)
		if err == nil {
			m.Log.Info("Windows network connection setting put back")
		}
	}
	m.mu.Lock()
	m.wcmAt = time.Time{}
	m.mu.Unlock()
	return err
}

// Connections lists the open connections; empty when stopped.
func (m *Manager) Connections() []ConnInfo {
	return m.conns.Snapshot()
}

// InterfaceInfo is one network interface the user can choose.
type InterfaceInfo struct {
	Name string `json:"name"`
	nic.Label
	IPv4 string   `json:"ipv4,omitempty"`
	IPv6 string   `json:"ipv6,omitempty"`
	DNS  []string `json:"dns"`
}

// Interfaces lists every usable interface, chosen or not.
func (m *Manager) Interfaces() ([]InterfaceInfo, error) {
	nics, err := nic.Discover(nil)
	if err != nil {
		return nil, err
	}
	out := []InterfaceInfo{}
	for _, n := range nics {
		i := InterfaceInfo{Name: n.Name, Label: nic.LabelOf(n.Name), DNS: []string{}}
		if n.IPv4 != nil {
			i.IPv4 = n.IPv4.String()
		}
		if n.IPv6 != nil {
			i.IPv6 = n.IPv6.String()
		}
		for _, d := range n.DNSServers() {
			i.DNS = append(i.DNS, d.String())
		}
		out = append(out, i)
	}
	return out, nil
}

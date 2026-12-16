// Package tunmode points the system's traffic and DNS at LinkFusion's
// virtual network interface, and puts everything back afterwards — after a
// normal stop, or on the next start after a crash.
//
// Routes: 0.0.0.0/1 and 128.0.0.0/1 (and ::/1, 8000::/1 when the machine
// has IPv6) go to the TUN interface. They are more specific than the
// default route, which stays untouched, and less specific than the local
// subnets, which keep using their own interfaces. LinkFusion's own
// connections are bound to physical interfaces, so they never loop back
// into the TUN.
package tunmode

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Addresses LinkFusion uses on the TUN interface. They must match
// fakeip.TunAddr and fakeip.DNSAddr.
const (
	TunIP   = "198.18.0.1"
	DNSIP   = "198.18.0.2"
	TunNet  = "198.18.0.0/15"
	TunIPv6 = "fdfe:dcba:9876::1"
)

// ErrConflict means another VPN or TUN already captures the default route.
var ErrConflict = errors.New("another VPN or virtual network interface is already handling all traffic")

// platform does the system-specific work.
type platform interface {
	// Conflict returns a description of another program holding the
	// default route, or "".
	Conflict() (string, error)
	// DefaultInterface names the physical interface the default route uses
	// (on Windows, its IPv4 address).
	DefaultInterface() (string, error)
	// HasIPv6 reports whether the machine has an IPv6 default route.
	HasIPv6() bool
	// Snapshot records the settings Up will change.
	Snapshot() (json.RawMessage, error)
	// Up configures the interface, routes and DNS; snap is what Snapshot
	// returned.
	Up(snap json.RawMessage, ifname string, ipv6 bool) error
	// Restore undoes Up (and what Maintain added).
	Restore(snap json.RawMessage, ifname string) error
	// Maintain adapts to network changes while TUN mode is on, returning
	// the snapshot with anything it changed recorded.
	Maintain(snap json.RawMessage, ipv6 bool) (json.RawMessage, bool, error)
}

type state struct {
	PID       int             `json:"pid"`
	Started   time.Time       `json:"started"`
	Interface string          `json:"interface"`
	IPv6      bool            `json:"ipv6,omitempty"`
	Snapshot  json.RawMessage `json:"snapshot"`
}

// Manager applies and undoes the system changes, keeping a state file.
type Manager struct {
	path string
	p    platform
}

// New returns a manager whose state file lives in dir.
func New(dir string) *Manager {
	return &Manager{path: filepath.Join(dir, "tun-state.json"), p: newPlatform()}
}

// StatePath is where the pre-change settings are kept.
func (m *Manager) StatePath() string { return m.path }

// Pending reports whether a previous run left changes behind.
func (m *Manager) Pending() bool {
	_, err := os.Stat(m.path)
	return err == nil
}

// Check refuses to start next to another VPN or TUN.
func (m *Manager) Check() error {
	what, err := m.p.Conflict()
	if err != nil {
		return err
	}
	if what != "" {
		return fmt.Errorf("%w (%s); turn it off first", ErrConflict, what)
	}
	return nil
}

// DefaultInterface is the physical interface "direct" traffic must be
// bound to while the TUN captures everything else.
func (m *Manager) DefaultInterface() (string, error) { return m.p.DefaultInterface() }

// Recover undoes changes a previous run left behind.
func (m *Manager) Recover() (bool, error) {
	st, err := m.read()
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := m.p.Restore(st.Snapshot, st.Interface); err != nil {
		return false, fmt.Errorf("restore DNS and routes: %w", err)
	}
	return true, os.Remove(m.path)
}

// Up records the current settings, then sends traffic and DNS to ifname.
func (m *Manager) Up(ifname string) error {
	if _, err := m.Recover(); err != nil {
		return err
	}
	snap, err := m.p.Snapshot()
	if err != nil {
		return fmt.Errorf("read DNS settings: %w", err)
	}
	ipv6 := m.p.HasIPv6()
	if err := m.write(state{PID: os.Getpid(), Started: time.Now(), Interface: ifname, IPv6: ipv6, Snapshot: snap}); err != nil {
		return fmt.Errorf("save state: %w", err)
	}
	if err := m.p.Up(snap, ifname, ipv6); err != nil {
		m.p.Restore(snap, ifname)
		os.Remove(m.path)
		return err
	}
	return nil
}

// Maintain keeps the system settings right for TUN mode after network
// changes; call it every few seconds while TUN mode is on.
func (m *Manager) Maintain() error {
	st, err := m.read()
	if err != nil {
		return err
	}
	snap, changed, err := m.p.Maintain(st.Snapshot, st.IPv6)
	if err != nil || !changed {
		return err
	}
	st.Snapshot = snap
	return m.write(st)
}

// Down restores the recorded settings.
func (m *Manager) Down() error {
	_, err := m.Recover()
	return err
}

func (m *Manager) read() (state, error) {
	var st state
	b, err := os.ReadFile(m.path)
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s is damaged: %w", m.path, err)
	}
	return st, nil
}

func (m *Manager) write(st state) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o755); err != nil {
		return err
	}
	tmp := m.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

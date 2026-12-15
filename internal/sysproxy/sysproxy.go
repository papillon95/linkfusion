// Package sysproxy points the operating system's proxy settings at
// LinkFusion and puts the previous settings back afterwards — after a normal
// stop, or on the next start after a crash.
package sysproxy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Settings is what LinkFusion wants the system to use.
type Settings struct {
	HTTP   string   // host:port of the HTTP proxy; "" leaves HTTP alone
	SOCKS  string   // host:port of the SOCKS5 proxy; "" leaves SOCKS alone
	Bypass []string // hosts that skip the proxy
}

// platform saves, applies and restores the system's settings.
type platform interface {
	// Snapshot returns the current settings, serialised.
	Snapshot() (json.RawMessage, error)
	Apply(s Settings) error
	Restore(snap json.RawMessage) error
	// Current reports whether the live settings still point at s, so a
	// change by another program can be noticed.
	Current(s Settings) (bool, error)
}

// state is written before the system is changed, so a crash can be undone.
type state struct {
	PID      int             `json:"pid"`
	Started  time.Time       `json:"started"`
	Settings Settings        `json:"settings"`
	Snapshot json.RawMessage `json:"snapshot"`
}

// Manager changes and restores the system proxy, keeping its state file in
// a directory.
type Manager struct {
	path string
	p    platform
}

// New returns a manager whose state file lives in dir.
func New(dir string) *Manager {
	return &Manager{path: filepath.Join(dir, "sysproxy-state.json"), p: newPlatform()}
}

// StatePath is where the pre-change settings are kept.
func (m *Manager) StatePath() string { return m.path }

// Pending reports whether a previous run left changes behind.
func (m *Manager) Pending() bool {
	_, err := os.Stat(m.path)
	return err == nil
}

// Recover restores the settings a previous run left behind, if any.
func (m *Manager) Recover() (bool, error) {
	st, err := m.read()
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := m.p.Restore(st.Snapshot); err != nil {
		return false, fmt.Errorf("restore system proxy: %w", err)
	}
	return true, os.Remove(m.path)
}

// Enable records the current settings, then applies s. Changes left by an
// earlier run are restored first, so their snapshot is never lost.
func (m *Manager) Enable(s Settings) error {
	if _, err := m.Recover(); err != nil {
		return err
	}
	snap, err := m.p.Snapshot()
	if err != nil {
		return fmt.Errorf("read system proxy: %w", err)
	}
	if err := m.write(state{PID: os.Getpid(), Started: time.Now(), Settings: s, Snapshot: snap}); err != nil {
		return fmt.Errorf("save system proxy state: %w", err)
	}
	if err := m.p.Apply(s); err != nil {
		m.p.Restore(snap) // undo a partial apply
		os.Remove(m.path)
		return fmt.Errorf("set system proxy: %w", err)
	}
	return nil
}

// Disable restores the recorded settings.
func (m *Manager) Disable() error {
	_, err := m.Recover()
	return err
}

// StillOurs reports whether the system proxy still points at LinkFusion.
func (m *Manager) StillOurs() (bool, error) {
	st, err := m.read()
	if err != nil {
		return false, err
	}
	return m.p.Current(st.Settings)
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

// write saves the state atomically and durably.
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
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, m.path)
}

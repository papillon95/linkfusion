// Package config loads LinkFusion's JSON configuration file.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"linkfusion/internal/rules"
)

// Config is the whole configuration. Every field is optional.
type Config struct {
	// Listen addresses; "" disables that proxy.
	Socks string `json:"socks"`
	HTTP  string `json:"http"`
	// Interfaces to use; empty means every usable one.
	Interfaces []string `json:"interfaces,omitempty"`
	// Weights per interface name; a missing name weighs 1.
	Weights map[string]float64 `json:"weights,omitempty"`
	// Adaptive gives faster links more connections (default true).
	Adaptive *bool `json:"adaptive,omitempty"`
	// Sticky keeps a host on one link for this long, e.g. "60s" (default off).
	Sticky Duration `json:"sticky,omitempty"`
	// SystemProxy points the operating system's proxy settings at LinkFusion
	// while it runs, and restores them afterwards.
	SystemProxy bool `json:"systemProxy"`
	// TUN captures every program's traffic with a virtual network interface,
	// including programs that ignore proxy settings (needs administrator
	// rights).
	TUN bool `json:"tun"`
	// ProxyBypass lists hosts the system proxy should not be used for.
	ProxyBypass []string `json:"proxyBypass,omitempty"`
	DNS         DNS      `json:"dns"`
	// Rules are matched in order before the built-in ones.
	Rules []Rule `json:"rules,omitempty"`
	// BuiltinRules adds the default direct rules (default true).
	BuiltinRules *bool  `json:"builtinRules,omitempty"`
	LogLevel     string `json:"logLevel,omitempty"`
}

// DNS selects how each link resolves names.
type DNS struct {
	Mode     string   `json:"mode"` // link | doh | system
	DoH      []string `json:"doh,omitempty"`
	Fallback []string `json:"fallback,omitempty"`
}

// Rule is one routing rule, e.g. {"match": "process:zoom.us", "action": "direct"}.
type Rule struct {
	Match  string `json:"match"`
	Action string `json:"action"`
}

// Duration is a time.Duration written as "60s" in JSON.
type Duration time.Duration

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(time.Duration(d).String()) }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration must be a string like \"60s\": %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Default returns the configuration used when no file exists.
func Default() Config {
	t := true
	return Config{
		Socks:        "127.0.0.1:10800",
		HTTP:         "127.0.0.1:10801",
		Adaptive:     &t,
		BuiltinRules: &t,
		ProxyBypass:  defaultBypass(),
		DNS: DNS{
			Mode:     "link",
			DoH:      []string{"https://223.5.5.5/dns-query", "https://1.1.1.1/dns-query"},
			Fallback: []string{"223.5.5.5", "1.1.1.1"},
		},
		Rules: []Rule{},
	}
}

// Load reads path over the defaults. A missing file is not an error.
func Load(path string) (Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	// Notepad and Windows PowerShell may save UTF-8 with a byte order mark.
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := c.RuleSet(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	switch c.DNS.Mode {
	case "", "link", "doh", "system":
	default:
		return c, fmt.Errorf("%s: dns.mode must be link, doh or system", path)
	}
	return c, nil
}

// Save writes c to path as indented JSON, creating the directory.
func Save(path string, c Config) error {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// RuleSet compiles the rules.
func (c Config) RuleSet() (*rules.Set, error) {
	var rs []rules.Rule
	for i, r := range c.Rules {
		p, err := rules.Parse(r.Match, r.Action)
		if err != nil {
			return nil, fmt.Errorf("rule %d: %w", i+1, err)
		}
		rs = append(rs, p)
	}
	return rules.NewSet(rs, c.BuiltinRules == nil || *c.BuiltinRules), nil
}

// IsAdaptive reports whether adaptive weighting is on (the default).
func (c Config) IsAdaptive() bool { return c.Adaptive == nil || *c.Adaptive }

// Dir is where configuration and state live: per user for an interactive
// run, machine-wide for a service (root on macOS, the Windows service).
func Dir(machine bool) string {
	if runtime.GOOS == "windows" {
		if machine {
			if pd := os.Getenv("ProgramData"); pd != "" {
				return filepath.Join(pd, "LinkFusion")
			}
		}
	} else if machine || os.Geteuid() == 0 {
		if runtime.GOOS == "darwin" {
			return "/Library/Application Support/LinkFusion"
		}
		return "/etc/linkfusion"
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "LinkFusion")
	}
	return "."
}

// defaultBypass lists the addresses the system proxy leaves alone: this
// computer and private networks (a router's admin page, a hotel's login
// page). Wildcards rather than CIDR, which Windows does not understand;
// 172.16.0.0/12 is 172.16.* through 172.31.*.
func defaultBypass() []string {
	b := []string{"localhost", "127.0.0.1", "::1", "*.local", "10.*"}
	for i := 16; i <= 31; i++ {
		b = append(b, fmt.Sprintf("172.%d.*", i))
	}
	return append(b, "192.168.*", "169.254.*")
}

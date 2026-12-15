package sysproxy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// networksetup drives /usr/sbin/networksetup. It is in a file without a
// build tag so its parsing is tested everywhere; newPlatform picks it on
// macOS only.
type networksetup struct {
	run func(args ...string) (string, error)
}

func execNetworksetup(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/networksetup", args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("networksetup %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	// networksetup reports some failures with exit status 0.
	if s := strings.TrimSpace(string(out)); strings.Contains(s, "requires admin") || strings.HasPrefix(s, "** Error") {
		return s, fmt.Errorf("networksetup %s: %s", strings.Join(args, " "), s)
	}
	return string(out), nil
}

// proxyKind maps to networksetup's verbs.
type proxyKind struct{ get, set, state string }

var (
	webProxy    = proxyKind{"-getwebproxy", "-setwebproxy", "-setwebproxystate"}
	secureProxy = proxyKind{"-getsecurewebproxy", "-setsecurewebproxy", "-setsecurewebproxystate"}
	socksProxy  = proxyKind{"-getsocksfirewallproxy", "-setsocksfirewallproxy", "-setsocksfirewallproxystate"}
)

type proxyValue struct {
	Enabled bool   `json:"enabled"`
	Server  string `json:"server"`
	Port    int    `json:"port"`
}

type serviceSnapshot struct {
	Service string     `json:"service"`
	Web     proxyValue `json:"web"`
	Secure  proxyValue `json:"secure"`
	Socks   proxyValue `json:"socks"`
	Bypass  []string   `json:"bypass"`
	AutoURL string     `json:"autoURL,omitempty"`
	AutoOn  bool       `json:"autoOn"`
}

// services lists the enabled network services.
func (n networksetup) services() ([]string, error) {
	out, err := n.run("-listallnetworkservices")
	if err != nil {
		return nil, err
	}
	var svcs []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "An asterisk") || strings.HasPrefix(l, "*") {
			continue
		}
		svcs = append(svcs, l)
	}
	return svcs, nil
}

func parseProxy(out string) proxyValue {
	var v proxyValue
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, val, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		val = strings.TrimSpace(val)
		switch strings.TrimSpace(k) {
		case "Enabled":
			v.Enabled = val == "Yes"
		case "Server":
			v.Server = val
		case "Port":
			v.Port, _ = strconv.Atoi(val)
		}
	}
	return v
}

func parseBypass(out string) []string {
	if strings.Contains(out, "There aren't any bypass domains") {
		return nil
	}
	var ds []string
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" {
			ds = append(ds, l)
		}
	}
	return ds
}

func (n networksetup) Snapshot() (json.RawMessage, error) {
	svcs, err := n.services()
	if err != nil {
		return nil, err
	}
	var snaps []serviceSnapshot
	for _, svc := range svcs {
		s := serviceSnapshot{Service: svc}
		for _, p := range []struct {
			k   proxyKind
			dst *proxyValue
		}{{webProxy, &s.Web}, {secureProxy, &s.Secure}, {socksProxy, &s.Socks}} {
			out, err := n.run(p.k.get, svc)
			if err != nil {
				return nil, err
			}
			*p.dst = parseProxy(out)
		}
		out, err := n.run("-getproxybypassdomains", svc)
		if err != nil {
			return nil, err
		}
		s.Bypass = parseBypass(out)
		if out, err := n.run("-getautoproxyurl", svc); err == nil {
			for _, l := range strings.Split(out, "\n") {
				if k, v, ok := strings.Cut(l, ":"); ok {
					switch strings.TrimSpace(k) {
					case "URL":
						if u := strings.TrimSpace(v); u != "(null)" {
							s.AutoURL = u
						}
					case "Enabled":
						s.AutoOn = strings.TrimSpace(v) == "Yes"
					}
				}
			}
		}
		snaps = append(snaps, s)
	}
	return json.Marshal(snaps)
}

func (n networksetup) Apply(s Settings) error {
	svcs, err := n.services()
	if err != nil {
		return err
	}
	for _, svc := range svcs {
		if s.HTTP != "" {
			h, p, err := net.SplitHostPort(s.HTTP)
			if err != nil {
				return err
			}
			for _, k := range []proxyKind{webProxy, secureProxy} {
				if _, err := n.run(k.set, svc, h, p); err != nil {
					return err
				}
			}
		}
		if s.SOCKS != "" {
			h, p, err := net.SplitHostPort(s.SOCKS)
			if err != nil {
				return err
			}
			if _, err := n.run(socksProxy.set, svc, h, p); err != nil {
				return err
			}
		}
		// A PAC file would take precedence over the manual proxy.
		if _, err := n.run("-setautoproxystate", svc, "off"); err != nil {
			return err
		}
		bypass := s.Bypass
		if len(bypass) == 0 {
			bypass = []string{"Empty"}
		}
		if _, err := n.run(append([]string{"-setproxybypassdomains", svc}, bypass...)...); err != nil {
			return err
		}
	}
	return nil
}

func (n networksetup) Restore(raw json.RawMessage) error {
	var snaps []serviceSnapshot
	if err := json.Unmarshal(raw, &snaps); err != nil {
		return err
	}
	var errs []string
	try := func(args ...string) {
		if _, err := n.run(args...); err != nil {
			errs = append(errs, err.Error())
		}
	}
	for _, s := range snaps {
		for _, p := range []struct {
			k proxyKind
			v proxyValue
		}{{webProxy, s.Web}, {secureProxy, s.Secure}, {socksProxy, s.Socks}} {
			if p.v.Server != "" && p.v.Port > 0 {
				try(p.k.set, s.Service, p.v.Server, strconv.Itoa(p.v.Port))
			}
			try(p.k.state, s.Service, onOff(p.v.Enabled))
		}
		bypass := s.Bypass
		if len(bypass) == 0 {
			bypass = []string{"Empty"}
		}
		try(append([]string{"-setproxybypassdomains", s.Service}, bypass...)...)
		if s.AutoURL != "" {
			try("-setautoproxyurl", s.Service, s.AutoURL)
		}
		try("-setautoproxystate", s.Service, onOff(s.AutoOn))
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func (n networksetup) Current(s Settings) (bool, error) {
	svcs, err := n.services()
	if err != nil {
		return false, err
	}
	for _, svc := range svcs {
		if s.HTTP != "" {
			out, err := n.run(webProxy.get, svc)
			if err != nil {
				return false, err
			}
			v := parseProxy(out)
			if !v.Enabled || net.JoinHostPort(v.Server, strconv.Itoa(v.Port)) != s.HTTP {
				return false, nil
			}
		}
	}
	return true, nil
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

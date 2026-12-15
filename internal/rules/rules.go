// Package rules decides where each connection goes: spread over all links,
// straight out the system's default route, over one named link, or nowhere.
package rules

import (
	"fmt"
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// Kind of action.
const (
	Aggregate = "aggregate"
	Direct    = "direct"
	Interface = "interface"
	Reject    = "reject"
)

// Action is what a matching rule does.
type Action struct {
	Kind string
	Link string // for Interface
}

func (a Action) String() string {
	if a.Kind == Interface {
		return Interface + ":" + a.Link
	}
	return a.Kind
}

// ParseAction reads "aggregate", "direct", "reject" or "interface:<name>".
func ParseAction(s string) (Action, error) {
	s = strings.TrimSpace(s)
	switch strings.ToLower(s) {
	case Aggregate, Direct, Reject:
		return Action{Kind: strings.ToLower(s)}, nil
	}
	if k, v, ok := strings.Cut(s, ":"); ok && strings.EqualFold(k, Interface) && strings.TrimSpace(v) != "" {
		return Action{Kind: Interface, Link: strings.TrimSpace(v)}, nil
	}
	return Action{}, fmt.Errorf("unknown action %q (want aggregate, direct, reject or interface:<name>)", s)
}

// Meta is what is known about a connection when it is routed.
type Meta struct {
	Host    string // domain or IP literal, lower case
	Port    int
	Process string // executable base name without .exe, or "" if unknown
	// ViaTUN is true for connections captured by the virtual interface,
	// false for ones a program sent to the proxy ports itself.
	ViaTUN bool
}

// Rule is one "type:value" condition with its action.
type Rule struct {
	Kind   string
	Value  string
	Action Action
	// TUNOnly limits the rule to connections captured by the virtual
	// interface (the built-in rules for other proxies: a proxy that
	// chooses to send its traffic to LinkFusion's port, like Clash with
	// dialer-proxy, wants it aggregated).
	TUNOnly bool

	cidr       *net.IPNet
	portLo     int
	portHi     int
	normalized string
}

// Match types.
const (
	MatchProcess       = "process"
	MatchDomain        = "domain"
	MatchDomainSuffix  = "domain-suffix"
	MatchDomainKeyword = "domain-keyword"
	MatchIPCIDR        = "ip-cidr"
	MatchPort          = "port"
)

// Parse reads a rule like "domain-suffix:steamcontent.com" with an action.
func Parse(match, action string) (Rule, error) {
	act, err := ParseAction(action)
	if err != nil {
		return Rule{}, err
	}
	kind, value, ok := strings.Cut(strings.TrimSpace(match), ":")
	value = strings.TrimSpace(value)
	if !ok || value == "" {
		return Rule{}, fmt.Errorf("rule %q: want type:value", match)
	}
	r := Rule{Kind: strings.ToLower(kind), Value: value, Action: act}
	switch r.Kind {
	case MatchProcess:
		r.normalized = normProcess(value)
	case MatchDomain, MatchDomainSuffix, MatchDomainKeyword:
		r.normalized = strings.ToLower(strings.Trim(value, "."))
	case MatchIPCIDR:
		if !strings.Contains(value, "/") {
			if ip := net.ParseIP(value); ip != nil && ip.To4() != nil {
				value += "/32"
			} else {
				value += "/128"
			}
		}
		_, n, err := net.ParseCIDR(value)
		if err != nil {
			return Rule{}, fmt.Errorf("rule %q: %v", match, err)
		}
		r.cidr = n
	case MatchPort:
		lo, hi, isRange := strings.Cut(value, "-")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		b := a
		var err2 error
		if isRange {
			b, err2 = strconv.Atoi(strings.TrimSpace(hi))
		}
		if err1 != nil || err2 != nil || a < 1 || b > 65535 || a > b {
			return Rule{}, fmt.Errorf("rule %q: bad port", match)
		}
		r.portLo, r.portHi = a, b
	default:
		return Rule{}, fmt.Errorf("rule %q: unknown type %q", match, kind)
	}
	return r, nil
}

func normProcess(s string) string {
	s = strings.ToLower(filepath.Base(strings.ReplaceAll(s, `\`, "/")))
	return strings.TrimSuffix(s, ".exe")
}

// NormProcess turns an executable path into the name rules match against.
func NormProcess(path string) string { return normProcess(path) }

func (r Rule) matches(m Meta) bool {
	if r.TUNOnly && !m.ViaTUN {
		return false
	}
	switch r.Kind {
	case MatchProcess:
		return m.Process != "" && m.Process == r.normalized
	case MatchDomain:
		return m.Host == r.normalized
	case MatchDomainSuffix:
		return m.Host == r.normalized || strings.HasSuffix(m.Host, "."+r.normalized)
	case MatchDomainKeyword:
		return net.ParseIP(m.Host) == nil && strings.Contains(m.Host, r.normalized)
	case MatchIPCIDR:
		ip := net.ParseIP(m.Host)
		return ip != nil && r.cidr.Contains(ip)
	case MatchPort:
		return m.Port >= r.portLo && m.Port <= r.portHi
	}
	return false
}

func (r Rule) String() string { return r.Kind + ":" + r.Value + " → " + r.Action.String() }

// Set is an ordered list of rules; the first match wins.
type Set struct {
	rules       []Rule
	Default     Action
	needProcess bool
}

// NewSet builds a set from rules in order. With builtin, the built-in rules
// are appended after them.
func NewSet(rs []Rule, builtin bool) *Set {
	s := &Set{rules: append([]Rule(nil), rs...), Default: Action{Kind: Aggregate}}
	if builtin {
		s.rules = append(s.rules, Builtin()...)
	}
	for _, r := range s.rules {
		if r.Kind == MatchProcess {
			s.needProcess = true
		}
	}
	return s
}

// NeedsProcess reports whether any rule matches on the process name, so
// the caller knows whether to look it up.
func (s *Set) NeedsProcess() bool { return s.needProcess }

// Rules returns the rules in matching order.
func (s *Set) Rules() []Rule { return append([]Rule(nil), s.rules...) }

// Match returns the action of the first matching rule, or Default, and the
// rule that matched (nil for the default).
func (s *Set) Match(m Meta) (Action, *Rule) {
	m.Host = strings.ToLower(strings.TrimSuffix(m.Host, "."))
	m.Process = normProcess(m.Process)
	if m.Process == "." {
		m.Process = ""
	}
	for i := range s.rules {
		if s.rules[i].matches(m) {
			return s.rules[i].Action, &s.rules[i]
		}
	}
	return s.Default, nil
}

// Builtin returns the default rules: local networks, conferencing apps and
// other proxies or game accelerators go direct.
func Builtin() []Rule {
	var rs []Rule
	add := func(match string) {
		r, err := Parse(match, Direct)
		if err != nil {
			panic(err)
		}
		rs = append(rs, r)
	}
	for _, c := range []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16",
		"224.0.0.0/4", "::1/128", "fc00::/7", "fe80::/10"} {
		add(MatchIPCIDR + ":" + c)
	}
	add(MatchDomainSuffix + ":local")
	add(MatchDomainSuffix + ":localhost")
	// Video meetings and calls: latency matters more than throughput.
	for _, p := range []string{"zoom.us", "zoom", "Microsoft Teams", "ms-teams", "Teams", "Feishu", "Lark", "DingTalk",
		"wemeet", "WeMeetApp", "TencentMeeting", "Webex", "CiscoCollabHost", "FaceTime"} {
		add(MatchProcess + ":" + p)
	}
	// Other proxies and game accelerators, when the virtual interface
	// captures them: they have their own routing and must not loop. When
	// one sends its traffic to LinkFusion's proxy port on purpose (Clash
	// with dialer-proxy), these rules do not apply and it is aggregated.
	for _, p := range []string{"clash", "clash-verge", "verge-mihomo", "mihomo", "clash-meta", "ClashX", "FlClash", "v2rayN",
		"v2ray", "xray", "sing-box", "hiddify", "nekobox", "nekoray", "ss-local", "Shadowsocks", "Proxifier",
		"uu", "UUBooster", "xunyou", "leigod", "qiyou", "linkfusion"} {
		add(MatchProcess + ":" + p)
		rs[len(rs)-1].TUNOnly = true
	}
	return rs
}

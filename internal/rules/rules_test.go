package rules

import "testing"

func mustParse(t *testing.T, match, action string) Rule {
	t.Helper()
	r, err := Parse(match, action)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestMatchOrderAndKinds(t *testing.T) {
	s := NewSet([]Rule{
		mustParse(t, "process:Steam.exe", "interface:Ethernet"),
		mustParse(t, "domain:exact.example.com", "reject"),
		mustParse(t, "domain-suffix:steamcontent.com", "aggregate"),
		mustParse(t, "domain-keyword:bank", "direct"),
		mustParse(t, "ip-cidr:203.0.113.0/24", "interface:en0"),
		mustParse(t, "ip-cidr:198.51.100.7", "reject"),
		mustParse(t, "port:3478-3481", "direct"),
	}, false)
	cases := []struct {
		m    Meta
		want string
	}{
		{Meta{Host: "x.test", Port: 443, Process: `C:\Program Files\Steam\steam.exe`}, "interface:Ethernet"},
		{Meta{Host: "exact.example.com", Port: 443}, "reject"},
		{Meta{Host: "sub.exact.example.com", Port: 443}, "aggregate"},
		{Meta{Host: "Cache1.SteamContent.com.", Port: 80}, "aggregate"},
		{Meta{Host: "steamcontent.com", Port: 80}, "aggregate"},
		{Meta{Host: "notsteamcontent.com", Port: 80}, "aggregate"},
		{Meta{Host: "mybank.cn", Port: 443}, "direct"},
		{Meta{Host: "203.0.113.9", Port: 443}, "interface:en0"},
		{Meta{Host: "198.51.100.7", Port: 443}, "reject"},
		{Meta{Host: "198.51.100.8", Port: 3479}, "direct"},
		{Meta{Host: "other.test", Port: 443}, "aggregate"},
	}
	for _, c := range cases {
		got, _ := s.Match(c.m)
		if got.String() != c.want {
			t.Errorf("%+v → %s, want %s", c.m, got, c.want)
		}
	}
	if !s.NeedsProcess() {
		t.Error("NeedsProcess should be true")
	}
}

func TestNotSuffixOfPartialLabel(t *testing.T) {
	s := NewSet([]Rule{mustParse(t, "domain-suffix:qq.com", "direct")}, false)
	if a, _ := s.Match(Meta{Host: "notqq.com"}); a.Kind != Aggregate {
		t.Fatal("suffix must match whole labels")
	}
}

func TestKeywordIgnoresIPs(t *testing.T) {
	s := NewSet([]Rule{mustParse(t, "domain-keyword:1", "reject")}, false)
	if a, _ := s.Match(Meta{Host: "1.1.1.1"}); a.Kind != Aggregate {
		t.Fatal("keyword rules match domains only")
	}
}

func TestBuiltin(t *testing.T) {
	s := NewSet(nil, true)
	for _, m := range []Meta{
		{Host: "192.168.1.10", Port: 80},
		{Host: "printer.local", Port: 631},
		{Host: "zoom.example", Port: 443, Process: "/Applications/zoom.us.app/Contents/MacOS/zoom.us"},
		{Host: "x", Port: 1, Process: "verge-mihomo", ViaTUN: true},
	} {
		if a, _ := s.Match(m); a.Kind != Direct {
			t.Errorf("%+v → %s, want direct", m, a)
		}
	}
	if a, _ := s.Match(Meta{Host: "8.8.8.8", Port: 443, Process: "Google Chrome"}); a.Kind != Aggregate {
		t.Errorf("public traffic → %s", a)
	}
}

func TestUserRulesBeatBuiltin(t *testing.T) {
	s := NewSet([]Rule{mustParse(t, "ip-cidr:192.168.5.0/24", "aggregate")}, true)
	if a, _ := s.Match(Meta{Host: "192.168.5.5"}); a.Kind != Aggregate {
		t.Fatal("a user rule must come before the built-in ones")
	}
}

func TestParseErrors(t *testing.T) {
	bad := [][2]string{
		{"domain", "direct"}, {"domain:", "direct"}, {"foo:bar", "direct"},
		{"ip-cidr:300.1.1.1/8", "direct"}, {"port:0", "direct"}, {"port:9-3", "direct"},
		{"domain:x", "nowhere"}, {"domain:x", "interface:"},
	}
	for _, b := range bad {
		if _, err := Parse(b[0], b[1]); err == nil {
			t.Errorf("Parse(%q, %q) accepted", b[0], b[1])
		}
	}
}

func TestProxyAppsDirectOnlyViaTUN(t *testing.T) {
	s := NewSet(nil, true)
	viaPort, _ := s.Match(Meta{Host: "node.example.com", Port: 443, Process: "mihomo"})
	if viaPort.Kind != Aggregate {
		t.Fatalf("Clash dialing through our SOCKS port must be aggregated, got %v", viaPort)
	}
	viaTUN, r := s.Match(Meta{Host: "node.example.com", Port: 443, Process: "mihomo", ViaTUN: true})
	if viaTUN.Kind != Direct || r == nil || !r.TUNOnly {
		t.Fatalf("captured by the TUN it goes direct, got %v", viaTUN)
	}
	// Conferencing apps go direct either way.
	if a, _ := s.Match(Meta{Host: "zoom.us", Port: 443, Process: "zoom.us"}); a.Kind != Direct {
		t.Fatal("zoom")
	}
}

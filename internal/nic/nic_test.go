package nic

import "testing"

func TestIsV6(t *testing.T) {
	cases := []struct {
		network, address string
		want             bool
	}{
		{"tcp4", "[::1]:80", false},
		{"tcp6", "1.2.3.4:80", true},
		{"tcp", "1.2.3.4:443", false},
		{"tcp", "[2001:db8::1]:443", true},
		{"tcp", "example.com:443", false},
		{"tcp", "garbage", false},
	}
	for _, c := range cases {
		if got := isV6(c.network, c.address); got != c.want {
			t.Errorf("isV6(%q, %q) = %v, want %v", c.network, c.address, got, c.want)
		}
	}
}

func TestDiscoverUnknownNameIsError(t *testing.T) {
	if _, err := Discover([]string{"no-such-interface-0"}); err == nil {
		t.Fatal("want an error for a missing interface")
	}
}

func TestParseScutilDNS(t *testing.T) {
	out := `DNS configuration

resolver #1
  nameserver[0] : 172.16.72.97
  if_index : 10 (en4)
  flags    : Request A records
  reach    : 0x00000002 (Reachable)

resolver #2
  domain   : local
  options  : mdns

DNS configuration (for scoped queries)

resolver #1
  nameserver[0] : 172.16.72.97
  nameserver[1] : 8.8.8.8
  if_index : 10 (en4)
  flags    : Scoped, Request A records

resolver #2
  nameserver[0] : 192.168.124.1
  nameserver[1] : fe80::1%12
  if_index : 12 (en0)
  flags    : Scoped, Request A records
`
	m := parseScutilDNS(out)
	if got := m["en4"]; len(got) != 2 || got[0].String() != "172.16.72.97" || got[1].String() != "8.8.8.8" {
		t.Fatalf("en4 %v", got)
	}
	if got := m["en0"]; len(got) != 1 || got[0].String() != "192.168.124.1" {
		t.Fatalf("en0 %v (a scoped fe80::1%%12 is not parseable and must be skipped)", got)
	}
}

func TestParseResolvConf(t *testing.T) {
	got := usableDNS(parseResolvConf("# c\nnameserver 127.0.0.53\nnameserver 9.9.9.9\nsearch x\n"))
	if len(got) != 1 || got[0].String() != "9.9.9.9" {
		t.Fatalf("%v", got)
	}
}

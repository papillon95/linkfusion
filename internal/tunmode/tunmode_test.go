package tunmode

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// fakeMac keeps DNS per service and a route set.
type fakeMac struct {
	dns     map[string][]string
	routes  map[string]string // destination → interface
	ifUp    map[string]bool
	ipv6    bool
	failOn  string
	calls   []string
	netstat string
	svcs    string // -listallnetworkservices output, when set
}

func newFakeMac() *fakeMac {
	return &fakeMac{
		dns:    map[string][]string{"Wi-Fi": nil, "USB 10/100/1000 LAN": {"10.0.0.53", "10.0.0.54"}},
		routes: map[string]string{"default": "en4"},
		ifUp:   map[string]bool{},
		netstat: `Routing tables

Internet:
Destination        Gateway            Flags               Netif Expire
default            172.16.71.254      UGScg                 en4
default            192.168.124.1      UGScIg                en0
127                127.0.0.1          UCS                   lo0
`,
	}
}

func (f *fakeMac) run(name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, line)
	if f.failOn != "" && strings.Contains(line, f.failOn) {
		return "", errors.New("simulated failure")
	}
	switch name {
	case netstat:
		return f.netstat, nil
	case networksetup:
		switch args[0] {
		case "-listallnetworkservices":
			if f.svcs != "" {
				return f.svcs, nil
			}
			return "An asterisk (*) denotes that a network service is disabled.\nUSB 10/100/1000 LAN\n*Thunderbolt Bridge\nWi-Fi\n", nil
		case "-getdnsservers":
			s := f.dns[args[1]]
			if len(s) == 0 {
				return "There aren't any DNS Servers set on " + args[1] + ".\n", nil
			}
			return strings.Join(s, "\n") + "\n", nil
		case "-setdnsservers":
			if args[2] == "Empty" {
				f.dns[args[1]] = nil
			} else {
				f.dns[args[1]] = append([]string(nil), args[2:]...)
			}
			return "", nil
		}
	case routeCmd:
		if i := slices.Index(args, "-ifscope"); i > 0 {
			key := "scoped:" + args[i+1]
			if args[1] == "add" {
				f.routes[key] = args[len(args)-1]
			} else {
				delete(f.routes, key)
			}
			return "", nil
		}
		if args[1] == "get" {
			if slices.Contains(args, "-inet6") {
				if !f.ipv6 {
					return "", errors.New("not in table")
				}
				return "interface: en4\n", nil
			}
			return "   route to: default\n    gateway: 172.16.71.254\n  interface: " + f.routes["default"] + "\n", nil
		}
		dst := args[len(args)-3]
		ifn := args[len(args)-1]
		if args[1] == "add" {
			f.routes[dst] = ifn
		} else if f.routes[dst] == ifn {
			delete(f.routes, dst)
		}
		return "", nil
	case ifconfig:
		f.ifUp[args[0]] = true
		return "", nil
	}
	return "", nil
}

func (f *fakeMac) snapshot() string { return fmt.Sprint(f.dns, f.routes) }

func mgr(t *testing.T, f *fakeMac) *Manager {
	return &Manager{path: filepath.Join(t.TempDir(), "tun-state.json"), p: darwin{run: f.run}}
}

func TestUpDownRestoresExactly(t *testing.T) {
	f := newFakeMac()
	before := f.snapshot()
	m := mgr(t, f)
	if err := m.Check(); err != nil {
		t.Fatal(err)
	}
	if d, err := m.DefaultInterface(); err != nil || d != "en4" {
		t.Fatalf("default %q %v", d, err)
	}
	if err := m.Up("utun7"); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"0.0.0.0/1", "128.0.0.0/1", TunNet} {
		if f.routes[r] != "utun7" {
			t.Fatalf("route %s → %q", r, f.routes[r])
		}
	}
	if f.routes["default"] != "en4" {
		t.Fatal("the default route must not be touched")
	}
	if f.routes["scoped:en4"] != "172.16.71.254" {
		t.Fatalf("no scoped default for the primary interface: %v", f.routes)
	}
	if _, ok := f.routes["::/1"]; ok {
		t.Fatal("no IPv6 routes without IPv6")
	}
	for svc, s := range f.dns {
		if !reflect.DeepEqual(s, []string{DNSIP}) {
			t.Fatalf("%s DNS %v", svc, s)
		}
	}
	if !m.Pending() {
		t.Fatal("state file missing while up")
	}
	if err := m.Down(); err != nil {
		t.Fatal(err)
	}
	if after := f.snapshot(); after != before {
		t.Fatalf("not restored:\nbefore %s\nafter  %s", before, after)
	}
	for _, c := range f.calls {
		if strings.Contains(c, "Thunderbolt") {
			t.Fatal("touched a disabled service")
		}
	}
}

func TestScopedDefaultOnlyWhenMissing(t *testing.T) {
	table := "default            172.16.71.254      UGScg                 en4\ndefault            192.168.124.1      UGScIg                en0\n"
	if hasScopedDefault(table, "en4") || !hasScopedDefault(table, "en0") {
		t.Fatal("flag I detection")
	}
	// Primary already scoped: nothing added, nothing removed afterwards.
	f := newFakeMac()
	f.netstat += "default            172.16.71.254      UGScIg                en4\n"
	m := mgr(t, f)
	if err := m.Up("utun7"); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.routes["scoped:en4"]; ok {
		t.Fatal("added a scoped default that already existed")
	}
	m.Down()
	for _, c := range f.calls {
		if strings.Contains(c, "-ifscope") {
			t.Fatalf("touched the existing scoped route: %s", c)
		}
	}
}

func TestIPv6Routes(t *testing.T) {
	f := newFakeMac()
	f.ipv6 = true
	m := mgr(t, f)
	if err := m.Up("utun7"); err != nil {
		t.Fatal(err)
	}
	if f.routes["::/1"] != "utun7" || f.routes["8000::/1"] != "utun7" {
		t.Fatalf("v6 routes %v", f.routes)
	}
	m.Down()
	if _, ok := f.routes["::/1"]; ok {
		t.Fatal("v6 route left behind")
	}
}

func TestCrashRecoveryAndRollback(t *testing.T) {
	f := newFakeMac()
	before := f.snapshot()
	dir := t.TempDir()
	m := &Manager{path: filepath.Join(dir, "s.json"), p: darwin{run: f.run}}
	m.Up("utun7")
	// crash; a new process starts
	m2 := &Manager{path: filepath.Join(dir, "s.json"), p: darwin{run: f.run}}
	if ok, err := m2.Recover(); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if f.snapshot() != before {
		t.Fatal("crash recovery did not restore")
	}
	// A failure half way rolls back.
	f.failOn = "-setdnsservers Wi-Fi 198.18.0.2"
	if err := m2.Up("utun7"); err == nil {
		t.Fatal("want error")
	}
	f.failOn = ""
	if f.snapshot() != before || m2.Pending() {
		t.Fatalf("partial Up not rolled back: %s", f.snapshot())
	}
}

func TestConflicts(t *testing.T) {
	f := newFakeMac()
	f.netstat += "0/1                utun3              USc                 utun3\n128.0/1            utun3              USc                 utun3\n"
	err := mgr(t, f).Check()
	if !errors.Is(err, ErrConflict) || !strings.Contains(err.Error(), "utun3") {
		t.Fatalf("want conflict, got %v", err)
	}
	g := newFakeMac()
	g.netstat += "default            link#20            UCSIg               ipsec0\n"
	if err := mgr(t, g).Check(); !errors.Is(err, ErrConflict) {
		t.Fatalf("ipsec default: %v", err)
	}
	h := newFakeMac()
	h.routes["default"] = "utun3"
	if _, err := mgr(t, h).DefaultInterface(); err == nil {
		t.Fatal("a VPN default interface must be refused")
	}
}

func TestWindowsRoutePrint(t *testing.T) {
	out := `===========================================================================
IPv4 Route Table
===========================================================================
Active Routes:
Network Destination        Netmask          Gateway       Interface  Metric
          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.20     35
          0.0.0.0          0.0.0.0      10.10.0.1      10.10.0.55       25
          0.0.0.0        128.0.0.0       10.8.0.1       10.8.0.6        5
        127.0.0.0        255.0.0.0         On-link         127.0.0.1    331
`
	c, d := parseRoutePrint(out, TunIP)
	if d != "10.10.0.55" {
		t.Fatalf("default interface %q", d)
	}
	if !strings.Contains(c, "10.8.0.6") {
		t.Fatalf("conflict %q", c)
	}
	ours := strings.Replace(out, "10.8.0.6 ", TunIP+" ", 1)
	if c, _ := parseRoutePrint(ours, TunIP); c != "" {
		t.Fatalf("our own route reported as conflict: %q", c)
	}
}

func TestWindowsCommands(t *testing.T) {
	var calls []string
	w := winNetsh{run: func(n string, a ...string) (string, error) {
		calls = append(calls, n+" "+strings.Join(a, " "))
		return "", nil
	}}
	if err := w.Up(nil, "LinkFusion", false); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(calls, "\n")
	if d, a := strings.Index(all, "dadtransmits=0"), strings.Index(all, "address="+TunIP); d < 0 || d > a {
		t.Errorf("duplicate address detection must be off before the address is set:\n%s", all)
	}
	for _, want := range []string{"prefix=0.0.0.0/1", "prefix=128.0.0.0/1", "address=" + DNSIP, "store=active", `name="LinkFusion"`} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
}

func TestWindowsIPv6(t *testing.T) {
	out := `===========================================================================
Active Routes:
 If Metric Network Destination      Gateway
 14    266 ::/0                     fe80::1
  1    331 ::1/128                  On-link
 14    266 2408:8207::/64           On-link
===========================================================================
Persistent Routes:
  None
`
	if !hasIPv6Default(out) {
		t.Fatal("default route not found")
	}
	none := strings.Replace(out, " 14    266 ::/0                     fe80::1\n", "", 1)
	if hasIPv6Default(none) {
		t.Fatal("found a default route that is not there")
	}
	persistentOnly := none + " 14    266 ::/0                     fe80::1\n"
	if hasIPv6Default(persistentOnly) {
		t.Fatal("a persistent route is not an active one")
	}
	var calls []string
	w := winNetsh{run: func(n string, a ...string) (string, error) {
		calls = append(calls, n+" "+strings.Join(a, " "))
		return "", nil
	}}
	w.Up(nil, "LinkFusion", true)
	all := strings.Join(calls, "\n")
	for _, want := range []string{"ipv6 add address interface=\"LinkFusion\" address=" + TunIPv6 + "/64", "prefix=::/1", "prefix=8000::/1", "ipv6 set interface interface=\"LinkFusion\" metric=1 dadtransmits=0"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	calls = nil
	w.Up(nil, "LinkFusion", false)
	if strings.Contains(strings.Join(calls, "\n"), "ipv6") {
		t.Error("IPv6 set up without IPv6")
	}
}

// The cable is unplugged and Wi-Fi becomes the primary interface, then an
// iPhone is plugged in: LinkFusion's pinned sockets on Wi-Fi need a scoped
// default route, the iPhone's service needs LinkFusion's DNS, and stopping
// puts everything back exactly.
func TestMaintainAfterNetworkChange(t *testing.T) {
	f := newFakeMac()
	before := f.snapshot()
	m := mgr(t, f)
	if err := m.Up("utun7"); err != nil {
		t.Fatal(err)
	}
	if err := m.Maintain(); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.routes["scoped:en0"]; ok {
		t.Fatal("nothing changed, yet a route was added")
	}
	f.netstat = `Internet:
Destination        Gateway            Flags               Netif Expire
default            192.168.124.1      UGScg                 en0
127                127.0.0.1          UCS                   lo0
`
	f.svcs = "An asterisk (*) denotes that a network service is disabled.\nUSB 10/100/1000 LAN\nWi-Fi\niPhone USB\n"
	f.dns["iPhone USB"] = []string{"172.20.10.1"}
	if err := m.Maintain(); err != nil {
		t.Fatal(err)
	}
	if f.routes["scoped:en0"] != "192.168.124.1" {
		t.Fatalf("Wi-Fi became primary but got no scoped default: %v", f.routes)
	}
	if got := f.dns["iPhone USB"]; len(got) != 1 || got[0] != DNSIP {
		t.Fatalf("new service DNS %v, want %s", got, DNSIP)
	}
	f.svcs = ""
	f.svcs = "An asterisk (*) denotes that a network service is disabled.\nUSB 10/100/1000 LAN\nWi-Fi\niPhone USB\n"
	if err := m.Down(); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.routes["scoped:en0"]; ok {
		t.Fatal("the scoped route added later was not removed")
	}
	if got := f.dns["iPhone USB"]; len(got) != 1 || got[0] != "172.20.10.1" {
		t.Fatalf("iPhone DNS not restored: %v", got)
	}
	delete(f.dns, "iPhone USB")
	if after := f.snapshot(); after != before {
		t.Fatalf("not restored exactly:\n before %s\n after  %s", before, after)
	}
}

// A service deleted while LinkFusion was not running must not make the
// restore fail forever (and with it every later start of TUN mode).
func TestRestoreSkipsRemovedService(t *testing.T) {
	f := newFakeMac()
	m := mgr(t, f)
	if err := m.Up("utun7"); err != nil {
		t.Fatal(err)
	}
	f.svcs = "An asterisk (*) denotes that a network service is disabled.\nWi-Fi\n"
	f.failOn = "-setdnsservers USB 10/100/1000 LAN"
	if err := m.Down(); err != nil {
		t.Fatalf("restore failed over a service that no longer exists: %v", err)
	}
	if m.Pending() {
		t.Fatal("state file left behind")
	}
}

package sysproxy

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// fakeNS simulates networksetup's state for two services.
type fakeNS struct {
	proxies  map[string]map[string]*proxyValue // service → kind → value
	bypass   map[string][]string
	autoURL  map[string]string
	autoOn   map[string]bool
	failVerb string
	calls    []string
}

func newFakeNS() *fakeNS {
	f := &fakeNS{proxies: map[string]map[string]*proxyValue{}, bypass: map[string][]string{},
		autoURL: map[string]string{}, autoOn: map[string]bool{}}
	for _, s := range []string{"Wi-Fi", "USB 10/100/1000 LAN"} {
		f.proxies[s] = map[string]*proxyValue{
			"web":   {Enabled: false, Server: "127.0.0.1", Port: 29758},
			"sweb":  {Enabled: false, Server: "127.0.0.1", Port: 29758},
			"socks": {Enabled: false, Server: "127.0.0.1", Port: 29757},
		}
		f.bypass[s] = []string{"*.local", "169.254/16"}
	}
	f.autoURL["Wi-Fi"] = "http://pac.example/proxy.pac"
	return f
}

func (f *fakeNS) run(args ...string) (string, error) {
	f.calls = append(f.calls, strings.Join(args, " "))
	verb := args[0]
	if verb == f.failVerb {
		return "", errors.New("simulated failure")
	}
	kind := map[string]string{"web": "web", "secureweb": "sweb", "socksfirewall": "socks"}
	switch verb {
	case "-listallnetworkservices":
		return "An asterisk (*) denotes that a network service is disabled.\nUSB 10/100/1000 LAN\n*Thunderbolt Bridge\nWi-Fi\n", nil
	case "-getproxybypassdomains":
		if len(f.bypass[args[1]]) == 0 {
			return "There aren't any bypass domains set on " + args[1] + ".\n", nil
		}
		return strings.Join(f.bypass[args[1]], "\n") + "\n", nil
	case "-setproxybypassdomains":
		if len(args) == 3 && args[2] == "Empty" {
			f.bypass[args[1]] = nil
		} else {
			f.bypass[args[1]] = append([]string(nil), args[2:]...)
		}
		return "", nil
	case "-getautoproxyurl":
		u := f.autoURL[args[1]]
		if u == "" {
			u = "(null)"
		}
		return fmt.Sprintf("URL: %s\nEnabled: %s\n", u, map[bool]string{true: "Yes", false: "No"}[f.autoOn[args[1]]]), nil
	case "-setautoproxyurl":
		f.autoURL[args[1]], f.autoOn[args[1]] = args[2], true
		return "", nil
	case "-setautoproxystate":
		f.autoOn[args[1]] = args[2] == "on"
		return "", nil
	}
	for name, k := range kind {
		v := f.proxies[args[1]]
		switch verb {
		case "-get" + name + "proxy":
			p := v[k]
			return fmt.Sprintf("Enabled: %s\nServer: %s\nPort: %d\nAuthenticated Proxy Enabled: 0\n",
				map[bool]string{true: "Yes", false: "No"}[p.Enabled], p.Server, p.Port), nil
		case "-set" + name + "proxy":
			port, _ := strconv.Atoi(args[3])
			*v[k] = proxyValue{Enabled: true, Server: args[2], Port: port}
			return "", nil
		case "-set" + name + "proxystate":
			v[k].Enabled = args[2] == "on"
			return "", nil
		}
	}
	return "", fmt.Errorf("fake: unknown verb %s", verb)
}

func (f *fakeNS) dump() string {
	on := map[string]bool{} // a missing entry and false both mean "off"
	for k, v := range f.autoOn {
		if v {
			on[k] = true
		}
	}
	return fmt.Sprintf("%v %v %v %v", flatten(f.proxies), f.bypass, f.autoURL, on)
}

func flatten(m map[string]map[string]*proxyValue) map[string]proxyValue {
	out := map[string]proxyValue{}
	for s, ks := range m {
		for k, v := range ks {
			out[s+"/"+k] = *v
		}
	}
	return out
}

var want = Settings{HTTP: "127.0.0.1:10801", SOCKS: "127.0.0.1:10800", Bypass: []string{"localhost", "*.local"}}

func TestApplyAndRestoreExactly(t *testing.T) {
	f := newFakeNS()
	before := f.dump()
	m := &Manager{path: filepath.Join(t.TempDir(), "state.json"), p: networksetup{run: f.run}}
	if err := m.Enable(want); err != nil {
		t.Fatal(err)
	}
	wifi := f.proxies["Wi-Fi"]
	if !wifi["web"].Enabled || wifi["web"].Port != 10801 || !wifi["socks"].Enabled || wifi["socks"].Port != 10800 {
		t.Fatalf("not applied: %v", flatten(f.proxies))
	}
	if f.autoOn["Wi-Fi"] {
		t.Fatal("PAC must be switched off while LinkFusion runs")
	}
	if !reflect.DeepEqual(f.bypass["Wi-Fi"], want.Bypass) {
		t.Fatalf("bypass %v", f.bypass["Wi-Fi"])
	}
	if ok, _ := m.StillOurs(); !ok {
		t.Fatal("StillOurs should be true right after Enable")
	}
	if err := m.Disable(); err != nil {
		t.Fatal(err)
	}
	if after := f.dump(); after != before {
		t.Fatalf("not restored exactly:\nbefore %s\nafter  %s", before, after)
	}
	if m.Pending() {
		t.Fatal("state file left behind")
	}
	for _, c := range f.calls {
		if strings.Contains(c, "Thunderbolt") {
			t.Fatal("touched a disabled service")
		}
	}
}

func TestCrashRecovery(t *testing.T) {
	f := newFakeNS()
	before := f.dump()
	dir := t.TempDir()
	m := &Manager{path: filepath.Join(dir, "state.json"), p: networksetup{run: f.run}}
	if err := m.Enable(want); err != nil {
		t.Fatal(err)
	}
	// The process dies here. A new process starts with the same state dir.
	m2 := &Manager{path: filepath.Join(dir, "state.json"), p: networksetup{run: f.run}}
	if !m2.Pending() {
		t.Fatal("the crash should have left state behind")
	}
	restored, err := m2.Recover()
	if err != nil || !restored {
		t.Fatal(restored, err)
	}
	if after := f.dump(); after != before {
		t.Fatalf("crash recovery did not restore:\nbefore %s\nafter  %s", before, after)
	}
}

func TestEnableTwiceKeepsOriginal(t *testing.T) {
	f := newFakeNS()
	before := f.dump()
	m := &Manager{path: filepath.Join(t.TempDir(), "state.json"), p: networksetup{run: f.run}}
	m.Enable(want)
	m.Enable(want) // must not snapshot our own settings as "original"
	m.Disable()
	if after := f.dump(); after != before {
		t.Fatalf("second Enable lost the original settings")
	}
}

func TestFailedApplyRollsBack(t *testing.T) {
	f := newFakeNS()
	before := f.dump()
	f.failVerb = "-setsocksfirewallproxy"
	m := &Manager{path: filepath.Join(t.TempDir(), "state.json"), p: networksetup{run: f.run}}
	if err := m.Enable(want); err == nil {
		t.Fatal("want an error")
	}
	f.failVerb = ""
	if after := f.dump(); after != before {
		t.Fatalf("partial apply not rolled back:\nbefore %s\nafter  %s", before, after)
	}
	if m.Pending() {
		t.Fatal("state file left after a rolled-back apply")
	}
}

func TestNoBypassDomains(t *testing.T) {
	if got := parseBypass("There aren't any bypass domains set on Wi-Fi.\n"); got != nil {
		t.Fatalf("%v", got)
	}
}

package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMissingFileGivesDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || c.Socks != "127.0.0.1:10800" || !c.IsAdaptive() {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestRoundTripAndOverrides(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	c := Default()
	c.Sticky = Duration(90 * time.Second)
	c.Rules = []Rule{{Match: "process:zoom.us", Action: "direct"}}
	if err := Save(p, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), `"sticky": "1m30s"`) {
		t.Fatalf("sticky not written as a string:\n%s", b)
	}
	got, err := Load(p)
	if err != nil || time.Duration(got.Sticky) != 90*time.Second || len(got.Rules) != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestPartialFileKeepsDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(p, []byte(`{"http": "", "adaptive": false}`), 0o644)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.HTTP != "" || c.Socks != "127.0.0.1:10800" || c.IsAdaptive() || c.DNS.Mode != "link" {
		t.Fatalf("%+v", c)
	}
}

func TestRejectsMistakes(t *testing.T) {
	for _, body := range []string{
		`{"sokcs": "x"}`,
		`{"rules": [{"match": "domain:x", "action": "teleport"}]}`,
		`{"dns": {"mode": "carrier-pigeon"}}`,
		`{"sticky": 60}`,
	} {
		p := filepath.Join(t.TempDir(), "c.json")
		os.WriteFile(p, []byte(body), 0o644)
		if _, err := Load(p); err == nil {
			t.Errorf("%s accepted", body)
		}
	}
}

func TestLoadWithByteOrderMark(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte("\xef\xbb\xbf{\"logLevel\":\"debug\"}"), 0o644)
	c, err := Load(p)
	if err != nil || c.LogLevel != "debug" {
		t.Fatalf("%+v %v", c.LogLevel, err)
	}
}

package fakeip

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "tun-fakeip.json")
	p := NewPool(0)
	if p.Dirty() {
		t.Fatal("a new pool is not dirty")
	}
	names := []string{"a.example.com", "b.example.com", "Video.CDN.test."}
	ips := map[string]netip.Addr{}
	for _, n := range names {
		ips[norm(n)] = p.IPFor(n)
	}
	if !p.Dirty() {
		t.Fatal("handing out an address makes the pool dirty")
	}
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	if p.Dirty() {
		t.Fatal("saved pool is still dirty")
	}
	p.IPFor("a.example.com") // known name: no change
	if p.Dirty() {
		t.Fatal("a repeated name made the pool dirty")
	}

	q, err := LoadPool(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if q.Dirty() {
		t.Fatal("a loaded pool is not dirty")
	}
	for n, ip := range ips {
		if got := q.IPFor(n); got != ip {
			t.Fatalf("%s: %v after reload, %v before", n, got, ip)
		}
		if got, ok := q.Name(ip); !ok || got != n {
			t.Fatalf("Name(%v) = %q %v after reload", ip, got, ok)
		}
	}
	// New names continue where the old run stopped: no collisions.
	seen := map[netip.Addr]bool{}
	for _, ip := range ips {
		seen[ip] = true
	}
	for i := 0; i < 100; i++ {
		ip := q.IPFor(fmt.Sprintf("new%d.example.com", i))
		if seen[ip] {
			t.Fatalf("new name got %v, already in use", ip)
		}
		seen[ip] = true
	}
	if !q.Dirty() {
		t.Fatal("new names make the loaded pool dirty")
	}
	// No temporary files are left behind.
	if ents, _ := os.ReadDir(filepath.Dir(path)); len(ents) != 1 {
		t.Fatalf("directory holds %d files", len(ents))
	}
}

func TestLoadKeepsReuseOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tun-fakeip.json")
	p := NewPool(4)
	for _, n := range []string{"a.test", "b.test", "c.test"} {
		p.IPFor(n)
	}
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	q, err := LoadPool(path, 4)
	if err != nil {
		t.Fatal(err)
	}
	d := q.IPFor("d.test") // the free fourth address
	for _, n := range []string{"a.test", "b.test", "c.test"} {
		if q.IPFor(n) == d {
			t.Fatalf("d.test took %s's address", n)
		}
	}
	// The pool is full: the next new name reuses the oldest, a.test.
	aIP := p.IPFor("a.test")
	if e := q.IPFor("e.test"); e != aIP {
		t.Fatalf("e.test got %v, want a.test's %v", e, aIP)
	}
	if _, ok := q.Name(aIP); !ok {
		t.Fatal("reused address unknown")
	}
	if n, _ := q.Name(aIP); n != "e.test" {
		t.Fatalf("reused address maps to %q", n)
	}
}

func TestLoadFallsBack(t *testing.T) {
	dir := t.TempDir()
	good := NewPool(0)
	good.IPFor("x.example.com")
	write := func(name string, mod func(*savedPool)) string {
		path := filepath.Join(dir, name)
		if err := good.Save(path); err != nil {
			t.Fatal(err)
		}
		if mod != nil {
			b, _ := os.ReadFile(path)
			var sp savedPool
			json.Unmarshal(b, &sp)
			mod(&sp)
			b, _ = json.Marshal(sp)
			os.WriteFile(path, b, 0o644)
		}
		return path
	}
	cases := map[string]string{
		"missing": filepath.Join(dir, "none.json"),
		"stale":   write("stale.json", func(sp *savedPool) { sp.SavedAt = time.Now().Add(-25 * time.Hour) }),
		"outside": write("outside.json", func(sp *savedPool) { sp.Entries[0].IP = "10.0.0.1" }),
		"size":    write("size.json", func(sp *savedPool) { sp.Size = 7 }),
		"dup": write("dup.json", func(sp *savedPool) {
			sp.Entries = append(sp.Entries, savedEntry{Name: "y.example.com", IP: sp.Entries[0].IP})
		}),
	}
	corrupt := filepath.Join(dir, "corrupt.json")
	os.WriteFile(corrupt, []byte("{not json"), 0o644)
	cases["corrupt"] = corrupt
	for what, path := range cases {
		p, err := LoadPool(path, 0)
		if err == nil {
			t.Fatalf("%s: loaded", what)
		}
		if p == nil || len(p.byIP) != 0 {
			t.Fatalf("%s: no fresh pool", what)
		}
		if ip := p.IPFor("z.example.com"); !Network.Contains(ip) {
			t.Fatalf("%s: fallback pool gave %v", what, ip)
		}
	}
}

// After a crash the file can miss the newest addresses; a reloaded pool must
// not hand those straight out again for other names.
func TestLoadSkipsPastSavedCursor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.json")
	p := NewPool(1 << 16)
	p.IPFor("saved.test")
	if err := p.Save(path); err != nil {
		t.Fatal(err)
	}
	lost := p.IPFor("lost.test") // handed out after the last save
	q, err := LoadPool(path, 1<<16)
	if err != nil {
		t.Fatal(err)
	}
	if got := q.IPFor("other.test"); got == lost {
		t.Fatalf("after reload %s went to a different name", lost)
	}
}

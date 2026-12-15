package diag

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"linkfusion/internal/nic"
)

func TestParseNetstat(t *testing.T) {
	out := `Name       Mtu   Network       Address            Ipkts Ierrs     Ibytes    Opkts Oerrs     Obytes  Coll
en4        1500  <Link#10>   d0:46:0c:fe:68:3f  5641678     0 4457803061  3526233     0 3336825324     0
en4        1500  fe80::8b9:7 fe80:a::8b9:7f1c:  5641678     - 4457803061  3526233     - 3336825324     -
utun3      1380  <Link#22>                          12     0       1234       10     0        999     0
`
	if n, err := parseNetstatIbytes(out, "en4"); err != nil || n != 4457803061 {
		t.Fatalf("en4 %d %v", n, err)
	}
	if n, err := parseNetstatIbytes(out, "utun3"); err != nil || n != 1234 {
		t.Fatalf("row without address: %d %v", n, err)
	}
	if _, err := parseNetstatIbytes(out, "en9"); err == nil {
		t.Fatal("missing interface")
	}
	rt := "default            172.16.71.254      UGScg                 en4\ndefault            link#22            UCSIg               utun3\ndefault            192.168.124.1      UGScIg                en0\n"
	if g := parseDefaultGateway(rt, "en0"); g != "192.168.124.1" {
		t.Fatal(g)
	}
	if g := parseDefaultGateway(rt, "utun3"); g != "" {
		t.Fatal("link# is not a gateway")
	}
	rp := "          0.0.0.0          0.0.0.0      192.168.1.1    192.168.1.20     35\n"
	if g := parseRoutePrintGateway(rp, "192.168.1.20"); g != "192.168.1.1" {
		t.Fatal(g)
	}
}

// fakeLink dials real local servers; down makes every dial fail; leak
// makes downloads not count on its interface (binding broken).
type fakeLink struct {
	name       string
	down, leak bool
	srv        string
	counters   *counterSet
}

type counterSet struct {
	mu sync.Mutex
	m  map[string]uint64
}

func (c *counterSet) add(name string, n uint64) { c.mu.Lock(); c.m[name] += n; c.mu.Unlock() }
func (c *counterSet) get(name string) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[name], nil
}

func (f *fakeLink) Name() string { return f.name }
func (f *fakeLink) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	if f.down {
		return nil, errors.New("network is unreachable")
	}
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", f.srv)
	if err != nil {
		return nil, err
	}
	who := f.name
	if f.leak {
		who = "other"
	}
	return &countConn{Conn: c, add: func(n int) { f.counters.add(who, uint64(n)) }}, nil
}
func (f *fakeLink) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	if f.down {
		return nil, errors.New("timeout")
	}
	return []net.IP{net.IPv4(1, 2, 3, 4)}, nil
}

type countConn struct {
	net.Conn
	add func(int)
}

func (c *countConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	c.add(n)
	return n, err
}

func TestRunVerdicts(t *testing.T) {
	payload := strings.Repeat("x", 300_000)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "trace") {
			fmt.Fprint(w, "ip=203.0.113.9\ncolo=HKG\n")
			return
		}
		io.WriteString(w, payload)
	}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	cs := &counterSet{m: map[string]uint64{}}
	links := map[string]*fakeLink{
		"en0": {name: "en0", srv: addr, counters: cs},
		"en4": {name: "en4", srv: addr, counters: cs, leak: true},
		"en7": {name: "en7", srv: addr, counters: cs, down: true},
	}
	o := Options{
		Probes:    2,
		Bind:      true,
		BindURL:   "http://example.test/down",
		BindBytes: 300_000,
		discover: func([]string) ([]nic.Interface, error) {
			return []nic.Interface{{Name: "en0"}, {Name: "en4"}, {Name: "en7"}}, nil
		},
		outbound: func(i nic.Interface) linkOut { return links[i.Name] },
		counters: cs.get,
		gateway:  func(n string) string { return "10.0.0.1" },
	}
	r := Run(context.Background(), o)
	got := map[string]Link{}
	for _, l := range r.Links {
		got[l.Name] = l
	}
	if l := got["en0"]; l.Verdict != "good" || l.Bind != "ok" || l.Loss != 0 || !l.DNSOK || l.RTTAvg <= 0 {
		t.Fatalf("en0 %+v", l)
	}
	if l := got["en4"]; l.Verdict != "bad" || l.Bind != "failed" {
		t.Fatalf("en4 should fail the bind check: %+v", l)
	}
	if l := got["en7"]; l.Verdict != "bad" || l.Loss != 100 || l.Issues[0].Code != "unreachable" {
		t.Fatalf("en7 %+v", l)
	}
	if r.Verdict != "bad" {
		t.Fatal("overall")
	}
	codes := ""
	for _, c := range r.Checks {
		codes += c.Code + " "
	}
	if !strings.Contains(codes, "single-link") {
		t.Fatalf("checks %s", codes)
	}
	if !strings.Contains(r.Text(), "binding failed") {
		t.Fatalf("text:\n%s", r.Text())
	}
}

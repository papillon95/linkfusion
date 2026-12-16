package dns

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// answer builds a reply to query q with the given addresses (A or AAAA by
// length), TTL 60, and flags (RCODE in the low bits).
func answer(q []byte, rcode uint16, ips ...net.IP) []byte {
	// question ends at the first 0 label after the header, plus 4 bytes
	end := 12
	for q[end] != 0 {
		end += int(q[end]) + 1
	}
	end += 5
	m := append([]byte(nil), q[:end]...)
	binary.BigEndian.PutUint16(m[2:], 0x8180|rcode)
	binary.BigEndian.PutUint16(m[6:], uint16(len(ips)))
	// a CNAME first, which the parser must skip
	for _, ip := range ips {
		typ := TypeA
		raw := ip.To4()
		if raw == nil {
			typ, raw = TypeAAAA, ip.To16()
		}
		m = append(m, 0xc0, 0x0c)
		m = binary.BigEndian.AppendUint16(m, typ)
		m = binary.BigEndian.AppendUint16(m, 1)
		m = binary.BigEndian.AppendUint32(m, 60)
		m = binary.BigEndian.AppendUint16(m, uint16(len(raw)))
		m = append(m, raw...)
	}
	return m
}

func qtypeOf(q []byte) uint16 {
	end := 12
	for q[end] != 0 {
		end += int(q[end]) + 1
	}
	return binary.BigEndian.Uint16(q[end+1:])
}

// udpServer answers A with 1.2.3.4 and AAAA with 2001:db8::1, and
// "missing.test" with NXDOMAIN.
func udpServer(t *testing.T, queries *atomic.Int64) string {
	t.Helper()
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pc.Close() })
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			queries.Add(1)
			q := buf[:n]
			var reply []byte
			switch {
			case bytes.Contains(q, []byte("\x07missing")):
				reply = answer(q, 3)
			case qtypeOf(q) == TypeAAAA:
				reply = answer(q, 0, net.ParseIP("2001:db8::1"))
			default:
				reply = answer(q, 0, net.IPv4(1, 2, 3, 4))
			}
			pc.WriteTo(reply, from)
		}
	}()
	return pc.LocalAddr().String()
}

func plainDial(ctx context.Context, network, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, addr)
}

func TestUDPLookupAndCache(t *testing.T) {
	var n atomic.Int64
	srv := udpServer(t, &n)
	r := New(Config{Servers: []string{srv}, WantIPv6: true}, plainDial)
	ips, err := r.LookupIP(context.Background(), "example.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(ips) != 2 || !ips[0].Equal(net.IPv4(1, 2, 3, 4)) || !ips[1].Equal(net.ParseIP("2001:db8::1")) {
		t.Fatalf("ips %v", ips)
	}
	before := n.Load()
	r.LookupIP(context.Background(), "EXAMPLE.test.")
	if n.Load() != before {
		t.Fatal("second lookup should come from the cache")
	}
}

func TestNXDOMAIN(t *testing.T) {
	var n atomic.Int64
	srv := udpServer(t, &n)
	r := New(Config{Servers: []string{srv}}, plainDial)
	_, err := r.LookupIP(context.Background(), "missing.test")
	var de *net.DNSError
	if err == nil || !errorsAs(err, &de) || !de.IsNotFound {
		t.Fatalf("want not-found, got %v", err)
	}
}

func errorsAs(err error, de **net.DNSError) bool {
	d, ok := err.(*net.DNSError)
	*de = d
	return ok
}

func TestLiteralAndLocalhost(t *testing.T) {
	r := New(Config{}, plainDial) // no servers: must not be needed
	if ips, err := r.LookupIP(context.Background(), "10.0.0.1"); err != nil || !ips[0].Equal(net.IPv4(10, 0, 0, 1)) {
		t.Fatal(ips, err)
	}
	if ips, err := r.LookupIP(context.Background(), "localhost"); err != nil || !ips[0].IsLoopback() {
		t.Fatal(ips, err)
	}
}

func TestDeadServerFallsThrough(t *testing.T) {
	var n atomic.Int64
	srv := udpServer(t, &n)
	dead, _ := net.ListenPacket("udp", "127.0.0.1:0") // never answers
	defer dead.Close()
	r := New(Config{Servers: []string{dead.LocalAddr().String(), srv}, Timeout: 400 * time.Millisecond}, plainDial)
	if _, err := r.LookupIP(context.Background(), "example.test"); err != nil {
		t.Fatal(err)
	}
}

func TestDoH(t *testing.T) {
	var calls atomic.Int64
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Content-Type") != "application/dns-message" {
			http.Error(w, "bad type", 415)
			return
		}
		q, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(answer(q, 0, net.IPv4(5, 6, 7, 8)))
	}))
	defer h.Close()
	r := New(Config{DoH: []string{h.URL + "/dns-query"}, Servers: []string{"192.0.2.1"}}, plainDial)
	ips, err := r.LookupIP(context.Background(), "doh.test")
	if err != nil || !ips[0].Equal(net.IPv4(5, 6, 7, 8)) {
		t.Fatal(ips, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("doh calls %d", calls.Load())
	}
}

func TestDoHFailureNeverFallsBackToPlain(t *testing.T) {
	var n atomic.Int64
	srv := udpServer(t, &n)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", 503)
	}))
	defer h.Close()
	r := New(Config{DoH: []string{h.URL}, Servers: []string{srv}}, plainDial)
	if _, err := r.LookupIP(context.Background(), "x.test"); err == nil {
		t.Fatal("want an error")
	}
	if n.Load() != 0 {
		t.Fatal("a failed DoH query leaked to plain DNS")
	}
}

func TestParseRejectsGarbage(t *testing.T) {
	for _, m := range [][]byte{nil, {1, 2, 3}, make([]byte, 12)} {
		if _, err := parseResponse(m, TypeA); err == nil {
			t.Errorf("%v parsed", m)
		}
	}
}

func TestBuildQueryRejectsBadNames(t *testing.T) {
	for _, n := range []string{"", "a..b", string(make([]byte, 64)) + ".com"} {
		if _, err := buildQuery(1, n, TypeA); err == nil {
			t.Errorf("%q accepted", n)
		}
	}
}

// When a link's DNS servers do not answer, the next names fail at once for
// a few seconds instead of each waiting for the timeout, so connections
// move to another link without delay.
func TestDeadServersFailFast(t *testing.T) {
	hang := func(ctx context.Context, network, address string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	r := New(Config{Servers: []string{"192.0.2.1"}, Timeout: 200 * time.Millisecond}, hang)
	if _, err := r.LookupIP(context.Background(), "a.example"); err == nil {
		t.Fatal("expected a failure")
	}
	t0 := time.Now()
	if _, err := r.LookupIP(context.Background(), "b.example"); err == nil {
		t.Fatal("expected a failure")
	}
	if d := time.Since(t0); d > 50*time.Millisecond {
		t.Fatalf("second name waited %v for dead servers", d)
	}
	r.SetServers([]string{"192.0.2.2"}) // new servers: try again
	t0 = time.Now()
	r.LookupIP(context.Background(), "c.example")
	if time.Since(t0) < 150*time.Millisecond {
		t.Fatal("new servers were not tried")
	}
}

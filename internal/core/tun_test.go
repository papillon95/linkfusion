package core

import (
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"

	"linkfusion/internal/engine"
	"linkfusion/internal/fakeip"
	"linkfusion/internal/rules"
)

// mapOut sends every connection to one echo server and records the
// address it was asked for.
type mapOut struct {
	name, to string
	mu       sync.Mutex
	asked    []string
}

func (m *mapOut) Name() string { return m.name }
func (m *mapOut) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	m.mu.Lock()
	m.asked = append(m.asked, addr)
	m.mu.Unlock()
	var d net.Dialer
	return d.DialContext(ctx, network, m.to)
}
func (m *mapOut) ListenPacket(ctx context.Context) (net.PacketConn, error) {
	return net.ListenPacket("udp", "127.0.0.1:0")
}
func (m *mapOut) got() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.asked...)
}

func echoServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().String()
}

func tunSetup(t *testing.T, rs []rules.Rule) (*tunRuntime, *mapOut, *mapOut) {
	echo := echoServer(t)
	link := &mapOut{name: "en0", to: echo}
	direct := &mapOut{name: "direct", to: echo}
	s := engine.New([]engine.Outbound{link}, engine.Options{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	r := NewRouter(s, rules.NewSet(rs, false), log)
	r.SetDirect(direct)
	c := &Core{Router: r, log: log, Sched: s}
	rt := &tunRuntime{c: c, pool: fakeip.NewPool(0)}
	rt.dns = &fakeip.Server{Pool: rt.pool}
	return rt, link, direct
}

func dnsQuery(t *testing.T, name string) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 7, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET})
	q, _ := b.Finish()
	return q
}

func resolve(t *testing.T, rt *tunRuntime, name string, viaTCP bool) netip.Addr {
	app, ours := net.Pipe()
	defer app.Close()
	dst := netip.MustParseAddrPort("8.8.8.8:53") // any server: DNS is captured wherever it goes
	q := dnsQuery(t, name)
	if viaTCP {
		go rt.HandleTCP(ours, netip.MustParseAddrPort("198.18.0.1:5000"), dst)
		app.Write(binary.BigEndian.AppendUint16(nil, uint16(len(q))))
	} else {
		go rt.HandleUDP(ours, netip.MustParseAddrPort("198.18.0.1:5000"), dst)
	}
	app.SetDeadline(time.Now().Add(3 * time.Second))
	app.Write(q)
	var r []byte
	if viaTCP {
		var l [2]byte
		io.ReadFull(app, l[:])
		r = make([]byte, binary.BigEndian.Uint16(l[:]))
		io.ReadFull(app, r)
	} else {
		r = make([]byte, 512)
		n, _ := app.Read(r)
		r = r[:n]
	}
	var m dnsmessage.Message
	if err := m.Unpack(r); err != nil || len(m.Answers) != 1 {
		t.Fatalf("dns reply %v %+v", err, m)
	}
	return netip.AddrFrom4(m.Answers[0].Body.(*dnsmessage.AResource).A)
}

func roundTrip(t *testing.T, rt *tunRuntime, dst netip.AddrPort) error {
	app, ours := net.Pipe()
	defer app.Close()
	go rt.HandleTCP(ours, netip.MustParseAddrPort("198.18.0.1:40000"), dst)
	app.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := app.Write([]byte("hello")); err != nil {
		return err
	}
	b := make([]byte, 5)
	_, err := io.ReadFull(app, b)
	return err
}

func TestTUNNameComesBackFromFakeIP(t *testing.T) {
	rt, link, direct := tunSetup(t, []rules.Rule{must(t, "domain-suffix:intranet.test", "direct")})
	ip := resolve(t, rt, "Download.Example.TEST.", false)
	if !fakeip.Network.Contains(ip) {
		t.Fatalf("not a fake address: %v", ip)
	}
	if err := roundTrip(t, rt, netip.AddrPortFrom(ip, 443)); err != nil {
		t.Fatal(err)
	}
	if got := link.got(); len(got) != 1 || got[0] != "download.example.test:443" {
		t.Fatalf("link was asked for %v; want the name, not the fake address", got)
	}
	// Rules see the name, so a domain rule works for programs that ignore proxies.
	ip2 := resolve(t, rt, "wiki.intranet.test.", true)
	if err := roundTrip(t, rt, netip.AddrPortFrom(ip2, 80)); err != nil {
		t.Fatal(err)
	}
	if got := direct.got(); len(got) != 1 || got[0] != "wiki.intranet.test:80" {
		t.Fatalf("direct asked for %v", got)
	}
	// A real address is used as it is.
	if err := roundTrip(t, rt, netip.MustParseAddrPort("93.184.216.34:443")); err != nil {
		t.Fatal(err)
	}
	if got := link.got(); got[len(got)-1] != "93.184.216.34:443" {
		t.Fatalf("got %v", got)
	}
}

func TestTUNStaleFakeIPIsDropped(t *testing.T) {
	rt, link, _ := tunSetup(t, nil)
	stale := netip.MustParseAddrPort("198.18.200.200:443")
	if err := roundTrip(t, rt, stale); err == nil {
		t.Fatal("a fake address nobody asked for must not connect")
	}
	if len(link.got()) != 0 {
		t.Fatal("dialled for a stale address")
	}
}

package fakeip

import (
	"encoding/binary"
	"net/netip"
	"testing"

	"golang.org/x/net/dns/dnsmessage"
)

func query(t *testing.T, name string, typ dnsmessage.Type) []byte {
	b := dnsmessage.NewBuilder(nil, dnsmessage.Header{ID: 0xbeef, RecursionDesired: true})
	b.StartQuestions()
	b.Question(dnsmessage.Question{Name: dnsmessage.MustNewName(name), Type: typ, Class: dnsmessage.ClassINET})
	m, err := b.Finish()
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func parse(t *testing.T, r []byte) dnsmessage.Message {
	var m dnsmessage.Message
	if err := m.Unpack(r); err != nil {
		t.Fatalf("reply does not parse: %v", err)
	}
	return m
}

func TestAAndPTRRoundTrip(t *testing.T) {
	s := &Server{Pool: NewPool(0)}
	r, err := s.Handle(query(t, "Download.Example.COM.", dnsmessage.TypeA))
	if err != nil {
		t.Fatal(err)
	}
	m := parse(t, r)
	if m.ID != 0xbeef || !m.Response || m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 1 {
		t.Fatalf("bad reply %+v", m.Header)
	}
	if m.Questions[0].Name.String() != "Download.Example.COM." {
		t.Fatal("question must be echoed as asked (0x20 case randomisation)")
	}
	a := m.Answers[0].Body.(*dnsmessage.AResource).A
	ip := netip.AddrFrom4(a)
	if !Network.Contains(ip) || ip == TunAddr || ip == DNSAddr {
		t.Fatalf("fake ip %v", ip)
	}
	if n, ok := s.Pool.Name(ip); !ok || n != "download.example.com" {
		t.Fatalf("Name(%v) = %q %v", ip, n, ok)
	}
	// Same name, same address.
	m2 := parse(t, must(s.Handle(query(t, "download.example.com.", dnsmessage.TypeA))))
	if m2.Answers[0].Body.(*dnsmessage.AResource).A != a {
		t.Fatal("address changed for the same name")
	}
	// Reverse lookup of the fake address gives the name.
	b := ip.As4()
	ptr := query(t, itoa(b[3])+"."+itoa(b[2])+"."+itoa(b[1])+"."+itoa(b[0])+".in-addr.arpa.", dnsmessage.TypePTR)
	m3 := parse(t, must(s.Handle(ptr)))
	if len(m3.Answers) != 1 || m3.Answers[0].Body.(*dnsmessage.PTRResource).PTR.String() != "download.example.com." {
		t.Fatalf("ptr %+v", m3.Answers)
	}
}

func TestNoIPv6OrHTTPSRecords(t *testing.T) {
	s := &Server{Pool: NewPool(0)}
	for _, typ := range []dnsmessage.Type{dnsmessage.TypeAAAA, dnsmessage.Type(65)} {
		m := parse(t, must(s.Handle(query(t, "example.com.", typ))))
		if m.RCode != dnsmessage.RCodeSuccess || len(m.Answers) != 0 {
			t.Fatalf("type %v: %+v", typ, m)
		}
	}
}

func TestExcludedAndOtherTypesGoReal(t *testing.T) {
	var asked []string
	s := &Server{Pool: NewPool(0), Real: func(q []byte) ([]byte, error) {
		var p dnsmessage.Parser
		p.Start(q)
		qq, _ := p.Question()
		asked = append(asked, qq.Name.String()+" "+qq.Type.String())
		return reply(q, q[12:], 0, nil), nil
	}}
	s.Handle(query(t, "printer.local.", dnsmessage.TypeA))
	s.Handle(query(t, "example.com.", dnsmessage.TypeMX))
	s.Handle(query(t, "1.1.168.192.in-addr.arpa.", dnsmessage.TypePTR))
	if len(asked) != 3 {
		t.Fatalf("real resolver asked %v", asked)
	}
}

func TestPoolReuse(t *testing.T) {
	p := NewPool(3)
	a := p.IPFor("a.com")
	p.IPFor("b.com")
	p.IPFor("c.com")
	d := p.IPFor("d.com") // reuses a's address
	if d != a {
		t.Fatalf("want reuse of %v, got %v", a, d)
	}
	if _, ok := p.Name(a); !ok {
		t.Fatal("reused address lost its new name")
	}
	if n, _ := p.Name(a); n != "d.com" {
		t.Fatalf("name %q", n)
	}
	if p.IPFor("a.com") == d {
		t.Fatal("a.com must get a new address after eviction")
	}
}

func TestGarbage(t *testing.T) {
	s := &Server{Pool: NewPool(0)}
	for _, q := range [][]byte{nil, make([]byte, 11), {0, 1, 0x80, 0, 0, 1, 0, 0, 0, 0, 0, 0, 3, 'a'}} {
		if _, err := s.Handle(q); err == nil {
			t.Errorf("accepted %v", q)
		}
	}
	// Two questions.
	q := query(t, "a.com.", dnsmessage.TypeA)
	binary.BigEndian.PutUint16(q[4:], 2)
	if _, err := s.Handle(q); err == nil {
		t.Error("accepted two questions")
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}

func itoa(b byte) string { return netip.AddrFrom4([4]byte{0, 0, 0, b}).String()[6:] }

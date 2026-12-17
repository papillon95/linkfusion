package proxy

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"testing"
	"time"
)

func udpEcho(t *testing.T) *net.UDPAddr {
	echo, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { echo.Close() })
	go func() {
		b := make([]byte, 2048)
		for {
			n, a, err := echo.ReadFrom(b)
			if err != nil {
				return
			}
			echo.WriteTo(append([]byte("re:"), b[:n]...), a)
		}
	}()
	return echo.LocalAddr().(*net.UDPAddr)
}

// associateUDP opens a UDP association and returns its control connection
// and a socket connected to its relay.
func associateUDP(t *testing.T, px string) (net.Conn, *net.UDPConn) {
	c, err := net.Dial("tcp", px)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.Write([]byte{5, 1, 0})
	io.ReadFull(c, make([]byte, 2))
	c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c, rep); err != nil || rep[1] != repOK {
		t.Fatalf("reply %v %v", rep, err)
	}
	relay := &net.UDPAddr{IP: net.IP(rep[4:8]), Port: int(binary.BigEndian.Uint16(rep[8:]))}
	u, err := net.DialUDP("udp", nil, relay)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { u.Close() })
	return c, u
}

func udpPing(t *testing.T, u *net.UDPConn, to *net.UDPAddr, msg string) {
	t.Helper()
	u.Write(append(appendAddr([]byte{0, 0, 0}, to.IP, to.Port), msg...))
	u.SetReadDeadline(time.Now().Add(3 * time.Second))
	b := make([]byte, 2048)
	n, err := u.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	_, port, payload, ok := parseUDPHeader(b[:n])
	if !ok || string(payload) != "re:"+msg || port != to.Port {
		t.Fatalf("reply %q port %d ok=%v", payload, port, ok)
	}
}

func TestSOCKS5UDPAssociationCap(t *testing.T) {
	echo := udpEcho(t)
	op := udpOpener{first: make(chan string, 16)}
	srv := &SOCKS5{Dialer: &net.Dialer{}, UDP: op, Log: quiet(), MaxUDPAssociations: 3}
	px := listen(t, srv.Serve)

	var ctl []net.Conn
	var socks []*net.UDPConn
	for i := 0; i < 5; i++ {
		c, u := associateUDP(t, px)
		udpPing(t, u, echo, "hi") // marks it active, in order
		ctl, socks = append(ctl, c), append(socks, u)
		time.Sleep(2 * time.Millisecond)
	}
	if n := srv.udpAssociations(); n > 3 {
		t.Fatalf("%d associations, cap 3", n)
	}
	// The two least recently used were ended: their control connections close.
	for i := 0; i < 2; i++ {
		ctl[i].SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, err := ctl[i].Read(make([]byte, 1)); err == nil || isTimeout(err) {
			t.Fatalf("association %d still open (%v)", i, err)
		}
	}
	// The newer ones still work.
	for i := 2; i < 5; i++ {
		udpPing(t, socks[i], echo, "again")
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func TestSOCKS5UDPReplyFromIPv6Sender(t *testing.T) {
	// The reply header is written in front of the payload in place; check
	// the longer IPv6 header too.
	echo6, err := net.ListenPacket("udp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	defer echo6.Close()
	go func() {
		b := make([]byte, 2048)
		for {
			n, a, err := echo6.ReadFrom(b)
			if err != nil {
				return
			}
			echo6.WriteTo(append([]byte("re:"), b[:n]...), a)
		}
	}()
	op := udp6Opener{}
	px := listen(t, (&SOCKS5{Dialer: &net.Dialer{}, UDP: op, Log: quiet()}).Serve)
	_, u := associateUDP(t, px)
	ea := echo6.LocalAddr().(*net.UDPAddr)
	u.Write(append(appendAddr([]byte{0, 0, 0}, ea.IP, ea.Port), "v6"...))
	u.SetReadDeadline(time.Now().Add(3 * time.Second))
	b := make([]byte, 2048)
	n, err := u.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	host, port, payload, ok := parseUDPHeader(b[:n])
	if !ok || string(payload) != "re:v6" || port != ea.Port || host != "::1" {
		t.Fatalf("reply %q from %s:%d ok=%v", payload, host, port, ok)
	}
}

type udp6Opener struct{}

func (udp6Opener) OpenUDP(ctx context.Context, target string) (UDPSession, error) {
	pc, err := net.ListenPacket("udp", "[::1]:0")
	return &plainUDP{pc}, err
}

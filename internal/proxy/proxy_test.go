package proxy

import (
	"bufio"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// echoServer echoes every connection back until it closes.
func echoServer(t *testing.T) string {
	t.Helper()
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

func listen(t *testing.T, serve func(net.Listener) error) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go serve(ln)
	return ln.Addr().String()
}

func socksConnect(t *testing.T, proxyAddr string, req []byte) (net.Conn, byte) {
	t.Helper()
	c, err := net.Dial("tcp", proxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	c.Write([]byte{5, 1, 0})
	var m [2]byte
	if _, err := io.ReadFull(c, m[:]); err != nil || m != [2]byte{5, 0} {
		t.Fatalf("method reply %v %v", m, err)
	}
	c.Write(req)
	var rep [10]byte // IPv4 bind address reply
	if _, err := io.ReadFull(c, rep[:4]); err != nil {
		t.Fatal(err)
	}
	if rep[3] == 1 {
		io.ReadFull(c, rep[4:10])
	} else {
		io.ReadFull(c, make([]byte, 18))
	}
	return c, rep[1]
}

func connectReq(atyp byte, addr []byte, port uint16) []byte {
	b := []byte{5, 1, 0, atyp}
	b = append(b, addr...)
	return binary.BigEndian.AppendUint16(b, port)
}

func TestSOCKS5ConnectIPv4AndDomain(t *testing.T) {
	echo := echoServer(t)
	_, ps, _ := net.SplitHostPort(echo)
	var port uint16
	for _, ch := range ps {
		port = port*10 + uint16(ch-'0')
	}
	px := listen(t, (&SOCKS5{Dialer: &net.Dialer{}, Log: quiet()}).Serve)

	for name, req := range map[string][]byte{
		"ipv4":   connectReq(1, []byte{127, 0, 0, 1}, port),
		"domain": connectReq(3, append([]byte{9}, "localhost"...), port),
	} {
		c, code := socksConnect(t, px, req)
		if code != repOK {
			t.Fatalf("%s: reply code %d", name, code)
		}
		c.Write([]byte("hello"))
		got := make([]byte, 5)
		if _, err := io.ReadFull(c, got); err != nil || string(got) != "hello" {
			t.Fatalf("%s: echo %q %v", name, got, err)
		}
		c.Close()
	}
}

func TestSOCKS5UDPAssociateRefused(t *testing.T) {
	px := listen(t, (&SOCKS5{Dialer: &net.Dialer{}, Log: quiet()}).Serve)
	req := []byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}
	c, code := socksConnect(t, px, req)
	defer c.Close()
	if code != repCmdUnsup {
		t.Fatalf("code %d, want %d", code, repCmdUnsup)
	}
}

func TestSOCKS5RefusedTarget(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := ln.Addr().(*net.TCPAddr)
	ln.Close()
	px := listen(t, (&SOCKS5{Dialer: &net.Dialer{}, Log: quiet()}).Serve)
	c, code := socksConnect(t, px, connectReq(1, dead.IP.To4(), uint16(dead.Port)))
	defer c.Close()
	if code != repRefused {
		t.Fatalf("code %d, want refused", code)
	}
}

func TestHTTPConnect(t *testing.T) {
	echo := echoServer(t)
	px := listen(t, (&HTTP{Dialer: &net.Dialer{}, Log: quiet()}).Serve)
	c, err := net.Dial("tcp", px)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	// Data sent in the same write as the CONNECT must still arrive.
	io.WriteString(c, "CONNECT "+echo+" HTTP/1.1\r\nHost: "+echo+"\r\n\r\nearly")
	br := bufio.NewReader(c)
	line, _ := br.ReadString('\n')
	if !strings.Contains(line, "200") {
		t.Fatalf("status line %q", line)
	}
	br.ReadString('\n') // blank line
	got := make([]byte, 5)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "early" {
		t.Fatalf("echo %q %v", got, err)
	}
}

func TestHTTPForward(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Connection") != "" {
			t.Error("hop-by-hop header leaked to origin")
		}
		io.WriteString(w, "from origin "+r.URL.Path)
	}))
	defer origin.Close()
	px := listen(t, (&HTTP{Dialer: &net.Dialer{}, Log: quiet()}).Serve)
	pu, _ := url.Parse("http://" + px)
	cl := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest("GET", origin.URL+"/a", nil)
	req.Header.Set("Proxy-Connection", "keep-alive")
	resp, err := cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if string(b) != "from origin /a" {
		t.Fatalf("body %q", b)
	}
}

func TestHTTPRejectsOriginForm(t *testing.T) {
	px := listen(t, (&HTTP{Dialer: &net.Dialer{}, Log: quiet()}).Serve)
	resp, err := http.Get("http://" + px + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

type rejectAll struct{}

func (rejectAll) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return nil, fmt.Errorf("x: %w", ErrRejected)
}

func TestRejectedCodes(t *testing.T) {
	px := listen(t, (&SOCKS5{Dialer: rejectAll{}, Log: quiet()}).Serve)
	c, code := socksConnect(t, px, connectReq(1, []byte{1, 2, 3, 4}, 80))
	c.Close()
	if code != repNotAllowed {
		t.Fatalf("socks code %d, want not allowed", code)
	}
	hx := listen(t, (&HTTP{Dialer: rejectAll{}, Log: quiet()}).Serve)
	pu, _ := url.Parse("http://" + hx)
	cl := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pu)}}
	resp, err := cl.Get("http://blocked.test/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("http status %d", resp.StatusCode)
	}
}

func TestSourceIsRecorded(t *testing.T) {
	echo := echoServer(t)
	got := make(chan Source, 1)
	d := dialFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		s, _ := SourceFrom(ctx)
		got <- s
		var nd net.Dialer
		return nd.DialContext(ctx, network, addr)
	})
	px := listen(t, (&HTTP{Dialer: d, Log: quiet()}).Serve)
	c, _ := net.Dial("tcp", px)
	defer c.Close()
	io.WriteString(c, "CONNECT "+echo+" HTTP/1.1\r\nHost: "+echo+"\r\n\r\n")
	s := <-got
	if s.Client == nil || s.Client.String() != c.LocalAddr().String() || s.Server == nil || s.Server.String() != px {
		t.Fatalf("source %+v; client %v proxy %v", s, c.LocalAddr(), px)
	}
}

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func (f dialFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

// plainUDP is a UDPSession over an ordinary socket.
type plainUDP struct{ pc net.PacketConn }

func (p *plainUDP) WriteTo(b []byte, host string, port int) (int, error) {
	a, err := net.ResolveUDPAddr("udp", net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		return 0, err
	}
	return p.pc.WriteTo(b, a)
}
func (p *plainUDP) ReadFrom(b []byte) (int, netip.AddrPort, error) {
	n, a, err := p.pc.ReadFrom(b)
	if err != nil {
		return 0, netip.AddrPort{}, err
	}
	return n, AddrPortOf(a), nil
}
func (p *plainUDP) Close() error { return p.pc.Close() }

type udpOpener struct{ first chan string }

func (o udpOpener) OpenUDP(ctx context.Context, target string) (UDPSession, error) {
	o.first <- target
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	return &plainUDP{pc}, err
}

func TestSOCKS5UDPAssociate(t *testing.T) {
	echo, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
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
	op := udpOpener{first: make(chan string, 1)}
	px := listen(t, (&SOCKS5{Dialer: &net.Dialer{}, UDP: op, Log: quiet()}).Serve)
	// Associate, reading the reply ourselves to learn the relay's address.
	c2, err := net.Dial("tcp", px)
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close()
	c2.Write([]byte{5, 1, 0})
	io.ReadFull(c2, make([]byte, 2))
	c2.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0})
	rep := make([]byte, 10)
	if _, err := io.ReadFull(c2, rep); err != nil || rep[1] != repOK {
		t.Fatalf("reply %v %v", rep, err)
	}
	relay := &net.UDPAddr{IP: net.IP(rep[4:8]), Port: int(binary.BigEndian.Uint16(rep[8:]))}

	u, err := net.DialUDP("udp", nil, relay)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	ea := echo.LocalAddr().(*net.UDPAddr)
	pkt := appendAddr([]byte{0, 0, 0}, ea.IP, ea.Port)
	u.Write(append(pkt, "ping"...))
	u.SetReadDeadline(time.Now().Add(3 * time.Second))
	b := make([]byte, 2048)
	n, err := u.Read(b)
	if err != nil {
		t.Fatal(err)
	}
	host, port, payload, ok := parseUDPHeader(b[:n])
	if !ok || string(payload) != "re:ping" || port != ea.Port || host != "127.0.0.1" {
		t.Fatalf("reply %q from %s:%d ok=%v", payload, host, port, ok)
	}
	if first := <-op.first; first != echo.LocalAddr().String() {
		t.Fatalf("first target %q", first)
	}
	// Fragmented datagrams are dropped.
	if _, _, _, ok := parseUDPHeader([]byte{0, 0, 1, 1, 1, 2, 3, 4, 0, 80, 'x'}); ok {
		t.Fatal("fragment accepted")
	}
}

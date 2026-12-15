package tunstack

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"golang.zx2c4.com/wireguard/tun"
	"golang.zx2c4.com/wireguard/tun/netstack"
)

// The "applications" are a second user-space stack (wireguard's netstack)
// whose packets go straight into ours through a pair of fake TUN devices,
// so the full path is tested without root or a real adapter.

// pipeDev is one end of an in-memory TUN cable.
type pipeDev struct {
	in   chan []byte
	out  chan []byte
	ev   chan tun.Event
	done chan struct{}
}

func pipePair() (*pipeDev, *pipeDev) {
	a2b, b2a := make(chan []byte, 512), make(chan []byte, 512)
	done := make(chan struct{})
	return &pipeDev{in: b2a, out: a2b, ev: make(chan tun.Event, 1), done: done},
		&pipeDev{in: a2b, out: b2a, ev: make(chan tun.Event, 1), done: done}
}

func (p *pipeDev) File() *os.File           { return nil }
func (p *pipeDev) MTU() (int, error)        { return 1420, nil }
func (p *pipeDev) Name() (string, error)    { return "pipe", nil }
func (p *pipeDev) Events() <-chan tun.Event { return p.ev }
func (p *pipeDev) BatchSize() int           { return 1 }
func (p *pipeDev) Close() error             { return nil }
func (p *pipeDev) Read(bufs [][]byte, sizes []int, off int) (int, error) {
	select {
	case b := <-p.in:
		sizes[0] = copy(bufs[0][off:], b)
		return 1, nil
	case <-p.done:
		return 0, io.EOF
	}
}
func (p *pipeDev) Write(bufs [][]byte, off int) (int, error) {
	for _, b := range bufs {
		select {
		case p.out <- append([]byte(nil), b[off:]...):
		case <-p.done:
			return 0, io.EOF
		}
	}
	return len(bufs), nil
}

// netDev adapts netstack's device (which reads/writes whole packets) to
// our pipe: it shuttles packets between them.
func cable(t *testing.T, app tun.Device, ours *pipeDev, theirs *pipeDev) {
	go func() { // app → ours
		bufs, sizes := [][]byte{make([]byte, 2048)}, []int{0}
		for {
			n, err := app.Read(bufs, sizes, 0)
			if err != nil {
				return
			}
			if n == 1 {
				theirs.Write([][]byte{bufs[0][:sizes[0]]}, 0)
			}
		}
	}()
	go func() { // ours → app
		bufs, sizes := [][]byte{make([]byte, 2048)}, []int{0}
		for {
			n, err := theirs.Read(bufs, sizes, 0)
			if err != nil {
				return
			}
			if n == 1 {
				app.Write([][]byte{bufs[0][:sizes[0]]}, 0)
			}
		}
	}()
}

// relay is a Handler that connects every flow to a fixed local server and
// records what it saw.
type relay struct {
	tcpTo, udpTo string
	seen         chan [2]netip.AddrPort
}

func (r *relay) HandleTCP(c net.Conn, src, dst netip.AddrPort) {
	r.seen <- [2]netip.AddrPort{src, dst}
	defer c.Close()
	up, err := net.Dial("tcp", r.tcpTo)
	if err != nil {
		return
	}
	defer up.Close()
	go io.Copy(up, c)
	io.Copy(c, up)
}

func (r *relay) HandleUDP(c net.Conn, src, dst netip.AddrPort) {
	r.seen <- [2]netip.AddrPort{src, dst}
	defer c.Close()
	up, err := net.Dial("udp", r.udpTo)
	if err != nil {
		return
	}
	defer up.Close()
	go io.Copy(up, c)
	buf := make([]byte, 2048)
	up.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := up.Read(buf)
	if err == nil {
		c.Write(buf[:n])
	}
}

func setup(t *testing.T) (*netstack.Net, *relay) {
	echoT, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { echoT.Close() })
	go func() {
		for {
			c, err := echoT.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	echoU, _ := net.ListenPacket("udp", "127.0.0.1:0")
	t.Cleanup(func() { echoU.Close() })
	go func() {
		b := make([]byte, 2048)
		for {
			n, a, err := echoU.ReadFrom(b)
			if err != nil {
				return
			}
			echoU.WriteTo(append([]byte("re:"), b[:n]...), a)
		}
	}()

	appDev, appNet, err := netstack.CreateNetTUN([]netip.Addr{netip.MustParseAddr("198.18.0.1")}, nil, 1420)
	if err != nil {
		t.Fatal(err)
	}
	ours, theirs := pipePair()
	t.Cleanup(func() { close(ours.done); appDev.Close() })
	r := &relay{tcpTo: echoT.Addr().String(), udpTo: echoU.LocalAddr().String(), seen: make(chan [2]netip.AddrPort, 16)}
	st, err := New(ours, r, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(st.Close)
	cable(t, appDev, ours, theirs)
	return appNet, r
}

func TestTCPAnyDestination(t *testing.T) {
	app, r := setup(t)
	for _, dst := range []string{"93.184.216.34:443", "198.18.3.7:80"} {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		c, err := app.DialContext(ctx, "tcp", dst)
		cancel()
		if err != nil {
			t.Fatalf("dial %s: %v", dst, err)
		}
		got := <-r.seen
		if got[1].String() != dst || got[0].Addr().String() != "198.18.0.1" {
			t.Fatalf("handler saw %v → %v, want 198.18.0.1 → %s", got[0], got[1], dst)
		}
		// 1 MB round trip checks flow control and large transfers.
		payload := make([]byte, 1<<20)
		for i := range payload {
			payload[i] = byte(i * 7)
		}
		go c.Write(payload)
		back := make([]byte, len(payload))
		c.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.ReadFull(c, back); err != nil {
			t.Fatal(err)
		}
		for i := range back {
			if back[i] != payload[i] {
				t.Fatalf("byte %d differs", i)
			}
		}
		c.Close()
	}
}

func TestUDPFlow(t *testing.T) {
	app, r := setup(t)
	c, err := app.DialUDPAddrPort(netip.AddrPort{}, netip.MustParseAddrPort("8.8.8.8:53"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.Write([]byte("ping"))
	got := <-r.seen
	if got[1].String() != "8.8.8.8:53" {
		t.Fatalf("saw %v", got)
	}
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	b := make([]byte, 100)
	n, err := c.Read(b)
	if err != nil || string(b[:n]) != "re:ping" {
		t.Fatalf("reply %q %v", b[:n], err)
	}
}

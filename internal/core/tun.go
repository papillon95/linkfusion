package core

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/netip"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"time"

	"golang.zx2c4.com/wireguard/tun"

	"linkfusion/internal/dnsguard"
	"linkfusion/internal/engine"
	"linkfusion/internal/fakeip"
	"linkfusion/internal/nic"
	"linkfusion/internal/proxy"
	"linkfusion/internal/tunmode"
	"linkfusion/internal/tunstack"
)

// tunRuntime is virtual network interface mode while it runs.
type tunRuntime struct {
	c     *Core
	dev   tun.Device
	st    *tunstack.Stack
	mode  *tunmode.Manager
	pool  *fakeip.Pool
	dns   *fakeip.Server
	name  string
	guard dnsguard.Guard

	poolPath string        // where the fake address mapping is kept; "" = nowhere
	saveStop chan struct{} // ends saveLoop
	saveDone chan struct{}

	mu         sync.Mutex
	defIf      string
	defKey     string // engine.KeyFor of the default interface
	direct     *engine.NICOutbound
	dnsServers []string
}

// createTUN is replaced in tests.
var createTUN = func() (tun.Device, error) {
	name := "utun"
	if runtime.GOOS == "windows" {
		name = "LinkFusion"
	}
	return tun.CreateTUN(name, 1500)
}

// TUNInterface names the virtual interface, or "" when TUN mode is off.
func (c *Core) TUNInterface() string {
	rt := c.tun.Load()
	if rt == nil {
		return ""
	}
	return rt.name
}

// startTUN creates the virtual interface and points all traffic and DNS at
// it. The order matters: direct traffic is pinned to the physical
// interface before the routes exist, so nothing ever loops.
func (c *Core) startTUN(ctx context.Context, mode *tunmode.Manager) error {
	if err := mode.Check(); err != nil {
		return err
	}
	rt := &tunRuntime{c: c, mode: mode}
	rt.poolPath, rt.pool = c.loadFakeIPs()
	if err := rt.refreshDirect(); err != nil {
		return err
	}
	rt.dns = &fakeip.Server{Pool: rt.pool, Real: rt.forwardDNS}

	dev, err := createTUN()
	if err != nil {
		return fmt.Errorf("create the virtual network interface: %w%s", err, tunHint())
	}
	rt.dev = dev
	rt.name, _ = dev.Name()
	rt.st, err = tunstack.New(dev, rt, c.log)
	if err != nil {
		dev.Close()
		return err
	}
	c.Router.SetDirect(rt.directOut())
	if err := mode.Up(rt.name); err != nil {
		rt.st.Close()
		dev.Close()
		c.Router.SetDirect(nil)
		return fmt.Errorf("set up routes and DNS: %w", err)
	}
	// Windows also asks the physical adapters' DNS servers; stop that so
	// every lookup comes to LinkFusion and site rules apply to all traffic.
	if g, err := dnsguard.Block(fakeip.DNSAddr, dnsguard.OwnPrograms()); err != nil {
		c.log.Warn("could not keep DNS on LinkFusion; some programs may get answers from the physical networks' DNS", "err", err)
	} else {
		rt.guard = g
	}
	rt.startSaving()
	c.tun.Store(rt)
	c.log.Info("virtual network interface mode on: all programs now go through LinkFusion",
		"interface", rt.name, "direct via", rt.defIf, "dns", fakeip.DNSAddr)
	return nil
}

// fakeIPFile keeps the fake address mapping across restarts, next to
// tunmode's tun-state.json.
const fakeIPFile = "tun-fakeip.json"

// fakeIPSaveEvery is how often a changed mapping is written.
var fakeIPSaveEvery = 30 * time.Second

// loadFakeIPs returns the fake address pool, restored from the last run
// when possible: programs keep the fake addresses they were given (DNS
// caches, open sockets), and after a restart those must still lead to the
// same names, not fail until the caches expire.
func (c *Core) loadFakeIPs() (string, *fakeip.Pool) {
	if c.o.StateDir == "" {
		return "", fakeip.NewPool(0)
	}
	path := filepath.Join(c.o.StateDir, fakeIPFile)
	pool, err := fakeip.LoadPool(path, 0)
	switch {
	case err == nil:
		c.log.Debug("restored the fake address mapping of the last run", "file", path)
	case !errors.Is(err, fs.ErrNotExist):
		c.log.Debug("starting with fresh fake addresses", "reason", err)
	}
	return path, pool
}

// startSaving writes the pool every fakeIPSaveEvery while it changes,
// until stopSaving.
func (rt *tunRuntime) startSaving() {
	if rt.poolPath == "" {
		return
	}
	rt.saveStop, rt.saveDone = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(rt.saveDone)
		tk := time.NewTicker(fakeIPSaveEvery)
		defer tk.Stop()
		for {
			select {
			case <-rt.saveStop:
				return
			case <-tk.C:
				rt.saveFakeIPs()
			}
		}
	}()
}

// stopSaving ends the saving loop and saves a last time.
func (rt *tunRuntime) stopSaving() {
	if rt.saveStop != nil {
		close(rt.saveStop)
		<-rt.saveDone
		rt.saveStop = nil
	}
	rt.saveFakeIPs()
}

func (rt *tunRuntime) saveFakeIPs() {
	if rt.poolPath == "" || !rt.pool.Dirty() {
		return
	}
	if err := rt.pool.Save(rt.poolPath); err != nil {
		rt.c.log.Warn("could not save the fake address mapping", "file", rt.poolPath, "err", err)
	}
}

func tunHint() string {
	switch runtime.GOOS {
	case "darwin":
		return " (it needs administrator rights: run with sudo or as the LinkFusion service)"
	case "windows":
		return " (it needs administrator rights and wintun.dll next to the program)"
	}
	return ""
}

// stopTUN restores routes and DNS, then removes the interface.
func (c *Core) stopTUN() error {
	rt := c.tun.Swap(nil)
	if rt == nil {
		return nil
	}
	if rt.guard != nil {
		rt.guard.Close()
	}
	rt.stopSaving()
	err := rt.mode.Down()
	rt.dev.Close() // first: it ends the stack's reading goroutine, so Close need not wait
	rt.st.Close()
	c.Router.SetDirect(nil)
	if err != nil {
		c.log.Error("could not restore routes and DNS; run `linkfusion restore`", "err", err)
		return err
	}
	c.log.Info("virtual network interface mode off: routes and DNS restored")
	return nil
}

// refreshDirect pins direct traffic to the interface the default route
// uses, and keeps that interface's DNS servers for names that must get
// real answers.
func (rt *tunRuntime) refreshDirect() error {
	name, err := rt.mode.DefaultInterface()
	if err != nil {
		return err
	}
	nics, _ := nic.Discover(nil)
	for _, n := range nics {
		if n.Name != name && (n.IPv4 == nil || n.IPv4.String() != name) {
			continue
		}
		// The same interface with the same addresses: keep it, picking up
		// new DNS servers. A new address (another Wi-Fi, sleep and wake,
		// DHCP) needs a new outbound: the old one binds the old address.
		key := engine.KeyFor(n)
		rt.mu.Lock()
		same := key == rt.defKey && rt.direct != nil
		d := rt.direct
		rt.mu.Unlock()
		if same {
			if d.RefreshDNS(15 * time.Second) {
				servers := hostsOf(d.Servers())
				rt.mu.Lock()
				rt.dnsServers = servers
				rt.mu.Unlock()
			}
			return nil
		}
		dnsOpts := rt.c.dns
		if dnsOpts.Mode == "system" {
			dnsOpts.Mode = "link" // the system resolver is our own fake DNS now
		}
		var servers []string
		for _, ip := range n.DNSServers() {
			servers = append(servers, ip.String())
		}
		if len(servers) == 0 {
			servers = dnsOpts.Fallback
		}
		ob := engine.NewNICOutbound(n, dnsOpts)
		rt.mu.Lock()
		rt.defIf, rt.defKey, rt.direct, rt.dnsServers = name, key, ob, servers
		rt.mu.Unlock()
		if rt.c.Router != nil && rt.c.tun.Load() == rt {
			rt.c.Router.SetDirect(ob)
			rt.c.log.Info("direct traffic now uses", "interface", n.Name)
		}
		return nil
	}
	return fmt.Errorf("default interface %s is not usable", name)
}

func hostsOf(servers []string) []string {
	out := make([]string, 0, len(servers))
	for _, s := range servers {
		if h, _, err := net.SplitHostPort(s); err == nil {
			s = h
		}
		out = append(out, s)
	}
	return out
}

func (rt *tunRuntime) directOut() *engine.NICOutbound {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.direct
}

// forwardDNS sends a query the fake DNS must not answer itself (local
// names, MX, TXT, …) to the default interface's real DNS servers.
func (rt *tunRuntime) forwardDNS(q []byte) ([]byte, error) {
	rt.mu.Lock()
	d, servers := rt.direct, rt.dnsServers
	rt.mu.Unlock()
	var lastErr error = errors.New("no DNS server")
	for _, s := range servers {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		pc, err := d.ListenPacket(ctx)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		ip, err := netip.ParseAddr(s)
		if err != nil {
			pc.Close()
			continue
		}
		pc.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := pc.WriteTo(q, net.UDPAddrFromAddrPort(netip.AddrPortFrom(ip, 53))); err != nil {
			pc.Close()
			lastErr = err
			continue
		}
		buf := make([]byte, 4096)
		for {
			n, _, err := pc.ReadFrom(buf)
			if err != nil {
				lastErr = err
				break
			}
			if n >= 2 && buf[0] == q[0] && buf[1] == q[1] {
				pc.Close()
				return buf[:n], nil
			}
		}
		pc.Close()
	}
	return nil, lastErr
}

// target turns the address a program dialled into the one to connect to:
// a fake address becomes the name it stands for.
func (rt *tunRuntime) target(dst netip.AddrPort) (string, bool) {
	port := strconv.Itoa(int(dst.Port()))
	if fakeip.Network.Contains(dst.Addr()) {
		name, ok := rt.pool.Name(dst.Addr())
		if !ok {
			// Unknown: handed out by a run whose mapping was not saved
			// (or long ago), or reused since.
			return "", false
		}
		return net.JoinHostPort(name, port), true
	}
	return net.JoinHostPort(dst.Addr().String(), port), true
}

func isDNS(dst netip.AddrPort) bool { return dst.Port() == 53 }

// HandleTCP connects a program's TCP connection through the rules and the
// scheduler.
func (rt *tunRuntime) HandleTCP(conn net.Conn, src, dst netip.AddrPort) {
	defer conn.Close()
	if isDNS(dst) {
		rt.serveDNSTCP(conn)
		return
	}
	address, ok := rt.target(dst)
	if !ok {
		return
	}
	ctx := withTUN(proxy.WithSource(context.Background(), net.TCPAddrFromAddrPort(src), net.TCPAddrFromAddrPort(dst)))
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	up, err := rt.c.Router.DialContext(dctx, "tcp", address)
	cancel()
	if err != nil {
		rt.c.log.Debug("tun connect", "target", address, "err", err)
		return
	}
	defer up.Close()
	proxy.Relay(conn, up)
}

// Idle timeouts of UDP flows; variables so tests can shorten them. Flows
// from the virtual interface are also closed by the stack itself after
// tunstack.UDPIdleTimeout (tunstack.DNSIdleTimeout for DNS), and the
// stack caps how many there are (tunstack.MaxUDPFlows).
var (
	udpIdle = 2 * time.Minute
	dnsIdle = 10 * time.Second
)

// readWaiter is implemented by the virtual interface's UDP flows: it waits
// for a datagram without holding a buffer.
type readWaiter interface{ WaitRead() error }

// readDatagram reads one datagram into a pooled buffer, taken only once
// there is something to read when conn can wait without one. Give the
// buffer back with proxy.PutUDPBuf.
func readDatagram(conn net.Conn) (*[]byte, int, error) {
	if w, ok := conn.(readWaiter); ok {
		if err := w.WaitRead(); err != nil {
			return nil, 0, err
		}
		// The stack closes idle flows itself, and WaitRead ignores the
		// deadline: an expired one would make Read drop the datagram
		// that just arrived.
		conn.SetReadDeadline(time.Time{})
	}
	bp := proxy.GetUDPBuf()
	n, err := conn.Read(*bp)
	if err != nil {
		proxy.PutUDPBuf(bp)
		return nil, 0, err
	}
	return bp, n, nil
}

// HandleUDP answers DNS (on any server address, so nothing leaks past the
// fake DNS) and relays other UDP flows.
func (rt *tunRuntime) HandleUDP(conn net.Conn, src, dst netip.AddrPort) {
	defer conn.Close()
	if isDNS(dst) {
		for {
			conn.SetReadDeadline(time.Now().Add(dnsIdle))
			bp, n, err := readDatagram(conn)
			if err != nil {
				return
			}
			r, err := rt.dns.Handle((*bp)[:n])
			proxy.PutUDPBuf(bp)
			if err == nil {
				conn.Write(r)
			}
		}
	}
	address, ok := rt.target(dst)
	if !ok {
		return
	}
	host, portStr, _ := net.SplitHostPort(address)
	port, _ := strconv.Atoi(portStr)
	ctx := withTUN(proxy.WithSource(context.Background(), net.UDPAddrFromAddrPort(src), net.UDPAddrFromAddrPort(dst)))
	s, err := rt.c.Router.OpenUDP(ctx, address)
	if err != nil {
		rt.c.log.Debug("tun udp", "target", address, "err", err)
		return
	}
	defer s.Close()
	go func() {
		// The upstream socket cannot be waited on without a buffer, so
		// this direction keeps one (from the shared pool) while it lives.
		bp := proxy.GetUDPBuf()
		defer proxy.PutUDPBuf(bp)
		b := *bp
		for {
			n, _, err := s.ReadFrom(b)
			if err != nil {
				conn.Close()
				return
			}
			conn.SetReadDeadline(time.Now().Add(udpIdle))
			if _, err := conn.Write(b[:n]); err != nil {
				return
			}
		}
	}()
	for {
		conn.SetReadDeadline(time.Now().Add(udpIdle))
		bp, n, err := readDatagram(conn)
		if err != nil {
			return
		}
		if _, err := s.WriteTo((*bp)[:n], host, port); err != nil {
			rt.c.log.Debug("tun udp send", "target", address, "err", err)
		}
		proxy.PutUDPBuf(bp)
	}
}

// serveDNSTCP answers DNS over TCP: each message has a 2-byte length.
func (rt *tunRuntime) serveDNSTCP(conn net.Conn) {
	var l [2]byte
	for {
		conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		if _, err := io.ReadFull(conn, l[:]); err != nil {
			return
		}
		q := make([]byte, binary.BigEndian.Uint16(l[:]))
		if _, err := io.ReadFull(conn, q); err != nil {
			return
		}
		r, err := rt.dns.Handle(q)
		if err != nil {
			return
		}
		out := binary.BigEndian.AppendUint16(nil, uint16(len(r)))
		if _, err := conn.Write(append(out, r...)); err != nil {
			return
		}
	}
}

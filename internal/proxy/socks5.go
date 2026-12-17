package proxy

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// SOCKS5 serves RFC 1928 CONNECT and UDP ASSOCIATE without authentication.
type SOCKS5 struct {
	Dialer Dialer
	// UDP handles UDP ASSOCIATE; nil answers "command not supported".
	UDP         UDPDialer
	Log         *slog.Logger
	DialTimeout time.Duration
	// UDPIdle closes a UDP association that moved no datagram for this long.
	UDPIdle time.Duration
	// MaxUDPAssociations caps concurrent UDP associations (default 512).
	// A new one beyond it ends the least recently active one.
	MaxUDPAssociations int

	assocMu sync.Mutex
	assocs  map[*association]struct{}
}

// DefaultMaxUDPAssociations is the cap when MaxUDPAssociations is 0.
const DefaultMaxUDPAssociations = 512

// UDPBufSize holds any UDP datagram.
const UDPBufSize = 65535

var udpBufs = sync.Pool{New: func() any { b := make([]byte, UDPBufSize); return &b }}

// GetUDPBuf takes a UDPBufSize buffer from a shared pool; give it back with
// PutUDPBuf. Taking one per datagram, rather than keeping one per flow,
// lets thousands of idle UDP flows share a few buffers.
func GetUDPBuf() *[]byte { return udpBufs.Get().(*[]byte) }

// PutUDPBuf returns a buffer from GetUDPBuf.
func PutUDPBuf(b *[]byte) {
	if b != nil && len(*b) == UDPBufSize {
		udpBufs.Put(b)
	}
}

const (
	cmdConnect      = 0x01
	cmdUDPAssociate = 0x03

	repOK          = 0x00
	repFailure     = 0x01
	repNotAllowed  = 0x02
	repNetUnreach  = 0x03
	repHostUnreach = 0x04
	repRefused     = 0x05
	repCmdUnsup    = 0x07
	repAddrUnsup   = 0x08
)

// ErrRejected is returned by a Dialer for a connection a rule refuses; the
// client gets "connection not allowed by ruleset".
var ErrRejected = errors.New("rejected by rule")

// Serve accepts connections on ln until it is closed.
func (s *SOCKS5) Serve(ln net.Listener) error {
	if s.Log == nil {
		s.Log = slog.Default()
	}
	if s.DialTimeout == 0 {
		s.DialTimeout = 20 * time.Second // three links × 6 s, see engine.attemptTimeout
	}
	if s.UDPIdle == 0 {
		s.UDPIdle = 2 * time.Minute
	}
	for {
		c, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.Log.Warn("socks5 accept", "err", err)
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go s.handle(c)
	}
}

func (s *SOCKS5) handle(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	cmd, target, err := s.handshake(c)
	if err != nil {
		s.Log.Debug("socks5 handshake", "err", err)
		return
	}
	c.SetDeadline(time.Time{})
	ctx := WithSource(context.Background(), c.RemoteAddr(), c.LocalAddr())

	if cmd == cmdUDPAssociate {
		s.associate(ctx, c)
		return
	}
	dctx, cancel := context.WithTimeout(ctx, s.DialTimeout)
	out, err := s.Dialer.DialContext(dctx, "tcp", target)
	cancel()
	if err != nil {
		s.Log.Debug("socks5 dial", "target", target, "err", err)
		writeReply(c, replyCode(err), nil)
		return
	}
	defer out.Close()
	if err := writeReply(c, repOK, out.LocalAddr()); err != nil {
		return
	}
	relay(c, out)
}

// handshake negotiates "no authentication" and reads the request. It
// replies itself to anything it refuses.
func (s *SOCKS5) handshake(c net.Conn) (byte, string, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return 0, "", err
	}
	if hdr[0] != 5 {
		return 0, "", fmt.Errorf("not SOCKS5 (version %d)", hdr[0])
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return 0, "", err
	}
	noAuth := false
	for _, m := range methods {
		noAuth = noAuth || m == 0
	}
	if !noAuth {
		c.Write([]byte{5, 0xff})
		return 0, "", errors.New("client offers no acceptable auth method")
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return 0, "", err
	}

	var req [3]byte
	if _, err := io.ReadFull(c, req[:]); err != nil {
		return 0, "", err
	}
	if req[0] != 5 {
		return 0, "", fmt.Errorf("bad request version %d", req[0])
	}
	host, port, err := readAddr(c)
	if err != nil {
		if errors.Is(err, errAddrType) {
			writeReply(c, repAddrUnsup, nil)
		}
		return 0, "", err
	}
	cmd := req[1]
	if cmd != cmdConnect && !(cmd == cmdUDPAssociate && s.UDP != nil) {
		writeReply(c, repCmdUnsup, nil)
		return 0, "", fmt.Errorf("command %d not supported", cmd)
	}
	return cmd, net.JoinHostPort(host, strconv.Itoa(port)), nil
}

var errAddrType = errors.New("unsupported address type")

// readAddr reads ATYP, address and port.
func readAddr(r io.Reader) (string, int, error) {
	var atyp [1]byte
	if _, err := io.ReadFull(r, atyp[:]); err != nil {
		return "", 0, err
	}
	var host string
	switch atyp[0] {
	case 1:
		var b [4]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", 0, err
		}
		host = net.IP(b[:]).String()
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return "", 0, err
		}
		b := make([]byte, n[0])
		if _, err := io.ReadFull(r, b); err != nil {
			return "", 0, err
		}
		host = string(b)
	case 4:
		var b [16]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return "", 0, err
		}
		host = net.IP(b[:]).String()
	default:
		return "", 0, fmt.Errorf("%w %d", errAddrType, atyp[0])
	}
	var p [2]byte
	if _, err := io.ReadFull(r, p[:]); err != nil {
		return "", 0, err
	}
	return host, int(binary.BigEndian.Uint16(p[:])), nil
}

// appendAddr appends ATYP, address and port.
func appendAddr(b []byte, ip net.IP, port int) []byte {
	if v4 := ip.To4(); v4 != nil {
		b = append(b, 1)
		b = append(b, v4...)
	} else {
		b = append(b, 4)
		b = append(b, ip.To16()...)
	}
	return binary.BigEndian.AppendUint16(b, uint16(port))
}

func writeReply(c net.Conn, code byte, bind net.Addr) error {
	ip, port := net.IPv4zero, 0
	switch a := bind.(type) {
	case *net.TCPAddr:
		ip, port = a.IP, a.Port
	case *net.UDPAddr:
		ip, port = a.IP, a.Port
	}
	_, err := c.Write(appendAddr([]byte{5, code, 0}, ip, port))
	return err
}

func replyCode(err error) byte {
	var dnsErr *net.DNSError
	switch {
	case errors.Is(err, ErrRejected):
		return repNotAllowed
	case isAny(err, errRefused):
		return repRefused
	case isAny(err, errNetUnreach):
		return repNetUnreach
	case errors.As(err, &dnsErr), isAny(err, errHostUnreach), errors.Is(err, context.DeadlineExceeded):
		return repHostUnreach
	}
	return repFailure
}

func isAny(err error, targets []error) bool {
	for _, t := range targets {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}

// association is one running UDP ASSOCIATE.
type association struct {
	c, relay net.Conn
	last     atomic.Int64 // UnixNano of the last datagram either way
}

func (a *association) touch() { a.last.Store(time.Now().UnixNano()) }

func (a *association) close() {
	a.c.Close()
	a.relay.Close()
}

// addAssoc registers a, ending the least recently active associations
// while there are too many.
func (s *SOCKS5) addAssoc(a *association) {
	limit := s.MaxUDPAssociations
	if limit <= 0 {
		limit = DefaultMaxUDPAssociations
	}
	var evict []*association
	s.assocMu.Lock()
	if s.assocs == nil {
		s.assocs = map[*association]struct{}{}
	}
	for len(s.assocs) >= limit {
		var oldest *association
		var at int64
		for b := range s.assocs {
			if l := b.last.Load(); oldest == nil || l < at {
				oldest, at = b, l
			}
		}
		delete(s.assocs, oldest)
		evict = append(evict, oldest)
	}
	s.assocs[a] = struct{}{}
	s.assocMu.Unlock()
	for _, b := range evict {
		s.Log.Debug("socks5 udp: too many associations, closing the least recently used")
		b.close()
	}
}

func (s *SOCKS5) removeAssoc(a *association) {
	s.assocMu.Lock()
	delete(s.assocs, a)
	s.assocMu.Unlock()
}

// udpAssociations reports how many UDP associations are open.
func (s *SOCKS5) udpAssociations() int {
	s.assocMu.Lock()
	defer s.assocMu.Unlock()
	return len(s.assocs)
}

// associate runs a UDP ASSOCIATE: a local UDP relay socket that lives as
// long as the control connection c. Only datagrams from the client's IP are
// accepted; the first one fixes the client's UDP port. An association has
// at most one upstream session at a time (it sends to any target), so the
// number of associations bounds UDP memory; see MaxUDPAssociations.
func (s *SOCKS5) associate(ctx context.Context, c net.Conn) {
	local := c.LocalAddr().(*net.TCPAddr)
	clientIP := c.RemoteAddr().(*net.TCPAddr).IP
	relayConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: local.IP})
	if err != nil {
		writeReply(c, repFailure, nil)
		return
	}
	defer relayConn.Close()
	if err := writeReply(c, repOK, relayConn.LocalAddr()); err != nil {
		return
	}
	a := &association{c: c, relay: relayConn}
	a.touch()
	s.addAssoc(a)
	defer s.removeAssoc(a)

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { // the association ends with its TCP connection
		io.Copy(io.Discard, c)
		cancel()
		relayConn.Close()
	}()

	var session UDPSession
	var sessionDead *atomic.Bool
	defer func() {
		if session != nil {
			session.Close()
		}
	}()
	var client *net.UDPAddr
	// The buffer comes from a pool shared by all UDP relays (an OS socket
	// cannot portably be waited on without one).
	bp := GetUDPBuf()
	defer PutUDPBuf(bp)
	buf := *bp
	for {
		relayConn.SetReadDeadline(time.Now().Add(s.UDPIdle))
		n, from, err := relayConn.ReadFromUDP(buf)
		if err != nil {
			break
		}
		if !from.IP.Equal(clientIP) {
			continue
		}
		if client == nil {
			client = from
		} else if from.Port != client.Port {
			continue
		}
		a.touch()
		host, port, payload, ok := parseUDPHeader(buf[:n])
		if !ok {
			continue // fragmented or malformed: dropped, as RFC 1928 allows
		}
		// A session whose link went away (its socket was closed) is
		// replaced, so the next datagram goes out over a working link.
		if session != nil && sessionDead.Load() {
			session.Close()
			session = nil
		}
		if session == nil {
			session, err = s.UDP.OpenUDP(ctx, net.JoinHostPort(host, strconv.Itoa(port)))
			if err != nil {
				s.Log.Debug("socks5 udp open", "target", host, "err", err)
				session = nil
				continue
			}
			sessionDead = &atomic.Bool{}
			go s.udpReturn(session, relayConn, client, sessionDead, a)
		}
		if _, err := session.WriteTo(payload, host, port); err != nil {
			s.Log.Debug("socks5 udp send", "target", host, "err", err)
			if errors.Is(err, net.ErrClosed) {
				sessionDead.Store(true)
			}
		}
	}
}

// udpHeaderRoom fits the largest SOCKS5 UDP header (IPv6 sender).
const udpHeaderRoom = 3 + 1 + 16 + 2

// udpReturn copies replies from the session back to the client, each with a
// SOCKS5 UDP header naming its sender.
func (s *SOCKS5) udpReturn(session UDPSession, relayConn *net.UDPConn, client *net.UDPAddr, dead *atomic.Bool, a *association) {
	bp := GetUDPBuf()
	defer PutUDPBuf(bp)
	buf := *bp
	for {
		// Read past room for the header, then write the header just in
		// front of the payload: no copy and no allocation per datagram.
		n, from, err := session.ReadFrom(buf[udpHeaderRoom:])
		if err != nil {
			dead.Store(true)
			return
		}
		a.touch()
		var hdr [udpHeaderRoom]byte
		h := appendAddr(append(hdr[:0], 0, 0, 0), from.Addr().Unmap().AsSlice(), int(from.Port()))
		start := udpHeaderRoom - len(h)
		copy(buf[start:], h)
		pkt := buf[start : udpHeaderRoom+n]
		if _, err := relayConn.WriteToUDP(pkt, client); err != nil {
			return
		}
	}
}

// parseUDPHeader splits a client datagram into target and payload.
func parseUDPHeader(b []byte) (host string, port int, payload []byte, ok bool) {
	if len(b) < 4 || b[2] != 0 { // RSV RSV FRAG; no fragmentation support
		return "", 0, nil, false
	}
	r := &sliceReader{b: b[3:]}
	host, port, err := readAddr(r)
	if err != nil {
		return "", 0, nil, false
	}
	return host, port, r.b, true
}

type sliceReader struct{ b []byte }

func (r *sliceReader) Read(p []byte) (int, error) {
	if len(r.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, r.b)
	r.b = r.b[n:]
	return n, nil
}

// AddrPortOf converts a net.Addr to netip.AddrPort, for UDPSession
// implementations.
func AddrPortOf(a net.Addr) netip.AddrPort {
	if u, ok := a.(*net.UDPAddr); ok {
		return u.AddrPort()
	}
	ap, _ := netip.ParseAddrPort(a.String())
	return ap
}

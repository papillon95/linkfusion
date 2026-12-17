// Package fakeip answers DNS queries arriving through the TUN device with
// made-up addresses from 198.18.0.0/15, and remembers which name each one
// stands for. When an application then connects to that address,
// LinkFusion knows the name, picks a link, and resolves the name on that
// link — so every connection uses the DNS answer that suits its line.
package fakeip

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
	"strings"
	"sync"
)

// Network is the range fake addresses come from (reserved for benchmarking
// by RFC 2544, so it never clashes with real hosts).
var Network = netip.MustParsePrefix("198.18.0.0/15")

// Fixed addresses inside Network.
var (
	TunAddr = netip.MustParseAddr("198.18.0.1") // the TUN interface itself
	DNSAddr = netip.MustParseAddr("198.18.0.2") // where the system sends DNS queries
)

// Pool hands out fake addresses and maps them back to names. When it runs
// out it reuses the least recently handed out address.
type Pool struct {
	mu     sync.Mutex
	first  uint32
	size   uint32
	next   uint32
	byIP   map[uint32]string
	byName map[string]uint32
	dirty  bool // changed since the last Save
}

// NewPool returns a pool over Network, minus the fixed addresses. size
// limits it (0 = the whole range), mainly for tests.
func NewPool(size int) *Pool {
	base := binary.BigEndian.Uint32(Network.Addr().AsSlice())
	first := base + 3 // .0.0 network, .0.1 TUN, .0.2 DNS
	total := uint32(1)<<(32-Network.Bits()) - 4
	if size > 0 && uint32(size) < total {
		total = uint32(size)
	}
	p := &Pool{first: first, size: total, byIP: map[uint32]string{}, byName: map[string]uint32{}}
	if size == 0 {
		// A random start, so after a restart an address a program still
		// remembers from the last run is unknown (and refused) rather than
		// handed to some other site.
		var b [4]byte
		rand.Read(b[:])
		p.next = binary.BigEndian.Uint32(b[:]) % total
	}
	return p
}

func norm(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

// IPFor returns the fake address for name, assigning one if needed.
func (p *Pool) IPFor(name string) netip.Addr {
	name = norm(name)
	p.mu.Lock()
	defer p.mu.Unlock()
	if ip, ok := p.byName[name]; ok {
		return u32(ip)
	}
	ip := p.first + p.next
	p.next = (p.next + 1) % p.size
	if old, ok := p.byIP[ip]; ok {
		delete(p.byName, old)
	}
	p.byIP[ip] = name
	p.byName[name] = ip
	p.dirty = true
	return u32(ip)
}

// Name returns the name a fake address stands for.
func (p *Pool) Name(ip netip.Addr) (string, bool) {
	if !ip.Is4() || !Network.Contains(ip) {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	n, ok := p.byIP[binary.BigEndian.Uint32(ip.AsSlice())]
	return n, ok
}

func u32(v uint32) netip.Addr {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return netip.AddrFrom4(b)
}

// Server answers DNS queries.
type Server struct {
	Pool *Pool
	// Real resolves a query for real (for names that must not get a fake
	// address and for record types other than A/AAAA). nil answers those
	// with an empty reply.
	Real func(query []byte) ([]byte, error)
	// Exclude reports names that get real answers: local names, and
	// anything else the caller decides.
	Exclude func(name string) bool
	// TTL of fake answers, in seconds. Short, so a stale fake address is
	// never used long after the pool reuses it.
	TTL uint32
}

// Record types.
const (
	typeA     = 1
	typePTR   = 12
	typeAAAA  = 28
	typeSVCB  = 64
	typeHTTPS = 65
)

var errBadQuery = errors.New("malformed DNS query")

// DefaultExclude keeps local and single-label names off fake addresses.
func DefaultExclude(name string) bool {
	n := norm(name)
	return !strings.Contains(n, ".") || n == "localhost" || strings.HasSuffix(n, ".local") ||
		strings.HasSuffix(n, ".localhost") || strings.HasSuffix(n, ".lan") || strings.HasSuffix(n, ".home.arpa") ||
		strings.HasSuffix(n, ".in-addr.arpa") && !strings.HasSuffix(n, ".18.198.in-addr.arpa") && !strings.HasSuffix(n, ".19.198.in-addr.arpa") ||
		strings.HasSuffix(n, ".ip6.arpa")
}

// Handle answers one query message.
func (s *Server) Handle(q []byte) ([]byte, error) {
	if len(q) < 12 {
		return nil, errBadQuery
	}
	if q[2]&0x80 != 0 || binary.BigEndian.Uint16(q[4:]) != 1 {
		return nil, errBadQuery // a response, or not exactly one question
	}
	name, end, err := readName(q, 12)
	if err != nil || end+4 > len(q) {
		return nil, errBadQuery
	}
	qtype := binary.BigEndian.Uint16(q[end:])
	question := q[12 : end+4]

	exclude := s.Exclude
	if exclude == nil {
		exclude = DefaultExclude
	}
	if qtype == typePTR {
		if ip, ok := ptrAddr(name); ok {
			if real, ok := s.Pool.Name(ip); ok {
				return reply(q, question, 0, ptrRecord(real, s.ttl())), nil
			}
		}
	}
	if exclude(name) || (qtype != typeA && qtype != typeAAAA && qtype != typeHTTPS && qtype != typeSVCB) {
		if s.Real != nil {
			if r, err := s.Real(q); err == nil {
				return r, nil
			}
			return reply(q, question, 2, nil), nil // SERVFAIL
		}
		return reply(q, question, 0, nil), nil
	}
	switch qtype {
	case typeA:
		ip := s.Pool.IPFor(name)
		rr := make([]byte, 0, 16)
		rr = append(rr, 0xc0, 12) // name: pointer to the question
		rr = binary.BigEndian.AppendUint16(rr, typeA)
		rr = binary.BigEndian.AppendUint16(rr, 1)
		rr = binary.BigEndian.AppendUint32(rr, s.ttl())
		rr = binary.BigEndian.AppendUint16(rr, 4)
		rr = append(rr, ip.AsSlice()...)
		return reply(q, question, 0, [][]byte{rr}), nil
	default:
		// No IPv6 or HTTPS records: the application falls back to the fake
		// IPv4 address, so the connection comes through the TUN with its name.
		return reply(q, question, 0, nil), nil
	}
}

func (s *Server) ttl() uint32 {
	if s.TTL == 0 {
		return 1
	}
	return s.TTL
}

// reply builds a response to q with the given answers.
func reply(q, question []byte, rcode byte, answers [][]byte) []byte {
	r := make([]byte, 12, 12+len(question)+64)
	copy(r, q[:2])                     // id
	r[2] = 0x80 | (q[2] & 0x79) | 0x04 // QR, opcode, AA, RD copied
	r[3] = 0x80 | rcode                // RA
	binary.BigEndian.PutUint16(r[4:], 1)
	binary.BigEndian.PutUint16(r[6:], uint16(len(answers)))
	r = append(r, question...)
	for _, a := range answers {
		r = append(r, a...)
	}
	return r
}

func ptrRecord(name string, ttl uint32) [][]byte {
	rr := []byte{0xc0, 12}
	rr = binary.BigEndian.AppendUint16(rr, typePTR)
	rr = binary.BigEndian.AppendUint16(rr, 1)
	rr = binary.BigEndian.AppendUint32(rr, ttl)
	enc := encodeName(name)
	rr = binary.BigEndian.AppendUint16(rr, uint16(len(enc)))
	return [][]byte{append(rr, enc...)}
}

func encodeName(name string) []byte {
	var b []byte
	for _, l := range strings.Split(norm(name), ".") {
		if l == "" {
			continue
		}
		b = append(b, byte(len(l)))
		b = append(b, l...)
	}
	return append(b, 0)
}

// readName reads an uncompressed question name at off.
func readName(m []byte, off int) (string, int, error) {
	var labels []string
	for {
		if off >= len(m) {
			return "", 0, errBadQuery
		}
		l := int(m[off])
		off++
		if l == 0 {
			break
		}
		if l > 63 || off+l > len(m) {
			return "", 0, errBadQuery
		}
		labels = append(labels, string(m[off:off+l]))
		off += l
	}
	return strings.Join(labels, "."), off, nil
}

// ptrAddr turns d.c.b.a.in-addr.arpa into a.b.c.d.
func ptrAddr(name string) (netip.Addr, bool) {
	n := norm(name)
	rest, ok := strings.CutSuffix(n, ".in-addr.arpa")
	if !ok {
		return netip.Addr{}, false
	}
	p := strings.Split(rest, ".")
	if len(p) != 4 {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(p[3] + "." + p[2] + "." + p[1] + "." + p[0])
	return ip, err == nil
}

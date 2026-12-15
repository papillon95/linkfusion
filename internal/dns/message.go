// Package dns is a small stub resolver that sends its queries over a chosen
// network link, as plain DNS (UDP with TCP fallback) or DNS over HTTPS.
package dns

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
)

// Query types.
const (
	TypeA    uint16 = 1
	TypeAAAA uint16 = 28
)

// buildQuery returns a DNS query for name with recursion desired.
func buildQuery(id uint16, name string, qtype uint16) ([]byte, error) {
	name = strings.TrimSuffix(name, ".")
	if name == "" || len(name) > 253 {
		return nil, fmt.Errorf("invalid name %q", name)
	}
	b := make([]byte, 12, 12+len(name)+6)
	binary.BigEndian.PutUint16(b[0:], id)
	b[2] = 0x01                          // RD
	binary.BigEndian.PutUint16(b[4:], 1) // QDCOUNT
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 {
			return nil, fmt.Errorf("invalid name %q", name)
		}
		b = append(b, byte(len(label)))
		b = append(b, label...)
	}
	b = append(b, 0)
	b = binary.BigEndian.AppendUint16(b, qtype)
	b = binary.BigEndian.AppendUint16(b, 1) // IN
	return b, nil
}

// response is the part of a DNS reply the resolver needs.
type response struct {
	id        uint16
	rcode     int
	truncated bool
	ips       []net.IP
	ttl       uint32 // smallest TTL among the address records
}

var errShort = errors.New("dns: short message")

// parseResponse reads the A and AAAA records of the answer section,
// following no CNAMEs itself (recursive servers include the chain).
func parseResponse(m []byte, qtype uint16) (response, error) {
	var r response
	if len(m) < 12 {
		return r, errShort
	}
	r.id = binary.BigEndian.Uint16(m[0:])
	flags := binary.BigEndian.Uint16(m[2:])
	if flags&0x8000 == 0 {
		return r, errors.New("dns: not a response")
	}
	r.truncated = flags&0x0200 != 0
	r.rcode = int(flags & 0x000f)
	qd := int(binary.BigEndian.Uint16(m[4:]))
	an := int(binary.BigEndian.Uint16(m[6:]))
	off := 12
	var err error
	for i := 0; i < qd; i++ {
		if off, err = skipName(m, off); err != nil {
			return r, err
		}
		off += 4
	}
	r.ttl = ^uint32(0)
	for i := 0; i < an; i++ {
		if off, err = skipName(m, off); err != nil {
			return r, err
		}
		if off+10 > len(m) {
			return r, errShort
		}
		typ := binary.BigEndian.Uint16(m[off:])
		ttl := binary.BigEndian.Uint32(m[off+4:])
		rdlen := int(binary.BigEndian.Uint16(m[off+8:]))
		off += 10
		if off+rdlen > len(m) {
			return r, errShort
		}
		rd := m[off : off+rdlen]
		off += rdlen
		if typ != qtype {
			continue
		}
		switch {
		case typ == TypeA && rdlen == 4:
			r.ips = append(r.ips, net.IP(append([]byte(nil), rd...)))
		case typ == TypeAAAA && rdlen == 16:
			r.ips = append(r.ips, net.IP(append([]byte(nil), rd...)))
		default:
			continue
		}
		if ttl < r.ttl {
			r.ttl = ttl
		}
	}
	if len(r.ips) == 0 {
		r.ttl = 0
	}
	return r, nil
}

// skipName returns the offset just past the (possibly compressed) name at off.
func skipName(m []byte, off int) (int, error) {
	for {
		if off >= len(m) {
			return 0, errShort
		}
		l := int(m[off])
		switch {
		case l == 0:
			return off + 1, nil
		case l&0xc0 == 0xc0:
			if off+2 > len(m) {
				return 0, errShort
			}
			return off + 2, nil
		case l&0xc0 != 0:
			return 0, errors.New("dns: bad label")
		default:
			off += 1 + l
		}
	}
}

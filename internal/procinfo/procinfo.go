// Package procinfo finds which local process owns a TCP connection to one
// of LinkFusion's proxy ports.
package procinfo

import (
	"errors"
	"net"
	"sync"
	"time"
)

// Process is the owner of a connection.
type Process struct {
	PID  int
	Path string // full executable path when known
	Name string // executable base name
}

// ErrNotFound means no process owns a socket with those ports (it may have
// closed already, or belong to another user).
var ErrNotFound = errors.New("procinfo: owner not found")

// ErrUnsupported means this build cannot look processes up.
var ErrUnsupported = errors.New("procinfo: not supported in this build")

// Finder caches lookups for a short time; one app opening many connections
// costs one table scan per client port.
type Finder struct {
	mu    sync.Mutex
	cache map[cacheKey]cacheEntry
	ttl   time.Duration
	look  func(client, server *net.TCPAddr) (Process, error)
}

type cacheKey struct{ clientPort, serverPort int }

type cacheEntry struct {
	p       Process
	err     error
	expires time.Time
}

// NewFinder returns a Finder using the platform lookup.
func NewFinder() *Finder {
	return &Finder{cache: map[cacheKey]cacheEntry{}, ttl: 10 * time.Second, look: lookupTCP}
}

// tunNet holds the virtual interface's address: connections captured by
// the TUN come from there and belong to programs on this machine.
var tunNet = &net.IPNet{IP: net.IPv4(198, 18, 0, 0), Mask: net.CIDRMask(15, 32)}

// Lookup returns the process on the client side of a connection that our
// proxy accepted: client is the connection's remote address, server its
// local address (for a TUN connection, the address the program dialled).
// Only clients on this machine are looked up.
func (f *Finder) Lookup(client, server net.Addr) (Process, error) {
	c, ok1 := client.(*net.TCPAddr)
	s, ok2 := server.(*net.TCPAddr)
	if !ok1 || !ok2 {
		return Process{}, ErrNotFound
	}
	if !c.IP.IsLoopback() && !tunNet.Contains(c.IP) {
		return Process{}, ErrNotFound // another machine using our proxy
	}
	k := cacheKey{c.Port, s.Port}
	now := time.Now()
	f.mu.Lock()
	if e, ok := f.cache[k]; ok && now.Before(e.expires) {
		f.mu.Unlock()
		return e.p, e.err
	}
	f.mu.Unlock()
	p, err := f.look(c, s)
	f.mu.Lock()
	if len(f.cache) > 2048 {
		for key, e := range f.cache {
			if now.After(e.expires) {
				delete(f.cache, key)
			}
		}
	}
	f.cache[k] = cacheEntry{p, err, now.Add(f.ttl)}
	f.mu.Unlock()
	return p, err
}

// Supported reports whether this build can look processes up.
func (f *Finder) Supported() bool {
	_, err := f.look(&net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1})
	return !errors.Is(err, ErrUnsupported)
}

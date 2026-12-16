package dns

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Dialer opens connections over one link ("udp" or "tcp" to an IP:port).
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

// Config chooses how a link resolves names.
type Config struct {
	// Servers are plain DNS servers (IP or IP:port) used over this link.
	Servers []string
	// DoH URLs, e.g. https://223.5.5.5/dns-query. When set, plain DNS is not
	// used at all: a failed DoH query never falls back to cleartext.
	DoH []string
	// WantIPv6 also asks for AAAA records.
	WantIPv6 bool
	Timeout  time.Duration
}

// Resolver resolves names over one link and caches the answers.
type Resolver struct {
	cfg  Config
	dial Dialer
	doh  *http.Client

	mu    sync.Mutex
	cache map[string]cacheEntry
}

type cacheEntry struct {
	ips     []net.IP
	expires time.Time
	err     error // the servers did not answer: fail fast until expires
}

const (
	minTTL = 10 * time.Second
	maxTTL = 10 * time.Minute
	negTTL = 5 * time.Second
	// failTTL: after the link's DNS servers failed to answer, further
	// names fail at once for this long instead of each waiting for the
	// timeout, so connections go to another link without delay.
	failTTL = 5 * time.Second
)

// New returns a resolver whose queries all go through dial.
func New(cfg Config, dial Dialer) *Resolver {
	if cfg.Timeout == 0 {
		cfg.Timeout = 3 * time.Second
	}
	for i, s := range cfg.Servers {
		if _, _, err := net.SplitHostPort(s); err != nil {
			cfg.Servers[i] = net.JoinHostPort(s, "53")
		}
	}
	r := &Resolver{cfg: cfg, dial: dial, cache: map[string]cacheEntry{}}
	if len(cfg.DoH) > 0 {
		r.doh = &http.Client{
			Timeout: cfg.Timeout + 2*time.Second,
			Transport: &http.Transport{
				Proxy:             nil,
				DialContext:       func(ctx context.Context, network, addr string) (net.Conn, error) { return dial(ctx, "tcp", addr) },
				ForceAttemptHTTP2: true,
				MaxIdleConns:      4,
				IdleConnTimeout:   60 * time.Second,
			},
		}
	}
	return r
}

// Mode describes where queries go, for logs.
func (r *Resolver) Mode() string {
	if r.doh != nil {
		return "DoH " + strings.Join(r.cfg.DoH, ", ")
	}
	return "DNS " + strings.Join(r.servers(), ", ")
}

// failKey is the cache entry that records failing servers (not a valid name).
const failKey = " failing"

func (r *Resolver) servers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cfg.Servers
}

// Servers returns the plain DNS servers in use (host:port).
func (r *Resolver) Servers() []string { return r.servers() }

// SetServers replaces the plain DNS servers, for example after the network
// handed out new ones, and forgets cached answers from the old ones.
func (r *Resolver) SetServers(servers []string) {
	norm := make([]string, 0, len(servers))
	for _, s := range servers {
		if _, _, err := net.SplitHostPort(s); err != nil {
			s = net.JoinHostPort(s, "53")
		}
		norm = append(norm, s)
	}
	r.mu.Lock()
	r.cfg.Servers = norm
	r.cache = map[string]cacheEntry{}
	r.mu.Unlock()
}

// LookupIP returns the addresses of host, IPv4 first.
func (r *Resolver) LookupIP(ctx context.Context, host string) ([]net.IP, error) {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip := net.ParseIP(host); ip != nil {
		return []net.IP{ip}, nil
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return []net.IP{net.IPv4(127, 0, 0, 1)}, nil
	}
	now := time.Now()
	r.mu.Lock()
	if e, ok := r.cache[failKey]; ok && now.Before(e.expires) {
		r.mu.Unlock()
		return nil, e.err
	}
	if e, ok := r.cache[host]; ok && now.Before(e.expires) {
		r.mu.Unlock()
		if len(e.ips) == 0 {
			return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
		}
		return e.ips, nil
	}
	r.mu.Unlock()

	type result struct {
		resp response
		err  error
	}
	types := []uint16{TypeA}
	if r.cfg.WantIPv6 {
		types = append(types, TypeAAAA)
	}
	results := make([]result, len(types))
	var wg sync.WaitGroup
	for i, t := range types {
		wg.Add(1)
		go func(i int, t uint16) {
			defer wg.Done()
			resp, err := r.query(ctx, host, t)
			results[i] = result{resp, err}
		}(i, t)
	}
	wg.Wait()

	var ips []net.IP
	ttl := ^uint32(0)
	var firstErr error
	nx := false
	for _, res := range results {
		if res.err != nil {
			if firstErr == nil {
				firstErr = res.err
			}
			continue
		}
		if res.resp.rcode == 3 {
			nx = true
		}
		ips = append(ips, res.resp.ips...)
		if len(res.resp.ips) > 0 && res.resp.ttl < ttl {
			ttl = res.resp.ttl
		}
	}
	if len(ips) == 0 {
		if firstErr != nil && !nx {
			if ctx.Err() == nil {
				r.mu.Lock()
				r.cache[failKey] = cacheEntry{expires: time.Now().Add(failTTL), err: firstErr}
				r.mu.Unlock()
			}
			return nil, firstErr
		}
		r.put(host, nil, negTTL)
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	d := time.Duration(ttl) * time.Second
	if d < minTTL {
		d = minTTL
	} else if d > maxTTL {
		d = maxTTL
	}
	r.put(host, ips, d)
	return ips, nil
}

func (r *Resolver) put(host string, ips []net.IP, d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cache) > 4096 {
		now := time.Now()
		for k, e := range r.cache {
			if now.After(e.expires) {
				delete(r.cache, k)
			}
		}
	}
	r.cache[host] = cacheEntry{ips: ips, expires: time.Now().Add(d)}
}

func (r *Resolver) query(ctx context.Context, host string, qtype uint16) (response, error) {
	var idb [2]byte
	rand.Read(idb[:])
	id := binary.BigEndian.Uint16(idb[:])
	if r.doh != nil {
		q, err := buildQuery(0, host, qtype) // RFC 8484: ID 0 for cacheability
		if err != nil {
			return response{}, err
		}
		var lastErr error
		for _, u := range r.cfg.DoH {
			resp, err := r.dohQuery(ctx, u, q, qtype)
			if err == nil {
				return resp, nil
			}
			lastErr = err
		}
		return response{}, lastErr
	}
	q, err := buildQuery(id, host, qtype)
	if err != nil {
		return response{}, err
	}
	servers := r.servers()
	if len(servers) == 0 {
		return response{}, errors.New("dns: no servers configured")
	}
	var lastErr error
	for _, srv := range servers {
		resp, err := r.udpQuery(ctx, srv, q, id, qtype)
		if err == nil && resp.truncated {
			resp, err = r.tcpQuery(ctx, srv, q, id, qtype)
		}
		if err == nil && (resp.rcode == 0 || resp.rcode == 3) {
			return resp, nil
		}
		if err == nil {
			err = fmt.Errorf("dns: %s answered rcode %d", srv, resp.rcode)
		}
		lastErr = err
		if ctx.Err() != nil {
			break
		}
	}
	return response{}, lastErr
}

func (r *Resolver) udpQuery(ctx context.Context, srv string, q []byte, id, qtype uint16) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	c, err := r.dial(ctx, "udp", srv)
	if err != nil {
		return response{}, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	buf := make([]byte, 1500)
	for attempt := 0; attempt < 2; attempt++ {
		if _, err := c.Write(q); err != nil {
			return response{}, err
		}
		c.SetReadDeadline(time.Now().Add(r.cfg.Timeout / 2))
		for {
			n, err := c.Read(buf)
			if err != nil {
				break // timeout: resend once
			}
			resp, err := parseResponse(buf[:n], qtype)
			if err != nil || resp.id != id {
				continue // stray or spoofed packet
			}
			return resp, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return response{}, fmt.Errorf("dns: %s did not answer", srv)
}

func (r *Resolver) tcpQuery(ctx context.Context, srv string, q []byte, id, qtype uint16) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	c, err := r.dial(ctx, "tcp", srv)
	if err != nil {
		return response{}, err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	msg := binary.BigEndian.AppendUint16(nil, uint16(len(q)))
	if _, err := c.Write(append(msg, q...)); err != nil {
		return response{}, err
	}
	var l [2]byte
	if _, err := io.ReadFull(c, l[:]); err != nil {
		return response{}, err
	}
	m := make([]byte, binary.BigEndian.Uint16(l[:]))
	if _, err := io.ReadFull(c, m); err != nil {
		return response{}, err
	}
	resp, err := parseResponse(m, qtype)
	if err == nil && resp.id != id {
		err = errors.New("dns: id mismatch")
	}
	return resp, err
}

func (r *Resolver) dohQuery(ctx context.Context, url string, q []byte, qtype uint16) (response, error) {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(q))
	if err != nil {
		return response{}, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("Accept", "application/dns-message")
	resp, err := r.doh.Do(req)
	if err != nil {
		return response{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return response{}, fmt.Errorf("doh: %s returned %s", url, resp.Status)
	}
	m, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
	if err != nil {
		return response{}, err
	}
	return parseResponse(m, qtype)
}

// Package proxy serves the local SOCKS5 and HTTP proxy ports.
package proxy

import (
	"context"
	"io"
	"net"
	"net/netip"
	"sync"
)

// Dialer opens outbound connections; the engine's Scheduler and a plain
// *net.Dialer both satisfy it.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// relay copies both ways until both directions finish. A clean EOF on one
// side half-closes the other; an error tears both down.
func relay(a, b net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	cp := func(dst, src net.Conn) {
		defer wg.Done()
		_, err := io.Copy(dst, src)
		if err != nil {
			a.Close()
			b.Close()
			return
		}
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		} else {
			dst.Close()
		}
	}
	go cp(a, b)
	go cp(b, a)
	wg.Wait()
}

type sourceKey struct{}

// Source is the accepted client connection a request came in on.
type Source struct {
	Client net.Addr // the application's end
	Server net.Addr // our listening end
}

// WithSource records the client connection in ctx for the router.
func WithSource(ctx context.Context, client, server net.Addr) context.Context {
	return context.WithValue(ctx, sourceKey{}, Source{client, server})
}

// SourceFrom returns the client connection recorded by WithSource.
func SourceFrom(ctx context.Context) (Source, bool) {
	s, ok := ctx.Value(sourceKey{}).(Source)
	return s, ok
}

// UDPDialer opens UDP sessions for SOCKS5 UDP ASSOCIATE. The first target
// decides which link the session uses.
type UDPDialer interface {
	OpenUDP(ctx context.Context, firstTarget string) (UDPSession, error)
}

// UDPSession sends datagrams to host:port targets over one link.
type UDPSession interface {
	WriteTo(p []byte, host string, port int) (int, error)
	ReadFrom(p []byte) (int, netip.AddrPort, error)
	Close() error
}

// Relay copies between a and b both ways until both directions finish,
// then returns; the caller closes both.
func Relay(a, b net.Conn) { relay(a, b) }

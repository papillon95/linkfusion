package proxy

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

// HTTP is an HTTP/1.1 forward proxy: CONNECT tunnels for HTTPS and
// absolute-form requests for plain HTTP.
type HTTP struct {
	Dialer      Dialer
	Log         *slog.Logger
	DialTimeout time.Duration
	transport   *http.Transport
}

// Serve accepts connections on ln until it is closed.
func (p *HTTP) Serve(ln net.Listener) error {
	if p.Log == nil {
		p.Log = slog.Default()
	}
	if p.DialTimeout == 0 {
		p.DialTimeout = 20 * time.Second // three links × 6 s, see engine.attemptTimeout
	}
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           p.Dialer.DialContext,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
	}
	srv := &http.Server{Handler: p, ReadHeaderTimeout: 10 * time.Second}
	err := srv.Serve(ln)
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (p *HTTP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if client, err := net.ResolveTCPAddr("tcp", r.RemoteAddr); err == nil {
		server, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
		r = r.WithContext(WithSource(r.Context(), client, server))
	}
	if r.Method == http.MethodConnect {
		p.connect(w, r)
		return
	}
	if !r.URL.IsAbs() || r.URL.Scheme != "http" {
		http.Error(w, "LinkFusion is a proxy: send an absolute http:// URL or use CONNECT", http.StatusBadRequest)
		return
	}
	out := r.Clone(r.Context())
	out.RequestURI = ""
	removeHopHeaders(out.Header)
	resp, err := p.transport.RoundTrip(out)
	if err != nil {
		p.Log.Debug("http forward", "url", r.URL.String(), "err", err)
		http.Error(w, "upstream: "+err.Error(), statusFor(err))
		return
	}
	defer resp.Body.Close()
	removeHopHeaders(resp.Header)
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func (p *HTTP) connect(w http.ResponseWriter, r *http.Request) {
	target := r.Host
	if _, _, err := net.SplitHostPort(target); err != nil {
		target = net.JoinHostPort(target, "443")
	}
	ctx, cancel := context.WithTimeout(r.Context(), p.DialTimeout)
	out, err := p.Dialer.DialContext(ctx, "tcp", target)
	cancel()
	if err != nil {
		p.Log.Debug("http connect", "target", target, "err", err)
		http.Error(w, "upstream: "+err.Error(), statusFor(err))
		return
	}
	defer out.Close()
	c, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "hijack unsupported", http.StatusInternalServerError)
		return
	}
	defer c.Close()
	if _, err := c.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n")); err != nil {
		return
	}
	// Bytes the client sent right after its CONNECT may sit in the reader.
	if n := buf.Reader.Buffered(); n > 0 {
		early, _ := buf.Reader.Peek(n)
		if _, err := out.Write(early); err != nil {
			return
		}
	}
	relay(c, out)
}

var hopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

func removeHopHeaders(h http.Header) {
	for _, f := range h.Values("Connection") {
		for _, name := range strings.Split(f, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

func statusFor(err error) int {
	if errors.Is(err, ErrRejected) {
		return http.StatusForbidden
	}
	return http.StatusBadGateway
}

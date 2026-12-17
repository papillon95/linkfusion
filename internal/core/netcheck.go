package core

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"linkfusion/internal/engine"
)

// LinkCheck is what LinkFusion learned about one network by reaching out
// through it: its public address (two networks with the same one share one
// broadband line, so they cannot add up) and whether it first wants a login
// in the browser.
type LinkCheck struct {
	ExitIP  string    `json:"exitIp,omitempty"`
	Captive bool      `json:"captive,omitempty"` // needs a web login; kept out of use until then
	Login   string    `json:"login,omitempty"`   // host of the login page, when it redirected there
	At      time.Time `json:"at"`
}

const (
	recheckEvery   = 10 * time.Minute
	recheckCaptive = 15 * time.Second
	recheckFailed  = time.Minute
)

// Endpoints for the checks; replaced in tests.
var (
	exitIPURLs = []string{
		"https://1.1.1.1/cdn-cgi/trace",
		"https://[2606:4700:4700::1111]/cdn-cgi/trace",
		"https://myip.ipip.net",
		"https://api.ipify.org",
	}
	// Plain-HTTP pages with known content. A network that needs a login
	// answers them with its own page or a redirect instead.
	captiveURLs = []struct{ url, want string }{
		{"http://captive.apple.com/hotspot-detect.html", "Success"},
		{"http://www.msftconnecttest.com/connecttest.txt", "Microsoft Connect Test"},
	}
)

type checker struct {
	mu      sync.Mutex
	results map[string]LinkCheck // by outbound key
	running map[string]bool
}

func (k *checker) snapshot(outs map[string]*engine.NICOutbound) map[string]LinkCheck {
	k.mu.Lock()
	defer k.mu.Unlock()
	m := map[string]LinkCheck{}
	for name, ob := range outs {
		if r, ok := k.results[ob.Key()]; ok {
			m[name] = r
		}
	}
	return m
}

// checkLinks starts checks for the links that need one. It never blocks.
func (c *Core) checkLinks(ctx context.Context) {
	c.mu.Lock()
	outs := make(map[string]*engine.NICOutbound, len(c.outs))
	for n, o := range c.outs {
		outs[n] = o
	}
	c.mu.Unlock()
	k := &c.checks
	now := time.Now()
	k.mu.Lock()
	if k.results == nil {
		k.results, k.running = map[string]LinkCheck{}, map[string]bool{}
	}
	keys := map[string]bool{}
	for name, ob := range outs {
		key := ob.Key()
		keys[key] = true
		r, ok := k.results[key]
		every := recheckEvery
		switch {
		case r.Captive:
			every = recheckCaptive
		case ok && r.ExitIP == "":
			every = recheckFailed
		}
		if k.running[key] || (ok && now.Sub(r.At) < every) {
			continue
		}
		k.running[key] = true
		go func(name, key string, ob *engine.NICOutbound) {
			r := checkLink(ctx, ob)
			k.mu.Lock()
			delete(k.running, key)
			old, had := k.results[key]
			k.results[key] = r
			k.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			c.mu.Lock()
			cur := c.outs[name]
			c.mu.Unlock()
			if cur == nil || cur.Key() != key {
				return // the link changed while it was checked: its own check decides
			}
			hosts := []string{"captive.apple.com", "www.msftconnecttest.com", "msftconnecttest.com"}
			if r.Login != "" {
				hosts = append(hosts, r.Login)
			}
			c.Sched.SetBlocked(name, r.Captive, hosts...)
			if r.Captive && !old.Captive {
				c.log.Warn("this network needs a login in the browser first; it is not used until then", "link", name)
			} else if old.Captive && !r.Captive {
				c.log.Info("network login done; the link is used again", "link", name)
			}
			if r.ExitIP != "" && (!had || old.ExitIP != r.ExitIP) {
				c.log.Info("link public address", "link", name, "ip", r.ExitIP)
			}
		}(name, key, ob)
	}
	for key := range k.results { // forget links that are gone
		if !keys[key] && !k.running[key] {
			delete(k.results, key)
		}
	}
	k.mu.Unlock()
}

var ipRe = regexp.MustCompile(`\b(\d{1,3}(?:\.\d{1,3}){3}|[0-9a-fA-F:]*:[0-9a-fA-F:]+)\b`)

type dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// checkTLS is the TLS configuration of the checks; replaced in tests.
var checkTLS *tls.Config

func checkLink(ctx context.Context, ob dialer) LinkCheck {
	r := LinkCheck{}
	defer func() { r.At = time.Now() }() // rechecks count from the end of a check
	tr := &http.Transport{
		Proxy:             nil,
		DialContext:       ob.DialContext,
		TLSNextProto:      map[string]func(string, *tls.Conn) http.RoundTripper{},
		DisableKeepAlives: true,
		TLSClientConfig:   checkTLS,
	}
	defer tr.CloseIdleConnections()
	cl := &http.Client{Transport: tr, Timeout: 6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	type answer struct {
		code     int
		body     string
		location string
	}
	get := func(ctx context.Context, u string) (answer, error) {
		req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
		if err != nil {
			return answer{}, err
		}
		resp, err := cl.Do(req)
		if err != nil {
			return answer{}, err
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
		if err != nil {
			return answer{}, err // cut off: a slow network, not a login page
		}
		return answer{resp.StatusCode, string(b), resp.Header.Get("Location")}, nil
	}

	// The login-page check runs alongside the HTTPS ones, so a network that
	// needs a login is found in seconds, not after every HTTPS attempt timed
	// out. It decides only if HTTPS gets nowhere.
	type portal struct {
		captive bool
		login   string
	}
	pctx, stop := context.WithCancel(ctx)
	defer stop()
	pch := make(chan portal, 1)
	go func() {
		var p portal
		ok := false
		for _, c := range captiveURLs {
			a, err := get(pctx, c.url)
			if err != nil {
				continue
			}
			switch {
			case a.code == 200 && strings.Contains(a.body, c.want):
				ok = true
			case a.code >= 300 && a.code < 400:
				p.captive = true // sent elsewhere: to a login page
				if u, err := url.Parse(a.location); err == nil && u.Hostname() != "" {
					p.login = u.Hostname()
				}
			case a.code == 200:
				p.captive = true // its own page instead of the expected text
			}
			// Other answers (4xx, 5xx from a proxy or overloaded cache)
			// say nothing about a login.
		}
		if ok {
			p = portal{}
		}
		pch <- p
	}()

	for _, u := range exitIPURLs {
		a, err := get(ctx, u)
		if err != nil || a.code != 200 {
			continue
		}
		if ip := parseIP(a.body); ip != "" {
			r.ExitIP = ip
			return r // HTTPS works, so no login page is in the way
		}
	}
	select {
	case p := <-pch:
		r.Captive, r.Login = p.captive, p.login
	case <-ctx.Done():
	}
	return r
}

func parseIP(body string) string {
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		if v, found := strings.CutPrefix(sc.Text(), "ip="); found {
			if net.ParseIP(strings.TrimSpace(v)) != nil {
				return strings.TrimSpace(v)
			}
		}
	}
	for _, m := range ipRe.FindAllString(body, -1) {
		if ip := net.ParseIP(m); ip != nil && !ip.IsLoopback() && !ip.IsUnspecified() {
			return m
		}
	}
	return ""
}

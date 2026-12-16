// Package diag checks the health of each link ("网络体检") and writes a
// diagnostic report a teammate can send when something does not work.
package diag

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"linkfusion/internal/engine"
	"linkfusion/internal/nic"
	"linkfusion/internal/speedsrc"
)

// Options controls a health check.
type Options struct {
	Interfaces []string                    // empty: every usable interface
	DNS        engine.DNSOptions           // how each link resolves names
	Probes     int                         // TCP connects per target (default 5)
	Targets    []string                    // TCP probe targets (default 1.1.1.1:443, 223.5.5.5:443)
	Bind       bool                        // download through each link and check its byte counter
	BindURL    string                      // what to download for the bind check
	BindURLs   []string                    // or several, tried in turn (default: speedsrc.Sources)
	BindBytes  int64                       // how much of it
	Extra      func(*Report)               // adds checks that need the caller's state
	outbound   func(nic.Interface) linkOut // tests
	counters   func(name string) (uint64, error)
	gateway    func(name string) string
	discover   func(only []string) ([]nic.Interface, error)
}

// linkOut is what a check needs from a link.
type linkOut interface {
	Name() string
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
	LookupIP(ctx context.Context, host string) ([]net.IP, error)
}

// Link is the result for one link.
type Link struct {
	Name       string   `json:"name"`
	IPv4       string   `json:"ipv4,omitempty"`
	IPv6       string   `json:"ipv6,omitempty"`
	Gateway    string   `json:"gateway,omitempty"`
	DNSServers []string `json:"dnsServers,omitempty"`

	Sent    int     `json:"sent"`
	Lost    int     `json:"lost"`
	Loss    float64 `json:"loss"`   // percent
	RTTMin  float64 `json:"rttMin"` // milliseconds
	RTTAvg  float64 `json:"rttAvg"`
	RTTMax  float64 `json:"rttMax"`
	Jitter  float64 `json:"jitter"`
	DNSOK   bool    `json:"dnsOk"`
	DNSTime float64 `json:"dnsTime"` // milliseconds
	DNSErr  string  `json:"dnsError,omitempty"`
	ExitIP  string  `json:"exitIp,omitempty"`
	Colo    string  `json:"colo,omitempty"`

	// Bind is "ok", "failed", "skipped" or "unknown" (counters unreadable
	// or the download failed).
	Bind       string  `json:"bind"`
	BindDetail string  `json:"bindDetail,omitempty"`
	Speed      float64 `json:"speed,omitempty"` // bytes/s of the bind download

	Verdict string  `json:"verdict"` // good | warn | bad
	Issues  []Issue `json:"issues,omitempty"`
}

// Issue is one finding. Code is stable (the UI translates it); Detail is
// English for logs and the command line.
type Issue struct {
	Code   string `json:"code"`
	Level  string `json:"level"` // warn | bad | info
	Detail string `json:"detail"`
}

// Report is a whole health check.
type Report struct {
	Time     time.Time `json:"time"`
	Duration float64   `json:"duration"` // seconds
	OS       string    `json:"os"`
	Links    []Link    `json:"links"`
	Checks   []Issue   `json:"checks,omitempty"` // machine-wide findings
	Verdict  string    `json:"verdict"`
}

// AddCheck records a machine-wide finding.
func (r *Report) AddCheck(code, level, detail string) {
	r.Checks = append(r.Checks, Issue{Code: code, Level: level, Detail: detail})
}

func (l *Link) issue(code, level, format string, a ...any) {
	l.Issues = append(l.Issues, Issue{Code: code, Level: level, Detail: fmt.Sprintf(format, a...)})
}

func (o *Options) fill() {
	if o.Probes <= 0 {
		o.Probes = 5
	}
	if len(o.Targets) == 0 {
		o.Targets = []string{"1.1.1.1:443", "223.5.5.5:443"}
	}
	if len(o.BindURLs) == 0 {
		if o.BindURL != "" {
			o.BindURLs = []string{o.BindURL}
		} else {
			o.BindURLs = speedsrc.Sources // the first that works, see bindCheck
		}
	}
	if o.BindBytes == 0 {
		o.BindBytes = 2_000_000
	}
	if o.DNS.Mode == "" {
		o.DNS = engine.DefaultDNS()
	}
	if o.outbound == nil {
		dns := o.DNS
		o.outbound = func(i nic.Interface) linkOut { return engine.NewNICOutbound(i, dns) }
	}
	if o.counters == nil {
		o.counters = ifaceCounter
	}
	if o.gateway == nil {
		o.gateway = gatewayOf
	}
	if o.discover == nil {
		o.discover = nic.Discover
	}
}

// Run checks every link. It takes about 5–15 seconds.
func Run(ctx context.Context, o Options) Report {
	o.fill()
	start := time.Now()
	r := Report{Time: start, OS: runtime.GOOS + "/" + runtime.GOARCH}
	nics, err := o.discover(o.Interfaces)
	if err != nil && len(nics) == 0 {
		r.AddCheck("no-interfaces", "bad", err.Error())
	}
	r.Links = make([]Link, len(nics))
	outs := make([]linkOut, len(nics))
	var wg sync.WaitGroup
	for i, n := range nics {
		outs[i] = o.outbound(n)
		l := &r.Links[i]
		l.Name = n.Name
		if n.IPv4 != nil {
			l.IPv4 = n.IPv4.String()
		}
		if n.IPv6 != nil {
			l.IPv6 = n.IPv6.String()
		}
		for _, ip := range n.DNSServers() {
			l.DNSServers = append(l.DNSServers, ip.String())
		}
		l.Gateway = o.gateway(n.Name)
		wg.Add(1)
		go func(l *Link, out linkOut) {
			defer wg.Done()
			probe(ctx, l, out, o)
			checkDNS(ctx, l, out)
			exitIP(ctx, l, out)
		}(l, outs[i])
	}
	wg.Wait()
	// One at a time, so each interface's counter sees only its own download.
	for i := range r.Links {
		if o.Bind {
			bindCheck(ctx, &r.Links[i], outs[i], o)
		} else {
			r.Links[i].Bind = "skipped"
		}
		judge(&r.Links[i])
	}
	machineChecks(&r)
	if o.Extra != nil {
		o.Extra(&r)
	}
	r.Verdict = overall(r)
	r.Duration = math.Round(time.Since(start).Seconds()*10) / 10
	return r
}

func ms(d time.Duration) float64 { return math.Round(float64(d)/float64(time.Millisecond)*10) / 10 }

// probe measures latency, loss and jitter with TCP connects: unlike ping
// they need no administrator rights and go out through the bound socket
// exactly as real traffic does.
func probe(ctx context.Context, l *Link, out linkOut, o Options) {
	var rtts []time.Duration
	for i := 0; i < o.Probes; i++ {
		for _, t := range o.Targets {
			l.Sent++
			c, cancel := context.WithTimeout(ctx, 2*time.Second)
			t0 := time.Now()
			conn, err := out.DialContext(c, "tcp", t)
			d := time.Since(t0)
			cancel()
			if err != nil {
				l.Lost++
				continue
			}
			conn.Close()
			rtts = append(rtts, d)
		}
		if i < o.Probes-1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	if l.Sent > 0 {
		l.Loss = math.Round(float64(l.Lost)/float64(l.Sent)*1000) / 10
	}
	if len(rtts) == 0 {
		return
	}
	var sum, jit time.Duration
	mn, mx := rtts[0], rtts[0]
	for i, d := range rtts {
		sum += d
		mn, mx = min(mn, d), max(mx, d)
		if i > 0 {
			diff := d - rtts[i-1]
			if diff < 0 {
				diff = -diff
			}
			jit += diff
		}
	}
	l.RTTMin, l.RTTMax, l.RTTAvg = ms(mn), ms(mx), ms(sum/time.Duration(len(rtts)))
	if len(rtts) > 1 {
		l.Jitter = ms(jit / time.Duration(len(rtts)-1))
	}
}

func checkDNS(ctx context.Context, l *Link, out linkOut) {
	var errs []string
	for _, h := range []string{"www.apple.com", "www.baidu.com"} {
		c, cancel := context.WithTimeout(ctx, 4*time.Second)
		t0 := time.Now()
		ips, err := out.LookupIP(c, h)
		d := time.Since(t0)
		cancel()
		if err == nil && len(ips) > 0 {
			l.DNSOK = true
			if l.DNSTime == 0 || ms(d) < l.DNSTime {
				l.DNSTime = ms(d)
			}
			continue
		}
		if err == nil {
			err = errors.New("no addresses")
		}
		errs = append(errs, h+": "+err.Error())
	}
	if !l.DNSOK {
		l.DNSErr = strings.Join(errs, "; ")
	}
}

func client(out linkOut, timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil, DialContext: out.DialContext}}
}

func exitIP(ctx context.Context, l *Link, out linkOut) {
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://1.1.1.1/cdn-cgi/trace", nil)
	resp, err := client(out, 6*time.Second).Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		k, v, _ := strings.Cut(sc.Text(), "=")
		switch k {
		case "ip":
			l.ExitIP = v
		case "colo":
			l.Colo = v
		}
	}
}

// bindCheck downloads through the link and checks that the interface's
// own receive counter grew by about as much. If binding silently failed
// (the traffic left through another interface), it does not.
func bindCheck(ctx context.Context, l *Link, out linkOut, o Options) {
	before, err := o.counters(l.Name)
	if err != nil {
		l.Bind, l.BindDetail = "unknown", "cannot read interface counters: "+err.Error()
		return
	}
	// Try each server until one delivers: some are slow or blocked from
	// some countries.
	var n int64
	var el time.Duration
	for _, u := range o.BindURLs {
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		t0 := time.Now()
		resp, err := client(out, 20*time.Second).Do(req)
		if err != nil {
			l.Bind, l.BindDetail = "unknown", "test download failed: "+err.Error()
			continue
		}
		n, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, o.BindBytes))
		resp.Body.Close()
		el = time.Since(t0)
		if n >= o.BindBytes/2 {
			break
		}
	}
	if n == 0 && l.Bind == "unknown" {
		return
	}
	after, err := o.counters(l.Name)
	if err != nil {
		l.Bind, l.BindDetail = "unknown", "cannot read interface counters: "+err.Error()
		return
	}
	if el > 0 {
		l.Speed = math.Round(float64(n) / el.Seconds())
	}
	if n < o.BindBytes/2 {
		l.Bind, l.BindDetail = "unknown", fmt.Sprintf("test download stopped after %d bytes", n)
		return
	}
	got := int64(after - before)
	if after < before {
		got = 0
	}
	if got >= n*8/10 {
		l.Bind = "ok"
		l.BindDetail = fmt.Sprintf("downloaded %d bytes, interface received %d", n, got)
	} else {
		l.Bind = "failed"
		l.BindDetail = fmt.Sprintf("downloaded %d bytes but the interface received only %d: traffic left through another interface", n, got)
	}
}

func judge(l *Link) {
	switch {
	case l.Sent > 0 && l.Lost == l.Sent:
		l.issue("unreachable", "bad", "no probe got through (%d sent)", l.Sent)
	case l.Loss >= 20:
		l.issue("high-loss", "bad", "%.0f%% of probes lost", l.Loss)
	case l.Loss > 0:
		l.issue("loss", "warn", "%.0f%% of probes lost", l.Loss)
	}
	if l.RTTAvg > 300 {
		l.issue("high-latency", "warn", "average connect time %.0f ms", l.RTTAvg)
	}
	if l.Jitter > 50 {
		l.issue("high-jitter", "warn", "jitter %.0f ms", l.Jitter)
	}
	if !l.DNSOK && l.Lost < l.Sent {
		l.issue("dns-failed", "bad", "DNS over this link failed: %s", l.DNSErr)
	} else if l.DNSOK && l.DNSTime > 500 {
		l.issue("slow-dns", "warn", "DNS took %.0f ms", l.DNSTime)
	}
	if l.Gateway == "" {
		l.issue("no-gateway", "warn", "no default gateway found for %s", l.Name)
	}
	if l.Bind == "failed" {
		l.issue("bind-failed", "bad", "%s", l.BindDetail)
	}
	l.Verdict = "good"
	for _, i := range l.Issues {
		if i.Level == "bad" {
			l.Verdict = "bad"
			break
		}
		if i.Level == "warn" {
			l.Verdict = "warn"
		}
	}
}

func machineChecks(r *Report) {
	usable := 0
	exits := map[string]bool{}
	for _, l := range r.Links {
		if l.Verdict != "bad" {
			usable++
		}
		if l.ExitIP != "" {
			exits[l.ExitIP] = true
		}
	}
	switch {
	case len(r.Links) == 0:
		r.AddCheck("no-links", "bad", "no usable network interface")
	case usable < 2:
		r.AddCheck("single-link", "warn", fmt.Sprintf("%d of %d links work: nothing to aggregate", usable, len(r.Links)))
	}
	if len(exits) == 1 && usable >= 2 {
		var ip string
		for k := range exits {
			ip = k
		}
		r.AddCheck("same-exit-ip", "info", "every link reaches the Internet as "+ip+": they may share one upstream connection, which then caps the total speed")
	}
}

func overall(r Report) string {
	v := "good"
	all := append([]Issue(nil), r.Checks...)
	for _, l := range r.Links {
		all = append(all, l.Issues...)
	}
	for _, i := range all {
		if i.Level == "bad" {
			return "bad"
		}
		if i.Level == "warn" {
			v = "warn"
		}
	}
	return v
}

// Text renders the report for a terminal.
func (r Report) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "LinkFusion health check  %s  (%s, %.1fs)\n\n", r.Time.Format("2006-01-02 15:04:05"), r.OS, r.Duration)
	for _, l := range r.Links {
		fmt.Fprintf(&b, "%-8s %-5s  %s", l.Name, strings.ToUpper(l.Verdict), l.IPv4)
		if l.Gateway != "" {
			fmt.Fprintf(&b, "  gateway %s", l.Gateway)
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "         latency %.0f/%.0f/%.0f ms (min/avg/max)  jitter %.0f ms  loss %.0f%% (%d/%d)\n",
			l.RTTMin, l.RTTAvg, l.RTTMax, l.Jitter, l.Loss, l.Lost, l.Sent)
		if l.DNSOK {
			fmt.Fprintf(&b, "         DNS ok %.0f ms via %s\n", l.DNSTime, strings.Join(l.DNSServers, ", "))
		} else {
			fmt.Fprintf(&b, "         DNS FAILED: %s\n", l.DNSErr)
		}
		if l.ExitIP != "" {
			fmt.Fprintf(&b, "         exit IP %s (%s)\n", l.ExitIP, l.Colo)
		}
		fmt.Fprintf(&b, "         binding %s", l.Bind)
		if l.Speed > 0 {
			fmt.Fprintf(&b, ", test download %.1f MB/s", l.Speed/1e6)
		}
		if l.BindDetail != "" && l.Bind != "ok" {
			fmt.Fprintf(&b, " (%s)", l.BindDetail)
		}
		b.WriteString("\n")
		for _, i := range l.Issues {
			fmt.Fprintf(&b, "         ! %s\n", i.Detail)
		}
		b.WriteString("\n")
	}
	checks := append([]Issue(nil), r.Checks...)
	sort.SliceStable(checks, func(i, j int) bool { return rank(checks[i].Level) > rank(checks[j].Level) })
	for _, c := range checks {
		fmt.Fprintf(&b, "[%s] %s\n", c.Level, c.Detail)
	}
	fmt.Fprintf(&b, "\nOverall: %s\n", strings.ToUpper(r.Verdict))
	return b.String()
}

func rank(level string) int {
	switch level {
	case "bad":
		return 2
	case "warn":
		return 1
	}
	return 0
}

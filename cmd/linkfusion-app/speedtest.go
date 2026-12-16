package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"linkfusion/internal/engine"
	"linkfusion/internal/nic"
	"linkfusion/internal/speedsrc"
)

// SpeedResult is what the window shows after "测一下". Every number is
// measured: Alone is each network downloading by itself, Rate all of them
// together through LinkFusion, so the window can say how much faster it
// really is.
type SpeedResult struct {
	Bytes   int64       `json:"bytes"`
	Seconds float64     `json:"seconds"`
	Rate    float64     `json:"rate"`            // bytes per second, all networks through LinkFusion
	Alone   []LinkSpeed `json:"alone,omitempty"` // each network by itself, before that
	Parts   []LinkSpeed `json:"parts,omitempty"` // what each network carried in the combined test
	Source  string      `json:"source"`          // where it downloaded from, e.g. "阿里云镜像"
}

// LinkSpeed is one network's measured speed in bytes per second.
type LinkSpeed struct {
	Name string  `json:"name"`
	Rate float64 `json:"rate"`
}

// sourceName names a speed test server for the window.
func sourceName(u string, zh bool) string {
	switch {
	case strings.Contains(u, "cloudflare"):
		return "Cloudflare"
	case strings.Contains(u, "aliyun"):
		return pick(zh, "阿里云镜像", "Alibaba Cloud mirror")
	case strings.Contains(u, "huaweicloud"):
		return pick(zh, "华为云镜像", "Huawei Cloud mirror")
	case strings.Contains(u, "tencent"):
		return pick(zh, "腾讯云镜像", "Tencent Cloud mirror")
	}
	return u
}

// speedTest downloads with several connections at once through
// LinkFusion's own proxy port for about d, the way a download manager or
// Steam would, so the connections are spread over every network. zh picks
// the language of the messages.
func (b *backend) speedTest(ctx context.Context, d time.Duration, zh bool) (SpeedResult, error) {
	st, err := b.Status()
	if err != nil {
		return SpeedResult{}, err
	}
	if !st.Running {
		return SpeedResult{}, errors.New(pick(zh, "LinkFusion 没有在运行", "LinkFusion isn't running"))
	}
	var proxy *url.URL
	switch {
	case st.Socks != "":
		proxy = &url.URL{Scheme: "socks5", Host: st.Socks}
	case st.HTTP != "":
		proxy = &url.URL{Scheme: "http", Host: st.HTTP}
	default:
		return SpeedResult{}, errors.New(pick(zh, "代理端口都关了，请在“设置”里打开 SOCKS5 或 HTTP", "The proxy ports are all off. Turn on SOCKS5 or HTTP in “Settings”."))
	}
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true, TLSNextProto: http1Only()}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	// One server at a time, the fastest first, for every part of the test.
	// (Two servers alternating per connection would line up with the links
	// alternating too, so each network would get a different server and the
	// numbers would compare servers, not networks.) A server that fails or
	// refuses (Cloudflare limits repeated downloads) is swapped for the next.
	srcs := speedsrc.Rank(ctx, client, speedsrc.Sources, 6*time.Second)
	if len(srcs) == 0 {
		return SpeedResult{}, errors.New(pick(zh, "测速服务器都连不上，请检查网络", "Can't reach any speed test server. Please check your network."))
	}
	src := &sourceList{urls: srcs}
	// Each network by itself first, when there is more than one: that is
	// the speed without LinkFusion to compare against.
	var alone []LinkSpeed
	var names2 []string
	for _, l := range st.Links {
		if l.Healthy {
			names2 = append(names2, l.Name)
		}
	}
	if len(names2) > 1 {
		alone = measureAlone(ctx, names2, src, aloneTime)
	}
	before := linkBytes(st.Links)
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	start := time.Now()
	total, firstErr := download(ctx, client, src, 8)
	secs := time.Since(start).Seconds()
	r := SpeedResult{Bytes: total, Seconds: secs, Alone: alone, Source: src.names(zh)}
	if secs > 0 {
		r.Rate = float64(r.Bytes) / secs
		if st2, err := b.Status(); err == nil {
			after := linkBytes(st2.Links)
			for _, l := range st2.Links {
				if n := after[l.Name] - before[l.Name]; before[l.Name] > 0 || n > 0 {
					r.Parts = append(r.Parts, LinkSpeed{l.Name, float64(n) / secs})
				}
			}
		}
	}
	if r.Bytes == 0 && firstErr != nil {
		return r, fmt.Errorf(pick(zh, "测速下载失败：%w", "Speed test download failed: %w"), firstErr)
	}
	return r, nil
}

// aloneTime is how long each network downloads by itself.
const aloneTime = 4 * time.Second

// sourceList is the speed test servers, fastest first; everyone uses the
// current one until it fails.
type sourceList struct {
	urls []string
	cur  atomic.Int32
	used sync.Map // url → true once it delivered data, for the result
}

func (s *sourceList) get() string {
	return s.urls[int(s.cur.Load())%len(s.urls)]
}

// failed moves on from u, unless someone already did.
func (s *sourceList) failed(u string) {
	i := s.cur.Load()
	if s.urls[int(i)%len(s.urls)] == u {
		s.cur.CompareAndSwap(i, i+1)
	}
}

func (s *sourceList) names(zh bool) string {
	var out []string
	for _, u := range s.urls {
		if _, ok := s.used.Load(u); ok {
			out = append(out, sourceName(u, zh))
		}
	}
	return strings.Join(out, pick(zh, "、", ", "))
}

// download fetches from src over conns connections at once until ctx ends
// and returns the bytes received, with the first error if nothing came
// through.
func download(ctx context.Context, client *http.Client, src *sourceList, conns int) (int64, error) {
	var total atomic.Int64
	var firstErr error
	var once sync.Once
	var wg sync.WaitGroup
	for i := 0; i < conns; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			buf := make([]byte, 64<<10)
			for ctx.Err() == nil {
				u := src.get()
				req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
				resp, err := client.Do(req)
				if err == nil && resp.StatusCode != http.StatusOK {
					resp.Body.Close()
					err = fmt.Errorf("%s: HTTP %d", sourceName(u, false), resp.StatusCode)
				}
				if err != nil {
					if ctx.Err() == nil {
						once.Do(func() { firstErr = err })
						src.failed(u)
						time.Sleep(300 * time.Millisecond)
					}
					continue
				}
				var got int64
				for {
					n, err := resp.Body.Read(buf)
					total.Add(int64(n))
					got += int64(n)
					if err != nil {
						if err != io.EOF && got < 1<<20 && ctx.Err() == nil {
							src.failed(u) // cut off almost at once
						}
						break
					}
				}
				resp.Body.Close()
				if got >= 1<<20 {
					src.used.Store(u, true)
				}
			}
		}()
	}
	wg.Wait()
	return total.Load(), firstErr
}

// measureAlone downloads over each named network by itself, one after the
// other, with sockets pinned to that network exactly as LinkFusion's own
// connections are (so it also works while TUN mode is on).
func measureAlone(ctx context.Context, names []string, src *sourceList, d time.Duration) []LinkSpeed {
	nics, _ := nic.Discover(nil)
	var out []LinkSpeed
	for _, name := range names {
		var ifc *nic.Interface
		for i := range nics {
			if nics[i].Name == name {
				ifc = &nics[i]
			}
		}
		if ifc == nil {
			continue
		}
		o := engine.NewNICOutbound(*ifc, engine.DefaultDNS())
		tr := &http.Transport{DialContext: o.DialContext, DisableKeepAlives: true, TLSNextProto: http1Only()}
		c, cancel := context.WithTimeout(ctx, d)
		t0 := time.Now()
		n, _ := download(c, &http.Client{Transport: tr}, src, 8)
		secs := time.Since(t0).Seconds()
		cancel()
		tr.CloseIdleConnections()
		if ctx.Err() != nil {
			break
		}
		out = append(out, LinkSpeed{name, float64(n) / secs})
	}
	return out
}

func linkBytes(ls []engine.LinkStats) map[string]uint64 {
	m := map[string]uint64{}
	for _, l := range ls {
		m[l.Name] = l.RxBytes
	}
	return m
}

// http1Only keeps every request on its own HTTP/1.1 connection, like a
// download manager, in both parts of the test (HTTP/2 would put them all on
// one connection, which can only use one network).
func http1Only() map[string]func(string, *tls.Conn) http.RoundTripper {
	return map[string]func(string, *tls.Conn) http.RoundTripper{}
}

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"linkfusion/internal/speedsrc"
)

// SpeedResult is what the window shows after "测一下".
type SpeedResult struct {
	Bytes   int64   `json:"bytes"`
	Seconds float64 `json:"seconds"`
	Rate    float64 `json:"rate"`   // bytes per second over the whole test
	Source  string  `json:"source"` // where it downloaded from, e.g. "阿里云镜像"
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
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), MaxConnsPerHost: 0, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
	// The two fastest servers from here; connections alternate between them.
	srcs := speedsrc.Rank(ctx, client, speedsrc.Sources, 6*time.Second)
	if len(srcs) == 0 {
		return SpeedResult{}, errors.New(pick(zh, "测速服务器都连不上，请检查网络", "Can't reach any speed test server. Please check your network."))
	}
	if len(srcs) > 2 {
		srcs = srcs[:2]
	}
	var names []string
	for _, u := range srcs {
		names = append(names, sourceName(u, zh))
	}
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	var total atomic.Int64
	var firstErr error
	var once sync.Once
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for ctx.Err() == nil {
				req, _ := http.NewRequestWithContext(ctx, "GET", srcs[i%len(srcs)], nil)
				resp, err := client.Do(req)
				if err != nil {
					if ctx.Err() == nil {
						once.Do(func() { firstErr = err })
						time.Sleep(300 * time.Millisecond)
					}
					continue
				}
				buf := make([]byte, 64<<10)
				for {
					n, err := resp.Body.Read(buf)
					total.Add(int64(n))
					if err != nil {
						break
					}
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}(i)
	}
	wg.Wait()
	secs := time.Since(start).Seconds()
	r := SpeedResult{Bytes: total.Load(), Seconds: secs, Source: strings.Join(names, pick(zh, "、", ", "))}
	if secs > 0 {
		r.Rate = float64(r.Bytes) / secs
	}
	if r.Bytes == 0 && firstErr != nil {
		return r, fmt.Errorf(pick(zh, "测速下载失败：%w", "Speed test download failed: %w"), firstErr)
	}
	return r, nil
}

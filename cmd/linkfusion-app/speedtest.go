package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"sync/atomic"
	"time"
)

// speedTestURL serves as many bytes as asked; Cloudflare's speed test
// endpoint, the same one the health check uses.
const speedTestURL = "https://speed.cloudflare.com/__down?bytes=50000000"

// SpeedResult is what the window shows after "测一下".
type SpeedResult struct {
	Bytes   int64   `json:"bytes"`
	Seconds float64 `json:"seconds"`
	Rate    float64 `json:"rate"` // bytes per second over the whole test
}

// speedTest downloads with several connections at once through
// LinkFusion's own proxy port for about d, the way a download manager or
// Steam would, so the connections are spread over every network.
func (b *backend) speedTest(ctx context.Context, d time.Duration) (SpeedResult, error) {
	st, err := b.Status()
	if err != nil {
		return SpeedResult{}, err
	}
	if !st.Running {
		return SpeedResult{}, errors.New("LinkFusion 没有在运行")
	}
	var proxy *url.URL
	switch {
	case st.Socks != "":
		proxy = &url.URL{Scheme: "socks5", Host: st.Socks}
	case st.HTTP != "":
		proxy = &url.URL{Scheme: "http", Host: st.HTTP}
	default:
		return SpeedResult{}, errors.New("代理端口都关了，请在“设置”里打开 SOCKS5 或 HTTP")
	}
	tr := &http.Transport{Proxy: http.ProxyURL(proxy), MaxConnsPerHost: 0, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr}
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
				req, _ := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s&lf=%d-%d", speedTestURL, i, time.Now().UnixNano()), nil)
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
	r := SpeedResult{Bytes: total.Load(), Seconds: secs}
	if secs > 0 {
		r.Rate = float64(r.Bytes) / secs
	}
	if r.Bytes == 0 && firstErr != nil {
		return r, fmt.Errorf("测速下载失败：%w", firstErr)
	}
	return r, nil
}

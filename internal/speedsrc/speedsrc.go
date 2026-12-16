// Package speedsrc lists the downloads used to measure speed, and picks
// the ones that are fast from where the user is: Cloudflare is quick
// abroad but often slow in mainland China, the Chinese mirrors the other
// way round.
package speedsrc

import (
	"context"
	"io"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Sources are large files that never change (a fixed Node.js release on
// the Alibaba, Huawei and Tencent mirrors), plus Cloudflare's speed test.
var Sources = []string{
	"https://speed.cloudflare.com/__down?bytes=50000000",
	"https://mirrors.aliyun.com/nodejs-release/v20.11.0/node-v20.11.0-linux-x64.tar.xz",
	"https://repo.huaweicloud.com/nodejs/v20.11.0/node-v20.11.0-linux-x64.tar.xz",
	"https://mirrors.cloud.tencent.com/nodejs-release/v20.11.0/node-v20.11.0-linux-x64.tar.xz",
}

// probeBytes is how much of each source Rank downloads.
const probeBytes = 256 << 10

// Rank downloads the start of every source at once through client and
// returns the ones that answered, fastest first. It gives up on a source
// after timeout.
func Rank(ctx context.Context, client *http.Client, sources []string, timeout time.Duration) []string {
	type result struct {
		url string
		d   time.Duration
	}
	var mu sync.Mutex
	var ok []result
	var wg sync.WaitGroup
	for _, u := range sources {
		wg.Add(1)
		go func(u string) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
			if err != nil {
				return
			}
			req.Header.Set("Range", "bytes=0-262143")
			t0 := time.Now()
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
				return
			}
			n, _ := io.Copy(io.Discard, io.LimitReader(resp.Body, probeBytes))
			if n < probeBytes/2 {
				return
			}
			mu.Lock()
			ok = append(ok, result{u, time.Since(t0)})
			mu.Unlock()
		}(u)
	}
	wg.Wait()
	sort.Slice(ok, func(i, j int) bool { return ok[i].d < ok[j].d })
	out := make([]string, len(ok))
	for i, r := range ok {
		out[i] = r.url
	}
	return out
}

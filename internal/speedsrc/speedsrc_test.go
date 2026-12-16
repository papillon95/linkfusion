package speedsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRankFastestFirstAndDropsBroken(t *testing.T) {
	body := strings.Repeat("x", probeBytes)
	mk := func(delay time.Duration, code int) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(delay)
			w.WriteHeader(code)
			if code < 300 {
				w.Write([]byte(body))
			}
		}))
	}
	slow, fast, broken, hung := mk(150*time.Millisecond, 206), mk(0, 200), mk(0, 404), mk(2*time.Second, 200)
	defer slow.Close()
	defer fast.Close()
	defer broken.Close()
	defer hung.Close()
	got := Rank(context.Background(), http.DefaultClient, []string{slow.URL, broken.URL, hung.URL, fast.URL}, 500*time.Millisecond)
	if len(got) != 2 || got[0] != fast.URL || got[1] != slow.URL {
		t.Fatalf("got %v", got)
	}
}

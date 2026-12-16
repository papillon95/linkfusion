package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.7.0", "0.6.1", true},
		{"0.6.1", "0.6.0-phase6", true},
		{"0.10.0", "0.9.3", true},
		{"0.6.1", "0.6.1", false},
		{"0.6.0", "0.6.1", false},
		{"1.0", "0.99.99", true},
	} {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestUpdaterCheck(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write([]byte(`{"version":"99.0.0","page":"https://github.com/papillon95/linkfusion/releases/tag/v99.0.0",
		  "downloads":{"mac":{"url":"m"},"windows-x64":{"url":"w"},"windows-arm64":{"url":"a"}}}`))
	}))
	defer srv.Close()
	u := newUpdater()
	u.url = srv.URL
	info, err := u.Check(context.Background())
	if err != nil || !info.Newer || info.Latest != "99.0.0" || info.Current != version {
		t.Fatalf("%+v %v", info, err)
	}
	u.Check(context.Background())
	if hits != 1 {
		t.Fatalf("asked %d times, want 1 (cached)", hits)
	}
	if downloadKey("windows", "arm64") != "windows-arm64" || downloadKey("darwin", "amd64") != "mac" || downloadKey("linux", "amd64") != "" {
		t.Fatal("downloadKey")
	}
	if !safeLink(info.Page) || safeLink("https://evil.example/x") {
		t.Fatal("safeLink")
	}
}

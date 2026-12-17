package core

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

func withCheckURLs(t *testing.T, exit []string, captive []struct{ url, want string }, tlsSrv *httptest.Server) {
	oe, oc, ot := exitIPURLs, captiveURLs, checkTLS
	exitIPURLs, captiveURLs = exit, captive
	if tlsSrv != nil {
		checkTLS = tlsSrv.Client().Transport.(*http.Transport).TLSClientConfig
	}
	t.Cleanup(func() { exitIPURLs, captiveURLs, checkTLS = oe, oc, ot })
}

func TestCheckFindsExitIP(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "fl=1\nh=1.1.1.1\nip=203.0.113.7\nts=1\ncolo=HKG\n")
	}))
	defer srv.Close()
	withCheckURLs(t, []string{srv.URL}, nil, srv)
	r := checkLink(context.Background(), &net.Dialer{})
	if r.ExitIP != "203.0.113.7" || r.Captive {
		t.Fatalf("got %+v", r)
	}
}

func TestCheckChineseIPPage(t *testing.T) {
	if got := parseIP("当前 IP：198.51.100.23  来自于：中国 广东 深圳  电信"); got != "198.51.100.23" {
		t.Fatalf("parseIP = %q", got)
	}
}

func TestCheckDetectsLoginPage(t *testing.T) {
	// HTTPS goes nowhere; plain HTTP is answered with a login page.
	portal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://login.example/portal", http.StatusFound)
	}))
	defer portal.Close()
	dead := "https://127.0.0.1:1/"
	withCheckURLs(t, []string{dead}, []struct{ url, want string }{{portal.URL, "Success"}}, nil)
	r := checkLink(context.Background(), &net.Dialer{})
	if !r.Captive || r.Login != "login.example" {
		t.Fatalf("login page not detected: %+v", r)
	}
}

// A slow or overloaded network is not a login page: an error status, or a
// page whose body never finishes, must not take a working link out of use.
func TestCheckNoFalseLoginWhenSlowOrBusy(t *testing.T) {
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "busy", http.StatusServiceUnavailable)
	}))
	defer busy.Close()
	release := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select { // headers, then the body never comes
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer slow.Close()
	defer close(release)
	withCheckURLs(t, []string{"https://127.0.0.1:1/"}, []struct{ url, want string }{{busy.URL, "Success"}, {slow.URL, "Success"}}, nil)
	if r := checkLink(context.Background(), &net.Dialer{}); r.Captive {
		t.Fatalf("false login page: %+v", r)
	}
}

func TestCheckNoFalseLoginWhenOffline(t *testing.T) {
	// Nothing answers at all: that is a dead network, not a login page.
	withCheckURLs(t, []string{"https://127.0.0.1:1/"}, []struct{ url, want string }{{"http://127.0.0.1:1/", "Success"}}, nil)
	if r := checkLink(context.Background(), &net.Dialer{}); r.Captive || r.ExitIP != "" {
		t.Fatalf("got %+v", r)
	}
}

func TestCheckNoFalseLoginWhenHTTPOK(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<HTML><BODY>Success</BODY></HTML>")
	}))
	defer ok.Close()
	withCheckURLs(t, []string{"https://127.0.0.1:1/"}, []struct{ url, want string }{{ok.URL, "Success"}}, nil)
	if r := checkLink(context.Background(), &net.Dialer{}); r.Captive {
		t.Fatalf("false login page: %+v", r)
	}
}

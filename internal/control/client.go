package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/core"
	"linkfusion/internal/diag"
)

// Client talks to the API on a Unix socket.
type Client struct {
	Path string
	hc   *http.Client
}

// NewClient returns a client for the socket at path.
func NewClient(path string) *Client {
	return &Client{Path: path, hc: &http.Client{Transport: transport(path), Timeout: 15 * time.Second}}
}

func transport(path string) *http.Transport {
	return &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns: 4,
	}
}

// Find returns a client for the first socket that answers: the service's,
// then the user's. ok is false when neither does.
func Find() (*Client, bool) {
	for _, machine := range []bool{true, false} {
		c := NewClient(SocketPath(machine))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_, err := c.Status(ctx)
		cancel()
		if err == nil {
			return c, true
		}
	}
	return nil, false
}

// Proxy forwards requests to the socket, for the desktop app's web view.
func (c *Client) Proxy() http.Handler {
	rp := httputil.NewSingleHostReverseProxy(&url.URL{Scheme: "http", Host: "linkfusion"})
	rp.Transport = transport(c.Path)
	return rp
}

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://linkfusion"+path, body)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e apiError
		if json.NewDecoder(resp.Body).Decode(&e) == nil && e.Error != "" {
			return errors.New(e.Error)
		}
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Status(ctx context.Context) (core.Status, error) {
	var s core.Status
	return s, c.do(ctx, "GET", "/v1/status", nil, &s)
}

func (c *Client) Connections(ctx context.Context) ([]core.ConnInfo, error) {
	var cs []core.ConnInfo
	return cs, c.do(ctx, "GET", "/v1/connections", nil, &cs)
}

func (c *Client) Config(ctx context.Context) (config.Config, error) {
	var cfg config.Config
	return cfg, c.do(ctx, "GET", "/v1/config", nil, &cfg)
}

func (c *Client) SetConfig(ctx context.Context, cfg config.Config) error {
	return c.do(ctx, "PUT", "/v1/config", cfg, nil)
}

func (c *Client) Start(ctx context.Context) error {
	return c.long().do(ctx, "POST", "/v1/start", nil, nil)
}
func (c *Client) Stop(ctx context.Context) error { return c.do(ctx, "POST", "/v1/stop", nil, nil) }

func (c *Client) SetSystemProxy(ctx context.Context, on bool) error {
	return c.do(ctx, "POST", "/v1/system-proxy", map[string]bool{"enabled": on}, nil)
}

// SetTUN turns virtual network interface mode on or off.
func (c *Client) SetTUN(ctx context.Context, on bool) error {
	return c.long().do(ctx, "POST", "/v1/tun", map[string]bool{"enabled": on}, nil)
}

// SetKeepNetworks lets Windows keep a cable and Wi-Fi connected together,
// or puts its own setting back.
func (c *Client) SetKeepNetworks(ctx context.Context, on bool) error {
	return c.do(ctx, "POST", "/v1/keep-networks", map[string]bool{"enabled": on}, nil)
}

// Diagnose runs the network health check in the running LinkFusion.
func (c *Client) Diagnose(ctx context.Context, bind bool) (diag.Report, error) {
	var r diag.Report
	q := ""
	if !bind {
		q = "?bind=0"
	}
	return r, c.long().do(ctx, "GET", "/v1/diagnose"+q, nil, &r)
}

// Report fetches a diagnostic report (zip bytes) from the running LinkFusion.
func (c *Client) Report(ctx context.Context) ([]byte, error) {
	return c.long().raw(ctx, "/v1/report")
}

// Clash fetches the Clash / Mihomo configuration lines.
func (c *Client) Clash(ctx context.Context) (string, error) {
	b, err := c.raw(ctx, "/v1/clash")
	return string(b), err
}

// long returns a client for calls that take tens of seconds.
func (c *Client) long() *Client {
	return &Client{Path: c.Path, hc: &http.Client{Transport: c.hc.Transport, Timeout: 90 * time.Second}}
}

func (c *Client) raw(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://linkfusion"+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e apiError
		if json.NewDecoder(resp.Body).Decode(&e) == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("GET %s: %s", path, resp.Status)
	}
	return io.ReadAll(resp.Body)
}

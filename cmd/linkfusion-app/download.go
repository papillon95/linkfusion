package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"linkfusion/internal/engine"
	"linkfusion/internal/fetch"
	"linkfusion/internal/nic"
)

// The accelerated download: one link split into pieces fetched over every
// working network at once, so even a file a browser would fetch over one
// connection gets the combined speed.

type dlJob struct {
	ID       int            `json:"id"`
	URL      string         `json:"url"`
	File     string         `json:"file"`
	State    string         `json:"state"` // running, done, failed, cancelled
	Error    string         `json:"error,omitempty"`
	Progress fetch.Progress `json:"progress"`
	Started  time.Time      `json:"started"`
	Ended    time.Time      `json:"ended,omitzero"`
	cancel   context.CancelFunc
}

type downloads struct {
	mu   sync.Mutex
	next int
	jobs []*dlJob
}

func downloadsDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return os.TempDir()
	}
	d := filepath.Join(home, "Downloads")
	if st, err := os.Stat(d); err == nil && st.IsDir() {
		return d
	}
	return home
}

// freeName returns dir/name, or "name (2).ext" and so on if it exists.
func freeName(dir, name string) string {
	p := filepath.Join(dir, name)
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	for i := 2; i < 1000; i++ {
		_, err1 := os.Stat(p)
		_, err2 := os.Stat(p + ".part")
		if errors.Is(err1, os.ErrNotExist) && errors.Is(err2, os.ErrNotExist) {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
	return p
}

// paths lists the networks to download over: the ones LinkFusion finds
// working, or every usable interface when it is not running.
func (b *backend) downloadPaths() []fetch.Path {
	use := map[string]bool{}
	if st, err := b.Status(); err == nil && st.Running {
		for _, l := range st.Links {
			if l.Healthy && !st.Checks[l.Name].Captive {
				use[l.Name] = true
			}
		}
	}
	nics, _ := nic.Discover(nil)
	var out []fetch.Path
	for _, n := range nics {
		if len(use) > 0 && !use[n.Name] {
			continue
		}
		o := engine.NewNICOutbound(n, engine.DefaultDNS())
		out = append(out, fetch.Path{Name: n.Name, Dial: o.DialContext})
	}
	return out
}

func (d *downloads) start(b *backend, raw string) (*dlJob, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("not a download link (it must start with http:// or https://)")
	}
	paths := b.downloadPaths()
	if len(paths) == 0 {
		return nil, errors.New("no working network")
	}
	dest := freeName(downloadsDir(), fetch.FileName(u.String(), nil))
	ctx, cancel := context.WithCancel(context.Background())
	d.mu.Lock()
	d.next++
	j := &dlJob{ID: d.next, URL: u.String(), File: dest, State: "running", Started: time.Now(), cancel: cancel}
	d.jobs = append(d.jobs, j)
	if len(d.jobs) > 20 { // keep the list short: drop the oldest finished
		for i, x := range d.jobs {
			if x.State != "running" {
				d.jobs = append(d.jobs[:i], d.jobs[i+1:]...)
				break
			}
		}
	}
	d.mu.Unlock()
	go func() {
		p, err := fetch.Download(ctx, j.URL, dest, paths, fetch.Options{UserAgent: "Mozilla/5.0 LinkFusion"}, func(p fetch.Progress) {
			d.mu.Lock()
			j.Progress = p
			d.mu.Unlock()
		})
		d.mu.Lock()
		defer d.mu.Unlock()
		j.Progress, j.Ended = p, time.Now()
		switch {
		case err == nil:
			j.State = "done"
		case ctx.Err() != nil:
			j.State = "cancelled"
			os.Remove(dest + ".part")
		default:
			j.State, j.Error = "failed", err.Error()
			os.Remove(dest + ".part")
		}
		b.log.Info("accelerated download finished", "file", filepath.Base(dest), "state", j.State, "bytes", p.Done, "err", j.Error)
	}()
	return j, nil
}

func (d *downloads) list() []dlJob {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]dlJob, 0, len(d.jobs))
	for i := len(d.jobs) - 1; i >= 0; i-- {
		out = append(out, *d.jobs[i])
	}
	return out
}

func (d *downloads) find(id int) *dlJob {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, j := range d.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

func (d *downloads) cancelAll() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, j := range d.jobs {
		if j.cancel != nil {
			j.cancel()
		}
	}
}

func (b *backend) downloadRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /app/download", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ URL string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		j, err := b.dl.start(b, body.URL)
		if err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]int{"id": j.ID})
	})
	mux.HandleFunc("GET /app/downloads", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(b.dl.list())
	})
	mux.HandleFunc("POST /app/download/cancel", func(w http.ResponseWriter, r *http.Request) {
		var id int
		fmt.Sscan(r.URL.Query().Get("id"), &id)
		if j := b.dl.find(id); j != nil && j.cancel != nil {
			j.cancel()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /app/download/reveal", func(w http.ResponseWriter, r *http.Request) {
		var id int
		fmt.Sscan(r.URL.Query().Get("id"), &id)
		if j := b.dl.find(id); j != nil && j.State == "done" {
			reveal(j.File)
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// latestURL is written by scripts/upload-cos.mjs at every release.
const latestURL = "https://mamahug-1256157831.cos.ap-guangzhou.myqcloud.com/linkfusion/latest.json"

// UpdateInfo is what the window shows about new versions.
type UpdateInfo struct {
	Current  string `json:"current"`
	Latest   string `json:"latest"`
	Newer    bool   `json:"newer"`
	Download string `json:"download,omitempty"` // the installer for this computer
	Page     string `json:"page,omitempty"`     // release notes
}

type latestFile struct {
	Version   string `json:"version"`
	Page      string `json:"page"`
	Downloads map[string]struct {
		URL string `json:"url"`
	} `json:"downloads"`
}

// downloadKey names this computer's installer in latest.json.
func downloadKey(goos, goarch string) string {
	switch {
	case goos == "darwin":
		return "mac"
	case goos == "windows" && goarch == "arm64":
		return "windows-arm64"
	case goos == "windows":
		return "windows-x64"
	}
	return ""
}

// newerVersion reports whether a is a later version than b: numbers
// compared one by one ("0.10.0" > "0.9.3"); anything after "-" is ignored.
func newerVersion(a, b string) bool {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < len(pa) || i < len(pb); i++ {
		var x, y int
		if i < len(pa) {
			x = pa[i]
		}
		if i < len(pb) {
			y = pb[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}

func versionParts(v string) []int {
	v = strings.TrimPrefix(strings.SplitN(v, "-", 2)[0], "v")
	var out []int
	for _, p := range strings.Split(v, ".") {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

// updater asks at most every few hours; the window may ask often.
type updater struct {
	url    string
	client *http.Client

	mu   sync.Mutex
	at   time.Time
	last UpdateInfo
}

func newUpdater() *updater {
	return &updater{url: latestURL, client: &http.Client{Timeout: 8 * time.Second}}
}

func (u *updater) Check(ctx context.Context) (UpdateInfo, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if !u.at.IsZero() && time.Since(u.at) < 6*time.Hour {
		return u.last, nil
	}
	req, err := http.NewRequestWithContext(ctx, "GET", u.url, nil)
	if err != nil {
		return UpdateInfo{}, err
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return UpdateInfo{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return UpdateInfo{}, errors.New("update check: " + resp.Status)
	}
	var f latestFile
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		return UpdateInfo{}, err
	}
	info := UpdateInfo{Current: version, Latest: f.Version, Newer: newerVersion(f.Version, version), Page: f.Page}
	if d, ok := f.Downloads[downloadKey(runtime.GOOS, runtime.GOARCH)]; ok {
		info.Download = d.URL
	}
	u.at, u.last = time.Now(), info
	return info, nil
}

// safeLink reports whether the window may open u: only our own download
// host and GitHub.
func safeLink(u string) bool {
	// Pages that make a network's login page appear (hotel/airport Wi-Fi).
	if u == "http://captive.apple.com/" || u == "http://www.msftconnecttest.com/redirect" {
		return true
	}
	return strings.HasPrefix(u, "https://mamahug-1256157831.cos.ap-guangzhou.myqcloud.com/linkfusion/") ||
		strings.HasPrefix(u, "https://github.com/papillon95/linkfusion/")
}

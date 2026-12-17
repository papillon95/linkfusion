package fetch

import (
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// FileName suggests a safe local file name from the Content-Disposition
// header (if any) or the last URL path segment.
func FileName(rawURL string, header http.Header) string {
	var name string
	if header != nil {
		if cd := header.Get("Content-Disposition"); cd != "" {
			if _, params, err := mime.ParseMediaType(cd); err == nil {
				name = params["filename"] // filename* is decoded into this too
			}
		}
	}
	if name == "" {
		if u, err := url.Parse(rawURL); err == nil {
			p := u.EscapedPath()
			if un, err := url.PathUnescape(p); err == nil {
				p = un
			}
			name = path.Base(p)
		}
	}
	return sanitize(name)
}

var reservedWin = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true, "COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true, "LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func sanitize(name string) string {
	// Drop any directory part (either separator).
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "_")
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r < 0x20 || r == 0x7f || unicode.IsControl(r):
			b.WriteRune('_')
		case strings.ContainsRune(`<>:"/\|?*`, r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.Trim(b.String(), " .")
	if name == "" {
		return "download"
	}
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	if reservedWin[strings.ToUpper(strings.TrimSpace(base))] {
		name = "_" + name
	}
	// Keep within common file-system limits (255 bytes), preserving the extension.
	const maxLen = 200
	if len(name) > maxLen {
		ext := path.Ext(name)
		if len(ext) > 20 {
			ext = ""
		}
		cut := maxLen - len(ext)
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut] + ext
	}
	return name
}

// Reserve picks dir/name, or "name (2).ext" and so on when that is taken,
// and creates it empty so no other download (or program) gets the same name
// before this one finishes. Download replaces the empty file at the end;
// on failure call Unreserve.
func Reserve(dir, name string) (string, error) {
	ext := filepath.Ext(name)
	for _, double := range []string{".tar.gz", ".tar.xz", ".tar.bz2", ".tar.zst"} {
		if strings.HasSuffix(strings.ToLower(name), double) {
			ext = name[len(name)-len(double):] // "x (2).tar.gz", not "x.tar (2).gz"
		}
	}
	base := strings.TrimSuffix(name, ext)
	p := filepath.Join(dir, name)
	for i := 2; i < 1000; i++ {
		if _, err := os.Stat(p + ".part"); errors.Is(err, os.ErrNotExist) {
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			if err == nil {
				f.Close()
				return p, nil
			}
			if !errors.Is(err, os.ErrExist) {
				return "", err
			}
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
	return "", errors.New("fetch: no free file name for " + name)
}

// Unreserve removes what a failed or cancelled download to p left behind:
// its partial file, and the empty file Reserve made (never a file with data).
func Unreserve(p string) {
	os.Remove(p + ".part")
	if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() && st.Size() == 0 {
		os.Remove(p)
	}
}

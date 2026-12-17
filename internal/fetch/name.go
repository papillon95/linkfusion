package fetch

import (
	"mime"
	"net/http"
	"net/url"
	"path"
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

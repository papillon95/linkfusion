package main

import (
	"os"
	"strings"
	"sync"
)

// zhUI reports whether the system language is Chinese. The tray menu and
// the messages sent to the window are in Chinese on Chinese systems and in
// English everywhere else.
var zhUI = sync.OnceValue(func() bool {
	if l := systemLanguage(); l != "" {
		return isChinese(l)
	}
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if l := os.Getenv(k); l != "" {
			return isChinese(l)
		}
	}
	return false
})

func isChinese(lang string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh")
}

// tr picks the Chinese or English text by the system language.
func tr(zh, en string) string { return pick(zhUI(), zh, en) }

func pick(zh bool, zhText, en string) string {
	if zh {
		return zhText
	}
	return en
}

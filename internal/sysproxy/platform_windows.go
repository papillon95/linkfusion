//go:build windows

package sysproxy

import (
	"encoding/json"
	"errors"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// wininet writes the current user's WinINet proxy settings, which Edge,
// Chrome and most Windows programs follow, then tells WinINet to reload.
type wininet struct{}

func newPlatform() platform { return wininet{} }

const internetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

type winSnapshot struct {
	ProxyEnable   *uint32 `json:"proxyEnable"`
	ProxyServer   *string `json:"proxyServer"`
	ProxyOverride *string `json:"proxyOverride"`
	AutoConfigURL *string `json:"autoConfigURL"`
}

func (wininet) Snapshot() (json.RawMessage, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	var s winSnapshot
	if v, _, err := k.GetIntegerValue("ProxyEnable"); err == nil {
		u := uint32(v)
		s.ProxyEnable = &u
	}
	str := func(name string) *string {
		if v, _, err := k.GetStringValue(name); err == nil {
			return &v
		}
		return nil
	}
	s.ProxyServer, s.ProxyOverride, s.AutoConfigURL = str("ProxyServer"), str("ProxyOverride"), str("AutoConfigURL")
	return json.Marshal(s)
}

func (wininet) Apply(s Settings) error {
	if s.HTTP == "" {
		return errors.New("the Windows system proxy needs the HTTP proxy port")
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if err := k.SetStringValue("ProxyServer", s.HTTP); err != nil {
		return err
	}
	if err := k.SetStringValue("ProxyOverride", strings.Join(append(append([]string{}, s.Bypass...), "<local>"), ";")); err != nil {
		return err
	}
	k.DeleteValue("AutoConfigURL") // a PAC file would take precedence
	if err := k.SetDWordValue("ProxyEnable", 1); err != nil {
		return err
	}
	return refresh()
}

func (wininet) Restore(raw json.RawMessage) error {
	var s winSnapshot
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	setStr := func(name string, v *string) error {
		if v == nil {
			err := k.DeleteValue(name)
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
			return err
		}
		return k.SetStringValue(name, *v)
	}
	var errs []error
	errs = append(errs, setStr("ProxyServer", s.ProxyServer), setStr("ProxyOverride", s.ProxyOverride),
		setStr("AutoConfigURL", s.AutoConfigURL))
	if s.ProxyEnable != nil {
		errs = append(errs, k.SetDWordValue("ProxyEnable", *s.ProxyEnable))
	} else {
		errs = append(errs, k.SetDWordValue("ProxyEnable", 0))
	}
	errs = append(errs, refresh())
	return errors.Join(errs...)
}

func (wininet) Current(s Settings) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, internetSettings, registry.QUERY_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()
	on, _, _ := k.GetIntegerValue("ProxyEnable")
	server, _, _ := k.GetStringValue("ProxyServer")
	return on == 1 && server == s.HTTP, nil
}

var (
	wininetDLL         = windows.NewLazySystemDLL("wininet.dll")
	internetSetOptionW = wininetDLL.NewProc("InternetSetOptionW")
)

// refresh makes running programs pick up the new settings.
func refresh() error {
	const settingsChanged, refreshOpt = 39, 37 // INTERNET_OPTION_SETTINGS_CHANGED, INTERNET_OPTION_REFRESH
	if r, _, err := internetSetOptionW.Call(0, settingsChanged, 0, 0); r == 0 {
		return err
	}
	if r, _, err := internetSetOptionW.Call(0, refreshOpt, 0, 0); r == 0 {
		return err
	}
	return nil
}

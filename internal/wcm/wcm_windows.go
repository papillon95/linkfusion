package wcm

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"linkfusion/internal/nic"
)

const (
	keyPath   = `SOFTWARE\Policies\Microsoft\Windows\WcmSvc\GroupPolicy`
	valueName = "fMinimizeConnections"
)

var (
	userenv          = windows.NewLazySystemDLL("userenv.dll")
	procRefreshPolEx = userenv.NewProc("RefreshPolicyEx")
)

// read returns the value and whether it is set. Not set means the default,
// which minimizes.
func read() (uint32, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, keyPath, registry.QUERY_VALUE)
	if err != nil {
		return 0, false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(valueName)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

// Get reports the policy now.
func Get(dir string) State {
	v, set := read()
	_, err := os.Stat(filepath.Join(dir, stateFile))
	return State{
		Applies:   true,
		Minimize:  !set || v != 0,
		Changed:   err == nil,
		Relevant:  nic.HasWiredAndWiFi(),
		CanChange: windows.GetCurrentProcessToken().IsElevated(),
	}
}

// refresh tells Windows the machine policy changed, so the connection
// manager reads it now instead of at the next policy refresh.
func refresh() {
	if procRefreshPolEx.Find() == nil {
		procRefreshPolEx.Call(1, 1) // bMachine = TRUE, RP_FORCE
	}
}

// Allow sets the policy to 0 (keep every network), saving the old value in
// dir first. It needs administrator rights (the service has them).
func Allow(dir string) error {
	path := filepath.Join(dir, stateFile)
	created := false
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		created = true
		v, set := read()
		b, _ := json.Marshal(saved{Existed: set, Value: v})
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, b, 0o644); err != nil {
			return err
		}
	}
	undo := func(err error) error {
		if created { // nothing changed: nothing to put back later
			os.Remove(path)
		}
		return err
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, keyPath, registry.SET_VALUE)
	if err != nil {
		return undo(err)
	}
	err = k.SetDWordValue(valueName, 0)
	k.Close()
	if err != nil {
		return undo(err)
	}
	refresh()
	if v, set := read(); !set || v != 0 {
		// A domain's Group Policy wrote its own value straight back.
		return ErrManaged
	}
	return nil
}

// Restore puts back the value saved by Allow and reports whether there was
// one.
func Restore(dir string) (bool, error) {
	path := filepath.Join(dir, stateFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var s saved
	if err := json.Unmarshal(b, &s); err != nil {
		os.Remove(path)
		return false, err
	}
	if s.Existed {
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, keyPath, registry.SET_VALUE)
		if err != nil {
			return false, err
		}
		err = k.SetDWordValue(valueName, s.Value)
		k.Close()
		if err != nil {
			return false, err
		}
	} else {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, keyPath, registry.SET_VALUE)
		if err == nil {
			err = k.DeleteValue(valueName)
			k.Close()
		}
		if err != nil && !errors.Is(err, registry.ErrNotExist) && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return false, err
		}
	}
	refresh()
	return true, os.Remove(path)
}

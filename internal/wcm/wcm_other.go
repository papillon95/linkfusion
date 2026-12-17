//go:build !windows

package wcm

// Get reports the policy; it does not exist here.
func Get(dir string) State { return State{} }

// Allow lets Windows keep several networks connected.
func Allow(dir string) error { return ErrNotWindows }

// Restore puts back the policy saved by Allow; nothing to do here.
func Restore(dir string) (bool, error) { return false, nil }

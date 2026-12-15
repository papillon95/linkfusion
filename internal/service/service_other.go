//go:build !darwin && !windows

package service

func Install(Spec) error                { return ErrUnsupported }
func Uninstall() error                  { return ErrUnsupported }
func Query() (Status, error)            { return Status{}, ErrUnsupported }
func RunIfService(Runner) (bool, error) { return false, nil }

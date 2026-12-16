//go:build !darwin && !windows

package tunmode

import (
	"encoding/json"
	"errors"
)

var errUnsupported = errors.New("virtual network interface mode is only supported on macOS and Windows")

type unsupported struct{}

func newPlatform() platform { return unsupported{} }

func (unsupported) Conflict() (string, error)              { return "", errUnsupported }
func (unsupported) DefaultInterface() (string, error)      { return "", errUnsupported }
func (unsupported) HasIPv6() bool                          { return false }
func (unsupported) Snapshot() (json.RawMessage, error)     { return nil, errUnsupported }
func (unsupported) Up(json.RawMessage, string, bool) error { return errUnsupported }
func (unsupported) Restore(json.RawMessage, string) error  { return errUnsupported }
func (unsupported) Maintain(s json.RawMessage, _ bool) (json.RawMessage, bool, error) {
	return s, false, nil
}

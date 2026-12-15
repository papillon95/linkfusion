//go:build !darwin && !windows

package sysproxy

import (
	"encoding/json"
	"errors"
)

var errUnsupported = errors.New("system proxy takeover is only supported on macOS and Windows")

type unsupported struct{}

func newPlatform() platform { return unsupported{} }

func (unsupported) Snapshot() (json.RawMessage, error) { return nil, errUnsupported }
func (unsupported) Apply(Settings) error               { return errUnsupported }
func (unsupported) Restore(json.RawMessage) error      { return errUnsupported }
func (unsupported) Current(Settings) (bool, error)     { return false, errUnsupported }

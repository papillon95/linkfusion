//go:build windows

package tunmode

func newPlatform() platform { return winNetsh{run: execRun} }

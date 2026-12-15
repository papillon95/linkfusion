//go:build darwin

package tunmode

func newPlatform() platform { return darwin{run: execRun} }

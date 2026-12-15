//go:build darwin

package sysproxy

func newPlatform() platform { return networksetup{run: execNetworksetup} }

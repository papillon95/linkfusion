//go:build !windows

package control

func secureMachineSocket(string) error { return nil }

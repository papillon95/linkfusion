//go:build !darwin && !windows

package nic

func platformInactive() []Inactive { return nil }

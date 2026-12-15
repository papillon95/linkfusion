//go:build !darwin && !windows

package nic

func platformLabels() (map[string]string, map[string]string) { return nil, nil }

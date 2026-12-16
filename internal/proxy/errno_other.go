//go:build !windows

package proxy

import "syscall"

var (
	errRefused     = []error{syscall.ECONNREFUSED}
	errNetUnreach  = []error{syscall.ENETUNREACH}
	errHostUnreach = []error{syscall.EHOSTUNREACH}
)

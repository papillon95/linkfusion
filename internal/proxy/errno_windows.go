//go:build windows

package proxy

import "syscall"

// Winsock reports these instead of the POSIX numbers.
var (
	errRefused     = []error{syscall.ECONNREFUSED, syscall.Errno(10061)} // WSAECONNREFUSED
	errNetUnreach  = []error{syscall.ENETUNREACH, syscall.Errno(10051)}  // WSAENETUNREACH
	errHostUnreach = []error{syscall.EHOSTUNREACH, syscall.Errno(10065)} // WSAEHOSTUNREACH
)

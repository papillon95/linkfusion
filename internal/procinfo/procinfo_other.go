//go:build !windows && !(darwin && cgo)

package procinfo

import "net"

func lookupTCP(client, server *net.TCPAddr) (Process, error) {
	return Process{}, ErrUnsupported
}

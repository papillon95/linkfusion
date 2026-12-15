//go:build windows

package procinfo

import (
	"encoding/binary"
	"net"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	iphlpapi            = windows.NewLazySystemDLL("iphlpapi.dll")
	getExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	tcpTableOwnerPidConnections = 4 // TCP_TABLE_OWNER_PID_CONNECTIONS
	afInet                      = 2
	afInet6                     = 23
)

func lookupTCP(client, server *net.TCPAddr) (Process, error) {
	af := uint32(afInet)
	rowSize := 24 // MIB_TCPROW_OWNER_PID
	if client.IP.To4() == nil {
		af, rowSize = afInet6, 56 // MIB_TCP6ROW_OWNER_PID
	}
	var size uint32
	getExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, uintptr(af), tcpTableOwnerPidConnections, 0)
	if size == 0 {
		return Process{}, ErrNotFound
	}
	var buf []byte
	for tries := 0; tries < 3; tries++ {
		size += 4096
		buf = make([]byte, size)
		r, _, _ := getExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0,
			uintptr(af), tcpTableOwnerPidConnections, 0)
		if r == 0 {
			break
		}
		if r != uintptr(windows.ERROR_INSUFFICIENT_BUFFER) {
			return Process{}, windows.Errno(r)
		}
		buf = nil
	}
	if len(buf) < 4 {
		return Process{}, ErrNotFound
	}
	n := int(binary.LittleEndian.Uint32(buf))
	// Ports are DWORDs holding a network-order 16-bit port in the low bytes.
	port := func(b []byte) int { return int(b[0])<<8 | int(b[1]) }
	for i := 0; i < n; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		row := buf[off : off+rowSize]
		var lport, rport int
		var pid uint32
		if af == afInet {
			lport, rport, pid = port(row[8:]), port(row[16:]), binary.LittleEndian.Uint32(row[20:])
		} else {
			lport, rport, pid = port(row[20:]), port(row[44:]), binary.LittleEndian.Uint32(row[52:])
		}
		if lport == client.Port && rport == server.Port {
			return processByPID(int(pid)), nil
		}
	}
	return Process{}, ErrNotFound
}

func processByPID(pid int) Process {
	p := Process{PID: pid}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return p
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err == nil {
		p.Path = windows.UTF16ToString(buf[:n])
		p.Name = filepath.Base(p.Path)
	}
	return p
}

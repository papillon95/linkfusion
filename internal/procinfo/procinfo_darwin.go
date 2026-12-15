//go:build darwin && cgo

package procinfo

/*
#include <libproc.h>
#include <sys/proc_info.h>
#include <arpa/inet.h>
#include <stdlib.h>

// find_tcp_owner returns the pid owning a TCP socket whose local port is
// lport and foreign port is fport, or -1. Ports are in host order.
static int find_tcp_owner(int lport, int fport) {
	int n = proc_listallpids(NULL, 0);
	if (n <= 0) return -1;
	int cap = n + 64;
	int *pids = malloc(sizeof(int) * cap);
	if (!pids) return -1;
	n = proc_listallpids(pids, sizeof(int) * cap);
	int found = -1;
	for (int i = 0; i < n && found < 0; i++) {
		int pid = pids[i];
		if (pid <= 0) continue;
		int size = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, NULL, 0);
		if (size <= 0) continue;
		struct proc_fdinfo *fds = malloc(size);
		if (!fds) continue;
		size = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, fds, size);
		int count = size > 0 ? size / (int)PROC_PIDLISTFD_SIZE : 0;
		for (int j = 0; j < count; j++) {
			if (fds[j].proc_fdtype != PROX_FDTYPE_SOCKET) continue;
			struct socket_fdinfo si;
			int got = proc_pidfdinfo(pid, fds[j].proc_fd, PROC_PIDFDSOCKETINFO, &si, PROC_PIDFDSOCKETINFO_SIZE);
			if (got != PROC_PIDFDSOCKETINFO_SIZE) continue;
			if (si.psi.soi_kind != SOCKINFO_TCP) continue;
			struct in_sockinfo *in = &si.psi.soi_proto.pri_tcp.tcpsi_ini;
			if (ntohs((uint16_t)in->insi_lport) == lport && ntohs((uint16_t)in->insi_fport) == fport) {
				found = pid;
				break;
			}
		}
		free(fds);
	}
	free(pids);
	return found;
}
*/
import "C"

import (
	"net"
	"path/filepath"
	"unsafe"
)

func lookupTCP(client, server *net.TCPAddr) (Process, error) {
	pid := int(C.find_tcp_owner(C.int(client.Port), C.int(server.Port)))
	if pid < 0 {
		return Process{}, ErrNotFound
	}
	p := Process{PID: pid}
	buf := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	if n := C.proc_pidpath(C.int(pid), unsafe.Pointer(&buf[0]), C.uint32_t(len(buf))); n > 0 {
		p.Path = string(buf[:n])
		p.Name = filepath.Base(p.Path)
	} else {
		name := make([]byte, 64)
		if n := C.proc_name(C.int(pid), unsafe.Pointer(&name[0]), C.uint32_t(len(name))); n > 0 {
			p.Name = string(name[:n])
		}
	}
	return p, nil
}

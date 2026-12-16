// Package dnsguard keeps programs from asking DNS servers other than
// LinkFusion's while its virtual network interface is on.
//
// Windows asks the DNS servers of every network adapter at once (Smart
// Multi-Homed Name Resolution), so without this some answers come from the
// physical adapters' servers: those connections reach LinkFusion as bare
// addresses, and rules by site name do not apply to them. On Windows, Block
// adds firewall (WFP) filters that stop outgoing DNS except to LinkFusion's
// DNS address, over loopback, and from LinkFusion's own programs. The
// filters belong to a dynamic WFP session: Windows removes them when the
// session is closed or the process ends, even by a crash, so nothing can be
// left behind. Elsewhere Block does nothing.
package dnsguard

import (
	"net/netip"
	"os"
	"path/filepath"
)

// Guard is an active block; Close lifts it.
type Guard interface{ Close() error }

type nop struct{}

func (nop) Close() error { return nil }

// OwnPrograms lists LinkFusion's executables next to the running one that
// must keep reaching the physical networks' DNS servers.
func OwnPrograms() []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	dir := filepath.Dir(exe)
	out := []string{exe}
	for _, n := range []string{"LinkFusion.exe", "linkfusion-cli.exe", "linkfusion.exe"} {
		p := filepath.Join(dir, n)
		if p == exe {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// Block stops outgoing DNS (port 53, TCP and UDP, IPv4 and IPv6) except to
// allow, over loopback, and from programs.
func Block(allow netip.Addr, programs []string) (Guard, error) { return block(allow, programs) }

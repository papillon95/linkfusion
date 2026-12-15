package diag

import (
	"errors"
	"strconv"
	"strings"
)

// parseNetstatIbytes finds Ibytes on the <Link#n> row for name. Columns:
// Name Mtu Network Address Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll;
// the link row may lack the Address column.
func parseNetstatIbytes(out, name string) (uint64, error) {
	lines := strings.Split(out, "\n")
	if len(lines) == 0 {
		return 0, errors.New("empty netstat output")
	}
	head := strings.Fields(lines[0])
	col := -1
	for i, h := range head {
		if h == "Ibytes" {
			col = i
		}
	}
	if col < 0 {
		return 0, errors.New("no Ibytes column")
	}
	for _, l := range lines[1:] {
		f := strings.Fields(l)
		if len(f) < 3 || f[0] != name || !strings.HasPrefix(f[2], "<Link#") {
			continue
		}
		// Count from the end, where the columns never go missing.
		idx := len(f) - (len(head) - col)
		if idx < 0 {
			return 0, errors.New("short netstat row")
		}
		return strconv.ParseUint(f[idx], 10, 64)
	}
	return 0, errors.New("no link row for " + name)
}

// parseDefaultGateway returns the gateway of the default route through
// name in `netstat -rn -f inet` output.
func parseDefaultGateway(out, name string) string {
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) >= 4 && f[0] == "default" && f[3] == name && !strings.HasPrefix(f[1], "link#") {
			return f[1]
		}
	}
	return ""
}

// parseRoutePrintGateway returns the gateway of the default route whose
// interface address is ip in Windows `route print -4` output.
func parseRoutePrintGateway(out, ip string) string {
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) == 5 && f[0] == "0.0.0.0" && f[1] == "0.0.0.0" && f[3] == ip {
			return f[2]
		}
	}
	return ""
}

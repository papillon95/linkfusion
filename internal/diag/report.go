package diag

import (
	"archive/zip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Bundle is what goes into a diagnostic report besides the system's own
// state, which WriteZip collects itself.
type Bundle struct {
	Version    string
	Health     Report
	ConfigPath string
	StateDir   string
	Status     any    // the running core's status, or nil
	LogPath    string // a log file to include the end of, if readable
}

// What the report deliberately leaves out, so people can send it freely
// inside the team: the connections list (which sites were visited).
const reportReadme = `LinkFusion diagnostic report

health.txt / health.json  network health check of every link
status.json               LinkFusion's state when the report was made (if running)
config.json               the configuration file
state/                    settings saved before LinkFusion changed them (present only while a change is applied)
system/                   network interfaces, routes, DNS and proxy settings of this computer
log.txt                   the end of the service log (if there is one)

Not included: the list of connections (which websites were open).
Included: this computer's IP addresses, interface names and DNS servers.
`

// WriteZip writes the report to w.
func WriteZip(w io.Writer, b Bundle) error {
	z := zip.NewWriter(w)
	now := time.Now()
	add := func(name string, data []byte) error {
		f, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	j := func(v any) []byte {
		out, _ := json.MarshalIndent(v, "", "  ")
		return append(out, '\n')
	}
	head := fmt.Sprintf("LinkFusion %s on %s/%s, report made %s\n\n", b.Version, runtime.GOOS, runtime.GOARCH, now.Format(time.RFC3339))
	files := []struct {
		name string
		data []byte
	}{
		{"README.txt", []byte(head + reportReadme)},
		{"health.txt", []byte(b.Health.Text())},
		{"health.json", j(b.Health)},
	}
	if b.Status != nil {
		files = append(files, struct {
			name string
			data []byte
		}{"status.json", j(b.Status)})
	}
	for _, f := range files {
		if err := add(f.name, f.data); err != nil {
			return err
		}
	}
	if data, err := os.ReadFile(b.ConfigPath); err == nil {
		add("config.json", data)
	} else {
		add("config.json", []byte("(no config file at "+b.ConfigPath+": defaults in use)\n"))
	}
	for _, name := range []string{"sysproxy-state.json", "tun-state.json"} {
		if data, err := os.ReadFile(filepath.Join(b.StateDir, name)); err == nil {
			add("state/"+name, data)
		}
	}
	for _, c := range systemCommands() {
		out, err := run(c.cmd[0], c.cmd[1:]...)
		if err != nil {
			out += "\n(" + err.Error() + ")\n"
		}
		add("system/"+c.file, []byte("$ "+strings.Join(c.cmd, " ")+"\n\n"+out))
	}
	if b.LogPath != "" {
		if data, err := tail(b.LogPath, 256<<10); err == nil {
			add("log.txt", data)
		}
	}
	return z.Close()
}

type sysCmd struct {
	file string
	cmd  []string
}

func tail(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > n {
		f.Seek(st.Size()-n, io.SeekStart)
	}
	return io.ReadAll(f)
}

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/control"
	"linkfusion/internal/core"
	"linkfusion/internal/engine"
	"linkfusion/internal/install"
)

func printStats(ctx context.Context, stats func() []engine.LinkStats, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		var parts []string
		var total float64
		for _, st := range stats() {
			mark := "✓"
			if !st.Healthy {
				mark = "✗"
			}
			parts = append(parts, fmt.Sprintf("%s%s ↓%s ↑%s conns %d", st.Name, mark, rate(st.RxRate), rate(st.TxRate), st.Active))
			total += st.RxRate
		}
		fmt.Fprintf(os.Stderr, "%s  %s  | total ↓%s\n", time.Now().Format("15:04:05"), strings.Join(parts, "  "), rate(total))
	}
}

func printTotals(links []engine.LinkStats) {
	for _, st := range links {
		fmt.Fprintf(os.Stderr, "%-8s downloaded %s, uploaded %s, %d connections\n", st.Name, size(st.RxBytes), size(st.TxBytes), st.Conns)
	}
}

// runCheck fetches Cloudflare's trace page through each interface and prints
// the public IP it sees. It returns a non-zero exit code if any link fails.
func runCheck(outs []engine.Outbound) int {
	code := 0
	for _, o := range outs {
		cl := &http.Client{
			Timeout:   8 * time.Second,
			Transport: &http.Transport{Proxy: nil, DialContext: o.DialContext},
		}
		t0 := time.Now()
		resp, err := cl.Get("https://1.1.1.1/cdn-cgi/trace")
		if err != nil {
			fmt.Printf("%-8s FAIL  %v\n", o.Name(), err)
			code = 1
			continue
		}
		fields := map[string]string{}
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if k, v, ok := strings.Cut(sc.Text(), "="); ok {
				fields[k] = v
			}
		}
		resp.Body.Close()
		fmt.Printf("%-8s ok    exit IP %-16s via %-4s %v\n", o.Name(), fields["ip"], fields["colo"], time.Since(t0).Round(time.Millisecond))
	}
	return code
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseWeights(s string) (map[string]float64, error) {
	m := map[string]float64{}
	for _, p := range splitList(s) {
		k, v, ok := strings.Cut(p, "=")
		w, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if !ok || err != nil || w <= 0 {
			return nil, fmt.Errorf("bad weight %q: want name=number, e.g. en0=2", p)
		}
		m[strings.TrimSpace(k)] = w
	}
	return m, nil
}

func rate(bps float64) string { return size(uint64(bps)) + "/s" }

func size(b uint64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	f := float64(b)
	i := 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%dB", b)
	}
	return fmt.Sprintf("%.1f%s", f, units[i])
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "linkfusion:", err)
	os.Exit(1)
}

func cmdDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	var c common
	c.register(fs)
	quick := fs.Bool("quick", false, "skip the 2 MB test download per link that verifies interface binding")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	fs.Parse(args)
	cfg, err := config.Load(c.path())
	if err != nil {
		return err
	}
	_, running := control.Find()
	if !*asJSON {
		fmt.Fprintln(os.Stderr, "Checking every link, this takes about 10 seconds…")
	}
	r := core.Diagnose(context.Background(), cfg, c.stateDir(), running, !*quick)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	fmt.Print(r.Text())
	if r.Verdict == "bad" {
		os.Exit(2)
	}
	return nil
}

func cmdReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	var c common
	c.register(fs)
	out := fs.String("o", "", "where to write the zip (default: "+control.ReportName(time.Now())+" in the current folder)")
	fs.Parse(args)
	path := *out
	if path == "" {
		path = control.ReportName(time.Now())
	}
	fmt.Fprintln(os.Stderr, "Collecting the health check and network settings, this takes about 15 seconds…")
	var data []byte
	if cl, ok := control.Find(); ok {
		var err error
		if data, err = cl.Report(context.Background()); err != nil {
			return err
		}
	} else {
		cfg, err := config.Load(c.path())
		if err != nil {
			return err
		}
		m := core.NewManagerWith(cfg, c.path(), c.stateDir(), c.machine, version, slog.New(slog.NewTextHandler(io.Discard, nil)))
		var buf bytes.Buffer
		if err := m.WriteReport(context.Background(), &buf); err != nil {
			return err
		}
		data = buf.Bytes()
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	fmt.Println("Wrote", path, "— it holds this computer's IP addresses and network settings, but not which websites were visited.")
	return nil
}

func cmdClash(args []string) error {
	fs := flag.NewFlagSet("clash", flag.ExitOnError)
	var c common
	c.register(fs)
	fs.Parse(args)
	if cl, ok := control.Find(); ok {
		text, err := cl.Clash(context.Background())
		if err != nil {
			return err
		}
		fmt.Print(text)
		return nil
	}
	cfg, err := config.Load(c.path())
	if err != nil {
		return err
	}
	text, err := core.ClashConfig(cfg)
	if err != nil {
		return err
	}
	fmt.Print(text)
	return nil
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	yes := fs.Bool("yes", false, "do not ask for confirmation")
	keep := fs.Bool("keep-config", false, "keep the configuration (for a reinstall)")
	fs.Parse(args)
	if !*yes {
		fmt.Print(`This removes LinkFusion from this computer:
  - quits the LinkFusion app and stops the background service
  - puts back any system proxy, route and DNS settings LinkFusion changed
  - deletes the app, the command line tool, the service, logs`)
		if !*keep {
			fmt.Print(" and the configuration")
		}
		fmt.Print("\nType yes to continue: ")
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if strings.TrimSpace(strings.ToLower(line)) != "yes" {
			return errors.New("cancelled")
		}
	}
	err := install.Uninstall(install.Options{KeepConfig: *keep, Log: func(s string) { fmt.Println(" ", s) }})
	if err != nil {
		return fmt.Errorf("uninstall finished with problems: %w", err)
	}
	fmt.Println("LinkFusion has been removed.")
	return nil
}

// cmdCtl controls the LinkFusion that is already running (the service,
// the desktop app or a `linkfusion run`), for scripts.
func cmdCtl(args []string) error {
	const use = "usage: linkfusion ctl [-user] status [-json] | start | stop | tun on|off | proxy on|off | keep-networks on|off\n" +
		"  -user  control the LinkFusion of this user (desktop app or `linkfusion run`) even when the service is running"
	user := len(args) > 0 && args[0] == "-user"
	if user {
		args = args[1:]
	}
	if len(args) == 0 {
		return errors.New(use)
	}
	var cl *control.Client
	if user {
		cl = control.NewClient(control.SocketPath(false))
	} else if found, ok := control.Find(); ok {
		cl = found
	} else {
		return errors.New("LinkFusion is not running (no service, app or `linkfusion run` answered)")
	}
	ctx := context.Background()
	onOff := func() (bool, error) {
		if len(args) < 2 || (args[1] != "on" && args[1] != "off") {
			return false, errors.New(use)
		}
		return args[1] == "on", nil
	}
	switch args[0] {
	case "status":
		st, err := cl.Status(ctx)
		if err != nil {
			return err
		}
		if len(args) > 1 && args[1] == "-json" {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(st)
		}
		state := "stopped"
		if st.Running {
			state = "running"
		}
		if st.Error != "" {
			state += " (error: " + st.Error + ")"
		}
		fmt.Printf("LinkFusion %s, %s, socket %s\n", st.Version, state, cl.Path)
		fmt.Printf("  socks %s  http %s  system proxy %v  virtual interface %q\n", offOr(st.Socks), offOr(st.HTTP), st.SystemProxy, st.TUN)
		for _, l := range st.Links {
			fmt.Printf("  %-12s healthy=%-5v active=%-3d rx %s\n", l.Name, l.Healthy, l.Active, rate(l.RxRate))
		}
		return nil
	case "start":
		return cl.Start(ctx)
	case "stop":
		return cl.Stop(ctx)
	case "keep-networks": // Windows: let a cable and Wi-Fi stay connected together
		on, err := onOff()
		if err != nil {
			return err
		}
		return cl.SetKeepNetworks(ctx, on)
	case "tun":
		on, err := onOff()
		if err != nil {
			return err
		}
		return cl.SetTUN(ctx, on)
	case "proxy":
		on, err := onOff()
		if err != nil {
			return err
		}
		return cl.SetSystemProxy(ctx, on)
	}
	return errors.New(use)
}

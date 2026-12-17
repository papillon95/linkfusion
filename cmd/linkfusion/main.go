// Command linkfusion spreads connections from local SOCKS5 and HTTP proxy
// ports across several network interfaces.
//
//	linkfusion [run] [flags]      run in the foreground (the default)
//	linkfusion list               list usable interfaces and their DNS servers
//	linkfusion check              show each interface's exit IP and latency
//	linkfusion doctor             network health check of every link
//	linkfusion report             write a diagnostic report (zip)
//	linkfusion clash              Clash / Mihomo dialer-proxy configuration
//	linkfusion ctl status|start|stop|tun on|off|proxy on|off
//	linkfusion restore            put back system proxy, routes and DNS left behind
//	linkfusion config init|path   write a default config file / show its path
//	linkfusion service install|uninstall|status
//	linkfusion version
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"linkfusion/internal/config"
	"linkfusion/internal/control"
	"linkfusion/internal/core"
	"linkfusion/internal/engine"
	"linkfusion/internal/nic"
	"linkfusion/internal/service"
	"linkfusion/internal/sysproxy"
	"linkfusion/internal/tunmode"
)

var version = "0.8.0"

func main() {
	args := os.Args[1:]
	cmd := "run"
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		cmd, args = args[0], args[1:]
	}
	var err error
	switch cmd {
	case "run":
		err = cmdRun(args)
	case "list":
		err = cmdList(args)
	case "check":
		err = cmdCheck(args)
	case "restore":
		err = cmdRestore(args)
	case "doctor":
		err = cmdDoctor(args)
	case "report":
		err = cmdReport(args)
	case "clash":
		err = cmdClash(args)
	case "get":
		err = cmdGet(args)
	case "uninstall":
		err = cmdUninstall(args)
	case "ctl":
		err = cmdCtl(args)
	case "config":
		err = cmdConfig(args)
	case "service":
		err = cmdService(args)
	case "version", "-version", "--version":
		fmt.Println("linkfusion", version)
	case "help", "-h", "--help":
		usage()
	default:
		usage()
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		fatal(err)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `LinkFusion `+version+` — use several network interfaces at once

Commands:
  run        run the proxies in the foreground (default; see run -h)
  list       list usable interfaces and their DNS servers
  check      show each interface's public exit IP and latency
  doctor     network health check: latency, loss, jitter, DNS, gateway, binding
  report     write a diagnostic report (zip) to send when something is wrong
  get        download one file in pieces over all networks at once: get URL [-o file]
  clash      print the Clash / Mihomo lines that route its nodes through LinkFusion
  ctl        control the running LinkFusion: status | start | stop | tun on|off | proxy on|off
  restore    restore system proxy, routes and DNS a crashed run left behind
  config     init: write a default config file;  path: print where it is
  service    install | uninstall | status  (needs sudo / Administrator)
  uninstall  remove LinkFusion completely and restore every setting it changed (needs sudo / Administrator)
  version    print the version
`)
}

// common holds the flags every command shares.
type common struct {
	configPath string
	machine    bool
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.configPath, "config", "", "config file (default: "+defaultConfigPath(false)+")")
	fs.BoolVar(&c.machine, "service", false, "use the machine-wide config and state (set by `service install`)")
}

func (c *common) path() string {
	if c.configPath != "" {
		return c.configPath
	}
	return defaultConfigPath(c.machine)
}

// stateDir keeps the system proxy state next to the config file.
func (c *common) stateDir() string { return filepath.Dir(c.path()) }

func defaultConfigPath(machine bool) string {
	return filepath.Join(config.Dir(machine), "config.json")
}

func newLogger(level string, verbose bool) *slog.Logger {
	return newLoggerTo(os.Stderr, level, verbose)
}

// serviceLog opens the Windows service's log file (a service has no
// console), starting it afresh once it passes 4 MB. Nil elsewhere.
func serviceLog(machine bool) io.Writer {
	if !machine || runtime.GOOS != "windows" {
		return nil
	}
	p := service.LogPath(runtime.GOOS, os.Getenv("ProgramData"))
	os.MkdirAll(filepath.Dir(p), 0o755)
	flag := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fi, err := os.Stat(p); err == nil && fi.Size() > 4<<20 {
		flag |= os.O_TRUNC
	}
	f, err := os.OpenFile(p, flag, 0o644)
	if err != nil {
		return nil
	}
	return f
}

func newLoggerTo(w io.Writer, level string, verbose bool) *slog.Logger {
	l := slog.LevelInfo
	switch level {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	}
	if verbose {
		l = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: l}))
	slog.SetDefault(log)
	return log
}

func cmdRun(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var c common
	c.register(fs)
	var (
		socksAddr   = fs.String("socks", "", "SOCKS5 listen address, \"off\" to disable (config: socks)")
		httpAddr    = fs.String("http", "", "HTTP proxy listen address, \"off\" to disable (config: http)")
		ifaces      = fs.String("if", "", "comma-separated interfaces to use, e.g. en0,en4 (config: interfaces)")
		weights     = fs.String("weights", "", "relative weights, e.g. en0=2,en4=1 (config: weights)")
		sticky      = fs.Duration("sticky", 0, "keep each host on one link for this long, e.g. 60s (config: sticky)")
		systemProxy = fs.Bool("system-proxy", false, "point the system proxy at LinkFusion while running (config: systemProxy)")
		tunMode     = fs.Bool("tun", false, "virtual network interface mode: capture every program's traffic, needs sudo / Administrator (config: tun)")
		statsEvery  = fs.Duration("stats", 2*time.Second, "print per-link rates this often (0 = off)")
		verbose     = fs.Bool("v", false, "debug logging: shows the rule chosen for every connection")
	)
	fs.Parse(args)

	cfg, err := config.Load(c.path())
	if err != nil {
		return err
	}
	// Flags given on the command line win over the file.
	var flagErr error
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "socks":
			cfg.Socks = offOr(*socksAddr)
		case "http":
			cfg.HTTP = offOr(*httpAddr)
		case "if":
			cfg.Interfaces = splitList(*ifaces)
		case "weights":
			cfg.Weights, flagErr = parseWeights(*weights)
		case "sticky":
			cfg.Sticky = config.Duration(*sticky)
		case "system-proxy":
			cfg.SystemProxy = *systemProxy
		case "tun":
			cfg.TUN = *tunMode
		}
	})
	if flagErr != nil {
		return flagErr
	}
	log := newLogger(cfg.LogLevel, *verbose)
	if w := serviceLog(c.machine); w != nil {
		// The file first: a service has no console, and MultiWriter stops at
		// the first writer that fails.
		log = newLoggerTo(io.MultiWriter(w, os.Stderr), cfg.LogLevel, *verbose)
	}

	run := func(ctx context.Context) error {
		m := core.NewManagerWith(cfg, c.path(), c.stateDir(), c.machine, version, log)
		ln, err := control.Listen(control.SocketPath(c.machine), c.machine)
		if err != nil {
			return err
		}
		defer ln.Close()
		go control.Serve(ln, m)
		if err := m.Start(); err != nil {
			return err
		}
		log.Info("LinkFusion "+version+" running", "config", c.path(), "rules", len(cfg.Rules), "control", ln.Addr())
		if *statsEvery > 0 && !c.machine {
			go printStats(ctx, func() []engine.LinkStats { return m.Status().Links }, *statsEvery)
		}
		<-ctx.Done()
		last := m.Status().Links
		err = m.Stop()
		if !c.machine {
			fmt.Fprintln(os.Stderr)
			printTotals(last)
		}
		return err
	}

	if ok, err := service.RunIfService(run); ok || err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return run(ctx)
}

func offOr(s string) string {
	if s == "off" || s == "none" {
		return ""
	}
	return s
}

func cmdList(args []string) error {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	ifaces := fs.String("if", "", "only these interfaces")
	fs.Parse(args)
	nics, err := nic.Discover(splitList(*ifaces))
	if err != nil {
		return err
	}
	if len(nics) == 0 {
		return errors.New("no usable network interface found")
	}
	for _, n := range nics {
		fmt.Printf("%s  DNS %v\n", n, n.DNSServers())
	}
	return nil
}

func cmdCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	var c common
	c.register(fs)
	ifaces := fs.String("if", "", "only these interfaces")
	fs.Parse(args)
	cfg, err := config.Load(c.path())
	if err != nil {
		return err
	}
	names := cfg.Interfaces
	if *ifaces != "" {
		names = splitList(*ifaces)
	}
	nics, err := nic.Discover(names)
	if err != nil {
		return err
	}
	if len(nics) == 0 {
		return errors.New("no usable network interface found")
	}
	dns := engine.DefaultDNS()
	if cfg.DNS.Mode != "" {
		dns.Mode = cfg.DNS.Mode
	}
	if len(cfg.DNS.DoH) > 0 {
		dns.DoH = cfg.DNS.DoH
	}
	if len(cfg.DNS.Fallback) > 0 {
		dns.Fallback = cfg.DNS.Fallback
	}
	var outs []engine.Outbound
	for _, n := range nics {
		outs = append(outs, engine.NewNICOutbound(n, dns))
	}
	if runCheck(outs) != 0 {
		return errors.New("some interfaces failed")
	}
	return nil
}

func cmdRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ExitOnError)
	var c common
	c.register(fs)
	fs.Parse(args)
	// Both, even if one fails: a failed proxy restore must not leave the
	// routes and DNS changed.
	m := sysproxy.New(c.stateDir())
	done, perr := m.Recover()
	if done {
		fmt.Println("System proxy settings restored.")
	}
	t := tunmode.New(c.stateDir())
	tdone, terr := t.Recover()
	if err := errors.Join(perr, terr); err != nil {
		return err
	}
	if tdone {
		fmt.Println("Routes and DNS settings restored.")
	}
	if !done && !tdone {
		fmt.Println("Nothing to restore: no saved settings in", filepath.Dir(m.StatePath()))
	}
	return nil
}

func cmdConfig(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: linkfusion config init|path [-config file] [-service]")
	}
	fs := flag.NewFlagSet("config", flag.ExitOnError)
	var c common
	c.register(fs)
	force := fs.Bool("force", false, "overwrite an existing file")
	fs.Parse(args[1:])
	switch args[0] {
	case "path":
		fmt.Println(c.path())
		return nil
	case "init":
		if _, err := os.Stat(c.path()); err == nil && !*force {
			return fmt.Errorf("%s already exists (use -force to overwrite)", c.path())
		}
		cfg := config.Default()
		cfg.Rules = []config.Rule{
			{Match: "domain-suffix:example-intranet.com", Action: "direct"},
		}
		if err := config.Save(c.path(), cfg); err != nil {
			return err
		}
		fmt.Println("Wrote", c.path())
		return nil
	}
	return fmt.Errorf("unknown config command %q", args[0])
}

func cmdService(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: linkfusion service install|uninstall|status [-config file]")
	}
	fs := flag.NewFlagSet("service", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file for the service (default: "+defaultConfigPath(true)+")")
	fs.Parse(args[1:])
	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
		runArgs := []string{"run", "-service", "-stats", "0"}
		path := defaultConfigPath(true)
		if *cfgPath != "" {
			if path, err = filepath.Abs(*cfgPath); err != nil {
				return err
			}
			runArgs = append(runArgs, "-config", path)
		}
		if _, err := config.Load(path); err != nil {
			return fmt.Errorf("the service would not start: %w", err)
		}
		if err := service.Install(service.Spec{Exe: exe, Args: runArgs}); err != nil {
			return err
		}
		fmt.Println("Installed and started. Config:", path)
		return nil
	case "uninstall":
		if err := service.Uninstall(); err != nil {
			return err
		}
		fmt.Println("Stopped and removed.")
		return nil
	case "status":
		st, err := service.Query()
		if err != nil {
			return err
		}
		switch {
		case !st.Installed:
			fmt.Println("not installed")
		case st.Running:
			fmt.Println("running;", st.Detail)
		default:
			fmt.Println("installed, not running;", st.Detail)
		}
		return nil
	}
	return fmt.Errorf("unknown service command %q", args[0])
}

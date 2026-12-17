package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"linkfusion/internal/engine"
	"linkfusion/internal/fetch"
	"linkfusion/internal/nic"
)

// cmdGet downloads one file over every usable network at once.
func cmdGet(args []string) error {
	fs := flag.NewFlagSet("get", flag.ExitOnError)
	out := fs.String("o", "", "where to save (default: the file name from the link, in the current folder)")
	ifs := fs.String("if", "", "comma-separated interfaces to use (default: all usable)")
	// Accept the URL before or after the flags.
	var url string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		url, args = args[0], args[1:]
	}
	fs.Parse(args)
	if url == "" && fs.NArg() > 0 {
		url = fs.Arg(0)
	}
	if url == "" {
		return errors.New("usage: linkfusion get URL [-o file] [-if en0,en4]")
	}
	var only []string
	if *ifs != "" {
		only = strings.Split(*ifs, ",")
	}
	nics, err := nic.Discover(only)
	if err != nil {
		return err
	}
	var paths []fetch.Path
	for _, n := range nics {
		o := engine.NewNICOutbound(n, engine.DefaultDNS())
		paths = append(paths, fetch.Path{Name: n.Name, Dial: o.DialContext})
	}
	if len(paths) == 0 {
		return errors.New("no usable network interface")
	}
	dest := *out
	reserved := false
	if dest == "" {
		// Never replace a file already here: pick "name (2)" and so on.
		if dest, err = fetch.Reserve(".", fetch.FileName(url, nil)); err != nil {
			return err
		}
		reserved = true
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	start := time.Now()
	p, err := fetch.Download(ctx, url, dest, paths, fetch.Options{}, func(p fetch.Progress) {
		pct := "?"
		if p.Total > 0 {
			pct = fmt.Sprintf("%3d%%", p.Done*100/p.Total)
		}
		line := fmt.Sprintf("\r%s  %s  ", pct, rate(p.Rate))
		for _, x := range p.Paths {
			line += fmt.Sprintf(" %s %s", x.Name, rate(x.Rate))
		}
		fmt.Fprint(os.Stderr, line+"   ")
	})
	fmt.Fprintln(os.Stderr)
	if err != nil {
		if reserved {
			fetch.Unreserve(dest)
		} else {
			os.Remove(dest + ".part")
		}
		return err
	}
	secs := time.Since(start).Seconds()
	fmt.Printf("saved %s: %d bytes in %.1fs, average %s", dest, p.Done, secs, rate(float64(p.Done)/secs))
	if !p.Split {
		fmt.Print(" (the server does not allow downloading in pieces, so one network was used)")
	}
	fmt.Println()
	for _, x := range p.Paths {
		fmt.Printf("  %-10s %d bytes\n", x.Name, x.Bytes)
	}
	return nil
}

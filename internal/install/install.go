// Package install removes LinkFusion from a computer without leaving
// anything behind: it stops the app and the service, puts back every
// system setting LinkFusion changed, and deletes its files. On Windows it
// also installs (the Setup program); on macOS the .pkg installs.
package install

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"linkfusion/internal/sysproxy"
	"linkfusion/internal/tunmode"
	"linkfusion/internal/wcm"
)

// Options controls an uninstall.
type Options struct {
	// KeepConfig leaves the configuration folders in place (for a
	// reinstall); state files are still processed.
	KeepConfig bool
	// Log receives one line per step.
	Log func(string)
}

func (o Options) log(format string, a ...any) {
	if o.Log != nil {
		o.Log(fmt.Sprintf(format, a...))
	}
}

// Layout is where LinkFusion's pieces live on this computer.
type Layout struct {
	App        string   // the application (bundle or folder) to delete
	Links      []string // symlinks to delete if they point into App
	Files      []string // single files to delete
	ConfigDirs []string // configuration and state folders, machine and user
	CacheDirs  []string // caches, deleted even when the configuration is kept
	Receipt    string   // macOS package receipt id to forget, or ""
}

// restoreState undoes settings recorded in every config folder. It runs
// after the service and app have stopped, so anything still recorded was
// left behind by a crash.
func restoreState(l Layout, o Options) error {
	var errs []error
	for _, d := range l.ConfigDirs {
		if ok, err := sysproxy.New(d).Recover(); err != nil {
			errs = append(errs, fmt.Errorf("restore system proxy (%s): %w", d, err))
		} else if ok {
			o.log("restored the system proxy settings saved in %s", d)
		}
		if ok, err := tunmode.New(d).Recover(); err != nil {
			errs = append(errs, fmt.Errorf("restore routes and DNS (%s): %w", d, err))
		} else if ok {
			o.log("restored the routes and DNS settings saved in %s", d)
		}
		if ok, err := wcm.Restore(d); err != nil {
			errs = append(errs, fmt.Errorf("restore the Windows network connection setting (%s): %w", d, err))
		} else if ok {
			o.log("put back the Windows setting for keeping several networks connected")
		}
	}
	return errors.Join(errs...)
}

// removeFiles deletes the application, links, files and (unless kept) the
// configuration folders. Missing ones are fine.
func removeFiles(l Layout, o Options) error {
	var errs []error
	rm := func(p string, all bool) {
		if p == "" {
			return
		}
		if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
			return
		}
		var err error
		if all {
			err = os.RemoveAll(p)
		} else {
			err = os.Remove(p)
		}
		if err != nil {
			errs = append(errs, err)
			return
		}
		o.log("removed %s", p)
	}
	for _, link := range l.Links {
		if target, err := os.Readlink(link); err == nil && l.App != "" && within(target, l.App) {
			rm(link, false)
		}
	}
	for _, f := range l.Files {
		rm(f, false)
	}
	if !o.KeepConfig {
		for _, d := range l.ConfigDirs {
			rm(d, true)
		}
	}
	for _, d := range l.CacheDirs {
		rm(d, true)
	}
	rm(l.App, true)
	return errors.Join(errs...)
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	path, dir = filepath.Clean(path), filepath.Clean(dir)
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

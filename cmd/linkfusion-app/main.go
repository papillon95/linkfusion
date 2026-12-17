// Command linkfusion-app is LinkFusion's desktop app: a menu bar (macOS)
// or tray (Windows) icon with a main window. It controls the background
// service when one is installed, and otherwise runs LinkFusion itself.
package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"image/color"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"linkfusion/internal/core"
)

var version = "0.8.1"

//go:embed frontend
var frontend embed.FS

func main() {
	web := flag.String("web", "", "serve the window's pages on this address and open no window, e.g. 127.0.0.1:18900 (for debugging)")
	dir := flag.String("dir", "", "run a built-in LinkFusion with its config and state in this folder (for testing)")
	assetsDir := flag.String("assets", "", "with -web: serve the pages from this folder instead of the built-in copy (for editing the UI)")
	iconDir := flag.String("export-icons", "", "write the app icon as a macOS .iconset into this folder and exit (used by the build script)")
	flag.Parse()
	if *iconDir != "" {
		if err := exportIcons(*iconDir); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(log)
	b := newBackend(log, *dir)

	site, _ := fs.Sub(frontend, "frontend")
	if *web != "" {
		if *assetsDir != "" {
			site = os.DirFS(*assetsDir)
		}
		serveWeb(*web, b, http.FileServer(http.FS(site)), log)
		return
	}
	var window *application.WebviewWindow
	app := application.New(application.Options{
		Name:        "LinkFusion",
		Description: "Use several network connections at once",
		Icon:        appIcon(256),
		Assets:      application.AssetOptions{Handler: b.handler(http.FileServer(http.FS(site)))},
		Mac: application.MacOptions{
			ActivationPolicy: application.ActivationPolicyAccessory, // menu bar app, no Dock icon
		},
		// The browser engine's cache: in our own folder, so uninstalling removes it.
		Windows: application.WindowsOptions{WebviewUserDataPath: webviewDataDir()},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "com.linkfusion.app",
			OnSecondInstanceLaunch: func(application.SecondInstanceData) {
				if window != nil {
					window.Show()
					window.Focus()
				}
			},
		},
		OnShutdown: b.Close,
	})

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:      "main",
		Title:     "LinkFusion",
		Width:     1040,
		Height:    700,
		MinWidth:  820,
		MinHeight: 560,
		URL:       "/",
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 38,
		},
	})
	// A menu bar app is not brought forward by macOS on its own: focus the
	// window at launch, and again when the app is opened while running
	// (double-clicking it in Finder, `open`, Spotlight).
	showWindow := func() { window.Show(); window.Focus() }
	app.Event.OnApplicationEvent(events.Common.ApplicationStarted, func(*application.ApplicationEvent) { showWindow() })
	if runtime.GOOS == "darwin" {
		app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { showWindow() })
	}
	// Closing the window keeps LinkFusion running in the menu bar / tray.
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		window.Hide()
		e.Cancel()
	})

	tray := app.SystemTray.New()
	if runtime.GOOS == "darwin" {
		tray.SetTemplateIcon(trayIcon(44, color.Black))
	} else {
		tray.SetIcon(appIcon(64))
	}
	tray.SetTooltip("LinkFusion")

	menu := app.NewMenu()
	statusItem := menu.Add(tr("正在启动…", "Starting…")).SetEnabled(false)
	linksItem := menu.Add("").SetEnabled(false)
	menu.AddSeparator()
	runItem := menu.Add(tr("停止聚合", "Stop combining"))
	tunItem := menu.AddCheckbox(tr("虚拟网卡模式", "TUN mode"), false)
	proxyItem := menu.AddCheckbox(tr("接管系统代理", "Use as system proxy"), false)
	menu.AddSeparator()
	menu.Add(tr("打开主窗口", "Open main window")).OnClick(func(*application.Context) { window.Show(); window.Focus() })
	quitLabel := tr("退出 LinkFusion", "Quit LinkFusion")
	if b.Mode == "service" {
		quitLabel = tr("退出界面（后台服务继续运行）", "Quit (background service keeps running)")
	}
	menu.Add(quitLabel).OnClick(func(*application.Context) { app.Quit() })

	var last core.Status
	runItem.OnClick(func(*application.Context) {
		if err := b.SetRunning(!last.Running); err != nil {
			showError(app, err)
		}
	})
	tunItem.OnClick(func(ctx *application.Context) {
		on := ctx.ClickedMenuItem().Checked()
		go func() {
			if err := b.SetTUN(on); err != nil {
				showError(app, err)
			}
		}()
	})
	proxyItem.OnClick(func(ctx *application.Context) {
		if err := b.SetSystemProxy(ctx.ClickedMenuItem().Checked()); err != nil {
			showError(app, err)
		}
	})
	tray.SetMenu(menu)
	tray.OnClick(func() { tray.OpenMenu() })

	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for range t.C {
			st, err := b.Status()
			if err != nil {
				statusItem.SetLabel(tr("未连接到 LinkFusion 服务", "Not connected to the LinkFusion service"))
				linksItem.SetLabel(err.Error())
				tray.SetLabel("")
				menu.Update()
				continue
			}
			last = st
			healthy := 0
			for _, l := range st.Links {
				if l.Healthy {
					healthy++
				}
			}
			switch {
			case st.Running:
				mode := ""
				if st.TUN != "" {
					mode = tr("（虚拟网卡）", " (TUN mode)")
				}
				statusItem.SetLabel(fmt.Sprintf(tr("聚合中%s · ↓ %s  ↑ %s", "Combining%s · ↓ %s  ↑ %s"), mode, rate(st.RxRate), rate(st.TxRate)))
				linksItem.SetLabel(fmt.Sprintf(tr("%d 条线路可用，共 %d 条 · %d 个连接", "%d of %d networks working · %d connections"), healthy, len(st.Links), st.Conns))
				runItem.SetLabel(tr("停止聚合", "Stop combining"))
			case st.Error != "":
				statusItem.SetLabel(tr("启动失败", "Failed to start"))
				linksItem.SetLabel(st.Error)
				runItem.SetLabel(tr("重新开启聚合", "Start combining again"))
			default:
				statusItem.SetLabel(tr("已停止", "Stopped"))
				linksItem.SetLabel("")
				runItem.SetLabel(tr("开启聚合", "Start combining"))
			}
			linksItem.SetHidden(linksItem.Label() == "")
			proxyItem.SetChecked(st.SystemProxy)
			proxyItem.SetEnabled(st.Running)
			tunItem.SetChecked(st.TUN != "")
			tunItem.SetEnabled(st.Running)
			menu.Update()
			if runtime.GOOS == "darwin" {
				if st.Running && st.RxRate >= 1024 {
					tray.SetLabel(rate(st.RxRate))
				} else {
					tray.SetLabel("")
				}
			}
			tray.SetTooltip("LinkFusion · " + statusItem.Label())
		}
	}()

	if err := app.Run(); err != nil {
		log.Error("app", "err", err)
		b.Close()
		os.Exit(1)
	}
}

func showError(app *application.App, err error) {
	app.Dialog.Error().SetTitle("LinkFusion").SetMessage(err.Error()).Show()
}

func rate(bps float64) string {
	switch {
	case bps >= 1<<30:
		return fmt.Sprintf("%.1f GB/s", bps/(1<<30))
	case bps >= 1<<20:
		return fmt.Sprintf("%.1f MB/s", bps/(1<<20))
	case bps >= 1<<10:
		return fmt.Sprintf("%.0f KB/s", bps/(1<<10))
	}
	return fmt.Sprintf("%.0f B/s", bps)
}

// localOnly refuses requests that a web page elsewhere could make: a Host
// that is not this computer (DNS rebinding) or a write from another origin
// (a page POSTing to localhost).
func localOnly(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		ip := net.ParseIP(host)
		if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && o != "http://"+r.Host {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

// serveWeb serves the UI over plain HTTP until interrupted.
func serveWeb(addr string, b *backend, assets http.Handler, log *slog.Logger) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: addr, Handler: localOnly(b.handler(assets))}
	go func() {
		<-ctx.Done()
		srv.Close()
	}()
	log.Info("serving the UI", "url", "http://"+addr+"/")
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Error("web", "err", err)
	}
	b.Close()
}

// exportIcons writes the sizes iconutil needs to build an .icns file.
func exportIcons(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, sz := range []int{16, 32, 128, 256, 512} {
		for _, scale := range []int{1, 2} {
			name := fmt.Sprintf("icon_%dx%d.png", sz, sz)
			if scale == 2 {
				name = fmt.Sprintf("icon_%dx%d@2x.png", sz, sz)
			}
			if err := os.WriteFile(filepath.Join(dir, name), appIcon(sz*scale), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

// webviewDataDir is where WebView2 keeps its cache on Windows:
// %LOCALAPPDATA%\LinkFusion\WebView2 (Wails would use %APPDATA%\LinkFusion.exe).
func webviewDataDir() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	if d, err := os.UserCacheDir(); err == nil {
		return filepath.Join(d, "LinkFusion", "WebView2")
	}
	return ""
}

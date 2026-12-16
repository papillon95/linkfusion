//go:build windows

package main

import (
	"bufio"
	"embed"
	"fmt"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"

	"linkfusion/internal/install"
)

var version = "0.6.0-phase6"

//go:embed payload
var payload embed.FS

func run() {
	if len(os.Args) == 4 && os.Args[1] == install.CleanupFlag {
		install.RunCleanup(os.Args[2], os.Args[3])
		return
	}
	var uninstall, quiet, keep bool
	for _, a := range os.Args[1:] {
		switch strings.ToLower(strings.TrimLeft(a, "/-")) {
		case "uninstall", "u":
			uninstall = true
		case "quiet", "q", "s", "silent":
			quiet = true
		case "keep-config":
			keep = true
		}
	}
	if !install.IsAdmin() {
		if err := elevate(); err != nil {
			fail(quiet, fmt.Errorf("需要管理员权限：%w", err))
		}
		return // the elevated copy does the work
	}
	log := func(s string) { fmt.Println(" ", s) }
	if uninstall {
		fmt.Println("卸载 LinkFusion " + version)
		fmt.Println("将退出 LinkFusion、停止后台服务、还原它改过的系统代理/路由/DNS，并删除程序文件" + map[bool]string{true: "（保留设置）", false: "和设置"}[keep] + "。")
		if !quiet && !confirm("继续卸载？") {
			return
		}
		if err := install.UninstallWindows(install.Options{KeepConfig: keep, Log: log}); err != nil {
			fail(quiet, err)
		}
		done(quiet, "LinkFusion 已卸载。")
		return
	}
	fmt.Println("安装 LinkFusion " + version + " 到 " + install.WinDir())
	fmt.Println("将安装程序、后台服务和“开始”菜单快捷方式；已有的设置会保留。")
	if !quiet && !confirm("继续安装？") {
		return
	}
	files, err := payloadFiles()
	if err != nil {
		fail(quiet, err)
	}
	if err := install.InstallWindows(files, version, install.Options{Log: log}); err != nil {
		fail(quiet, err)
	}
	done(quiet, "安装完成。可从“开始”菜单打开 LinkFusion；卸载请到“设置 → 应用 → 已安装的应用”。")
	if !quiet {
		startApp()
	}
}

func payloadFiles() ([]install.Payload, error) {
	var files []install.Payload
	for _, name := range []string{install.WinAppExe, install.WinCLIExe, install.WinDLL} {
		data, err := payload.ReadFile(path.Join("payload", name))
		if err != nil {
			return nil, fmt.Errorf("安装包不完整，缺少 %s（请用 scripts/build-windows-setup.sh 构建）", name)
		}
		files = append(files, install.Payload{Name: name, Data: data})
	}
	return files, nil
}

// elevate starts this program again with administrator rights (the UAC prompt).
func elevate() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := make([]string, 0, len(os.Args))
	for _, a := range os.Args[1:] {
		args = append(args, syscall.EscapeArg(a))
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(exe)
	params, _ := windows.UTF16PtrFromString(strings.Join(args, " "))
	return windows.ShellExecute(0, verb, file, params, nil, windows.SW_SHOWNORMAL)
}

func startApp() {
	exe := install.WinDir() + `\` + install.WinAppExe
	file, _ := windows.UTF16PtrFromString(exe)
	windows.ShellExecute(0, nil, file, nil, nil, windows.SW_SHOWNORMAL)
}

var in = bufio.NewReader(os.Stdin)

func confirm(q string) bool {
	fmt.Print(q + " [Y/n] ")
	line, _ := in.ReadString('\n')
	a := strings.ToLower(strings.TrimSpace(line))
	return a == "" || a == "y" || a == "yes" || a == "是"
}

func done(quiet bool, msg string) {
	fmt.Println(msg)
	if !quiet {
		fmt.Print("按回车键关闭…")
		in.ReadString('\n')
	}
}

func fail(quiet bool, err error) {
	fmt.Println("出错了：", err)
	if !quiet {
		fmt.Print("按回车键关闭…")
		in.ReadString('\n')
	}
	os.Exit(1)
}

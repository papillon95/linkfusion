// Command linkfusion-setup is the Windows installer: LinkFusion-Setup.exe.
//
//	LinkFusion-Setup.exe                 install (or upgrade, keeping the settings)
//	LinkFusion-Setup.exe /uninstall      remove everything, restoring system settings
//	add /quiet to skip the questions, /keep-config to keep the settings on uninstall
//
// It carries the window app, the command line tool and wintun.dll, asks for
// administrator rights itself, and copies itself into the install folder,
// where "Apps & features" runs it to uninstall.
package main

func main() { run() }

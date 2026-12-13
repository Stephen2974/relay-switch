//go:build windows

package main

import "golang.org/x/sys/windows"

func startupError(detail string) {
	msg, _ := windows.UTF16PtrFromString(detail)
	title, _ := windows.UTF16PtrFromString("Relay Switch · 启动失败")
	_, _ = windows.MessageBox(0, msg, title, windows.MB_ICONERROR|windows.MB_OK)
}

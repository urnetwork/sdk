//go:build windows && !ios_extension && !sidecar_http

package sdk

import (
	"syscall"

	"golang.org/x/sys/windows"
)

// No console window for the app-daemon command.
func sidecarDaemonProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
}

// Linux's rule alone: a person's own ur is installed under their profile here.
func sidecarDaemonRootOwned(path string) bool {
	return true
}

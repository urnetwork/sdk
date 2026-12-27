//go:build !ios_extension && !js && !sidecar_http && (!ios || macos) && !android && !windows

package sdk

import (
	"os"
	"path/filepath"
	"syscall"
)

// A session of its own, so a signal to the app's group does not reach the daemon while it starts.
func sidecarDaemonProcessAttributes() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// Whether the program path leads to, and every folder above it, is root's and no one else's to write.
func sidecarDaemonRootOwned(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	// the link's own folders decide what it names
	for _, start := range []string{resolved, filepath.Dir(path)} {
		for at := start; ; at = filepath.Dir(at) {
			info, err := os.Stat(at)
			if err != nil {
				return false
			}
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok || stat.Uid != 0 || info.Mode().Perm()&0o022 != 0 {
				return false
			}
			if at == filepath.Dir(at) {
				break
			}
		}
	}
	return true
}

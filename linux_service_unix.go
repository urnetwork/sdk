//go:build !ios_extension && !js && !sidecar_http && !ios && !android && !windows

package sdk

import "golang.org/x/sys/unix"

// Nil where this process may write to folder, and EROFS where nobody can.
func linuxServiceWritable(folder string) error {
	return unix.Access(folder, unix.W_OK)
}

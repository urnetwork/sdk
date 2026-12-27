//go:build !ios_extension

package sdk

// sidecar_limits.go -- the bounds that an app checks before it hands something over, as while it reads a file that the person
// picked. What takes it checks again, against its own.

const (
	// one picture for Support as it is sent, which the app makes smaller, and its longest side, so that a screen stays readable
	SidecarSupportPictureMaxByteCount      = 2 * 1024 * 1024
	SidecarSupportPictureMaxEdgePixelCount = 3200
	// a key for a git server, read from a file
	SidecarGitKeyFileMaxByteCount = 64 * 1024
	// the archive of a program
	SidecarProgramFileMaxByteCount = 64 * 1024 * 1024
	SidecarPortMin                 = 1
	SidecarPortMax                 = 65535
)

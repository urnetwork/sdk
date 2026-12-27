//go:build !ios_extension && !js

package sdk

// sidecar_native_host.go -- a desktop app's program as the native host that a browser
// starts for URnetwork's extension (the root's native_host_app.go): on a computer with
// the app and no ur, the app's own program is what the browser can start. The app's
// first instructions ask IsSidecarNativeHost, before it opens a window, a log or its
// single instance, and exit with what RunSidecarNativeHost answers.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/nativehost"
)

// Opens the app for a person who pressed so in their browser.
type SidecarNativeHostApp interface {
	// Starts the app's program without arguments, detached from this process: Firefox
	// ends what its native host started with it. False where it could not
	OpenApp() bool
}

func sidecarNativeHostOpen(app SidecarNativeHostApp) error {
	if app == nil || !app.OpenApp() {
		return errors.New("the app could not be started")
	}
	return nil
}

// Whether the app's program was started as a browser's native host, by its arguments
// without its own name. On a Mac those are the browser's alone.
func IsSidecarNativeHost(arguments *StringList) bool {
	return arguments != nil && (sidecar.IsAppNativeHost(arguments.getAll()) || nativehost.StartedByBrowser(arguments.getAll()))
}

// Serves the browser on this process's stdin and stdout until its stream ends, and
// answers the process's exit code. app may be nil.
func RunSidecarNativeHost(arguments *StringList, app SidecarNativeHostApp) int {
	if arguments == nil {
		return 1
	}
	return sidecar.RunAppNativeHost(context.Background(), arguments.getAll(), func() error { return sidecarNativeHostOpen(app) })
}

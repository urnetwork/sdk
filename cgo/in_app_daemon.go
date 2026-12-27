//go:build ((linux && !android) || windows) && !sdk_no_daemon

package main

// ur's daemon for a desktop app that runs it in its own process (../sidecar_in_app.go): linked here and nowhere else, so
// no other build of the sdk carries it. A build for a language package may leave it out with the tag sdk_no_daemon.
import (
	_ "github.com/urnetwork/sidecar/cli"
)

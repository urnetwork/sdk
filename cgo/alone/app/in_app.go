//go:build sidecar_alone && linux && !sdk_mobile_bind

package main

// Windows' and Linux's app holds ur's daemon, as their sdk library links it (../../in_app_daemon.go). No phone's build does.
import (
	_ "github.com/urnetwork/sidecar/cli"
)

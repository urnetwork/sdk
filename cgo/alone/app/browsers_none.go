//go:build sidecar_alone && sdk_mobile_bind && !macos && !(darwin && !ios)

package main

import (
	"github.com/urnetwork/sdk"
)

// A phone's app: no browser starts it.
func servesBrowser() {}

func (self *app) serveBrowsers(host *sdk.SidecarAppHost) {}

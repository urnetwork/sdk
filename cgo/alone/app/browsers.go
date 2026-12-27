//go:build sidecar_alone && (!sdk_mobile_bind || macos || (darwin && !ios))

package main

// browsers.go -- the app's program as a browser starts it for our extension, and the Mac app's own service for it.

import (
	"encoding/json"
	"os"

	"github.com/urnetwork/sdk"
)

// linux app/src/NativeHost.cpp: RunIfStarted, windows app/src/App/main.cpp: wWinMain, and apple's main, each before anything else.
// The process ends here where a browser started it.
func servesBrowser() {
	arguments := sdk.NewStringList()
	for _, argument := range os.Args[1:] {
		arguments.Add(argument)
	}
	if !sdk.IsSidecarNativeHost(arguments) {
		return
	}
	config := &Config{}
	if err := json.Unmarshal([]byte(os.Getenv(configEnv)), config); err != nil {
		os.Exit(2)
	}
	if start := starts[config.App]; start == nil || start.browsers == "" {
		os.Exit(2)
	} else if start.browsers == "app" {
		os.Exit(sdk.RunSidecarNativeHostIn(arguments, config.Directory, nil))
	}
	os.Exit(sdk.RunSidecarNativeHost(arguments, nil))
}

// apple: ServeBrowsers in the app group's folder, after SetPersonUnlock
func (self *app) serveBrowsers(host *sdk.SidecarAppHost) {
	if self.start.browsers == "app" {
		host.ServeBrowsers(self.config.Directory)
	}
}

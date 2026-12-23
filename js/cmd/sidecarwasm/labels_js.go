//go:build js && wasm && sidecar_page

// The network's label on ur.io (§12.5's label row; DESIGN-COMPUTE §39.13): the page Worker of one of the member's own
// devices reads its network's label from api at each client generation, as `ur daemon` and the apps do for theirs, so
// a file's `ur://` name reads the same in the browser as on the device that wrote it, and one written there opens
// here. The root it is kept under is the host list's, whatever environment's urls the page opened with, as the apps
// take it. A page that is not a member's device, and a quick burner, read no label.

package main

import (
	"github.com/urnetwork/sidecar"
)

func init() {
	registerPageComponent(&pageComponentRegistration{name: "network label", configure: configurePageLabel, start: startPageLabel})
}

// Names the user root the label is kept under, where the page's urls came without one.
func configurePageLabel(settings *sidecar.SidecarSettings) error {
	if settings.UserRoot != "" {
		return nil
	}
	list, err := sidecar.SidecarHostListV1()
	if err != nil {
		return err
	}
	settings.UserRoot = list.UserRoot
	return nil
}

// The network's label refresh, until the network closes.
type pageLabel struct {
	remove func()
}

// Adds the label refresh to a member's own device.
func startPageLabel(network *pageNetwork) (pageComponent, error) {
	if network.ephemeral || !network.memberDevice {
		return nil, sidecar.ErrDeviceSealRefused
	}
	remove, err := network.local.AddComponent(network.local.NewNetworkLabelRefreshComponent(nil))
	if err != nil {
		return nil, err
	}
	return &pageLabel{remove: remove}, nil
}

// Ends the refresh.
func (self *pageLabel) Close() {
	self.remove()
}

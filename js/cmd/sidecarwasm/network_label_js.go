//go:build js && wasm && sidecar_page

// The network's own names in ur.io's page Worker (sidecar DESIGN.md §12.5): the label and alias that the addresses of its
// mail are spelled under. With none of them no inbox, address or category can be read. Every other host of the core adds
// the dns component, which follows the zone: its hints bring a rename while the page is open, and a label that comes later
// than the page. The page adds it too, and beside it the label refresh, as ur daemon does, which asks api alone at each
// client generation: the names then come also from an environment whose dns block answers no page (GET /dns/zone is read
// from another origin, which dns.yml's browser_origins has to name).

package main

import (
	"github.com/urnetwork/sidecar"
)

const pageNetworkLabelPartName = "network-label"

func init() {
	registerPageComponent(&pageComponentRegistration{
		name:      pageNetworkLabelPartName,
		configure: configurePageNetworkLabel,
		start:     startPageNetworkLabel,
	})
}

// The part's two components are the Sidecar's own, which ends them with itself.
type pageNetworkLabel struct{}

func (pageNetworkLabel) Close() {}

// The root that the names sit under. An environment's urls name none, so it is the host table's, as in every app
// (sdk's sidecar_host.go).
func configurePageNetworkLabel(settings *sidecar.SidecarSettings) error {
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

func startPageNetworkLabel(network *pageNetwork) (pageComponent, error) {
	if network == nil || network.local == nil {
		return nil, errPageView
	}
	for _, component := range []sidecar.SidecarComponent{
		network.local.NewDnsComponent(),
		network.local.NewNetworkLabelRefreshComponent(nil),
	} {
		if _, err := network.local.AddComponent(component); err != nil {
			return nil, err
		}
	}
	return pageNetworkLabel{}, nil
}

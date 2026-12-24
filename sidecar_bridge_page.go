//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_page.go -- what ur.io's Bridge shows (owner decision 1165): the
// network's lists as a browser may use them, and the rule that would open a
// blocked endpoint, which the person's passkey adds. A browser has no ports and
// sends nothing into the network, so its own row is left out, an address is copied
// for a device that runs URnetwork, and a public name alone opens.
//
// It is apart from the page's source (sidecar_bridge_view_source_js.go), which no
// native test builds.

import (
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

// The lists as a page shows them. An entry says what the network's rules let the
// person's devices reach, and nothing of it is asked for or hidden here.
func sidecarBridgePageList(list *sidecar.ListenersAppList) *sidecar.ListenersAppList {
	page := *list
	page.Devices = slices.DeleteFunc(slices.Clone(list.Devices), func(device *sidecar.ListenersAppDevice) bool {
		return device == nil || device.Whose == sidecarBridgeThisDevice
	})
	for i, device := range page.Devices {
		shown := *device
		shown.Entries = make([]*sidecar.ListenersAppEntry, 0, len(device.Entries))
		for _, entry := range device.Entries {
			if entry == nil {
				continue
			}
			each := *entry
			// nobody asks for access here
			each.Ask = false
			if each.Kind != sidecarBridgeKindTls {
				// a port of the network, which a browser does not reach
				each.Openable, each.OpenUrl = false, ""
			}
			shown.Entries = append(shown.Entries, &each)
		}
		page.Devices[i] = &shown
	}
	return &page
}

// A view that is over hides the lists that it showed: they would pass for current.
func sidecarBridgePageError(err error) error {
	if errors.Is(err, sidecar.ErrListenersViewOver) {
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	return err
}

// The rule that would open an endpoint. The person's passkey adds it (owner decision
// 1165), so a browser that holds none only shows it: it is added in an app.
func sidecarBridgePagePlan(plan *sidecar.ListenersRulePlan, presenceHeld bool) *sidecar.ListenersRulePlan {
	page := *plan
	if !presenceHeld {
		page.PlanId, page.MayEdit = "", false
	}
	return &page
}

// A public name's sign-in, to read: the device that publishes it changes it.
func sidecarBridgePageNames(state *sidecar.TlsSignInState) *sidecar.TlsSignInState {
	page := &sidecar.TlsSignInState{Endpoints: make([]*sidecar.TlsSignInEndpoint, 0, len(state.Endpoints))}
	for _, endpoint := range state.Endpoints {
		if endpoint != nil {
			each := *endpoint
			each.Published, each.Url = false, ""
			page.Endpoints = append(page.Endpoints, &each)
		}
	}
	return page
}

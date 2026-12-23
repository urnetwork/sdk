//go:build js && wasm && sidecar_page

package main

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// A member's own device reads its network's label under the host list's user root, as the apps do, once. A page that is
// no device of the member's reads none.
func TestPageNetworkLabelIsReadByTheMembersDevice(t *testing.T) {
	list, err := sidecar.SidecarHostListV1()
	if err != nil {
		t.Fatal(err)
	}
	for _, memberDevice := range []bool{true, false} {
		installTestPageWebSocket(t)
		worker := testPageWorker(t)
		if _, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), Urls: testPageServiceUrls(), MemberDevice: memberDevice}); err != nil {
			t.Fatal(err)
		}
		network := worker.current()
		if network.settings.UserRoot == "" || network.settings.UserRoot != list.UserRoot {
			t.Fatalf("the page keeps its label under %q, not %q", network.settings.UserRoot, list.UserRoot)
		}
		remove, err := network.local.AddComponent(network.local.NewNetworkLabelRefreshComponent(nil))
		if err == nil {
			remove()
		}
		if reads := err != nil; reads != memberDevice {
			t.Fatalf("a page with member device %v reads the label: %v (%v)", memberDevice, reads, err)
		}
	}
}

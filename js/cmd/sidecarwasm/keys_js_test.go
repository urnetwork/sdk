//go:build js && wasm && sidecar_page

// The hold of the person's provider keys is an enrolled member's, never a legacy or burner Worker's.
package main

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// Whether the network's status shows the keys' part as running.
func testProviderKeysRun(status *pageStatusView) bool {
	for _, component := range status.Components {
		if component.Name == "keys" && component.State == pageComponentStateRunning {
			return true
		}
	}
	return false
}

// A member's Worker holds them once, and a sign-out ends the hold with the Worker left open.
func TestPageProviderKeysNeedMember(t *testing.T) {
	if testProviderKeysRun(testOpenNetwork(t, testPageWorker(t), sidecar.NewId())) {
		t.Fatal("a legacy Worker holds provider keys")
	}
	for _, registration := range pageComponentRegistrations {
		if registration.name != "keys" {
			continue
		}
		if _, err := registration.start(&pageNetwork{memberDevice: true, ephemeral: true}); err == nil {
			t.Fatal("a burner holds provider keys")
		}
	}
	worker := testPageWorker(t)
	status, err := worker.open(&pageOpenConfig{NetworkId: sidecar.NewId().String(), MemberId: testMemberId.String(), Urls: testPageServiceUrls(), MemberDevice: true})
	if err != nil {
		t.Fatal(err)
	}
	if !testProviderKeysRun(status) {
		t.Fatal("the member's Worker holds no provider keys")
	}
	network := worker.current()
	if detach, err := network.local.InstallPageProviderKeys(); err == nil || detach != nil {
		t.Fatal("a second hold of the provider keys")
	}
	network.signedOut()
	detach, err := network.local.InstallPageProviderKeys()
	if err != nil {
		t.Fatal("sign-out left the hold of the provider keys")
	}
	detach()
}

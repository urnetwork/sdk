//go:build !ios_extension && !js && !ios && !android && !sdk_mobile_bind

// The actual app path to both cloud adapters. Listing offers neither signs in nor starts a VM.

package sdk

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A default enrolled core offers both adapters without contacting either cloud. With no release OAuth client the
// explicit project request is still unavailable and opens no browser.
func TestSidecarCloudLocalOffersBothAdapters(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	host := &testCloudConnectHost{}
	local.SetConnectHost(host)
	setup := local.CloudSetup()
	if setup == nil {
		t.Fatal("the local app has no setup wizard")
	}
	var offers []*sidecar.CloudOffer
	if err := json.Unmarshal([]byte(testAppCloudOffers(t, setup)), &offers); err != nil {
		t.Fatal(err)
	}
	if len(offers) != 2 || offers[0].Cloud != sidecar.CloudAws || offers[1].Cloud != sidecar.CloudGcp || len(host.opened) != 0 {
		t.Fatalf("local offers before sign-in: %d clouds and %d browser calls", len(offers), len(host.opened))
	}
	callback, answer := testCloudCallback[*SidecarCloudResourceList](t)
	setup.Status(callback)
	// with no config verified yet, servers that only another device names must not look as if there were none
	if inventory, err := answer(); inventory != nil || !errors.Is(err, sidecar.ErrSidecarActNoAuthority) {
		t.Fatalf("the member's servers without a verified config: %+v, %v", inventory, err)
	}
	picker, ok := any(setup).(interface {
		Projects(callback SidecarBytesCallback)
	})
	if !ok {
		t.Fatal("no local project picker")
	}
	read, projectAnswer := testCloudCallback[*SidecarBytes](t)
	picker.Projects(read)
	if result, err := projectAnswer(); err != nil || result == nil || result.Ok ||
		result.Code != sidecar.CloudCodeNotOffered || len(host.opened) != 0 {
		t.Fatalf("a build without an OAuth client: %+v, %v", result, err)
	}
}

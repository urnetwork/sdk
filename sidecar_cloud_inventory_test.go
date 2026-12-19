//go:build !js && !ios && !android && !sdk_mobile_bind && !ios_extension

// The credential inventory from an app over a local device and a real control socket (QD-1859).

package sdk

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A credential without a stack is deleted, an inaccessible VM fails on its own, and an ordinary row matches Resource.
func TestSidecarCloudListsDeviceCredentials(t *testing.T) {
	world := newTestCloudDaemonWorld(t)
	running := sidecar.NewId()
	refused := sidecar.NewId()
	deleted := sidecar.NewId()
	keep := func(id sidecar.Id, account string) {
		t.Helper()
		credential := &sidecar.CloudCredential{
			StackId: id, Cloud: sidecar.CloudGcp, Account: account,
			Identifiers: map[string]string{"pool": testCloudCanary},
		}
		if err := world.adapter.credentials.Put(credential); err != nil {
			t.Fatal(err)
		}
	}
	keep(running, testCloudAccount)
	keep(refused, testCloudAccount)
	keep(deleted, testCloudAccount)
	world.madeStack(t, running)
	world.madeStack(t, refused)
	keep(refused, "removed-account")
	for _, setup := range []*SidecarCloudSetup{world.local.CloudSetup(), world.remote.CloudSetup()} {
		callback, answer := testCloudCallback[*SidecarCloudResourceList](t)
		setup.Status(callback)
		list, err := answer()
		if err != nil || list == nil || list.Len() != 3 {
			t.Errorf("the three credentials: %+v, %v", list, err)
			continue
		}
		rows := map[Id]*SidecarCloudResource{}
		for _, resource := range list.getAll() {
			if resource == nil || resource.ResourceId == nil {
				t.Fatal("a row lost its stack id")
			}
			rows[*resource.ResourceId] = resource
			if encoded, err := json.Marshal(resource); err != nil || strings.Contains(string(encoded), testCloudCanary) {
				t.Fatalf("a credential appeared in inventory or a resource did not encode: %v", err)
			}
		}
		resource := rows[*sidecarIdOfValue(running)]
		one, err := testCloudResourceJson(t, setup, running)
		encoded, encodeErr := json.Marshal(resource)
		if err != nil || encodeErr != nil || string(encoded) != one {
			t.Fatalf("the running VM differs from Resource: %s, %s, %v, %v", encoded, one, err, encodeErr)
		}
		failed := rows[*sidecarIdOfValue(refused)]
		if failed == nil || failed.State != sidecarCloudStateFailed || failed.Code != sidecar.CloudCodeAccessRemoved || failed.Size != "cpu-2" {
			t.Fatalf("the refused VM: %+v", failed)
		}
		gone := rows[*sidecarIdOfValue(deleted)]
		if gone == nil || gone.State != sidecarCloudStateDeleted || gone.Code != "" {
			t.Fatalf("the deleted record: %+v", gone)
		}
	}
}

// CL10's Sign in here needs only the member's stack record. Asking the VM for its status first would
// require the credential this device is signing in to obtain.
func TestSidecarCloudSignsInHereWithoutCredential(t *testing.T) {
	world := newTestCloudDaemonWorld(t)
	id := sidecar.NewId()
	credential := &sidecar.CloudCredential{StackId: id, Cloud: sidecar.CloudGcp, Account: testCloudAccount}
	if err := world.adapter.credentials.Put(credential); err != nil {
		t.Fatal(err)
	}
	world.madeStack(t, id)
	for _, setup := range []*SidecarCloudSetup{world.local.CloudSetup(), world.remote.CloudSetup()} {
		if err := world.adapter.credentials.Delete(id); err != nil {
			t.Fatal(err)
		}
		before := len(world.adapter.taken())
		result := testCloudResult(t, func(callback SidecarResultCallback) {
			setup.SignInTo(sidecarIdOfValue(id), callback)
		})
		if !result.Ok || result.Value != testCloudAccount {
			t.Errorf("sign-in required a credential before opening its page: %+v", result)
			continue
		}
		if calls := world.adapter.taken()[before:]; len(calls) != 0 {
			t.Fatalf("queried the VM before sign-in: %v", calls)
		}
		if got, err := world.adapter.credentials.Get(id); err != nil || got == nil || got.Account != testCloudAccount {
			t.Fatal("the new device kept no credential")
		}
		if _, err := testCloudResourceJson(t, setup, id); err != nil {
			t.Fatalf("the signed-in device could not read its VM: %v", err)
		}
	}
}

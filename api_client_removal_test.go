//go:build !ios_extension

package sdk

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
)

// Signs a removal as the app's Sidecar does, or answers err.
type testingClientRemovalSigner struct {
	err    error
	signed chan Id
}

func (self *testingClientRemovalSigner) signClientRemoval(ctx context.Context, clientIds []*Id) ([]byte, error) {
	self.signed <- *clientIds[0]
	if self.err != nil {
		return nil, self.err
	}
	return []byte("signed " + clientIds[0].String()), nil
}

// Another person's device of a Team goes with this device's signature, asked for only where the server wants it. Without
// one it stays listed, and the list says that it wasn't signed rather than that it is gone.
func TestManageDevicesSignsTheRemovalOfAnothersDevice(t *testing.T) {
	for name, test := range map[string]struct {
		needed  bool
		signer  *testingClientRemovalSigner
		errorId string
		signs   int
	}{
		"their own":  {signer: &testingClientRemovalSigner{}},
		"another's":  {needed: true, signer: &testingClientRemovalSigner{}, signs: 1},
		"not signed": {needed: true, signer: &testingClientRemovalSigner{err: errors.New("not confirmed")}, errorId: ManageDevicesErrorRemoveUnsigned, signs: 1},
		"no signer":  {needed: true, errorId: ManageDevicesErrorRemoveUnsigned},
	} {
		t.Run(name, func(t *testing.T) {
			clientId := NewId()
			server := &testingManageDevicesServer{
				removeSigned: test.needed,
				devices:      []*NetworkClientInfo{testingManagedClient(clientId, "Laptop", "", 1_000, false)},
			}
			api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
			server.install(t, api)
			if test.signer != nil {
				test.signer.signed = make(chan Id, 4)
				api.setClientRemovalSigner(test.signer)
			}
			vc := api.OpenManageDevicesViewController()
			defer vc.Close()
			listener := newTestingManageDevicesListener()
			defer vc.AddManageDevicesListener(listener).Close()
			vc.Start()
			listener.until(t, "the list did not load", func(snapshot *ManageDevicesSnapshot) bool { return snapshot.Loaded && !snapshot.Loading })
			vc.RemoveDevice(clientId)
			listener.until(t, "no removal began", func(snapshot *ManageDevicesSnapshot) bool { return snapshot.RemovingClientId != nil })
			snapshot := listener.until(t, "the removal did not end", func(snapshot *ManageDevicesSnapshot) bool { return snapshot.RemovingClientId == nil })
			connect.AssertEqual(t, snapshot.ErrorId, test.errorId)
			gone := test.errorId == ManageDevicesErrorNone
			connect.AssertEqual(t, snapshot.Devices.Len() == 0, gone)
			connect.AssertEqual(t, slices.Equal(server.removedClientIds(), []Id{*clientId}), gone)
			if test.signer != nil {
				connect.AssertEqual(t, len(test.signer.signed), test.signs)
			}
		})
	}
}

// A Sidecar that closes lets go of the Api, and of no other's place there.
func TestClientRemovalSignerIsLetGoByItsOwnerAlone(t *testing.T) {
	api := newTestingManageDevicesApi(t, testingManageDevicesNetworkJwt)
	first, second := &testingClientRemovalSigner{}, &testingClientRemovalSigner{}
	api.setClientRemovalSigner(first)
	api.setClientRemovalSigner(second)
	api.dropClientRemovalSigner(first)
	connect.AssertEqual(t, api.clientRemovalSigner == apiClientRemovalSigner(second), true)
	api.dropClientRemovalSigner(second)
	connect.AssertEqual(t, api.clientRemovalSigner == nil, true)
}

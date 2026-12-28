//go:build !ios_extension && !js && !ios && !android

// Test owner visibility, the peer probe and the final check before a store designation.
package sdk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/urnetwork/sidecar"
)

// A synthetic setup visit. The current Owner and receiver can change between reads.
type testMailStoreSetup struct {
	*testStorageBackend
	owner   bool
	current sidecar.Id
	probes  int
	writes  int
}

// Expose the current role without contacting a receiver.
func (self *testMailStoreSetup) mailStoreOwner(ctx context.Context) (bool, error) {
	return self.owner, nil
}

// Count each explicit probe and report the currently paired peer.
func (self *testMailStoreSetup) mailStoreReceiver(ctx context.Context) (*sidecar.MailStoreCandidate, error) {
	self.probes++
	return &sidecar.MailStoreCandidate{SidecarId: self.current, FreeBytes: 12345, Name: "receiver"}, nil
}

// Count a write only while the confirmed peer is still current.
func (self *testMailStoreSetup) designateMailStoreReceiver(ctx context.Context, expected sidecar.Id, signer SidecarPresenceSigner) error {
	if expected != self.current {
		return sidecar.ErrMailRemoteRefused
	}
	self.writes++
	return nil
}

// Owner visibility alone never probes a peer. The act rechecks the selected peer and current role.
func TestMailStoreReceiverSetupRechecksTheCurrentOwnerAndSubject(t *testing.T) {
	backend := &testMailStoreSetup{testStorageBackend: newTestStorageBackend(), current: sidecar.NewId()}
	storage := newTestStorage(t, backend, nil)
	call := func(f func(SidecarResultCallback)) (*SidecarResult, error) {
		callback := newTestEvsCallback[*SidecarResult]()
		f(callback)
		return callback.await(t)
	}
	ready := func(f func(SidecarResultCallback)) bool {
		answer, err := call(f)
		return err == nil && answer != nil && answer.Ok
	}
	if ready(storage.CanSetUpMailStore) || ready(storage.GetMailStoreReceiver) || backend.probes != 0 {
		t.Fatal("setup disclosed to a non-owner")
	}
	backend.owner = true
	if !ready(storage.CanSetUpMailStore) || backend.probes != 0 {
		t.Fatal("owner check probed the receiver")
	}
	answer, err := call(storage.GetMailStoreReceiver)
	candidate := &sidecar.MailStoreCandidate{}
	if err != nil || answer == nil || !answer.Ok || json.Unmarshal([]byte(answer.Value), candidate) != nil || candidate.SidecarId != backend.current || candidate.FreeBytes != 12345 {
		t.Fatal("missing live candidate")
	}
	approve := func(callback SidecarResultCallback) {
		storage.SetMailStoreReceiver(newId([16]byte(candidate.SidecarId)), callback)
	}
	backend.owner = false
	if ready(approve) || backend.writes != 0 {
		t.Fatal("former owner designated a store")
	}
	backend.owner = true
	backend.current = sidecar.NewId()
	if ready(approve) || backend.writes != 0 {
		t.Fatal("a replacement was designated")
	}
	backend.current = candidate.SidecarId
	if !ready(approve) || backend.writes != 1 {
		t.Fatal("confirmation did not designate the expected subject")
	}
}

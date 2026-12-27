//go:build js && wasm && sidecar_page

package main

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

type testLeavingSidecar struct {
	storage *sidecar.SidecarLogoutStorage
	err     error
	only    sidecar.SidecarOnlyDevice
	changes int
	unread  bool
}

func (self *testLeavingSidecar) LogoutStorage(ctx context.Context) (*sidecar.SidecarLogoutStorage, error) {
	return self.storage, self.err
}

func (self *testLeavingSidecar) OnlyDevice() sidecar.SidecarOnlyDevice { return self.only }

func (self *testLeavingSidecar) UnsavedChangeCount() (int, bool) { return self.changes, self.unread }

func testLeavingReply(t *testing.T, local pageLeavingSidecar) *pageLeavingReply {
	t.Helper()
	reply := &pageLeavingReply{}
	if err := json.Unmarshal((&pageLeaving{local: local}).HandleJson(t.Context(), []byte(`{"id":"a1","op":"browser_leaving"}`)), reply); err != nil {
		t.Fatal(err)
	}
	if reply.Id != "a1" || reply.Ok != (reply.Leaving != nil) || reply.Ok != (reply.Code == "") {
		t.Fatalf("the reply is %+v", reply)
	}
	return reply
}

// The person is asked wherever something would be here alone or can't be told, and only there.
func TestLeavingAsksWhereSomethingStaysHereAlone(t *testing.T) {
	none := &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageNone}
	for name, test := range map[string]struct {
		local   testLeavingSidecar
		asks    bool
		storage string
	}{
		"nothing is here":              {local: testLeavingSidecar{storage: none}},
		"not in a network":             {local: testLeavingSidecar{err: sidecar.ErrSidecarNoIdentity}},
		"the storage":                  {local: testLeavingSidecar{storage: &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn}, only: sidecar.SidecarOnlyDeviceStore}, asks: true, storage: "own"},
		"a storage that others use":    {local: testLeavingSidecar{storage: &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageShared}}, asks: true, storage: "shared"},
		"a storage that can't be read": {local: testLeavingSidecar{storage: &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageUnknown}}, asks: true, storage: "unknown"},
		"a storage on its way":         {local: testLeavingSidecar{storage: &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageUnknown, Moving: true}}, asks: true, storage: "unknown"},
		"the only way in":              {local: testLeavingSidecar{storage: none, only: sidecar.SidecarOnlyDeviceAccess}, asks: true},
	} {
		view := testLeavingReply(t, &test.local).Leaving
		if view == nil {
			t.Errorf("%s: no answer", name)
			continue
		}
		storage := ""
		if view.Storage != nil {
			storage = view.Storage.State
		}
		if view.Asks != test.asks || storage != test.storage || view.LastDevice != (test.local.only == sidecar.SidecarOnlyDeviceAccess) ||
			view.Moving != (test.local.storage != nil && test.local.storage.Moving) {
			t.Errorf("%s: %+v, storage %q", name, view, storage)
		}
	}
	// a sign-out that leaves the browser in the network deletes none of them, so they alone ask nothing
	if view := testLeavingReply(t, &testLeavingSidecar{storage: none, changes: 3, unread: true}).Leaving; view == nil || view.ChangeCount != 3 || !view.ChangesUnread || view.Asks {
		t.Errorf("with changes that the storage doesn't have the answer is %+v", view)
	}
	if reply := testLeavingReply(t, &testLeavingSidecar{err: errors.New("offline")}); reply.Code != "failed" {
		t.Errorf("a storage that nobody could ask about is answered as %+v", reply)
	}
}

// An opened network answers it, before it is in a network too, and it changes nothing.
func TestLeavingIsAnOperationOfTheWorker(t *testing.T) {
	person := newTestStoredPerson(t)
	signOut := testSignOutAnswers(t, person.worker.current(), nil)
	reply := &pageLeavingReply{}
	if err := json.Unmarshal(person.worker.handle(t.Context(), []byte(`{"id":"a1","op":"browser_leaving"}`)), reply); err != nil {
		t.Fatal(err)
	}
	if reply.Id != "a1" || signOut.count != 0 {
		t.Fatalf("%+v, after %d sign-outs", reply, signOut.count)
	}
	person.keeps(true)
}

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
	inboxes []*sidecar.InboxKeys
	// what the review of the losses fails with
	reviewErr error
}

func (self *testLeavingSidecar) ReviewLogout() (*sidecar.SidecarLogoutReview, error) {
	if self.reviewErr != nil {
		return nil, self.reviewErr
	}
	return &sidecar.SidecarLogoutReview{Inboxes: self.inboxes}, nil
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

// What a removal may lose for everyone is read where it is asked for, and one that can't be told is no none.
func TestLeavingNamesWhatARemovalLosesForEveryone(t *testing.T) {
	none := &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageNone}
	record := &sidecar.InboxKeys{RepoId: sidecar.NewId(), Record: true, Keys: sidecar.InboxKeysNobody}
	ask := func(local *testLeavingSidecar, request string) *pageLeavingReply {
		reply := &pageLeavingReply{}
		if err := json.Unmarshal((&pageLeaving{local: local}).HandleJson(t.Context(), []byte(request)), reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	const losses = `{"id":"a1","op":"browser_leaving","losses":true}`
	local := &testLeavingSidecar{storage: none, inboxes: []*sidecar.InboxKeys{record}}
	if reply := ask(local, `{"id":"a1","op":"browser_leaving"}`); !reply.Ok || reply.Leaving.Losses != nil {
		t.Fatalf("read without being asked for: %+v", reply.Leaving)
	}
	reply := ask(local, losses)
	if !reply.Ok || len(reply.Leaving.Losses.LostInboxes) != 1 || reply.Leaving.Losses.LossesUnread {
		t.Fatalf("%+v", reply)
	}
	if lost := reply.Leaving.Losses.LostInboxes[0]; lost.KindId != "record" || lost.RepoId != record.RepoId.String() || lost.KeysId != sidecar.InboxKeysNobody || !lost.Holds {
		t.Fatalf("%+v", lost)
	}
	for _, err := range []error{sidecar.ErrSidecarDevicesPrecondition, sidecar.ErrSidecarActNoAuthority} {
		if reply := ask(&testLeavingSidecar{storage: none, reviewErr: err}, losses); !reply.Ok || !reply.Leaving.Losses.LossesUnread {
			t.Fatalf("%v: %+v", err, reply)
		}
	}
	if reply := ask(&testLeavingSidecar{storage: none, reviewErr: errors.New("unreadable")}, losses); reply.Ok || reply.Code != "failed" {
		t.Fatalf("%+v", reply)
	}
}

// Keys that nobody else has go by the person's yes to them alone, and one to others, or to keys that stood better, is none.
func TestRemoveWaitsForTheYesToWhatIsLostForEveryone(t *testing.T) {
	person := newTestStoredPerson(t)
	signOut := testSignOutAnswers(t, person.worker.current(), nil)
	group := &sidecar.InboxKeys{RepoId: sidecar.NewId(), Keys: sidecar.InboxKeysNobody}
	signOut.inboxes = []*sidecar.InboxKeys{group}
	for name, agreed := range map[string][]pageLossAgreed{
		"no yes":          nil,
		"another inbox":   {{RepoId: sidecar.NewId().String(), KeysId: sidecar.InboxKeysNobody}},
		"others had them": {{RepoId: group.RepoId.String(), KeysId: sidecar.InboxKeysOthers}},
	} {
		view, err := person.worker.remove(t.Context(), true, agreed...)
		if lost, ok := view.LostInboxes.([]*pageLostInbox); err != nil || !ok || len(lost) != 1 || lost[0].RepoId != group.RepoId.String() || signOut.count != 0 {
			t.Fatalf("%s: %+v, %v, after %d sign-outs", name, view, err, signOut.count)
		}
		person.keeps(true)
	}
	view, err := person.worker.remove(t.Context(), false, pageLossAgreed{RepoId: group.RepoId.String(), KeysId: sidecar.InboxKeysNobody})
	if err != nil || view.LostInboxes != nil || signOut.count != 1 {
		t.Fatalf("%+v, %v, after %d sign-outs", view, err, signOut.count)
	}
	person.keeps(false)
}

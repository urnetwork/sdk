//go:build js && wasm && sidecar_page

// Signing out for good where the browser holds the network's own storage (owner decision 1187): the keys and the
// storage go together, after the person's own yes, or neither goes. Run in Node on the fake IndexedDB and the fake disk
// by test/sidecarwasm_island.test.ts.

package main

import (
	"context"
	"fmt"
	"slices"
	"syscall/js"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// One person's page Worker, enrolled, with a closed store of theirs in the browser.
type testStoredPerson struct {
	t         *testing.T
	control   js.Value
	prefix    string
	networkId sidecar.Id
	memberId  sidecar.Id
	worker    *pageWorker
	stores    *opfsFs
	// the closed store's name among them, the network's own
	store string
}

func newTestStoredPerson(t *testing.T) *testStoredPerson {
	t.Helper()
	control := testFakeIndexedDb(t)
	testFakeOpfs(t)
	installTestPageBindApi(t)
	self := &testStoredPerson{t: t, control: control, prefix: testDatabaseNamePrefix(t), networkId: sidecar.NewId(), memberId: sidecar.NewId()}
	self.stores = newOpfsFs(sidecar.SidecarInstanceForMember(self.networkId, self.memberId), defaultOpfsSettings())
	self.store = sidecar.StorageStoreDirectoryName(self.networkId, nil)
	backend, err := sidecar.OpenStorageBackend(self.stores, self.store, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.Close(); err != nil {
		t.Fatal(err)
	}
	self.open()
	testEnrollPerson(t, self.worker.current(), fmt.Sprintf(`,"user_id":%q,"member_id":%q`, sidecar.NewId(), self.memberId))
	return self
}

func (self *testStoredPerson) open() {
	self.t.Helper()
	self.worker = newPageWorker(context.Background())
	self.worker.databaseNamePrefix = self.prefix
	if _, err := self.worker.open(&pageOpenConfig{NetworkId: self.networkId.String(), MemberId: self.memberId.String(), Urls: testPageServiceUrls()}); err != nil {
		self.t.Fatal(err)
	}
}

// Holds the browser to have both the keys and the storage, or neither.
func (self *testStoredPerson) keeps(both bool) {
	self.t.Helper()
	names, err := self.stores.StorageRoots()
	if err != nil {
		self.t.Fatal(err)
	}
	database := self.control.Get("databases").Call("has", indexedDbMemberName(self.prefix, self.networkId, self.memberId)).Bool()
	if database != both || slices.Contains(names, self.store) != both {
		self.t.Fatalf("the keys are there: %t, the stores %q; want both %t", database, names, both)
	}
}

// The page reads that a removed browser's storage has others and whose word the removal is, and never that only this browser
// uses it.
func TestTheStorageOfARemovedBrowserNamesTheOthers(t *testing.T) {
	others := []sidecar.SidecarLogoutOther{{SidecarId: sidecar.NewId(), Name: "nas"}}
	for _, one := range []struct {
		held             sidecar.SidecarLogoutStorage
		state            string
		removed, servers bool
	}{
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, Removed: true}, "own", true, false},
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, Removed: true, Others: others}, "shared", true, false},
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, Removed: true, RemovedByServers: true, Others: others}, "shared", true, true},
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageShared, Removed: true, Others: others}, "shared", false, false},
	} {
		view := newPageRemoveStorageView(&one.held)
		if view.State != one.state || view.Removed != one.removed || view.RemovedByServers != one.servers || len(view.Names) != len(one.held.Others) {
			t.Errorf("%+v is shown as %+v", one.held, view)
		}
		// the person's yes to those sentences takes it all the same
		if pageMayRemove(&one.held, true) != one.removed || pageMayRemove(&one.held, false) {
			t.Errorf("%+v may go: %t", one.held, pageMayRemove(&one.held, true))
		}
	}
}

func TestRemoveRefusesStorageThatMayNotGo(t *testing.T) {
	person := newTestStoredPerson(t)
	signOut := testSignOutAnswers(t, person.worker.current(), nil)
	for _, held := range []*sidecar.SidecarLogoutStorage{
		{State: sidecar.SidecarLogoutStorageOwn, FolderCount: 12, MailboxCount: 2, VaultCount: 1, StoreByteCount: 3400},
		{State: sidecar.SidecarLogoutStorageShared, Others: []sidecar.SidecarLogoutOther{
			{SidecarId: sidecar.NewId(), Name: "nas"}, {SidecarId: sidecar.NewId()}, {MemberId: sidecar.NewId()},
		}},
		{State: sidecar.SidecarLogoutStorageUnknown},
	} {
		signOut.storage = held
		// a yes counts for storage that only this browser uses
		deleteStorage := held.State != sidecar.SidecarLogoutStorageOwn
		view, err := person.worker.remove(t.Context(), deleteStorage)
		if err != nil || view.Storage == nil || view.Storage.State != string(held.State) || signOut.count != 0 {
			t.Fatalf("%s: %+v, %v, after %d sign-outs", held.State, view, err, signOut.count)
		}
		if shown := view.Storage; held.State == sidecar.SidecarLogoutStorageOwn && (shown.FolderCount != 12 || shown.MailboxCount != 2 || shown.VaultCount != 1 || shown.StoreByteCount != 3400) ||
			held.State == sidecar.SidecarLogoutStorageShared && (!slices.Equal(shown.Names, []string{"nas"}) || shown.DeviceCount != 1 || shown.PersonCount != 1) {
			t.Fatalf("%s is shown as %+v", held.State, shown)
		}
		if person.worker.current() == nil {
			t.Fatal("the sidecar was closed")
		}
		person.keeps(true)
	}
	// another device joined between the question and the sign-out: no mark stands for the next start to act on, not even
	// while the core judges the storage again
	signOut.storage, signOut.err = &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn}, sidecar.ErrSidecarLogoutStorageShared
	signOut.during = func() {
		if marked, err := person.worker.current().database.get(indexedDbKeysStore, pageRemovingKey); err != nil || !marked.IsUndefined() {
			t.Errorf("marked before the core's answer: %v, %v", marked, err)
		}
	}
	if view, err := person.worker.remove(t.Context(), true); err != nil || view.Storage == nil || signOut.count != 1 {
		t.Fatalf("refused by the sign-out: %+v, %v", view, err)
	}
	person.worker.close(t.Context())
	person.open()
	person.keeps(true)
	if len(person.worker.current().instance.Networks()) != 1 {
		t.Fatal("the browser lost its place in the network")
	}
}

// Its own storage goes with the keys after the person's yes, told or not, also where the core left the removal undone.
func TestRemoveTakesOwnStorageWithTheKeys(t *testing.T) {
	for _, err := range []error{nil, sidecar.ErrSidecarErasePending, sidecar.ErrSidecarClosed} {
		person := newTestStoredPerson(t)
		signOut := testSignOutAnswers(t, person.worker.current(), err)
		signOut.storage = &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn}
		view, removeErr := person.worker.remove(t.Context(), true)
		if removeErr != nil || view.Storage != nil || view.Listed != (err == sidecar.ErrSidecarClosed) {
			t.Fatalf("%v: %+v, %v", err, view, removeErr)
		}
		if !signOut.args.DeleteStorage || signOut.args.KeepUnreadableStorage || signOut.args.Origin != sidecar.SidecarActConfirmed {
			t.Fatalf("signed out by %+v", signOut.args)
		}
		person.keeps(false)
	}
}

// ur.io staged without its member pages, and a store from before: this page Worker opens no store, so nobody here can say
// whose it is. The removal says so and takes nothing, with the person's yes too. The core judges, not a made-up answer.
func TestRemoveSeesAStoreItCannotOpen(t *testing.T) {
	person := newTestStoredPerson(t)
	network := person.worker.current()
	if network.memberDevice {
		t.Fatal("this Worker is a member device's")
	}
	for _, deleteStorage := range []bool{false, true} {
		view, err := person.worker.remove(t.Context(), deleteStorage)
		if err != nil || view.Storage == nil || view.Storage.State != string(sidecar.SidecarLogoutStorageUnknown) {
			t.Fatalf("with yes %t: %+v, %v", deleteStorage, view, err)
		}
		if person.worker.current() != network {
			t.Fatal("the sidecar was closed")
		}
		person.keeps(true)
	}
	// no store, and nothing to ask about
	if err := person.stores.RemoveStorageRoot(person.store); err != nil {
		t.Fatal(err)
	}
	if view, err := person.worker.remove(t.Context(), false); err != nil || view.Storage != nil {
		t.Fatalf("without a store: %+v, %v", view, err)
	}
	person.keeps(false)
}

// The browser takes the files of a Worker that ended back a moment after its lock, so the start after it waits for them.
func TestRemoveWaitsForTheWorkerThatEnded(t *testing.T) {
	person := newTestStoredPerson(t)
	if err := person.worker.current().database.put(indexedDbKeysStore, pageRemovingKey, js.ValueOf(true)); err != nil {
		t.Fatal(err)
	}
	person.worker.close(t.Context())
	disk := testFakeOpfs(t)
	path := "store/" + person.stores.Instance + "/" + person.store + "/format"
	disk.Call("hold", path)
	const wait = 200 * time.Millisecond
	began := time.Now()
	time.AfterFunc(wait, func() { disk.Call("release", path) })
	person.open()
	if waited := time.Since(began); waited < wait {
		t.Fatalf("it opened after %s, with the file still held", waited)
	}
	if networks := person.worker.current().instance.Networks(); len(networks) != 0 {
		t.Fatalf("it came back with %+v", networks)
	}
	if names, err := person.stores.StorageRoots(); err != nil || slices.Contains(names, person.store) {
		t.Fatalf("the storage stayed: %q, %v", names, err)
	}
}

// The page went away in the middle: the next start finishes, before it opens anything, and begins as a new browser.
func TestRemoveIsFinishedByTheNextStart(t *testing.T) {
	person := newTestStoredPerson(t)
	if err := person.worker.current().database.put(indexedDbKeysStore, pageRemovingKey, js.ValueOf(true)); err != nil {
		t.Fatal(err)
	}
	person.worker.close(t.Context())
	person.keeps(true)
	person.open()
	if networks := person.worker.current().instance.Networks(); len(networks) != 0 {
		t.Fatalf("it came back with %+v", networks)
	}
	if names, err := person.stores.StorageRoots(); err != nil || slices.Contains(names, person.store) {
		t.Fatalf("the storage stayed: %q, %v", names, err)
	}
	// once finished, the next start finds no mark
	person.worker.close(t.Context())
	person.open()
	marked, err := person.worker.current().database.get(indexedDbKeysStore, pageRemovingKey)
	if err != nil || !marked.IsUndefined() {
		t.Fatalf("the mark stands: %v, %v", marked, err)
	}
}

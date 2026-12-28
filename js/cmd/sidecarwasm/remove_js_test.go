//go:build js && wasm && (sidecar_http || sidecar_page)

// Signing out for good: the person's own database goes and nobody else's, whether or not the network could be told. Run
// in Node on the fake IndexedDB by test/sidecarwasm_ops.test.ts.

package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/urnetwork/sdk/js/sidecarworker"
	"github.com/urnetwork/sidecar"
)

// The network's answer to a sign-out: err, or nil where it takes the browser off its list.
type testSignOutSidecar struct {
	pageUnopenedSidecar
	err   error
	count int
	// whose the storage in this browser is, nil for none, and what the last sign-out was told
	storage *sidecar.SidecarLogoutStorage
	args    *sidecar.SidecarLogoutArgs
	// runs within the sign-out
	during func()
	testLosesSidecar
}

func (self *testSignOutSidecar) LogoutStorage(ctx context.Context) (*sidecar.SidecarLogoutStorage, error) {
	if self.storage == nil {
		return &sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageNone}, nil
	}
	return self.storage, nil
}

func (self *testSignOutSidecar) LogoutWith(ctx context.Context, args *sidecar.SidecarLogoutArgs) error {
	self.count += 1
	self.args = args
	if self.during != nil {
		self.during()
	}
	return self.err
}

// Makes network's sign-out answer err.
func testSignOutAnswers(t *testing.T, network *pageNetwork, err error) *testSignOutSidecar {
	t.Helper()
	signOut := &testSignOutSidecar{err: err}
	worker, workerErr := sidecarworker.NewWorker(&sidecarworker.WorkerArgs{
		Sidecar: signOut,
		Repo:    func(sidecar.Id) (sidecarworker.WorkerRepo, error) { return nil, sidecar.ErrSidecarClosed },
		Records: func() (sidecarworker.WorkerRecords, error) { return nil, sidecar.ErrSidecarClosed },
	})
	if workerErr != nil {
		t.Fatal(workerErr)
	}
	network.worker, network.signsOut = worker, signOut
	return signOut
}

// One of two people of a network takes their sidecar out: its database is gone, whatever the network said, the answer
// says whether the network still lists the browser, and the other person's database holds what it held.
func TestRemoveDeletesOnePersonsDatabase(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		// the network can't be asked at all, as offline
		offline bool
		listed  bool
	}{
		{name: "the network takes it off its list"},
		{name: "the network refuses", err: errors.New("refused"), listed: true},
		{name: "offline", offline: true, listed: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			control := testFakeIndexedDb(t)
			installTestPageBindApi(t)
			prefix, networkId, memberId, otherId := testDatabaseNamePrefix(t), sidecar.NewId(), sidecar.NewId(), sidecar.NewId()
			for _, id := range []sidecar.Id{memberId, otherId} {
				if err := testPersonWorker(t, prefix, networkId, id, func(network *pageNetwork) {
					testEnrollPerson(t, network, fmt.Sprintf(`,"user_id":%q,"member_id":%q`, sidecar.NewId(), id))
				}); err != nil {
					t.Fatal(err)
				}
			}
			own, other := indexedDbMemberName(prefix, networkId, memberId), indexedDbMemberName(prefix, networkId, otherId)
			before := testDatabaseRecords(control, other)
			worker := newPageWorker(context.Background())
			worker.databaseNamePrefix = prefix
			if _, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), MemberId: memberId.String(), Urls: testPageServiceUrls()}); err != nil {
				t.Fatal(err)
			}
			if !c.offline {
				testSignOutAnswers(t, worker.current(), c.err)
			}
			view, err := worker.remove(t.Context(), false)
			if err != nil || view.Listed != c.listed {
				t.Fatalf("removed %+v, %v", view, err)
			}
			if control.Get("databases").Call("has", own).Bool() {
				t.Fatal("the person's database is still there")
			}
			if !testRecordsEqual(before, testDatabaseRecords(control, other)) {
				t.Fatal("the other person's database changed")
			}
			if worker.current() != nil {
				t.Fatal("the sidecar is still open")
			}
			if _, err := worker.remove(t.Context(), false); !errors.Is(err, sidecar.ErrSidecarClosed) {
				t.Fatalf("a second removal: %v", err)
			}
			if clientId := testPersonClient(t, prefix, networkId, memberId); clientId != "" {
				t.Fatalf("they came back to %s", clientId)
			}
		})
	}
}

// A person whose sidecar is still in the database named by the network alone takes that one out.
func TestRemoveDeletesTheDatabaseItOpened(t *testing.T) {
	control := testFakeIndexedDb(t)
	installTestPageBindApi(t)
	prefix, networkId, memberId := testDatabaseNamePrefix(t), sidecar.NewId(), sidecar.NewId()
	testNetworkNamedDatabase(t, control, prefix, networkId, memberId, fmt.Sprintf(`,"member_id":%q`, memberId))
	worker := newPageWorker(context.Background())
	worker.databaseNamePrefix = prefix
	if _, err := worker.open(&pageOpenConfig{NetworkId: networkId.String(), MemberId: memberId.String(), Urls: testPageServiceUrls()}); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.remove(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if control.Get("databases").Call("has", indexedDbNetworkName(prefix, networkId)).Bool() {
		t.Fatal("the database it had open is still there")
	}
}

// Where the browser does not delete the database, the removal fails and says so, and another try deletes it with the
// first one's answer, the sidecar being closed by then.
func TestRemoveGoesOnFromADatabaseThatStayed(t *testing.T) {
	control := testFakeIndexedDb(t)
	installTestPageBindApi(t)
	worker, networkId := testPageWorker(t), sidecar.NewId()
	testOpenNetwork(t, worker, networkId)
	testEnrollPerson(t, worker.current(), fmt.Sprintf(`,"member_id":%q`, testMemberId))
	signOut := testSignOutAnswers(t, worker.current(), errors.New("refused"))
	name := indexedDbMemberName(worker.databaseNamePrefix, networkId, testMemberId)
	control.Set("deleteFault", "UnknownError")
	if view, err := worker.remove(t.Context(), false); err == nil {
		t.Fatalf("removed %+v", view)
	}
	if !control.Get("databases").Call("has", name).Bool() {
		t.Fatal("the fault left no database")
	}
	view, err := worker.remove(t.Context(), false)
	if err != nil || !view.Listed || signOut.count != 1 {
		t.Fatalf("the second try: %+v, %v, after %d sign-outs", view, err, signOut.count)
	}
	if control.Get("databases").Call("has", name).Bool() {
		t.Fatal("the second try left it")
	}
}

// A database that another connection holds is not deleted while it does: the wait ends with its context, and never
// answers that it is gone.
func TestDeleteWaitsForOpenConnections(t *testing.T) {
	control := testFakeIndexedDb(t)
	database := testIndexedDb(t)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := deleteIndexedDb(ctx, database.name); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a database in use: %v", err)
	}
	database.close()
	if err := deleteIndexedDb(t.Context(), database.name); err != nil {
		t.Fatal(err)
	}
	if control.Get("databases").Call("has", database.name).Bool() {
		t.Fatal("it is still there")
	}
}

// Nothing open, and a quick burner, which keeps nothing: there is nothing to take out.
func TestRemoveNeedsAnOpenSidecar(t *testing.T) {
	testFakeIndexedDb(t)
	if _, err := newPageWorker(context.Background()).remove(t.Context(), false); !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Fatalf("before open: %v", err)
	}
	worker := newPageWorker(context.Background())
	worker.opened = &pageNetwork{burner: &sidecarworker.QuickBurner{}}
	if _, err := worker.remove(t.Context(), false); !errors.Is(err, sidecar.ErrSidecarClosed) || worker.opened == nil {
		t.Fatalf("a quick burner: %v", err)
	}
}

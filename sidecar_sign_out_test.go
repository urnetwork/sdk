//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type testSignOutCallback chan *SidecarSignOutStorage

// See SidecarSignOutStorageCallback. An error comes as nil.
func (self testSignOutCallback) Result(storage *SidecarSignOutStorage, err error) { self <- storage }

// The page's four states, and one this build doesn't know, which asks as storage that can't be read does.
func TestSignOutStorageSaysWhatAPageAsks(t *testing.T) {
	sidecarId, memberId := sidecar.NewId(), sidecar.NewId()
	for _, c := range []struct {
		state sidecar.SidecarLogoutStorageState
		want  string
	}{
		{sidecar.SidecarLogoutStorageNone, SidecarSignOutStorageNone},
		{sidecar.SidecarLogoutStorageOwn, SidecarSignOutStorageOwn},
		{sidecar.SidecarLogoutStorageShared, SidecarSignOutStorageShared},
		{sidecar.SidecarLogoutStorageUnknown, SidecarSignOutStorageUnknown},
		{"later", SidecarSignOutStorageUnknown},
	} {
		if storage := newSidecarSignOutStorage(&sidecar.SidecarLogoutStorage{State: c.state}); storage.StateId != c.want {
			t.Errorf("%s: %s", c.state, storage.StateId)
		}
	}
	storage := newSidecarSignOutStorage(&sidecar.SidecarLogoutStorage{
		State: sidecar.SidecarLogoutStorageShared, FolderCount: 2, MailboxCount: 1, VaultCount: 3, StoreByteCount: 5, Moving: true,
		Others: []sidecar.SidecarLogoutOther{{SidecarId: sidecarId, MemberId: memberId, Name: "old laptop", Mine: true}, {MemberId: memberId}},
	})
	if storage.FolderCount != 2 || storage.MailboxCount != 1 || storage.VaultCount != 3 || storage.ByteCount != 5 || !storage.Moving || storage.Others.Len() != 2 {
		t.Fatalf("%+v", storage)
	}
	// a removed device's storage may go, but no page says of it that nobody else uses it, where its log names others
	others := []sidecar.SidecarLogoutOther{{SidecarId: sidecarId, MemberId: memberId, Name: "old laptop", Mine: true}}
	for _, c := range []struct {
		held             sidecar.SidecarLogoutStorage
		want             string
		removed, servers bool
	}{
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, Removed: true}, SidecarSignOutStorageOwn, true, false},
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, Removed: true, Others: others}, SidecarSignOutStorageShared, true, false},
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageOwn, Removed: true, RemovedByServers: true, Others: others}, SidecarSignOutStorageShared, true, true},
		// an old device's storage beside it that others still use: no yes takes that
		{sidecar.SidecarLogoutStorage{State: sidecar.SidecarLogoutStorageShared, Removed: true, Others: others}, SidecarSignOutStorageShared, false, false},
	} {
		if storage := newSidecarSignOutStorage(&c.held); storage.StateId != c.want || storage.Removed != c.removed || storage.RemovedByServers != c.servers || storage.Others.Len() != len(c.held.Others) {
			t.Errorf("%+v: %+v", c.held, storage)
		}
	}
	device, person := storage.Others.Get(0), storage.Others.Get(1)
	connect.AssertEqual(t, device, &SidecarSignOutOther{SidecarId: newId(sidecarId), MemberId: newId(memberId), Name: "old laptop", Mine: true})
	connect.AssertEqual(t, person, &SidecarSignOutOther{MemberId: newId(memberId)})
}

// Each refusal of the core has the code its page shows, wrapped or not, and a sign-out that is done while something is
// still here is no refusal: a page that offered it again would sign out of nothing.
func TestSignOutResultHasTheRefusalsCode(t *testing.T) {
	for _, c := range []struct {
		err   error
		ok    bool
		value string
		code  string
	}{
		{ok: true},
		{err: sidecar.ErrSidecarErasePending, ok: true, value: SidecarSignOutErasePending},
		{err: sidecar.ErrSidecarLogoutStorageOwn, code: SidecarSignOutAsksOwn},
		{err: sidecar.ErrSidecarLogoutStorageShared, code: SidecarSignOutAsksShared},
		{err: sidecar.ErrSidecarLogoutStorageUnknown, code: SidecarSignOutAsksUnknown},
		{err: sidecar.ErrSidecarNoIdentity, code: SidecarSignOutNotEnrolled},
		{err: sidecar.ErrSidecarNoKeptStorage, code: SidecarKeptStorageAbsent},
		{err: sidecar.ErrSidecarKeptStorageShared, code: SidecarKeptStorageShared},
		{err: sidecar.ErrSidecarKeptStorageUnread, code: SidecarKeptStorageUnread},
		{err: sidecar.ErrSidecarStoreLocked, code: SidecarSignOutLocked},
		{err: sidecar.ErrSidecarLogoutPending, code: SidecarSignOutOffline},
		{err: sidecar.ErrSidecarLogoutUnverified, code: SidecarSignOutOffline},
		{err: sidecar.ErrSidecarActNoAuthority, code: SidecarSignOutOffline},
		{err: sidecar.ErrSidecarDevicesPrecondition, code: SidecarSignOutNotEnrolled},
		{err: sidecar.ErrSidecarLogoutReviewStale, code: SidecarSignOutChanged},
		{err: sidecar.ErrSidecarClosed, code: SidecarSignOutFailed},
		{err: errors.New("another"), code: SidecarSignOutFailed},
	} {
		wrapped := c.err
		if wrapped != nil {
			wrapped = fmt.Errorf("sign out: %w", wrapped)
		}
		for _, err := range []error{c.err, wrapped} {
			if result := newSidecarSignOutResult(err); result.Ok != c.ok || result.Value != c.value || result.Code != c.code || (result.Message == "") != c.ok {
				t.Errorf("%v: %+v", err, *result)
			}
		}
	}
}

// An app paired with ur daemon signs nothing out here and is told where, and a closed Sidecar answers too.
func TestSignOutIsNotTheDaemonsApps(t *testing.T) {
	daemon := &testEraseDaemon{paired: testAppNetworkId}
	owner := &Sidecar{ctx: t.Context(), remote: daemon}
	asked := make(testSignOutCallback, 1)
	owner.SignOutStorage(asked)
	if storage := <-asked; storage != nil {
		t.Fatalf("%+v", *storage)
	}
	callback, results := testSidecarResultCallback()
	owner.signOut(testAppNetworkId, "ab", true, false, callback)
	if result := <-results; result.Ok || result.Code != SidecarSignOutNotHere {
		t.Fatalf("%+v", *result)
	}
	owner.DeleteKeptStorage(NewId(), callback)
	if result := <-results; result.Ok || result.Code != SidecarSignOutNotHere {
		t.Fatalf("%+v", *result)
	}
	owner.KeptStorageContents("a", asked)
	if storage := <-asked; storage != nil {
		t.Fatalf("%+v", *storage)
	}
	owner.DeleteKeptStorageByKey("a", callback)
	if result := <-results; result.Ok || result.Code != SidecarSignOutNotHere {
		t.Fatalf("%+v", *result)
	}
	if owner.KeptStorage().Len() != 0 || len(daemon.calls) != 0 {
		t.Fatalf("the daemon was asked %v", daemon.calls)
	}
}

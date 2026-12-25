//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

type testLeftStorageCallback chan *SidecarLeftStorageList

// See SidecarLeftStorageCallback.
func (self testLeftStorageCallback) Result(storages *SidecarLeftStorageList, err error) {
	if err != nil {
		storages = nil
	}
	self <- storages
}

func (self *testAppPhone) leftStorages() *SidecarLeftStorageList {
	self.t.Helper()
	callback := make(testLeftStorageCallback, 1)
	self.host.LeftStorage(callback)
	select {
	case storages := <-callback:
		if storages == nil {
			self.t.Fatal("the storage left here couldn't be listed")
		}
		return storages
	case <-time.After(testSidecarTimeout):
		self.t.Fatal("no answer")
		return nil
	}
}

// Somebody signed out of the app alone. The next person, and the sign-in screen, see that storage is here, its size and
// when it was used, with nothing that says whose; its own person doesn't see it as somebody else's, and has it whole.
func TestSidecarAppHostTellsOthersOnlyThatStorageIsLeft(t *testing.T) {
	phone := newTestAppPhone(t)
	if storages := phone.leftStorages(); storages.Len() != 0 || storages.Partial {
		t.Fatalf("on a new phone: %+v", storages.getAll())
	}
	first := testAppMemberClaims(testAppMemberId)
	firstSidecarId := phone.sidecarOf(first)
	instance := phone.host.GetSnapshot().Instance
	networkId, err := sidecar.ParseId(testAppNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	object := filepath.Join(phone.stateDir(instance), "store", sidecar.StorageStoreDirectoryName(networkId, nil), "seg", "object")
	usedAt := time.UnixMilli(1_700_000_000_000)
	if err := os.MkdirAll(filepath.Dir(object), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(object, make([]byte, 11), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(object, usedAt, usedAt); err != nil {
		t.Fatal(err)
	}
	if storages := phone.leftStorages(); storages.Len() != 0 {
		t.Fatalf("their own is told as somebody else's: %+v", *storages.Get(0))
	}

	requireLeft := func(when string) {
		t.Helper()
		storages := phone.leftStorages()
		want := SidecarLeftStorage{ReasonId: SidecarKeptStorageLeftSignedIn, ByteCount: 11, LastUsedAtMillis: usedAt.UnixMilli()}
		if storages.Len() != 1 || *storages.Get(0) != want || storages.Partial {
			t.Fatalf("%s: %+v", when, storages.getAll())
		}
		told, err := json.Marshal(storages.Get(0))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{testAppNetworkId, testAppMemberId, firstSidecarId, instance} {
			if strings.Contains(string(told), name) {
				t.Errorf("%s: %s names %s", when, told, name)
			}
		}
	}
	phone.signOut()
	requireLeft("with nobody signed in")
	phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId))
	requireLeft("for the next person")

	// no act of the next person reaches it: they have none to list, and a name of it deletes nothing
	next := phone.host.GetSidecar(phone.host.GetSnapshot().SessionId)
	if kept := next.KeptStorage(); kept.Len() != 0 {
		t.Fatalf("the next person can delete %+v", *kept.Get(0))
	}
	leftNetworkId, err := ParseId(testAppNetworkId)
	if err != nil {
		t.Fatal(err)
	}
	callback, results := testSidecarResultCallback()
	next.DeleteKeptStorage(leftNetworkId, callback)
	if result := <-results; result.Ok || result.Code != SidecarKeptStorageAbsent {
		t.Fatalf("by its network: %+v", *result)
	}
	for _, key := range []string{testAppNetworkId, firstSidecarId, instance, ""} {
		next.DeleteKeptStorageByKey(key, callback)
		if result := <-results; result.Ok || result.Code != SidecarKeptStorageAbsent {
			t.Fatalf("by the key %q: %+v", key, *result)
		}
	}
	requireLeft("after the next person tried to delete it")

	phone.signOut()
	if sidecarId := phone.sidecarOf(first); sidecarId != firstSidecarId {
		t.Fatalf("its own person is %s here, and was %s", sidecarId, firstSidecarId)
	}
	if storages := phone.leftStorages(); storages.Len() != 0 {
		t.Fatalf("its own person sees it as somebody else's: %+v", *storages.Get(0))
	}
	if _, err := os.Stat(object); err != nil {
		t.Fatal(err)
	}

	// one that doesn't read is said to be here, and the others are told all the same
	phone.signOut()
	unread := filepath.Join(phone.stateDir(strings.Repeat("ab", 16)), "sidecar.json")
	if err := os.MkdirAll(filepath.Dir(unread), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unread, []byte("no state"), 0o600); err != nil {
		t.Fatal(err)
	}
	if storages := phone.leftStorages(); storages.Len() != 1 || !storages.Partial {
		t.Fatalf("beside one that doesn't read: %+v, partial %v", storages.getAll(), storages.Partial)
	}
}

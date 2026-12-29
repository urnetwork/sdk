//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type testLeftDataCallback chan func() (*SidecarLeftData, error)

func (self testLeftDataCallback) Result(left *SidecarLeftData, err error) {
	self <- func() (*SidecarLeftData, error) { return left, err }
}

func (self *testAppPhone) leftData(space *NetworkSpace) SidecarLeftData {
	self.t.Helper()
	callback := make(testLeftDataCallback, 1)
	self.host.LeftData(space, callback)
	select {
	case answer := <-callback:
		left, err := answer()
		if err != nil {
			self.t.Fatal(err)
		}
		return *left
	case <-time.After(testSidecarTimeout):
		self.t.Fatal("no answer")
		return *newSidecarLeftData()
	}
}

// The erase of ids, or of every row that the question names.
func (self *testAppPhone) eraseLeftData(space *NetworkSpace, ids ...string) *SidecarResult {
	self.t.Helper()
	callback, results := testSidecarResultCallback()
	if len(ids) == 0 {
		left := self.leftData(space)
		for i := range left.Networks.Len() {
			ids = append(ids, left.Networks.Get(i).Id)
		}
	}
	self.host.EraseLeftData(space, sidecarStringListOf(ids), callback)
	select {
	case result := <-results:
		return result
	case <-time.After(testSidecarTimeout):
		self.t.Fatal("no answer")
		return nil
	}
}

// Two people signed out of the app alone. While somebody is signed in, by the host or by the app's own network space, nothing
// is told and nothing goes; with nobody it all goes by one yes, one state that can't be read included, and whoever signs in
// next begins anew.
func TestSidecarAppHostErasesWhatEarlierSignInsLeft(t *testing.T) {
	phone := newTestAppPhone(t)
	signedOut := NewAsyncLocalState(t.TempDir())
	defer signedOut.Close()
	nobody := &NetworkSpace{asyncLocalState: signedOut}
	if left := phone.leftData(nobody); left.Some || left.Networks.Len() != 0 {
		t.Fatalf("on a new phone: %+v", left)
	}
	first := testAppMemberClaims(testAppMemberId)
	firstSidecarId := phone.sidecarOf(first)
	instance := phone.host.GetSnapshot().Instance
	kept := func() bool {
		_, err := os.Stat(filepath.Join(phone.stateDir(instance), "net", testAppNetworkId))
		return err == nil
	}
	refused := func(when string, space *NetworkSpace) {
		t.Helper()
		if left := phone.leftData(space); left.Some || left.Networks.Len() != 0 {
			t.Fatalf("%s: %+v", when, left)
		}
		if result := phone.eraseLeftData(space, sidecarLeftId(instance, testAppNetworkId)); result.Ok || result.Code != SidecarLeftDataInUse || !kept() {
			t.Fatalf("%s: %+v, kept %v", when, *result, kept())
		}
	}
	refused("while they are signed in", nobody)
	phone.signOut()
	refused("before the app gave the host its device", phone.signIn(first).space)
	refused("with no word of who is signed in", nil)
	phone.sidecarOf(testAppMemberClaims(testAppOtherMemberId))
	phone.signOut()

	unread := filepath.Join(phone.stateDir(strings.Repeat("ab", 16)), "sidecar.json")
	if err := os.MkdirAll(filepath.Dir(unread), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unread, []byte("no state"), 0o600); err != nil {
		t.Fatal(err)
	}
	left := phone.leftData(nobody)
	if !left.Some || left.Networks.Len() != 3 || !kept() {
		t.Fatalf("with nobody signed in: %+v, kept %v", left, kept())
	}
	ids := []string{}
	for i := range left.Networks.Len() {
		ids = append(ids, left.Networks.Get(i).Id)
	}
	// the first of them is left out, and is all there afterwards
	mine := sidecarLeftId(instance, testAppNetworkId)
	others := slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return id == mine })
	if len(others) != 2 || !slices.Contains(others, sidecarLeftId(strings.Repeat("ab", 16), "")) {
		t.Fatalf("the question names %v", ids)
	}
	if result := phone.eraseLeftData(nobody, others...); !result.Ok || !kept() {
		t.Fatalf("the erase of the others: %+v, kept %v", *result, kept())
	}
	if left := phone.leftData(nobody); left.Networks.Len() != 1 || left.Networks.Get(0).Id != mine {
		t.Fatalf("after the erase of the others: %+v", left)
	}
	for range 2 {
		if result := phone.eraseLeftData(nobody, ids...); !result.Ok {
			t.Fatalf("the erase: %+v", *result)
		}
		if left := phone.leftData(nobody); left.Some || left.Networks.Len() != 0 || kept() {
			t.Fatalf("after the erase: %+v, kept %v", left, kept())
		}
	}
	if sidecarId := phone.sidecarOf(first); sidecarId == firstSidecarId {
		t.Fatal("the next sign-in goes on with what was erased")
	}
}

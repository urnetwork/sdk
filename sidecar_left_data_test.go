//go:build !ios_extension && !js

package sdk

import (
	"os"
	"path/filepath"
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
		return SidecarLeftData{}
	}
}

func (self *testAppPhone) eraseLeftData(space *NetworkSpace) *SidecarResult {
	self.t.Helper()
	callback, results := testSidecarResultCallback()
	self.host.EraseLeftData(space, callback)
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
	if left := phone.leftData(nobody); left != (SidecarLeftData{}) {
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
		if left := phone.leftData(space); left != (SidecarLeftData{}) {
			t.Fatalf("%s: %+v", when, left)
		}
		if result := phone.eraseLeftData(space); result.Ok || result.Code != SidecarLeftDataInUse || !kept() {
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
	if left := phone.leftData(nobody); !left.Some || !kept() {
		t.Fatalf("with nobody signed in: %+v, kept %v", left, kept())
	}
	for range 2 {
		if result := phone.eraseLeftData(nobody); !result.Ok {
			t.Fatalf("the erase: %+v", *result)
		}
		if left := phone.leftData(nobody); left != (SidecarLeftData{}) || kept() {
			t.Fatalf("after the erase: %+v, kept %v", left, kept())
		}
	}
	if sidecarId := phone.sidecarOf(first); sidecarId == firstSidecarId {
		t.Fatal("the next sign-in goes on with what was erased")
	}
}

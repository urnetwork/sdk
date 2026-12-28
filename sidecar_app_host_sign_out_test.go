//go:build !ios_extension && !js && !ios && !android

package sdk

// Signing out on a phone, around a scripted Sidecar: what is on file and when, that the same sign-in never enrolls again,
// what a refusal takes back, and how the app's next start goes on.

import (
	"errors"
	"os"
	"testing"

	"github.com/urnetwork/connect"
)

// What the person was shown of the sign-out.
const testAppSignOutReview = "ab"

// Signs out, and answers what the app hears.
func (self *testAppHost) signsOut(deleteStorage bool, keepUnreadableStorage bool) chan *SidecarResult {
	callback, results := testSidecarResultCallback()
	self.SignOut(testAppSignOutReview, deleteStorage, keepUnreadableStorage, callback)
	return results
}

// The answer of the last sign-out that role was asked for.
func (self *testAppRole) answersSignOut(t *testing.T, result *SidecarResult) {
	t.Helper()
	var answer func(*SidecarResult, error)
	self.platform.settledSet(func() {
		if 0 < len(self.signOuts) {
			answer = self.signOuts[len(self.signOuts)-1]
		}
	})
	if answer == nil {
		t.Fatal("no sign-out was asked for")
	}
	answer(result, nil)
	self.platform.settledSet(func() {})
}

func (self *testAppHost) requireSignOutOnFile(records ...sidecarAppSignOutRecord) {
	self.t.Helper()
	found := []sidecarAppSignOutRecord{}
	self.platform.settledSet(func() { found = self.platform.phone.signOuts() })
	// no record given is a nil slice, and none on file an empty one
	connect.AssertEqual(self.t, found, append([]sidecarAppSignOutRecord{}, records...))
}

func testAppSignOutRecord() sidecarAppSignOutRecord {
	return sidecarAppSignOutRecord{NetworkId: testAppNetworkId, ClientId: testAppClientId, instance: testAppInstance}
}

// The core is asked once its word is on file. After Ok this sign-in opens and enrolls nothing, what is left goes once the
// Sidecar has closed, and the person's next sign-in starts as always.
func TestSidecarAppHostSignsOut(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.called()
		results := host.signsOut(true, false)
		connect.AssertEqual(t, role.called(), "sign-out:true:false")
		record := testAppSignOutRecord()
		host.requireSignOutOnFile(record)
		connect.AssertEqual(t, host.state(), "online")

		// the core is out before it answers, as before a first enrollment
		role.says("unenrolled", "")
		connect.AssertEqual(t, role.called(), "")
		role.answersSignOut(t, &SidecarResult{Ok: true, Value: SidecarSignOutErasePending})
		connect.AssertEqual(t, (<-results).Value, SidecarSignOutErasePending)
		record.Done = true
		host.requireSignOutOnFile(record)
		connect.AssertEqual(t, host.state(), "not_signed_in")
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, true)
		connect.AssertEqual(t, role.isClosed(), true)
		connect.AssertEqual(t, host.platform.finished(), 0)
		host.platform.settledSet(func() { host.platform.signOutEnded = true })
		role.finishClose()
		connect.AssertEqual(t, host.platform.finished(), 1)
		record.Finished = true
		host.requireSignOutOnFile(record)
		connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppInstance), "")

		opens := host.openCount()
		host.SetForeground(false)
		host.SetForeground(true)
		host.SignInChanged()
		connect.AssertEqual(t, host.openCount(), opens)
		connect.AssertEqual(t, (<-host.signsOut(false, false)).Ok, true)

		// the app signs out, and the same person signs in with another client
		host.SetDevice(nil)
		again := newTestAppDevice()
		again.clientId = testAppOtherClientId
		host.SetDevice(again)
		connect.AssertEqual(t, host.openCount(), opens+1)
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
		host.requireSignOutOnFile()
		next := host.opened("unenrolled", "")
		connect.AssertEqual(t, next.called() != "", true)
		connect.AssertEqual(t, host.platform.finished(), 1)
	})
}

// A refusal takes the word back and leaves everything as it was, and both taps hear it.
func TestSidecarAppHostGoesOnAfterARefusedSignOut(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.called()
		first, second := host.signsOut(false, false), host.signsOut(false, false)
		connect.AssertEqual(t, role.called(), "sign-out:false:false")
		role.answersSignOut(t, &SidecarResult{Code: SidecarSignOutAsksOwn})
		connect.AssertEqual(t, (<-first).Code, SidecarSignOutAsksOwn)
		connect.AssertEqual(t, (<-second).Code, SidecarSignOutAsksOwn)
		host.requireSignOutOnFile()
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
		connect.AssertEqual(t, role.isClosed(), false)
		connect.AssertEqual(t, host.platform.finished(), 0)
		connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppInstance), testAppClientId)

		// and it can be asked again
		results := host.signsOut(true, false)
		connect.AssertEqual(t, role.called(), "sign-out:true:false")
		role.answersSignOut(t, &SidecarResult{Ok: true})
		connect.AssertEqual(t, (<-results).Ok, true)
	})
}

// Without its word on file nothing is asked.
func TestSidecarAppHostSignsOutOnlyWithItsWordOnFile(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		role.called()
		host.platform.settledSet(func() { host.platform.keepSignOutErr = errors.New("the disk is full") })
		connect.AssertEqual(t, (<-host.signsOut(true, false)).Code, SidecarSignOutFailed)
		connect.AssertEqual(t, role.called(), "")
		connect.AssertEqual(t, host.state(), "online")
	})
}

// It waits for a Sidecar that is still opening. One that can't be opened refuses it where something is here, and a phone
// with nothing of the person's lets them go.
func TestSidecarAppHostSignsOutWithNoSidecarOpen(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		results := host.signsOut(false, true)
		connect.AssertEqual(t, host.openCount(), 1)
		connect.AssertEqual(t, len(results), 0)
		role := host.opened("offline", "")
		role.answersSignOut(t, &SidecarResult{Ok: true})
		connect.AssertEqual(t, (<-results).Ok, true)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		// nothing is here yet
		host.shell.setOpen(false)
		connect.AssertEqual(t, (<-host.signsOut(false, false)).Ok, true)
		connect.AssertEqual(t, host.openCount(), 0)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("online", "")
		host.shell.setOpen(false)
		connect.AssertEqual(t, (<-host.signsOut(false, false)).Code, SidecarSignOutNotOpen)
		host.requireSignOutOnFile()
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(nil)
		connect.AssertEqual(t, (<-host.signsOut(false, false)).Code, SidecarSignOutNotEnrolled)
	})
}

// The sign-in ends while a sign-out still waits for its Sidecar to open: the page hears so, and the next sign-in isn't
// signed out by it.
func TestSidecarAppHostAnswersASignOutWhoseSignInEnded(t *testing.T) {
	again := newTestAppDevice()
	again.clientId = testAppOtherClientId
	for _, test := range []struct {
		next Device
		code string
	}{
		{next: nil, code: SidecarSignOutNotEnrolled},
		{next: again, code: SidecarSignOutNotOpen},
	} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.SetForeground(true)
			results := host.signsOut(true, false)
			connect.AssertEqual(t, host.openCount(), 1)
			connect.AssertEqual(t, len(results), 0)
			host.SetDevice(test.next)
			connect.AssertEqual(t, (<-results).Code, test.code)
			host.requireSignOutOnFile()
			connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
		})
	}
}

// A sign-out that waits while an earlier build's state is asked whose it is goes on in the place this turns out to be.
func TestSidecarAppHostSignsOutInThePersonsOwnPlace(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetDevice(nil)
		host.platform.keepShared(t, testAppMemberId, testAppClientId)
		host.SetDevice(host.device)
		first := host.front("online", "")
		host.SetDevice(newTestAppOtherMembersDevice())
		results := host.signsOut(true, false)
		connect.AssertEqual(t, host.platform.claims(), 0)
		connect.AssertEqual(t, len(results), 0)
		first.finishClose()
		connect.AssertEqual(t, host.platform.claims(), 1)
		connect.AssertEqual(t, host.lastOpen().instance, testAppOtherMembersInstance)
		role := host.opened("offline", "")
		role.answersSignOut(t, &SidecarResult{Ok: true})
		connect.AssertEqual(t, (<-results).Ok, true)
		host.requireSignOutOnFile(sidecarAppSignOutRecord{
			NetworkId: testAppNetworkId, ClientId: testAppOtherClientId, Done: true, instance: testAppOtherMembersInstance,
		})
	})
}

// An enrollment that was cut off names nobody until it is done. Where none is under way nobody can be asked, and the page
// hears so; where one is, the sign-out waits for it.
func TestSidecarAppHostAnswersASignOutOfACutOffEnrollment(t *testing.T) {
	cutOff := sidecarAppCore{stateId: "unenrolled", enrolled: true}
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		results := host.signsOut(true, false)
		role := host.openedWith(cutOff)
		connect.AssertEqual(t, (<-results).Code, SidecarSignOutNotOpen)
		host.requireSignOutOnFile()
		// the refusal changed nothing: it is set up to its end now
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		role := host.openedWith(cutOff)
		source := &sidecarAppSignOutSource{host: host.SidecarAppHost}
		if owner, err := source.opened(); owner != nil || err != nil {
			t.Fatalf("while it is set up: %v, %v", owner, err)
		}
		results := host.signsOut(true, false)
		host.platform.settledSet(func() {})
		connect.AssertEqual(t, len(results), 0)
		role.enrolls[0](&SidecarResult{Code: "refused", Message: "synthetic"}, nil)
		connect.AssertEqual(t, (<-results).Code, SidecarSignOutNotOpen)
		if owner, err := source.opened(); owner != nil || !errors.Is(err, errSidecarSignOutNotOpen) {
			t.Fatalf("after its refusal: %v, %v", owner, err)
		}
	})
}

// A keychain that stays locked refuses it, and doesn't let the page wait for good.
func TestSidecarAppHostSignsOutOnlyUnlocked(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetForeground(true)
		results := host.signsOut(true, false)
		role := host.opened("locked", "")
		connect.AssertEqual(t, len(results), 0)
		var answer func(*SidecarResult, error)
		host.platform.settledSet(func() { answer = role.unlocks[0] })
		answer(&SidecarResult{Code: sidecarAppCodeLocked}, nil)
		connect.AssertEqual(t, (<-results).Code, SidecarSignOutLocked)
		host.requireSignOutOnFile()
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
	})
}

// The next sign-in of the same person, while something of the last one's sign-out is still here: it opens, and keeps what
// it is enrolled under.
func TestSidecarAppHostSignsInAfterASignOutThatIsLeft(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		results := host.signsOut(true, false)
		host.platform.settledSet(func() { host.platform.finishErr = errors.New("busy") })
		role.answersSignOut(t, &SidecarResult{Ok: true, Value: SidecarSignOutErasePending})
		connect.AssertEqual(t, (<-results).Ok, true)
		role.finishClose()
		connect.AssertEqual(t, host.platform.finished(), 1)
		host.SetDevice(nil)
		again := newTestAppDevice()
		again.clientId = testAppOtherClientId
		host.SetDevice(again)
		connect.AssertEqual(t, host.GetSnapshot().SignedOut, false)
		core := newTestAppCore(testAppMemberId, "online", "")
		core.parentClientId = testAppOtherClientId
		host.openedWith(core)
		connect.AssertEqual(t, host.platform.phone.enrolledUnder(testAppInstance), testAppOtherClientId)
		host.platform.settledSet(func() { host.platform.finishErr = nil })
		host.Retry()
		connect.AssertEqual(t, host.platform.finished(), 1)
	})
}

// The app was killed. Before the core heard of the sign-out nothing is erased, and the person goes on; after it the sign-in
// stays signed out, whether or not the app heard so.
func TestSidecarAppHostGoesOnWithASignOut(t *testing.T) {
	for _, test := range []struct {
		done  bool
		ended bool
	}{{done: false, ended: false}, {done: false, ended: true}, {done: true, ended: true}} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.front("online", "")
			record := testAppSignOutRecord()
			record.Done = test.done
			if err := host.platform.phone.keepSignOut(record); err != nil {
				t.Fatal(err)
			}
			next := host.restart()
			next.platform.settledSet(func() { next.platform.signOutEnded, next.platform.finishErr = test.ended, errors.New("busy") })
			next.SetUserUnlocked(true)
			next.SetDevice(next.device)
			next.SetForeground(true)
			// until it is known, this sign-in opens nothing
			connect.AssertEqual(t, next.openCount(), 0)
			connect.AssertEqual(t, next.state(), "not_signed_in")
			count := next.platform.finished()
			next.platform.settledSet(func() { next.platform.finishErr = nil })
			next.Retry()
			connect.AssertEqual(t, next.platform.finished(), count+1)
			if !test.ended {
				next.requireSignOutOnFile()
				connect.AssertEqual(t, next.openCount(), 1)
				connect.AssertEqual(t, next.GetSnapshot().SignedOut, false)
				return
			}
			record.Done, record.Finished = true, true
			next.requireSignOutOnFile(record)
			connect.AssertEqual(t, next.openCount(), 0)
			connect.AssertEqual(t, next.GetSnapshot().SignedOut, true)
			// and no start after that has anything to go on with
			last := next.restart()
			last.SetDevice(last.device)
			last.SetUserUnlocked(true)
			last.SetForeground(true)
			connect.AssertEqual(t, last.platform.finished(), 0)
			connect.AssertEqual(t, last.openCount(), 0)
			connect.AssertEqual(t, last.GetSnapshot().SignedOut, true)
		})
	}
}

// The real files of a phone whose app was killed before the core marked anything: nothing goes.
func TestSidecarAppPhoneTakesASignOutWithoutAMarkBack(t *testing.T) {
	phone := newTestAppPhone(t)
	first := phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	phone.signOut()
	kept := phone.sealedFiles(testAppInstance)
	if ended, err := phone.finishSignOut(testAppSignOutRecord()); ended || err != nil {
		t.Fatalf("%t %v", ended, err)
	}
	if left := phone.sealedFiles(testAppInstance); !testSameFiles(left, kept) {
		t.Fatal("the person's sidecar changed")
	}
	connect.AssertEqual(t, phone.sidecarOf(testAppMemberClaims(testAppMemberId)), first)
}

// A state that doesn't read is no sign that everything went: the sign-out stays open until the state is gone.
func TestSidecarAppPhoneKeepsASignOutOpenWhileTheStateDoesNotRead(t *testing.T) {
	phone := newTestAppPhone(t)
	phone.sidecarOf(testAppMemberClaims(testAppMemberId))
	phone.signOut()
	directory := phone.stateDir(testAppInstance)
	// a link to itself, which nobody can read, not even root
	if err := errors.Join(os.Rename(directory, directory+".aside"), os.Symlink(directory, directory)); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, phone.keepsState(testAppInstance), true)
	if _, err := phone.finishSignOut(testAppSignOutRecord()); err == nil {
		t.Fatal("a state that doesn't read counts as gone")
	}
	if err := os.Remove(directory); err != nil {
		t.Fatal(err)
	}
	if ended, err := phone.finishSignOut(testAppSignOutRecord()); !ended || err != nil {
		t.Fatalf("%t %v", ended, err)
	}
}

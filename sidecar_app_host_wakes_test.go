//go:build !ios_extension && !js && !ios && !android

package sdk

// When a phone's Sidecar holds what wakes its closed app, around a scripted one: who has it held, when it is asked again,
// and what ends it. What the core then leases is its own test's (sidecar's evs_subscribe_wakes_test.go).

import (
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

// What the OS lets the app show, of the approvals and the mail alone.
func testAppAllowed(approvals bool, mail bool) *SidecarNotificationsAllowed {
	return &SidecarNotificationsAllowed{Approvals: approvals, Mail: mail}
}

// An app in front whose Sidecar is online, and which may show notifications.
func (self *testAppHost) frontNotified() *testAppRole {
	self.t.Helper()
	self.SetNotificationsAllowed(testAppAllowed(true, true))
	role := self.front("online", "")
	connect.AssertEqual(self.t, role.called(), "forwarding front clock hold-wakes")
	return role
}

// Once each time the app comes to the front, whatever the core says meanwhile.
func TestSidecarAppHostHoldsWhatWakesThePhone(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		// one ask is out
		role.says("online", "")
		connect.AssertEqual(t, role.called(), "")
		role.held(true)
		role.says("offline", "")
		role.says("online", "")
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		testAppAfter(24 * time.Hour)
		connect.AssertEqual(t, role.called(), "")
		// the member may have turned off an address on another device
		host.SetForeground(false)
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "back front clock hold-wakes")
		role.held(true)

		host.SetForeground(false)
		testAppAfter(time.Hour)
		role.finishClose()
		again := host.front("online", "")
		connect.AssertEqual(t, again.called(), "forwarding front clock hold-wakes")
	})
}

// A phone that is offline, one that waits to be let in, one whose network has yet to start and one that enrolls ask for
// nothing until they are this person's in their network.
func TestSidecarAppHostHoldsNoWakesBeforeItIsLetIn(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		role := host.front("offline", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		waiting := newTestAppCore(testAppMemberId, "online", "")
		waiting.waiting = true
		role.saysAll(waiting)
		starting := newTestAppCore(testAppMemberId, "online", "")
		starting.start = SidecarNetworkStartAsked
		role.saysAll(starting)
		connect.AssertEqual(t, role.called(), "")
		role.says("online", "")
		connect.AssertEqual(t, role.called(), "hold-wakes")
		role.held(true)
		// let in anew, it is another place in the log
		role.saysAll(waiting)
		role.says("online", "")
		connect.AssertEqual(t, role.called(), "hold-wakes")
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.phone.setEnrolledUnder(testAppOtherInstance, testAppOtherClientId)
		host.SetDevice(&testAppDevice{networkId: testAppOtherNetworkId, memberId: testAppMemberId, clientId: testAppClientId})
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		role := host.front("online", "")
		connect.AssertEqual(t, role.called(), "forwarding front clock enroll")
		role.enrolls[0](&SidecarResult{Ok: true}, nil)
		synctest.Wait()
		connect.AssertEqual(t, role.called(), "hold-wakes")
	})
}

// The person's word is the phone's: without notifications nothing is held, and what was is ended.
func TestSidecarAppHostEndsWhatWakesAPhoneWithoutNotifications(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		// nobody has said yet
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		// an earlier start of the app may have left leases
		host.SetNotificationsAllowed(testAppAllowed(false, false))
		connect.AssertEqual(t, role.called(), "end-wakes")
		role.held(true)
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		connect.AssertEqual(t, role.called(), "hold-wakes")
		// they change it while that is out
		host.SetNotificationsAllowed(testAppAllowed(false, false))
		connect.AssertEqual(t, role.called(), "")
		role.held(true)
		connect.AssertEqual(t, role.called(), "end-wakes")
		// the end that failed is tried again too
		role.held(false)
		testAppAfter(sidecarAppWakesAgainMin)
		connect.AssertEqual(t, role.called(), "end-wakes")
		role.held(true)

		// each has its own word
		host.SetNotificationsAllowed(testAppAllowed(false, true))
		connect.AssertEqual(t, role.called(), "hold-mail")
		role.held(true)
		host.SetNotificationsAllowed(testAppAllowed(true, false))
		connect.AssertEqual(t, role.called(), "hold-approvals")
	})
}

func TestSidecarAppHostAsksForItsWakesAfterALongerWaitEachTime(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		for _, minutes := range []int{1, 2, 4, 8, 16, 30, 30} {
			role.held(false)
			wait := time.Duration(minutes) * time.Minute
			testAppAfter(wait - time.Second)
			connect.AssertEqual(t, role.called(), "")
			testAppAfter(time.Second)
			connect.AssertEqual(t, role.called(), "hold-wakes")
		}
		role.held(true)
		testAppAfter(24 * time.Hour)
		connect.AssertEqual(t, role.called(), "")
	})
	// one that is away does nothing for it, and asks as the person is back
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		role.held(false)
		host.SetForeground(false)
		testAppAfter(2 * time.Minute)
		connect.AssertEqual(t, role.called(), "back")
		host.SetForeground(true)
		connect.AssertEqual(t, role.called(), "front clock hold-wakes")
	})
	// the wait of a Sidecar that has closed asks nothing of the next
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		role.held(false)
		host.shell.setOpen(false)
		testAppAfter(time.Hour)
		connect.AssertEqual(t, role.called(), "close")
	})
}

// From the moment a person signs out nothing more is held, though the app still says that it may notify.
func TestSidecarAppHostHoldsNoWakesOnceSignedOut(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		// the hold is still out, and fails with the sign-out
		host.signsOut(false, false)
		role.held(false)
		testAppAfter(time.Hour)
		role.says("online", "")
		host.SetNotificationsAllowed(testAppAllowed(false, false))
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		connect.AssertEqual(t, role.called(), "sign-out:false:false")
		role.answersSignOut(t, &SidecarResult{Ok: true})
		host.SetForeground(false)
		host.SetForeground(true)
		testAppAfter(time.Hour)
		connect.AssertEqual(t, role.called(), "close")
	})
	// a refusal leaves the person signed in, and their phone woken
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.frontNotified()
		host.signsOut(false, false)
		role.held(false)
		role.answersSignOut(t, &SidecarResult{Code: "no_answer"})
		connect.AssertEqual(t, role.called(), "sign-out:false:false")
		testAppAfter(sidecarAppWakesAgainMin)
		connect.AssertEqual(t, role.called(), "hold-wakes")
	})
}

// A desktop runs for as long as its app does, and nothing has to wake it.
func TestSidecarAppHostThatKeepsRunningHoldsNoWakes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		settings := DefaultSidecarAppHostSettings()
		settings.KeepRunning = true
		platform := newTestAppPlatform(t)
		host := &testAppHost{SidecarAppHost: newSidecarAppHost(settings, platform), t: t, platform: platform}
		host.setShell(&testAppShell{open: true})
		host.SetDevice(newTestAppDevice())
		host.SetUserUnlocked(true)
		host.SetNotificationsAllowed(testAppAllowed(true, true))
		role := host.front("online", "")
		host.SetNotificationsAllowed(testAppAllowed(false, false))
		connect.AssertEqual(t, role.called(), "forwarding front clock")
		host.end()
	})
}

//go:build !ios_extension && !js && !ios && !android

package sdk

// What a phone does with the sidecar of an account or a team that was deleted (sidecar_app_host_deleted.go): only the
// person's yes on this phone erases, nothing opens the state again, and an erase that was cut off goes on.

import (
	"errors"
	"os"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testAppUserId = "16180339-8874-4989-8848-204586834365"

// The same phone and files after the app's process ended, with nobody signed in.
func (self *testAppHost) restart() *testAppHost {
	self.t.Helper()
	self.Close()
	platform := &testAppPlatform{phone: self.platform.phone}
	next := &testAppHost{
		SidecarAppHost: newSidecarAppHost(DefaultSidecarAppHostSettings(), platform), t: self.t, platform: platform, shell: &testAppShell{open: true}, device: self.device,
	}
	next.setShell(next.shell)
	self.t.Cleanup(next.end)
	return next
}

// The page of a signed-out app, shown.
func (self *testAppHost) deletedPage() *SidecarDeletedNetworkViewController {
	self.t.Helper()
	page := self.OpenDeletedNetworkViewController()
	page.Start()
	sidecarViewSettle()
	return page
}

// How many erases were asked for.
func (self *testAppHost) requireErases(count int) []*testAppErase {
	self.t.Helper()
	erases := self.platform.erased()
	if len(erases) != count {
		self.t.Fatalf("%d erases, not %d", len(erases), count)
	}
	return erases
}

// The phone that confirmed the deletion erases once its Sidecar has closed, and never opens that place again.
func TestSidecarAppHostErasesWhatWasDeletedHere(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		callback, results := testSidecarResultCallback()
		host.EraseDeletedNetwork(testAppNetworkId, callback)
		connect.AssertEqual(t, host.state(), "not_signed_in")
		// not while the Sidecar still has the state
		host.requireErases(0)
		connect.AssertEqual(t, role.isClosed(), true)
		role.finishClose()
		erase := host.requireErases(1)[0]
		connect.AssertEqual(t, erase.record.NetworkId, testAppNetworkId)
		connect.AssertEqual(t, erase.record.MemberId, testAppMemberId)
		connect.AssertEqual(t, erase.record.ClientId, testAppClientId)
		connect.AssertEqual(t, erase.record.instance, testAppInstance)
		erase.answer <- nil
		connect.AssertEqual(t, (<-results).Ok, true)

		opens := host.openCount()
		host.SetForeground(false)
		host.SetForeground(true)
		host.SetWindow(SidecarAppWindowFill, 30_000)
		connect.AssertEqual(t, host.openCount(), opens)
		host.requireErases(1)

		// nor after a restart, though the app still has the old sign-in
		next := host.restart()
		next.SetDevice(next.device)
		next.SetUserUnlocked(true)
		next.SetForeground(true)
		connect.AssertEqual(t, next.state(), "not_signed_in")
		connect.AssertEqual(t, next.openCount(), 0)
		next.requireErases(0)
	})
}

// The app signs out right after the server's answer, and may be killed then: the erase goes on at the next start, and only
// once the phone's files can be read.
func TestSidecarAppHostGoesOnWithAnErase(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("online", "")
		host.EraseDeletedNetwork(testAppNetworkId, nil)
		host.SetDevice(nil)
		host.requireErases(0)

		next := host.restart()
		next.SetForeground(true)
		next.requireErases(0)
		next.SetUserUnlocked(true)
		erase := next.requireErases(1)[0]
		connect.AssertEqual(t, erase.record.MemberId, testAppMemberId)
		// nothing of the page while it runs by itself
		page := next.deletedPage()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarDeletedNetworkNone)

		// what is left is said, and tried again as the person comes back
		erase.answer <- errors.New("busy")
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarDeletedNetworkFailed)
		next.requireErases(1)
		next.SetForeground(false)
		next.SetForeground(true)
		next.requireErases(2)[1].answer <- nil
		sidecarViewSettle()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarDeletedNetworkNone)
	})
}

// A phone that hears that the network is gone erases nothing until the person says so there, and says so again at each
// start until then.
func TestSidecarAppHostAsksBeforeItErasesWhatWasDeletedElsewhere(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.device.team, host.device.networkName = true, "Atlas\u202e Labs"
		host.SignInChanged()
		role := host.front("online", "")
		page := host.deletedPage()
		connect.AssertEqual(t, page.GetSnapshot().StateId, SidecarDeletedNetworkNone)
		host.platform.settledSet(func() {
			host.platform.unsaved = &sidecar.SidecarUnsavedWork{SessionCount: 3, UnreadCount: 1, ChangeCount: 4}
		})
		host.platform.ends(host.device, AuthLogoutCauseNetworkDeleted)
		host.SetDevice(nil)
		sidecarViewSettle()
		// the folders are read once the Sidecar has let go of them, and the button waits for that
		snapshot := page.GetSnapshot()
		connect.AssertEqual(t, snapshot.StateId, SidecarDeletedNetworkOffer)
		connect.AssertEqual(t, snapshot.UnsavedId, SidecarDeletedNetworkUnsavedReading)
		connect.AssertEqual(t, snapshot.CanErase, false)
		host.platform.settledSet(func() { connect.AssertEqual(t, host.platform.countedCount, 0) })
		role.finishClose()
		sidecarViewSettle()
		snapshot = page.GetSnapshot()
		connect.AssertEqual(t, snapshot.UnsavedId, SidecarDeletedNetworkUnsavedKnown)
		connect.AssertEqual(t, snapshot.UnsavedSessionCount, 3)
		connect.AssertEqual(t, snapshot.UnreadSessionCount, 1)
		connect.AssertEqual(t, snapshot.UnsavedChangeCount, 4)
		connect.AssertEqual(t, snapshot.CanErase, true)
		connect.AssertEqual(t, snapshot.StateId, SidecarDeletedNetworkOffer)
		connect.AssertEqual(t, snapshot.KindId, SidecarDeletedNetworkTeam)
		connect.AssertEqual(t, snapshot.NetworkName, "Atlas Labs")
		host.requireErases(0)

		next := host.restart()
		next.SetUserUnlocked(true)
		next.SetForeground(true)
		nextPage := next.deletedPage()
		connect.AssertEqual(t, nextPage.GetSnapshot().StateId, SidecarDeletedNetworkOffer)
		next.requireErases(0)
		nextPage.Dismiss(nextPage.GetSnapshot().Key)
		sidecarViewSettle()
		connect.AssertEqual(t, nextPage.GetSnapshot().StateId, SidecarDeletedNetworkNone)
		next.requireErases(0)

		again := next.deletedPage()
		again.Erase(again.GetSnapshot().Key)
		sidecarViewSettle()
		connect.AssertEqual(t, again.GetSnapshot().StateId, SidecarDeletedNetworkErasing)
		next.requireErases(1)[0].answer <- nil
		sidecarViewSettle()
		connect.AssertEqual(t, again.GetSnapshot().StateId, SidecarDeletedNetworkErased)
		again.Dismiss(again.GetSnapshot().Key)
		sidecarViewSettle()
		connect.AssertEqual(t, again.GetSnapshot().StateId, SidecarDeletedNetworkNone)
		connect.AssertEqual(t, next.deletedPage().GetSnapshot().StateId, SidecarDeletedNetworkNone)
	})
}

// The app may drop the device before its listener is called, or take one whose sign-in has already ended.
func TestSidecarAppHostHearsOfTheDeletionAroundASignOut(t *testing.T) {
	for _, before := range []bool{false, true} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.front("online", "")
			if before {
				host.SetDevice(nil)
			}
			host.platform.settledSet(func() { host.platform.causes = map[Device]string{host.device: AuthLogoutCauseNetworkDeleted} })
			if before {
				host.SetDevice(host.device)
			}
			host.SetDevice(nil)
			connect.AssertEqual(t, host.deletedPage().GetSnapshot().StateId, SidecarDeletedNetworkOffer)
			host.requireErases(0)
		})
	}
}

// Every other end of a sign-in keeps the sidecar and says nothing.
func TestSidecarAppHostKeepsWhatAnotherEndOfTheSignInLeaves(t *testing.T) {
	for _, cause := range []string{"", AuthLogoutCauseSessionRevoked} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.front("online", "")
			host.platform.ends(host.device, cause)
			host.SetDevice(nil)
			connect.AssertEqual(t, host.deletedPage().GetSnapshot().StateId, SidecarDeletedNetworkNone)
			host.requireErases(0)
			connect.AssertEqual(t, len(host.platform.deletedNetworks()), 0)
		})
	}
}

// A phone with nothing of the network has nothing to offer, and one where a colleague's state may lie says nothing of it.
func TestSidecarAppHostOffersOnlyWhatIsThePersons(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.ends(host.device, AuthLogoutCauseNetworkDeleted)
		host.SetDevice(nil)
		connect.AssertEqual(t, host.deletedPage().GetSnapshot().StateId, SidecarDeletedNetworkNone)

		other := newTestAppOtherMembersDevice()
		host.platform.keepShared(t, testAppMemberId, testAppClientId)
		host.SetDevice(other)
		host.platform.ends(other, AuthLogoutCauseNetworkDeleted)
		connect.AssertEqual(t, host.deletedPage().GetSnapshot().StateId, SidecarDeletedNetworkNone)
		host.requireErases(0)
	})
}

// A member of a team who deletes their own account erases their account's sidecar, and the team's stays.
func TestSidecarAppHostErasesTheOwnAccountOfATeamsMember(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.device.team, host.device.userId = true, testAppUserId
		host.SignInChanged()
		role := host.front("online", "")
		callback, results := testSidecarResultCallback()
		host.EraseDeletedNetwork(testAppOtherNetworkId, callback)
		erase := host.requireErases(1)[0]
		connect.AssertEqual(t, erase.record.instance, sidecar.SidecarInstanceForMember(testAppId(testAppOtherNetworkId), testAppId(testAppUserId)))
		connect.AssertEqual(t, erase.record.MemberId, testAppUserId)
		erase.answer <- nil
		connect.AssertEqual(t, (<-results).Ok, true)
		connect.AssertEqual(t, host.state(), "online")
		connect.AssertEqual(t, role.isClosed(), false)
	})
}

// Nothing is erased for a sign-in that names nobody, or a deletion that named no network.
func TestSidecarAppHostRefusesAnEraseOfNothing(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		refused := func(networkId string) {
			t.Helper()
			callback, results := testSidecarResultCallback()
			host.EraseDeletedNetwork(networkId, callback)
			connect.AssertEqual(t, (<-results).Ok, false)
		}
		refused("")
		refused("no id")
		refused(sidecar.Id{}.String())
		// a sign-in that doesn't say who its user is, for another network than its own
		refused(testAppOtherNetworkId)
		host.SetDevice(nil)
		refused(testAppNetworkId)
		host.requireErases(0)
		connect.AssertEqual(t, len(host.platform.deletedNetworks()), 0)
	})
}

// A state that an earlier build left is asked whose it is before it goes.
func TestSidecarAppHostErasesAnEarlierBuildsState(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.platform.keepShared(t, testAppMemberId, testAppClientId)
		host.SetDevice(nil)
		host.SetDevice(host.device)
		callback, results := testSidecarResultCallback()
		host.EraseDeletedNetwork(testAppNetworkId, callback)
		erase := host.requireErases(1)[0]
		connect.AssertEqual(t, erase.record.instance, testAppSharedInstance)
		erase.answer <- nil
		connect.AssertEqual(t, (<-results).Ok, true)

		// not the one of whom it can't be told
		host.platform.settledSet(func() { host.platform.claimErr = errors.New("sealed") })
		other := newTestAppOtherMembersDevice()
		host.SetDevice(other)
		callback, results = testSidecarResultCallback()
		host.EraseDeletedNetwork(testAppNetworkId, callback)
		connect.AssertEqual(t, (<-results).Ok, false)
		host.requireErases(1)
	})
}

// What stands on file names no secret, and a file that isn't ours says nothing.
func TestSidecarAppPhoneKeepsTheDeletedNetworks(t *testing.T) {
	phone := newTestAppPlatform(t).phone
	record := sidecarAppDeletedNetwork{NetworkId: testAppNetworkId, MemberId: testAppMemberId, ClientId: testAppClientId, NetworkName: "atlas", Team: true, Confirmed: true, instance: testAppInstance}
	if err := phone.keepDeletedNetwork(record); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"half": `{"network_id":"`, "empty": `{}`, "long": string(make([]byte, sidecarAppFileMaxByteCount+1))} {
		if err := os.WriteFile(phone.pathBeside(name, sidecarAppDeletedSuffix), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	records := phone.deletedNetworks()
	if len(records) != 1 || records[0] != record {
		t.Fatalf("%+v", records)
	}
	// there is no state to erase, which leaves the mark alone
	if err := phone.erase(record); err != nil {
		t.Fatal(err)
	}
	erased := sidecarAppDeletedNetwork{NetworkId: testAppNetworkId, Erased: true, instance: testAppInstance}
	if records := phone.deletedNetworks(); len(records) != 1 || records[0] != erased {
		t.Fatalf("%+v", records)
	}
	connect.AssertEqual(t, phone.enrolledUnder(testAppInstance), "")
}

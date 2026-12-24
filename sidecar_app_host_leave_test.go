//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
)

// The app's own sign-out waits for the question's answer wherever this phone has something of the person's, enrolled or
// not, open or not. After any answer, or once the server ended the sign-in, it goes, and the next sign-in is asked again.
func TestSidecarAppHostAsksBeforeTheAppsOwnSignOut(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.shell.setOpen(false)
		connect.AssertEqual(t, host.MaySignOut(), true)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("online", "")
		connect.AssertEqual(t, host.MaySignOut(), false)
		host.shell.setOpen(false)
		connect.AssertEqual(t, host.MaySignOut(), false)

		// "leave it here", which signs out of the app alone
		host.leave(nil)
		connect.AssertEqual(t, host.MaySignOut(), true)
		host.SetDevice(nil)
		connect.AssertEqual(t, host.MaySignOut(), true)

		// the same person again, not enrolled yet: what they left is here
		again := newTestAppDevice()
		again.clientId = testAppOtherClientId
		host.SetDevice(again)
		connect.AssertEqual(t, host.MaySignOut(), false)
		// somebody else has nothing here
		host.SetDevice(newTestAppOtherMembersDevice())
		connect.AssertEqual(t, host.MaySignOut(), true)
	})
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		role := host.front("online", "")
		results := host.signsOut(false, false)
		connect.AssertEqual(t, host.MaySignOut(), false)
		role.answersSignOut(t, &SidecarResult{Code: SidecarSignOutAsksOwn})
		<-results
		connect.AssertEqual(t, host.MaySignOut(), false)
		results = host.signsOut(true, false)
		role.answersSignOut(t, &SidecarResult{Ok: true})
		<-results
		connect.AssertEqual(t, host.MaySignOut(), true)
	})
	for _, cause := range []string{"", AuthLogoutCauseSessionRevoked} {
		testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
			host.front("online", "")
			host.platform.ends(host.device, cause)
			connect.AssertEqual(t, host.MaySignOut(), true)
		})
	}
}

// The Sessions page can't end this phone's own session past the question: nothing is sent, and the page hears why. Another
// session goes as before, and this one too once the question is answered.
func TestClientSessionsAskBeforeThisPhonesOwn(t *testing.T) {
	testSidecarAppHost(t, func(t *testing.T, host *testAppHost) {
		host.front("online", "")
		api := newApi(t.Context(), nil, "https://api.example")
		defer testingCloseAndJoin(t, "api", api)
		api.SetByJwt(credentialTestJwt(t, testAppMemberClaims(testAppMemberId)))
		sent := make(chan string, 4)
		api.setHttpPostRaw(func(_ context.Context, url string, _ []byte, _ string) ([]byte, error) {
			sent <- url
			return nil, errors.New("no server in this test")
		})
		api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) {
			return nil, errors.New("no server in this test")
		})
		sessions := NewClientSessionViewControllerWithApi(t.Context(), api)
		defer sessions.Close()
		answered := make(chan struct{}, 4)
		sessions.testingAfterAction = func() { answered <- struct{}{} }
		ownId, otherId := newId(connect.NewId()), newId(connect.NewId())
		func() {
			sessions.stateLock.Lock()
			defer sessions.stateLock.Unlock()
			sessions.state.CurrentSessionId = ownId
		}()

		for range 2 {
			sessions.RevokeSession(ownId)
		}
		connect.AssertEqual(t, len(sent), 0)
		actions := sessions.GetSnapshot().Actions
		if actions.Len() != 1 || actions.Get(0).Error == nil || !actions.Get(0).Error.AsksSignOut || actions.Get(0).Loading || actions.Get(0).Pending {
			t.Fatalf("the page hears %+v", actions.getAll())
		}
		sessions.RevokeSession(otherId)
		<-answered
		connect.AssertEqual(t, len(sent), 1)
		host.leave(nil)
		sessions.RevokeSession(ownId)
		<-answered
		connect.AssertEqual(t, len(sent), 2)
	})
}

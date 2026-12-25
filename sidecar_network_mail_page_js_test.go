//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_network_mail_page_js_test.go -- ur.io's switch of the network's mail
// (sidecar_network_mail_page_js.go): each press asks once with the page's own
// sign-in, and what the server refuses shows.

import (
	"net/http"
	"testing"

	"github.com/urnetwork/connect"
)

func TestSidecarNetworkMailPageTurnsItOffAndOn(t *testing.T) {
	server, api := newTestTeamPage(t)
	mail := api.OpenSidecarNetworkMailViewController()
	defer mail.Close()
	mail.Start()
	connect.AssertEqual(t, mail.GetSnapshot().StateId, "")

	server.switched = func(route string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusForbidden}
	}
	mail.TurnOff()
	testTeamPageUntil(t, "the refusal", func() bool { return mail.GetSnapshot().StateId == SidecarTeamStepFailed })
	connect.AssertEqual(t, mail.GetSnapshot().Act, SidecarNetworkMailActTurnOff)
	connect.AssertEqual(t, mail.GetSnapshot().ErrorId, SidecarTeamErrorRole)

	// a limited sign-in: the page asks the person to sign in, and the same press then works
	server.stateLock.Lock()
	server.switched = func(route string) ([]byte, error) {
		return nil, &connect.HttpStatusError{StatusCode: http.StatusForbidden, Body: []byte(`{"error":"Sign in again to do this.","code":"sign_in_again"}`)}
	}
	server.stateLock.Unlock()
	mail.TurnOff()
	testTeamPageUntil(t, "the question to sign in", func() bool {
		return mail.GetSnapshot().StateId == SidecarTeamStepFailed && mail.GetSnapshot().ErrorId == SidecarTeamErrorSignInAgain
	})

	answered := make(chan struct{})
	server.stateLock.Lock()
	server.switched = func(route string) ([]byte, error) {
		<-answered
		return []byte(`{"disabled":true,"enabled_time":1710000000000}`), nil
	}
	server.stateLock.Unlock()
	mail.TurnOff()
	testTeamPageUntil(t, "the press on its way", func() bool { return mail.GetSnapshot().StateId == SidecarTeamStepSending })
	mail.TurnOff()
	mail.TurnOn()
	close(answered)
	testTeamPageUntil(t, "mail turned off", func() bool { return mail.GetSnapshot().StateId == SidecarTeamStepDone })
	connect.AssertEqual(t, mail.GetSnapshot().ErrorId, "")
	mail.TurnOn()
	testTeamPageUntil(t, "mail turned on", func() bool {
		return mail.GetSnapshot().Act == SidecarNetworkMailActTurnOn && mail.GetSnapshot().StateId == SidecarTeamStepDone
	})
	connect.AssertEqual(t, server.posts(), []string{"/mail/disable", "/mail/disable", "/mail/disable", "/mail/enable-again"})
}

//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

type pageApprovalsForTest struct {
	held bool
	err  error
}

func (self *pageApprovalsForTest) PresenceHeld() bool {
	return self.held
}

func (self *pageApprovalsForTest) PresenceCheck(ctx context.Context, ask func(step *sidecar.PagePresenceStep)) sidecar.SidecarPresenceCheck {
	if !self.held {
		return nil
	}
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		ask(&sidecar.PagePresenceStep{SessionId: string(message), Ceremony: &sidecar.PagePresenceCeremony{Operation: "decide"}})
		if self.err != nil {
			return nil, self.err
		}
		return &bridge.WebAuthnEvidence{}, nil
	}
}

// An act on a controller's screen: the page is told of the ceremony before it is answered, and that it is over
// whatever came of it.
func TestPageControllerPresenceTellsThePageItsCeremonyAndItsEnd(t *testing.T) {
	refused := errors.New("refused")
	for _, err := range []error{nil, refused} {
		posted := []string{}
		approvals := &pageApprovalsForTest{held: true, err: err}
		presence := &pageControllerPresence{
			approvals: func() (pageControllerApprovals, error) { return approvals, nil },
			post:      func(change []byte) { posted = append(posted, string(change)) },
		}
		connect.AssertEqual(t, presence.Held(), true)
		evidence, checkErr := presence.Check(t.Context())([]byte("one"))
		connect.AssertEqual(t, checkErr, err)
		connect.AssertEqual(t, evidence != nil, err == nil)
		connect.AssertEqual(t, len(posted), 2)
		connect.AssertEqual(t, posted[1], `{"presence_step":{"session_id":"one","done":true}}`)
	}
}

func TestPageControllerPresenceWithoutAKeyHasNoCheck(t *testing.T) {
	for _, approvals := range []func() (pageControllerApprovals, error){
		func() (pageControllerApprovals, error) { return &pageApprovalsForTest{}, nil },
		func() (pageControllerApprovals, error) { return nil, errors.New("closed") },
	} {
		presence := &pageControllerPresence{approvals: approvals, post: func([]byte) { t.Fatal("the page was asked") }}
		connect.AssertEqual(t, presence.Held(), false)
		connect.AssertEqual(t, presence.Check(t.Context()) == nil, true)
	}
}

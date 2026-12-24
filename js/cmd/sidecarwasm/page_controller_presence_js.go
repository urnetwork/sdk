//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

// page_controller_presence_js.go -- the browser's own key, for the acts that a
// person makes on a controller's screen. An act that the key covers opens a session
// of the Worker's one approvals channel, whose ceremony the page gets unasked, beside
// the views' changes, as {presence_step: {session_id, ceremony}}. The page runs it on
// a press of its own, and answers or cancels it with the presence_* operations; the
// Worker says {presence_step: {session_id, done}} once the act needs it no more. No
// view action carries a proof.

import (
	"context"
	"encoding/json"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The part of the core's sidecar.PageApprovalChannel that an act needs.
type pageControllerApprovals interface {
	PresenceHeld() bool
	PresenceCheck(ctx context.Context, ask func(step *sidecar.PagePresenceStep)) sidecar.SidecarPresenceCheck
}

// See sdk.SidecarPagePresence.
type pageControllerPresence struct {
	approvals func() (pageControllerApprovals, error)
	post      func(change []byte)
}

type pageControllerPresenceChange struct {
	PresenceStep *sidecar.PagePresenceStep `json:"presence_step"`
}

func (self *pageControllerPresence) Held() bool {
	approvals, err := self.approvals()
	return err == nil && approvals.PresenceHeld()
}

func (self *pageControllerPresence) Check(ctx context.Context) sidecar.SidecarPresenceCheck {
	approvals, err := self.approvals()
	if err != nil {
		return nil
	}
	sessionId := ""
	check := approvals.PresenceCheck(ctx, func(step *sidecar.PagePresenceStep) {
		sessionId = step.SessionId
		self.postStep(step)
	})
	if check == nil {
		return nil
	}
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		evidence, err := check(message)
		if sessionId != "" {
			self.postStep(&sidecar.PagePresenceStep{SessionId: sessionId, Done: true})
			sessionId = ""
		}
		return evidence, err
	}
}

func (self *pageControllerPresence) postStep(step *sidecar.PagePresenceStep) {
	if encoded, err := json.Marshal(&pageControllerPresenceChange{PresenceStep: step}); err == nil {
		self.post(encoded)
	}
}

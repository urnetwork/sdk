//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

// page_controller_presence_js.go -- the browser's own key, for the acts that a
// person makes on a controller's screen. An act that the key covers opens a session
// of the Worker's one approvals channel, whose ceremony the page gets unasked, beside
// the views' changes, as {presence_step: {session_id, ceremony}}. The page runs it on
// a press of its own, and answers or cancels it with the presence_* operations; the
// Worker says {presence_step: {session_id, done}} once the act needs it no more. A
// step that asks for what every agent will follow says which save it is, and its ceremony
// who, what and how much, line by line from the core, for the key origin's sheet to say.
// No view action carries a proof.
// An act of the frame's own sheet says so (frame): the frame then runs the ceremony
// itself, beside what the sheet says, and the page hears of it only where the browser
// can't ask there (sidecar owner decision 1437).

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The part of the core's sidecar.PageApprovalChannel that an act needs.
type pageControllerApprovals interface {
	PresenceHeld() bool
	PresenceCheck(ctx context.Context, ask func(step *sidecar.PagePresenceStep)) sidecar.SidecarPresenceCheck
	Unlock(ctx context.Context, ask func(step *sidecar.PagePresenceStep)) error
	Press(ctx context.Context, facts []*sidecar.ApprovalLine, ask func(step *sidecar.PagePresenceStep)) error
}

var errPagePresenceFacts = errors.New("nothing says what this act does")

var errPagePress = errors.New("the key origin's sheet doesn't ask for a press here")

var errPagePresenceFrame = errors.New("a sheet of the key origin's alone asks for an unlock")

// See sdk.SidecarPagePresence.
type pageControllerPresence struct {
	approvals func() (pageControllerApprovals, error)
	post      func(change []byte)
	// the acts are the frame's own sheet's
	framed bool
}

type pageControllerPresenceChange struct {
	PresenceStep *pageControllerPresenceStep `json:"presence_step"`
}

// Whether the page has words for what a passkey would confirm. One that it can't name is refused, and asks nothing.
func pagePresenceNames(save string) bool {
	switch sidecar.HarnessSave(save) {
	case "", sidecar.HarnessSaveInstructions, sidecar.HarnessSaveMemoryText, sidecar.HarnessSaveMemoryOn,
		sidecar.HarnessSaveParallel, sidecar.HarnessSaveDeadline, sidecar.HarnessSaveMentor, sidecar.HarnessSaveReviewer,
		sidecar.HarnessSaveProgram, sidecar.HarnessSaveProgramRefine, sidecar.HarnessSaveModels, sidecar.HarnessSaveSettings, sidecar.HarnessSaveDisclosure, sidecar.HarnessSavePolicy,
		sidecar.HarnessSaveAccessRule, sidecar.HarnessSaveAccessRules, sidecar.HarnessSaveTeamChange, sidecar.HarnessSaveTeamRoles, sidecar.HarnessSaveTeamDelete, sidecar.HarnessSaveTeamInvite, sidecar.HarnessSaveTeamAuthKey,
		sidecar.HarnessSaveTeamRepository, sidecar.HarnessSaveTeamOwnKeys,
		sidecar.HarnessSaveGoAppPublish, sidecar.HarnessSaveGoAppRunOn, sidecar.HarnessSaveGoAppBudget, sidecar.HarnessSaveProviderKey, sidecar.HarnessSaveGitHost, sidecar.HarnessSavePrivateValue, sidecar.HarnessSaveConnection, sidecar.HarnessSaveNetworkShare, sidecar.HarnessSaveOldVersions, sidecar.HarnessSaveApprovals, sidecar.HarnessSaveOwnCloud, sidecar.HarnessSaveTakeout, sidecar.HarnessSaveSupport,
		pagePresencePrivateInput:
		return true
	}
	return false
}

// Whether a step of save has to say who, what and how much (sidecar's harness_save_facts.go): each, one that is no save too,
// but what the person typed into the key origin's own sheet, which stands there beside the prompt.
func pagePresenceNeedsFacts(save string) bool {
	return save != pagePresencePrivateInput
}

type pageControllerPresenceStep struct {
	sidecar.PagePresenceStep
	Save string `json:"save,omitempty"`
	// the provider that is accepted with the save, untrusted
	Subject string `json:"subject,omitempty"`
	Frame   bool   `json:"frame,omitempty"`
}

// As much of a provider's name as the frame takes.
const pagePresenceSubjectMaxLength = 120

func (self *pageControllerPresence) Held() bool {
	approvals, err := self.approvals()
	return err == nil && approvals.PresenceHeld()
}

func (self *pageControllerPresence) Check(ctx context.Context, save string, accepts string) sidecar.SidecarPresenceCheck {
	if !pagePresenceNames(save) {
		return nil
	}
	approvals, err := self.approvals()
	if err != nil {
		return nil
	}
	subject := accepts
	if runes := []rune(accepts); pagePresenceSubjectMaxLength < len(runes) {
		subject = string(runes[:pagePresenceSubjectMaxLength])
	}
	sessionId := ""
	ctx, cancel := context.WithCancelCause(ctx)
	check := approvals.PresenceCheck(ctx, func(step *sidecar.PagePresenceStep) {
		if pagePresenceNeedsFacts(save) && (step.Ceremony == nil || len(step.Ceremony.Facts) == 0) {
			// the sheet couldn't say what this does, so nobody is asked
			cancel(errPagePresenceFacts)
			return
		}
		sessionId = step.SessionId
		self.postStep(&pageControllerPresenceStep{PagePresenceStep: *step, Save: save, Subject: subject})
	})
	if check == nil {
		cancel(nil)
		return nil
	}
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		defer cancel(nil)
		evidence, err := check(message)
		if cause := context.Cause(ctx); errors.Is(cause, errPagePresenceFacts) {
			return nil, cause
		}
		if sessionId != "" {
			self.postStep(&pageControllerPresenceStep{PagePresenceStep: sidecar.PagePresenceStep{SessionId: sessionId, Done: true}})
			sessionId = ""
		}
		return evidence, err
	}
}

func (self *pageControllerPresence) Unlock(ctx context.Context) error {
	if !self.framed {
		return errPagePresenceFrame
	}
	approvals, err := self.approvals()
	if err != nil {
		return err
	}
	sessionId := ""
	err = approvals.Unlock(ctx, func(step *sidecar.PagePresenceStep) {
		sessionId = step.SessionId
		self.postStep(&pageControllerPresenceStep{PagePresenceStep: *step})
	})
	if sessionId != "" {
		self.postStep(&pageControllerPresenceStep{PagePresenceStep: sidecar.PagePresenceStep{SessionId: sessionId, Done: true}})
	}
	return err
}

// The lines go along as a passkey's do, and the frame says them in the same sheet, whose button asks for no key. A sheet of
// the frame's own needs no second one.
func (self *pageControllerPresence) Press(ctx context.Context, save string, facts []*sidecar.ApprovalLine) error {
	if self.framed || save == "" || !pagePresenceNames(save) {
		return errPagePress
	}
	if len(facts) == 0 {
		return errPagePresenceFacts
	}
	approvals, err := self.approvals()
	if err != nil {
		return err
	}
	sessionId := ""
	err = approvals.Press(ctx, facts, func(step *sidecar.PagePresenceStep) {
		sessionId = step.SessionId
		self.postStep(&pageControllerPresenceStep{PagePresenceStep: *step, Save: save})
	})
	if sessionId != "" {
		self.postStep(&pageControllerPresenceStep{PagePresenceStep: sidecar.PagePresenceStep{SessionId: sessionId, Done: true}})
	}
	return err
}

func (self *pageControllerPresence) postStep(step *pageControllerPresenceStep) {
	step.Frame = self.framed
	if encoded, err := json.Marshal(&pageControllerPresenceChange{PresenceStep: step}); err == nil {
		self.post(encoded)
	}
}

//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sdk"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

type pageApprovalsForTest struct {
	held bool
	err  error
	// what its ceremony says of the act, as the core has it
	facts []*sidecar.ApprovalLine
}

// A line of the core's, whatever it says.
func pageFactsForTest() []*sidecar.ApprovalLine {
	return []*sidecar.ApprovalLine{{Id: "act", Name: "act", Values: []*sidecar.ApprovalNoteValue{{Kind: "word", Text: "a change"}}}}
}

func (self *pageApprovalsForTest) PresenceHeld() bool {
	return self.held
}

func (self *pageApprovalsForTest) PresenceCheck(ctx context.Context, ask func(step *sidecar.PagePresenceStep)) sidecar.SidecarPresenceCheck {
	if !self.held {
		return nil
	}
	return func(message []byte) (*bridge.WebAuthnEvidence, error) {
		ask(&sidecar.PagePresenceStep{SessionId: string(message), Ceremony: &sidecar.PagePresenceCeremony{Operation: "decide", Facts: self.facts}})
		if ctx.Err() != nil {
			// as the browser's, whose session ends with its context
			return nil, ctx.Err()
		}
		if self.err != nil {
			return nil, self.err
		}
		return &bridge.WebAuthnEvidence{}, nil
	}
}

func (self *pageApprovalsForTest) Unlock(ctx context.Context, ask func(step *sidecar.PagePresenceStep)) error {
	if !self.held {
		return sidecar.ErrPresenceNoKey
	}
	ask(&sidecar.PagePresenceStep{SessionId: "unlock", Ceremony: &sidecar.PagePresenceCeremony{Operation: "decide"}})
	return self.err
}

// The unlock before a sheet of the key origin's shows a secret: the frame alone asks for it, and hears that it is over
// whatever came of it. A page's own screen has none.
func TestPageControllerPresenceUnlocksForTheFrameAlone(t *testing.T) {
	refused := errors.New("refused")
	for _, err := range []error{nil, refused} {
		posted := []string{}
		presence := &pageControllerPresence{
			approvals: func() (pageControllerApprovals, error) { return &pageApprovalsForTest{held: true, err: err}, nil },
			post:      func(change []byte) { posted = append(posted, string(change)) },
			framed:    true,
		}
		if unlockErr := presence.Unlock(t.Context()); unlockErr != err {
			t.Errorf("the unlock: %v, wanted %v", unlockErr, err)
		}
		if len(posted) != 2 || !strings.Contains(posted[0], `"frame":true`) || strings.Contains(posted[0], `"save"`) ||
			posted[1] != `{"presence_step":{"session_id":"unlock","done":true,"frame":true}}` {
			t.Errorf("posted %q", posted)
		}
		posted = posted[:0]
		presence.framed = false
		if unlockErr := presence.Unlock(t.Context()); !errors.Is(unlockErr, errPagePresenceFrame) || len(posted) != 0 {
			t.Errorf("a page's own screen: %v, %q", unlockErr, posted)
		}
	}
}

// An act on a controller's screen: the page is told of the ceremony before it is answered, and that it is over
// whatever came of it.
func TestPageControllerPresenceTellsThePageItsCeremonyAndItsEnd(t *testing.T) {
	refused := errors.New("refused")
	for _, err := range []error{nil, refused} {
		posted := []string{}
		approvals := &pageApprovalsForTest{held: true, facts: pageFactsForTest(), err: err}
		presence := &pageControllerPresence{
			approvals: func() (pageControllerApprovals, error) { return approvals, nil },
			post:      func(change []byte) { posted = append(posted, string(change)) },
		}
		connect.AssertEqual(t, presence.Held(), true)
		evidence, checkErr := presence.Check(t.Context(), "", "")([]byte("one"))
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
		connect.AssertEqual(t, presence.Check(t.Context(), "", "") == nil, true)
	}
}

// A check that a controller gets as it opens asks the key that the browser holds at the act, not at the opening.
func TestPageControllerPresenceGivenAtOpeningAsksAtTheAct(t *testing.T) {
	approvals := &pageApprovalsForTest{facts: pageFactsForTest()}
	owner := sdk.NewSidecarOfPage(t.Context(), nil)
	defer owner.Close()
	check := owner.PagePresenceCheck(t.Context())
	for _, held := range []bool{false, true, false} {
		approvals.held = held
		owner.SetPagePresence(&pageControllerPresence{
			approvals: func() (pageControllerApprovals, error) { return approvals, nil }, post: func([]byte) {},
		})
		evidence, err := check([]byte("one"))
		connect.AssertEqual(t, evidence != nil, held)
		connect.AssertEqual(t, err == nil, held)
	}
}

// The person left the screen before its act came to the passkey: the page is asked nothing, and nothing is signed.
func TestPageControllerPresenceAsksNothingOnceItsViewEnded(t *testing.T) {
	owner := sdk.NewSidecarOfPage(t.Context(), nil)
	defer owner.Close()
	owner.SetPagePresence(&pageControllerPresence{
		approvals: func() (pageControllerApprovals, error) { return &pageApprovalsForTest{held: true}, nil },
		post:      func(change []byte) { t.Errorf("the page was asked: %s", change) },
	})
	ctx, cancel := context.WithCancel(t.Context())
	check := owner.PagePresenceCheck(ctx)
	cancel()
	evidence, err := check([]byte("one"))
	connect.AssertEqual(t, evidence == nil, true)
	connect.AssertEqual(t, err, context.Canceled)
}

// A step that asks for what every agent will follow says which save it is, and its end needs none.
func TestPageControllerPresenceNamesTheSaveItAsksFor(t *testing.T) {
	posted := []string{}
	presence := &pageControllerPresence{
		approvals: func() (pageControllerApprovals, error) {
			return &pageApprovalsForTest{held: true, facts: pageFactsForTest()}, nil
		},
		post: func(change []byte) { posted = append(posted, string(change)) },
	}
	_, err := presence.Check(t.Context(), string(sidecar.HarnessSaveInstructions), "")([]byte("one"))
	connect.AssertEqual(t, err, nil)
	connect.AssertEqual(t, len(posted), 2)
	connect.AssertEqual(t, strings.Contains(posted[0], `"save":"instructions"`) && strings.Contains(posted[0], `"session_id":"one"`), true)
	connect.AssertEqual(t, posted[1], `{"presence_step":{"session_id":"one","done":true}}`)
}

// A save that the page has no words for opens no window: the act has no check, which the core refuses.
func TestPageControllerPresenceRefusesASaveWithoutAName(t *testing.T) {
	presence := &pageControllerPresence{
		approvals: func() (pageControllerApprovals, error) { return &pageApprovalsForTest{held: true}, nil },
		post:      func(change []byte) { t.Errorf("the page was asked: %s", change) },
	}
	connect.AssertEqual(t, presence.Check(t.Context(), "a_later_save", "") == nil, true)
	for _, save := range []sidecar.HarnessSave{
		sidecar.HarnessSaveInstructions, sidecar.HarnessSaveMemoryText, sidecar.HarnessSaveMemoryOn, sidecar.HarnessSaveParallel, sidecar.HarnessSaveDeadline,
		sidecar.HarnessSaveMentor, sidecar.HarnessSaveReviewer, sidecar.HarnessSaveProgram, sidecar.HarnessSaveModels, sidecar.HarnessSaveSettings, sidecar.HarnessSaveDisclosure,
		sidecar.HarnessSavePolicy,
		sidecar.HarnessSaveAccessRule, sidecar.HarnessSaveAccessRules, sidecar.HarnessSaveTeamChange, sidecar.HarnessSaveTeamRoles, sidecar.HarnessSaveTeamDelete,
		sidecar.HarnessSaveGoAppPublish, sidecar.HarnessSaveGoAppBudget, sidecar.HarnessSaveApprovals,
	} {
		connect.AssertEqual(t, presence.Check(t.Context(), string(save), "") != nil, true)
	}
}

// A save or an act of the network's log whose ceremony doesn't say who, what and how much asks nobody: the key origin's sheet
// couldn't say it, and the page's word doesn't count. What the person typed in that sheet itself needs none.
func TestPageControllerPresenceAsksForNoSaveThatSaysNothing(t *testing.T) {
	for save, asked := range map[string]bool{
		string(sidecar.HarnessSaveInstructions): false, string(sidecar.HarnessSaveTeamChange): false, string(sidecar.HarnessSaveApprovals): false,
		"": false, pagePresencePrivateInput: true,
	} {
		posted := []string{}
		presence := &pageControllerPresence{
			approvals: func() (pageControllerApprovals, error) { return &pageApprovalsForTest{held: true}, nil },
			post:      func(change []byte) { posted = append(posted, string(change)) },
		}
		evidence, err := presence.Check(t.Context(), save, "")([]byte("one"))
		if (len(posted) != 0) != asked || (evidence != nil) != asked || errors.Is(err, errPagePresenceFacts) == asked {
			t.Errorf("%q: %d steps, %v", save, len(posted), err)
		}
	}
}

// A provider that is accepted with a save is named to the page, no longer than the frame takes it, and only while asked.
func TestPageControllerPresenceNamesTheProviderAccepted(t *testing.T) {
	long := strings.Repeat("\u00e9", pagePresenceSubjectMaxLength+1)
	for accepts, want := range map[string]string{"example": "example", long: strings.Repeat("\u00e9", pagePresenceSubjectMaxLength), "": ""} {
		posted := []string{}
		presence := &pageControllerPresence{
			approvals: func() (pageControllerApprovals, error) {
				return &pageApprovalsForTest{held: true, facts: pageFactsForTest()}, nil
			},
			post: func(change []byte) { posted = append(posted, string(change)) },
		}
		_, err := presence.Check(t.Context(), string(sidecar.HarnessSaveDisclosure), accepts)([]byte("one"))
		connect.AssertEqual(t, err, nil)
		connect.AssertEqual(t, len(posted), 2)
		connect.AssertEqual(t, strings.Contains(posted[0], `"subject":"`+want+`"`), want != "")
		connect.AssertEqual(t, strings.Contains(posted[1], "subject"), false)
	}
}

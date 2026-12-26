//go:build !ios_extension && !js

package sdk

// sidecar_bridge_enclave_source_test.go -- the taps of New enclave over a core that a
// test answers for: what is sent, whose approval it takes, and what is taken back.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

type testBridgeLauncher struct {
	answer    *sidecar.EnclaveAgainAnswer
	answerErr error
	state     *sidecar.EnclaveAgainState
	cancelErr error
	acts      []string
}

func (self *testBridgeLauncher) AgainOffer(ctx context.Context) (*sidecar.EnclaveAgainOffer, error) {
	return testBridgeCoreOffer(), nil
}

func (self *testBridgeLauncher) AgainAnswer(ctx context.Context, shown sidecar.EnclaveAgainOffer, origin sidecar.SidecarActOrigin) (*sidecar.EnclaveAgainAnswer, error) {
	if shown != *testBridgeCoreOffer() || origin != sidecar.SidecarActConfirmed {
		return nil, fmt.Errorf("asked for %+v as %v", shown, origin)
	}
	self.acts = append(self.acts, "again")
	return self.answer, self.answerErr
}

func (self *testBridgeLauncher) AgainWait(ctx context.Context, id sidecar.Id) (*sidecar.EnclaveAgainState, error) {
	self.acts = append(self.acts, "wait")
	return self.state, nil
}

func (self *testBridgeLauncher) AgainCancel(id sidecar.Id, origin sidecar.SidecarActOrigin) error {
	if origin != sidecar.SidecarActConfirmed {
		return errors.New("not the person")
	}
	self.acts = append(self.acts, "cancel")
	return self.cancelErr
}

func testBridgeCoreOffer() *sidecar.EnclaveAgainOffer {
	return &sidecar.EnclaveAgainOffer{
		Name: "build-box-2", Shape: "cpu-1", Provider: "cathedral", Tier: sidecar.ModelTierLight, Egress: "auto",
		HourNanoUsd: 6_000_000, ReserveNanoUsd: 4_320_000_000, DisclosureVersion: 2,
	}
}

func testBridgeActs(launcher *testBridgeLauncher, approve func(ctx context.Context) error) *sidecarBridgeEnclaveActs {
	return &sidecarBridgeEnclaveActs{
		launcher: func(ctx context.Context) (sidecarBridgeLauncher, error) { return launcher, nil },
		approve: func(ctx context.Context, approvalId sidecar.Id, requestSha256 string) error {
			if approvalId != (sidecar.Id{15: 2}) || requestSha256 != "c0de" {
				return fmt.Errorf("asked to approve %s, %s", approvalId, requestSha256)
			}
			launcher.acts = append(launcher.acts, "approve")
			return approve(ctx)
		},
		approveTimeout: func() time.Duration { return time.Minute },
	}
}

// What stands beside the button is what the core offers, and terms that can't be shown
// whole are the form's.
func TestSidecarBridgeOfferIsTheCores(t *testing.T) {
	offer, err := sidecarBridgeOfferOf(testBridgeCoreOffer())
	if err != nil || offer.formId != "" || offer.name != "build-box-2" || offer.machine != "cpu-1" || offer.providerId != "cathedral" || offer.tierId != SidecarModelTierLight ||
		offer.hourNanoUsd != 6_000_000 || offer.monthNanoUsd != 4_320_000_000 {
		t.Fatalf("offered %+v, %v", offer, err)
	}
	back := &sidecar.EnclaveAgainOffer{}
	if err := json.Unmarshal([]byte(offer.origin), back); err != nil || *back != *testBridgeCoreOffer() {
		t.Fatalf("a tap gives back %+v, %v", back, err)
	}
	for name, change := range map[string]func(offer *sidecar.EnclaveAgainOffer){
		"no tier":          func(offer *sidecar.EnclaveAgainOffer) { offer.Tier = "" },
		"an unknown tier":  func(offer *sidecar.EnclaveAgainOffer) { offer.Tier = "a new word" },
		"no price":         func(offer *sidecar.EnclaveAgainOffer) { offer.HourNanoUsd = 0 },
		"no seller":        func(offer *sidecar.EnclaveAgainOffer) { offer.Provider = "" },
		"no machine":       func(offer *sidecar.EnclaveAgainOffer) { offer.Shape = "" },
		"too much a month": func(offer *sidecar.EnclaveAgainOffer) { offer.ReserveNanoUsd = math.MaxUint64 },
		"a new reason":     func(offer *sidecar.EnclaveAgainOffer) { offer.Form = "a new word" },
	} {
		changed := testBridgeCoreOffer()
		change(changed)
		if offer, err := sidecarBridgeOfferOf(changed); err != nil || *offer != (sidecarBridgeOffer{formId: SidecarBridgeFormUnread}) {
			t.Errorf("%s: %+v, %v", name, offer, err)
		}
	}
	for form, formId := range sidecarBridgeForms {
		if offer, err := sidecarBridgeOfferOf(&sidecar.EnclaveAgainOffer{Form: form}); err != nil || offer.formId != formId || offer.origin != "" {
			t.Errorf("%s: %+v, %v", form, offer, err)
		}
	}
}

// The person's answer on this device decides. A prompt they close takes the request
// back, and one that this device can't put waits for another device.
func TestSidecarBridgeMakesOnThePersonsApproval(t *testing.T) {
	start := &sidecar.EnclaveAgainStart{EnclaveId: sidecar.Id{15: 1}, Name: "build-box-2", ApprovalId: sidecar.Id{15: 2}, RequestSha256: "c0de"}
	filed := &sidecar.EnclaveAgainAnswer{Start: start}
	creating := &sidecar.EnclaveAgainState{State: sidecar.EnclaveStartCreating}
	for _, test := range []struct {
		name   string
		answer *sidecar.EnclaveAgainAnswer
		state  *sidecar.EnclaveAgainState
		err    error
		// the taking back fails
		cancelErr error
		want      sidecarBridgeMade
		acts      []string
	}{
		{name: "approved", answer: filed, state: creating, want: sidecarBridgeMade{step: sidecarBridgeMadeApproved}, acts: []string{"again", "approve", "wait"}},
		{name: "approved, its post is on the way", answer: filed, state: creating, err: sidecar.ErrSidecarActPending, want: sidecarBridgeMade{step: sidecarBridgeMadeApproved}, acts: []string{"again", "approve", "wait"}},
		{name: "another device was faster", answer: filed, state: creating, err: errSidecarApprovalUnknown, want: sidecarBridgeMade{step: sidecarBridgeMadeApproved}, acts: []string{"again", "approve", "wait"}},
		{name: "another device refused it", answer: filed, state: &sidecar.EnclaveAgainState{State: sidecar.EnclaveStartRefused}, err: errSidecarApprovalUnknown,
			want: sidecarBridgeMade{step: sidecarBridgeMadeRefused}, acts: []string{"again", "approve", "wait"}},
		{name: "approved, and the balance fell meanwhile", answer: filed, state: &sidecar.EnclaveAgainState{State: sidecar.EnclaveStartRefused, Form: sidecar.EnclaveFormBalance},
			want: sidecarBridgeMade{step: sidecarBridgeMadeForm, formId: SidecarBridgeFormBalance}, acts: []string{"again", "approve", "wait"}},
		{name: "approved, and the seller failed", answer: filed, state: &sidecar.EnclaveAgainState{State: sidecar.EnclaveStartFailed}, want: sidecarBridgeMade{step: sidecarBridgeMadeFailed}, acts: []string{"again", "approve", "wait"}},
		{name: "the key's prompt was closed", answer: filed, err: errSidecarPresenceRefused, want: sidecarBridgeMade{step: sidecarBridgeMadeRefused}, acts: []string{"again", "approve", "cancel"}},
		{name: "the unlock was declined", answer: filed, err: &sidecarApprovalUnlockError{id: SidecarUnlockDeclined}, want: sidecarBridgeMade{step: sidecarBridgeMadeRefused}, acts: []string{"again", "approve", "cancel"}},
		{name: "declined, but not taken back", answer: filed, err: errSidecarPresenceRefused, cancelErr: errors.New("offline"), want: sidecarBridgeMade{step: sidecarBridgeMadeElsewhere}, acts: []string{"again", "approve", "cancel"}},
		{name: "no key here", answer: filed, err: fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner), want: sidecarBridgeMade{step: sidecarBridgeMadeElsewhere}, acts: []string{"again", "approve"}},
		{name: "this computer can't ask", answer: filed, err: &sidecarApprovalUnlockError{id: SidecarUnlockNoDisplay}, want: sidecarBridgeMade{step: sidecarBridgeMadeElsewhere}, acts: []string{"again", "approve"}},
		{name: "this device may not answer", answer: filed, err: errSidecarApprovalDecision, want: sidecarBridgeMade{step: sidecarBridgeMadeElsewhere}, acts: []string{"again", "approve"}},
		{name: "the form", answer: &sidecar.EnclaveAgainAnswer{Form: sidecar.EnclaveFormPrice}, want: sidecarBridgeMade{step: sidecarBridgeMadeForm, formId: SidecarBridgeFormPrice}, acts: []string{"again"}},
		{name: "the tiers' page", answer: &sidecar.EnclaveAgainAnswer{NeedsTiers: true}, want: sidecarBridgeMade{step: sidecarBridgeMadeTiers}, acts: []string{"again"}},
		{name: "other terms", answer: &sidecar.EnclaveAgainAnswer{Changed: true}, want: sidecarBridgeMade{step: sidecarBridgeMadeChanged}, acts: []string{"again"}},
	} {
		launcher := &testBridgeLauncher{answer: test.answer, state: test.state, cancelErr: test.cancelErr}
		acts := testBridgeActs(launcher, func(ctx context.Context) error { return test.err })
		offer, err := acts.enclaveOffer(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		filedIds := []string{}
		made, err := acts.makeEnclave(t.Context(), offer, func(enclaveId string) { filedIds = append(filedIds, enclaveId) })
		if test.answer == filed {
			test.want.enclaveId = start.EnclaveId.String()
		}
		if err != nil || *made != test.want || !slices.Equal(launcher.acts, test.acts) || (len(filedIds) == 1) != (test.answer == filed) {
			t.Errorf("%s: %+v, %v after %q, filed %q", test.name, made, err, launcher.acts, filedIds)
		}
	}

	failing := &testBridgeLauncher{answerErr: errors.New("offline")}
	acts := testBridgeActs(failing, func(ctx context.Context) error { return nil })
	offer, _ := acts.enclaveOffer(t.Context())
	if made, err := acts.makeEnclave(t.Context(), offer, func(enclaveId string) { t.Error("nothing was filed") }); err == nil {
		t.Errorf("a core that can't be asked: %+v", made)
	}
	if made, err := acts.makeEnclave(t.Context(), &sidecarBridgeOffer{origin: `{"name":"x","more":1}`}, nil); err == nil || len(failing.acts) != 1 {
		t.Errorf("an offer that isn't the core's: %+v", made)
	}
}

// Closing the page closes the prompt, and takes the request back though nobody hears of
// it any more.
func TestSidecarBridgeTakesBackAsThePageCloses(t *testing.T) {
	launcher := &testBridgeLauncher{answer: &sidecar.EnclaveAgainAnswer{Start: &sidecar.EnclaveAgainStart{EnclaveId: sidecar.Id{15: 1}, ApprovalId: sidecar.Id{15: 2}, RequestSha256: "c0de"}}}
	pageCtx, closePage := context.WithCancel(t.Context())
	defer closePage()
	acts := testBridgeActs(launcher, func(ctx context.Context) error {
		closePage()
		<-ctx.Done()
		return ctx.Err()
	})
	offer, err := acts.enclaveOffer(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	made, err := acts.makeEnclave(context.WithValue(t.Context(), sidecarViewOpenKey{}, pageCtx), offer, func(string) {})
	if err != nil || made.step != sidecarBridgeMadeRefused || !slices.Equal(launcher.acts, []string{"again", "approve", "cancel"}) {
		t.Fatalf("%+v, %v after %q", made, err, launcher.acts)
	}
}

// What is deleted is what was shown, or an earlier one where a start since then never
// came to be. A person who denies the request changed their mind, which is no failure.
func TestSidecarBridgeDeletesWhatWasShown(t *testing.T) {
	for _, test := range []struct {
		name        string
		incarnation int64
		err         error
		deleted     bool
		failed      bool
		errorId     string
		changes     int
	}{
		{name: "shown", incarnation: 2, deleted: true, changes: 1},
		{name: "its last start failed", incarnation: 3, deleted: true, changes: 1},
		{name: "started again since", incarnation: 1, failed: true},
		{name: "no such one", incarnation: -1, failed: true},
		{name: "denied", incarnation: 2, err: &sidecarControlError{Message: sidecar.ErrSidecarGateDenied.Error()}, changes: 1},
		{name: "denied in this process", incarnation: 2, err: sidecar.ErrSidecarGateDenied, changes: 1},
		{name: "the passkey's prompt was closed", incarnation: 2, err: errors.Join(errSidecarPresenceRefused, nil), changes: 1},
		{name: "the key's prompt for one that was never let in was closed", incarnation: 2, changes: 1,
			err: fmt.Errorf("%w: %w: closed", sidecar.ErrSidecarGateDenied, sidecar.ErrSidecarActPresence)},
		{name: "a browser without a key", incarnation: 2, failed: true, errorId: SidecarSaveNoKey, changes: 1,
			err: fmt.Errorf("%w: %w: %w", sidecar.ErrSidecarGateDenied, sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner)},
		{name: "still there", incarnation: 2, err: &sidecarControlError{Message: sidecar.ErrEnclaveRemovalPending.Error()}, failed: true, changes: 1},
	} {
		enclaves, backend := testEnclaveController(t)
		backend.changeErr = test.err
		acts := &sidecarBridgeEnclaveActs{enclaves: func(context.Context) *SidecarEnclaves { return enclaves }}
		deleted, err := acts.deleteEnclave(t.Context(), backend.id.String(), test.incarnation)
		if deleted != test.deleted || (err != nil) != test.failed || backend.changes != test.changes {
			t.Errorf("%s: deleted %t, %v, after %d changes", test.name, deleted, err, backend.changes)
		}
		if errorId, _ := sidecarComputeActErrorOf(err); test.errorId != "" && errorId != test.errorId {
			t.Errorf("%s: the page hears %q", test.name, errorId)
		}
	}
	enclaves, backend := testEnclaveController(t)
	acts := &sidecarBridgeEnclaveActs{enclaves: func(context.Context) *SidecarEnclaves { return enclaves }}
	if err := acts.stopEnclave(t.Context(), backend.id.String(), 3); !errors.Is(err, sidecar.ErrEnclaveSettingsConflict) || backend.changes != 0 {
		t.Errorf("another incarnation was stopped: %v", err)
	}
}

// The start from the form waits in the core for the same confirmation: closed, unanswered or
// left, it ends the start, and the core takes the request back. Any other answer leaves the
// request to wait, for this device's yes or another's.
func TestSidecarEnclaveAskEndsAStartNobodyConfirms(t *testing.T) {
	pageCtx, closePage := context.WithCancel(t.Context())
	defer closePage()
	for _, test := range []struct {
		name    string
		timeout time.Duration
		approve func(ctx context.Context) error
		refused bool
	}{
		{name: "approved", timeout: time.Minute, approve: func(ctx context.Context) error { return nil }},
		{name: "another device was faster", timeout: time.Minute, approve: func(ctx context.Context) error { return errSidecarApprovalUnknown }},
		{name: "no key here", timeout: time.Minute, approve: func(ctx context.Context) error {
			return fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner)
		}},
		{name: "the key's prompt was closed", timeout: time.Minute, approve: func(ctx context.Context) error { return errSidecarPresenceRefused }, refused: true},
		{name: "nobody answered", timeout: time.Millisecond, approve: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		}, refused: true},
		{name: "the page was left", timeout: time.Minute, approve: func(ctx context.Context) error {
			closePage()
			<-ctx.Done()
			return ctx.Err()
		}, refused: true},
	} {
		ask := sidecarEnclaveAsk(func(ctx context.Context, approvalId sidecar.Id, requestSha256 string) error {
			if approvalId != (sidecar.Id{15: 2}) || requestSha256 != "c0de" {
				t.Errorf("%s: asked to approve %s, %s", test.name, approvalId, requestSha256)
			}
			return test.approve(ctx)
		}, test.timeout)
		err := ask(context.WithValue(t.Context(), sidecarViewOpenKey{}, pageCtx), sidecar.Id{15: 2}, "c0de")
		if errors.Is(err, errSidecarPresenceRefused) != test.refused || (err != nil) != test.refused {
			t.Errorf("%s: %v", test.name, err)
		}
	}
}

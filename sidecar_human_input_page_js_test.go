//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

type testPageInputListener func()

func (self testPageInputListener) HumanInputChanged() { self() }

type testPageInputAnswer struct {
	answer *sidecar.HumanInputAnswer
	err    error
}

// What was typed in the frame's sheet reaches the agent's call alone, once, and only as
// the request asked for it.
func TestSidecarPageInputsTakeWhatTheSheetSends(t *testing.T) {
	inputs := NewSidecarPageInputs(t.Context(), func(ctx context.Context) sidecar.SidecarPresenceCheck { return nil })
	owner := NewSidecarOfPage(t.Context(), nil)
	owner.SetPageInputs(inputs)
	view := owner.OpenHumanInputViewController()
	defer view.Close()
	shown := make(chan struct{}, 1)
	defer view.AddListener(testPageInputListener(func() {
		if view.GetSnapshot().CanSubmit {
			select {
			case shown <- struct{}{}:
			default:
			}
		}
	})).Close()
	view.Start()
	answered := make(chan *testPageInputAnswer, 1)
	go func() {
		answer, err := inputs.dialogs.prompt(t.Context(), &sidecar.HumanInputRequest{
			RequestId: sidecar.NewId(), RunId: sidecar.NewId(), DeviceId: sidecar.NewId(), NotAfterMs: time.Now().Add(time.Hour).UnixMilli(),
			Fields: []sidecar.HumanInputField{{Kind: "password", Label: "registry"}, {Kind: "password", Label: "kept", Saved: true}, {Kind: "code", Label: "code"}},
		})
		answered <- &testPageInputAnswer{answer: answer, err: err}
	}()
	<-shown
	version := view.GetSnapshotSince(0).RequestVersion
	for _, refused := range []string{
		"", "{}", "[]", `[{"value":"a"},{"value":""}]`, `[{"value":""},{"value":""},{"value":"1"}]`, `[{"value":"a"},{"value":"b"},{"value":"1"}]`,
		`[{"value":"a","use":"always"},{"value":""},{"value":"1"}]`, `[{"value":"a"},{"value":"","use":"run"},{"value":"1"}]`,
		`[{"value":"a"},{"value":""},{"value":"1","use":"save"}]`,
	} {
		if view.Enter(version, refused) {
			t.Fatalf("took %q", refused)
		}
	}
	inputsJson := `[{"value":"sésame","use":"save"},{"value":""},{"value":"271804","use":""}]`
	if view.Enter(version-1, inputsJson) || !view.Enter(version, inputsJson) || view.Enter(version, inputsJson) {
		t.Fatal("an answer counts once, for the request that was shown")
	}
	result := <-answered
	if result.err != nil {
		t.Fatal(result.err)
	}
	connect.AssertEqual(t, result.answer.Uses, []string{sidecar.HumanInputSave, "", ""})
	connect.AssertEqual(t, []string{string(result.answer.Values[0]), string(result.answer.Values[1]), string(result.answer.Values[2])}, []string{"sésame", "", "271804"})
}

func TestSidecarPageInputsSayThatTheCheckDidNotPass(t *testing.T) {
	refusal := errors.New("the person cancelled")
	checks := []sidecar.SidecarPresenceCheck{nil, func(message []byte) (*bridge.WebAuthnEvidence, error) { return nil, refusal }}
	for i, want := range []error{errSidecarPresenceNoSigner, refusal} {
		inputs := NewSidecarPageInputs(t.Context(), func(ctx context.Context) sidecar.SidecarPresenceCheck {
			if _, ends := ctx.Deadline(); !ends {
				t.Error("a check without an end")
			}
			return checks[i]
		})
		owner := NewSidecarOfPage(t.Context(), nil)
		owner.SetPageInputs(inputs)
		view := owner.OpenHumanInputViewController()
		view.Start()
		if _, err := inputs.dialogs.check(nil); !errors.Is(err, want) {
			t.Fatalf("check %d: %v", i, err)
		}
		connect.AssertEqual(t, view.GetSnapshot().EndedReason, SidecarHumanInputNotConfirmed)
		view.DismissEnded()
		connect.AssertEqual(t, view.GetSnapshot().EndedReason, "")
		view.Close()
	}
}

func TestSidecarPageWithoutInputsIsAskedNothing(t *testing.T) {
	view := NewSidecarOfPage(t.Context(), nil).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	if snapshot := view.GetSnapshot(); snapshot.RequestId != "" || snapshot.CanSubmit || snapshot.EndedReason != "" {
		t.Fatalf("%+v", snapshot)
	}
}

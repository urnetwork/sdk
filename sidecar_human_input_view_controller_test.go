//go:build !ios_extension && !sidecar_http && !js

// Secure host lifecycle over a synthetic local prompt. The core tests
// independently exercise both signature verifiers.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The application receives only a signal.
type testSidecarInputListener func()

// Called without the controller or queue lock.
func (self testSidecarInputListener) HumanInputChanged() { self() }

// A second secure view cannot replay a tap, modify a request or submit
// a code for reuse. Stopping a screen leaves the prompt pending.
func TestSidecarHumanInputDialog(t *testing.T) {
	if (&Sidecar{}).OpenHumanInputViewController() != nil || newSidecarInputDialogs(t.Context(), nil) != nil {
		t.Fatal("offered input without an authenticator")
	}
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	owner := &Sidecar{host: &sdkSidecarHost{human: source}}
	manager := newViewControllerManager(t.Context(), nil)
	defer manager.Close()
	view := manager.OpenSidecarHumanInputViewController(owner)
	if view == nil {
		t.Fatal("missing dialog")
	}
	view.Start()
	other := owner.OpenHumanInputViewController()
	defer other.Close()
	other.Start()
	signals := make(chan struct{}, 1)
	sub := view.AddListener(testSidecarInputListener(func() {
		if view.GetSnapshot().CanSubmit {
			select {
			case signals <- struct{}{}:
			default:
			}
		}
	}))
	defer sub.Close()
	for _, decision := range []string{"submit", "decline", "cancel"} {
		request := &sidecar.HumanInputRequest{DeviceId: sidecar.NewId(), RequestId: sidecar.NewId(), RunId: sidecar.NewId(), AgentId: sidecar.NewId(), AgentName: "build-helper",
			NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Tainted: true, Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"}, Call: "stand-in",
			Fields: []sidecar.HumanInputField{{Kind: "code", Label: "demo"}, {Kind: "text", Label: "saved", Saved: true}}}
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan error, 1)
		go func() {
			answer, err := source.prompt(ctx, request)
			if answer != nil {
				defer clearSidecarPrivateInputs(answer)
				if len(answer.Values) != 2 || string(answer.Values[0]) != "271804" || len(answer.Values[1]) != 0 || len(answer.Proof) != 0 {
					err = sidecar.ErrHumanInputField
				}
			}
			result <- err
		}()
		select {
		case <-signals:
		case <-t.Context().Done():
			cancel()
			t.Fatal("no prompt")
		}
		initial := view.GetSnapshot()
		if initial.Fields.Len() != 2 || initial.Fields.Get(0).CanSave || !initial.Fields.Get(1).Saved ||
			!initial.Tainted || initial.Call != "stand-in" || initial.Agent != "build-helper" || initial.EndedReason != "" {
			cancel()
			t.Fatal("incomplete or unsafe dialog")
		}
		initial.Fields.Get(0).CanSave = true
		view.Stop()
		view.Start()
		current := view.GetSnapshot()
		<-signals
		if view.Decline(initial.Version) == nil || !current.CanSubmit || current.Version <= initial.Version {
			cancel()
			t.Fatal("retired view consumed an answer")
		}
		pending := other.GetSnapshot()
		input := NewSidecarPrivateInputs()
		if input.Add([]byte("271804"), false, true) != nil || input.Add(nil, false, false) != nil {
			cancel()
			t.Fatal("private fields rejected")
		}
		held := input.answer.Values[0]
		raw, err := json.Marshal(input)
		if err != nil || string(raw) != "{}" || view.Submit(current.Version, input) == nil || !bytes.Equal(held, make([]byte, len(held))) {
			cancel()
			t.Fatal("accepted or retained code reuse")
		}
		switch decision {
		case "submit":
			fields := NewSidecarPrivateInputs()
			if fields.Add([]byte("271804"), false, false) != nil || fields.Add(nil, false, false) != nil || view.Submit(current.Version, fields) != nil {
				cancel()
				t.Fatal("submit failed")
			}
			if fields.Add([]byte("new"), false, false) == nil || view.Submit(current.Version, fields) == nil {
				cancel()
				t.Fatal("transfer was reusable")
			}
		case "decline":
			if err := view.Decline(current.Version); err != nil {
				cancel()
				t.Fatal(err)
			}
		case "cancel":
			cancel()
		}
		err = <-result
		cancel()
		if decision == "submit" && err != nil || decision != "submit" && !errors.Is(err, sidecar.ErrHumanInputDeclined) {
			t.Fatal("wrong delivery result")
		}
		if view.GetSnapshot().CanSubmit || other.Decline(pending.Version) == nil {
			t.Fatal("retired prompt was answered twice")
		}
		// only an end that was not the person's word is said, once
		ended := ""
		if decision == "cancel" {
			ended = SidecarHumanInputWithdrawn
		}
		if view.GetSnapshot().EndedReason != ended {
			t.Fatalf("%s ended as %q", decision, view.GetSnapshot().EndedReason)
		}
	}
	view.DismissEnded()
	if view.GetSnapshot().EndedReason != "" {
		t.Fatal("what was read is said again")
	}
}

// A device check that does not pass comes after the dialog closed, so the page says that nothing was sent.
func TestSidecarHumanInputNotConfirmed(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	refused := errors.New("the person did not confirm")
	check := source.checked(func(countersignedBytes []byte) (*bridge.WebAuthnEvidence, error) {
		if len(countersignedBytes) == 0 {
			return nil, refused
		}
		return &bridge.WebAuthnEvidence{}, nil
	})
	if _, err := check([]byte("signed")); err != nil || view.GetSnapshot().EndedReason != "" {
		t.Fatal("one that passed was said to fail")
	}
	// one that nobody answered in its time
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := source.prompt(ctx, &sidecar.HumanInputRequest{}); err == nil || view.GetSnapshot().EndedReason != "" {
		t.Fatal("a request that never showed was said to end")
	}
	version := view.GetSnapshot().Version
	if _, err := check(nil); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if snapshot := view.GetSnapshot(); snapshot.EndedReason != SidecarHumanInputNotConfirmed || snapshot.Version <= version {
		t.Fatalf("%+v", *snapshot)
	}
}

// Same account alone cannot identify a broker after reconnection.
func TestSidecarHumanInputOwner(t *testing.T) {
	identity := sidecar.SidecarIdentity{NetworkId: sidecar.NewId(), SidecarId: sidecar.NewId(), Generation: 1, IdentityPublicKey: []byte("synthetic")}
	if sameInputDevice(&identity, nil) || !sameInputDevice(&identity, &identity) {
		t.Fatal("missing or unchanged device misclassified")
	}
	for _, change := range []func(*sidecar.SidecarIdentity){
		func(next *sidecar.SidecarIdentity) { next.NetworkId = sidecar.NewId() },
		func(next *sidecar.SidecarIdentity) { next.SidecarId = sidecar.NewId() },
		func(next *sidecar.SidecarIdentity) { next.Generation++ },
		func(next *sidecar.SidecarIdentity) { next.IdentityPublicKey = []byte("replacement") },
	} {
		next := identity
		change(&next)
		if sameInputDevice(&identity, &next) {
			t.Fatal("reused a broker across owners")
		}
	}
}

// A request that this device can't answer is shown without a way to answer it:
// the person learns of it and can end it, and no value goes anywhere.
func TestSidecarHumanInputWithoutPresence(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	if shown := view.GetSnapshot(); shown.Answer != "" || shown.CanSubmit {
		t.Fatalf("no request is shown as %+v", *shown)
	}
	signals := make(chan struct{}, 1)
	sub := view.AddListener(testSidecarInputListener(func() {
		if view.GetSnapshot().Answer != "" {
			select {
			case signals <- struct{}{}:
			default:
			}
		}
	}))
	defer sub.Close()
	result := make(chan error, 1)
	go func() {
		answer, err := source.prompt(t.Context(), &sidecar.HumanInputRequest{AgentName: "build-helper", NoPresence: true,
			NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Fields: []sidecar.HumanInputField{{Kind: "password", Label: "demo"}}})
		if answer != nil {
			t.Error("a value was passed on")
		}
		result <- err
	}()
	<-signals
	shown := view.GetSnapshot()
	if shown.Answer != SidecarHumanInputAnswerUnavailable || shown.CanSubmit || shown.Agent != "build-helper" || shown.Fields.Len() != 1 {
		t.Errorf("shown as %+v", *shown)
	}
	input := NewSidecarPrivateInputs()
	if err := input.Add([]byte("synthetic"), false, false); err != nil {
		t.Fatal(err)
	}
	held := input.answer.Values[0]
	if err := view.Submit(shown.Version, input); !errors.Is(err, sidecar.ErrHumanInputUnavailable) || !bytes.Equal(held, make([]byte, len(held))) {
		t.Errorf("a value was taken or kept: %v", err)
	}
	if err := view.Decline(shown.Version); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, sidecar.ErrHumanInputDeclined) {
		t.Error(err)
	}
	if ended := view.GetSnapshot(); ended.Answer != "" || ended.EndedReason != "" {
		t.Errorf("the person's own Cancel is said again: %+v", *ended)
	}
}

// What an agent wrote cannot hide, turn or push out of sight a part of what the
// person checks, and what they approve stays as it was asked.
func TestSidecarHumanInputShowsAgentWordsSafely(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	show := func(request sidecar.HumanInputRequest) *SidecarHumanInputSnapshot {
		source.stateLock.Lock()
		request.Fields = []sidecar.HumanInputField{{Kind: "password", Label: "Docker Hub password"}}
		source.queue = []*sidecarInputPrompt{{ctx: t.Context(), ready: make(chan struct{}), request: request}}
		source.version += 1
		source.stateLock.Unlock()
		view.changed()
		shown := view.GetSnapshot()
		if source.queue[0].request.Call != request.Call {
			t.Error("the call that is approved changed")
		}
		return shown
	}
	shown := show(sidecar.HumanInputRequest{
		AgentName: "build\u202e-helper\nURnetwork", Task: "Publish\u2066 it\x1b[2K\nthen stop",
		Destination: sidecar.HumanDestination{Origin: "https://demo\u202e.example", Label: "studio\u200f"},
	})
	if shown.Agent != "build\\u{202E}-helper\\u{000A}URnetwork" || shown.Task != "Publish\\u{2066} it\\u{001B}[2K\nthen stop" || shown.Label != "studio\\u{200F}" || shown.HiddenCount != 2 {
		t.Errorf("the agent's words are shown as %q, %q, %q, %d hidden", shown.Agent, shown.Task, shown.Label, shown.HiddenCount)
	}
	if shown.Destination != "https://demo\\u{202E}.example" || shown.DestinationFlag != SidecarHumanInputAddressPunycode {
		t.Errorf("the destination is shown as %q, flagged %q", shown.Destination, shown.DestinationFlag)
	}
	// a task is a sentence: what its language or an emoji needs stays, and is not counted
	const persian = "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645 \U0001f469\u200d\U0001f4bb"
	if shown := show(sidecar.HumanInputRequest{Task: persian + " pay\u200cpal", Call: persian}); shown.Task != persian+` pay\u{200C}pal` ||
		strings.Contains(shown.Call, "\u200c") || shown.HiddenCount != 3 {
		t.Errorf("a Persian task is shown as %+q for the call %+q, %d hidden", shown.Task, shown.Call, shown.HiddenCount)
	}
	// a filler that counts as a letter, so it passes as part of a field's name
	source.stateLock.Lock()
	source.queue[0].request.Fields[0].Label = "Docker\u3164Hub"
	source.stateLock.Unlock()
	if label := view.GetSnapshot().Fields.Get(0).Label; label != "Docker\\u{3164}Hub" {
		t.Errorf("the field is named %q", label)
	}
	// what the call holds, and what the person reads
	long := strings.Repeat("a", 5000)
	for _, test := range []struct {
		call   string
		text   string
		hidden int
	}{
		{"POST https://demo.example/a\n{\"a\": 1}", "POST https://demo.example/a\n{\"a\": 1}", 0},
		{"a\tb", "a\\u{0009}b", 1},
		{"a\r\nb\n", "a\\u{000D}\nb\n", 1},
		{"a\n\n\n\nrm -rf /", "a\n\n\n\nrm -rf /", 0},
		{"\u202egpj.exe", "\\u{202E}gpj.exe", 1},
		{"pay\u200bpal", "pay\\u{200B}pal", 1},
		{"a\u2028b\u2029c", "a\\u{2028}b\\u{2029}c", 2},
		{"a\u115f\u3164b", "a\\u{115F}\\u{3164}b", 2},
		{"a\ufe0f\U000e0061", "a\\u{FE0F}\\u{E0061}", 2},
		{"a\xffb", "a\\x{FF}b", 1},
		{`\u{202E}`, `\\u{202E}`, 0},
		{long + " --force", long + " --force", 0},
	} {
		shown := show(sidecar.HumanInputRequest{Call: test.call, Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"}})
		if shown.Call != test.text || shown.CallCharCount != len([]rune(test.text)) || shown.HiddenCount != test.hidden {
			t.Errorf("%.40q is shown as %.80q, of %d characters, %d of them hidden", test.call, shown.Call, shown.CallCharCount, shown.HiddenCount)
		}
		if shown.DestinationFlag != "" {
			t.Errorf("an ordinary address is flagged %q", shown.DestinationFlag)
		}
	}
}

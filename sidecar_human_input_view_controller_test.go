//go:build !ios_extension && !sidecar_http && !js

// Secure host lifecycle over a synthetic local prompt. The core tests
// independently exercise both signature verifiers.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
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
	if (&Sidecar{}).OpenHumanInputViewController() != nil || newSidecarInputDialogs(t.Context(), nil, true) != nil {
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
		if err != nil || string(raw) != "{}" || view.Submit(current.RequestVersion, input) == nil || !bytes.Equal(held, make([]byte, len(held))) {
			cancel()
			t.Fatal("accepted or retained code reuse")
		}
		switch decision {
		case "submit":
			fields := NewSidecarPrivateInputs()
			if fields.Add([]byte("271804"), false, false) != nil || fields.Add(nil, false, false) != nil || view.Submit(current.RequestVersion, fields) != nil {
				cancel()
				t.Fatal("submit failed")
			}
			if fields.Add([]byte("new"), false, false) == nil || view.Submit(current.RequestVersion, fields) == nil {
				cancel()
				t.Fatal("transfer was reusable")
			}
		case "decline":
			if err := view.Decline(current.RequestVersion); err != nil {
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

// A run that read outside content is asked each time, so its dialog neither offers nor takes a reuse for the run.
func TestSidecarHumanInputTaintedReuse(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	source.queue = []*sidecarInputPrompt{{
		ctx: t.Context(), ready: make(chan struct{}),
		request: sidecar.HumanInputRequest{
			RequestId: sidecar.NewId(), Tainted: true, Destination: sidecar.HumanDestination{Origin: "studio", EnclaveId: sidecar.NewId()},
			Fields: []sidecar.HumanInputField{{Kind: "password", Label: "Registry"}},
		},
	}}
	view.Start()
	shown := view.GetSnapshot()
	if shown.Fields.Len() != 1 || shown.Fields.Get(0).CanUseForRun || !shown.Fields.Get(0).CanSave || !shown.InEnclave {
		t.Fatalf("the dialog offers %+v", shown.Fields.Get(0))
	}
	for _, run := range []bool{true, false} {
		input := NewSidecarPrivateInputs()
		if err := input.Add([]byte("synthetic-one"), run, false); err != nil {
			t.Fatal(err)
		}
		if err := view.Submit(shown.RequestVersion, input); errors.Is(err, sidecar.ErrHumanInputField) != run {
			t.Fatalf("a submit with reuse %t: %v", run, err)
		}
	}
}

// A value asked afresh because its name is saved for another destination
// may serve the run, but the dialog neither offers nor takes a Save of it.
func TestSidecarHumanInputTakenName(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	source.queue = []*sidecarInputPrompt{{
		ctx: t.Context(), ready: make(chan struct{}),
		request: sidecar.HumanInputRequest{
			RequestId: sidecar.NewId(), Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"},
			Fields: []sidecar.HumanInputField{{Kind: "token", Label: "taken"}, {Kind: "token", Label: "new"}}, SavedNames: []string{"taken"},
		},
	}}
	view.Start()
	shown := view.GetSnapshot()
	if shown.Fields.Len() != 2 || shown.Fields.Get(0).CanSave || !shown.Fields.Get(0).CanUseForRun || !shown.Fields.Get(1).CanSave {
		t.Fatalf("the dialog offers %+v and %+v", shown.Fields.Get(0), shown.Fields.Get(1))
	}
	submit := func(save bool) error {
		input := NewSidecarPrivateInputs()
		if err := errors.Join(input.Add([]byte("synthetic-one"), !save, save), input.Add([]byte("synthetic-two"), false, true)); err != nil {
			t.Fatal(err)
		}
		return view.Submit(shown.RequestVersion, input)
	}
	if err := submit(true); !errors.Is(err, sidecar.ErrHumanInputField) {
		t.Fatalf("a save over a taken name: %v", err)
	}
	if err := submit(false); err != nil {
		t.Fatalf("the same dialog, kept for the run: %v", err)
	}
}

// A request whose presence did not verify comes back before the ones that wait behind it, and says so. Its answer goes
// to it alone.
func TestSidecarHumanInputUnverified(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	request := func(label string, unverified bool) *sidecar.HumanInputRequest {
		return &sidecar.HumanInputRequest{RequestId: sidecar.NewId(), Call: label, Unverified: unverified,
			Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"}, Fields: []sidecar.HumanInputField{{Kind: "password", Label: label}}}
	}
	source.queue = []*sidecarInputPrompt{{ctx: t.Context(), ready: make(chan struct{}), request: *request("behind", false)}}
	shown := make(chan *SidecarHumanInputSnapshot, 1)
	sub := view.AddListener(testSidecarInputListener(func() {
		if current := view.GetSnapshot(); current.Call == "again" {
			select {
			case shown <- current:
			default:
			}
		}
	}))
	defer sub.Close()
	type result struct {
		answer *sidecar.HumanInputAnswer
		err    error
	}
	results := make(chan result, 1)
	go func() {
		answer, err := source.prompt(t.Context(), request("again", true))
		results <- result{answer: answer, err: err}
	}()
	select {
	case current := <-shown:
		if !current.Unverified || current.PendingCount != 2 || current.Fields.Len() != 1 || current.Fields.Get(0).Label != "again" {
			t.Fatalf("the dialog asks again as %+v", current)
		}
		input := NewSidecarPrivateInputs()
		if err := input.Add([]byte("synthetic-one"), false, false); err != nil {
			t.Fatal(err)
		}
		if err := view.Submit(current.RequestVersion, input); err != nil {
			t.Fatal(err)
		}
	case <-time.After(testSidecarTimeout):
		t.Fatal("the request did not come back")
	}
	if got := <-results; got.err != nil || len(got.answer.Values) != 1 || string(got.answer.Values[0]) != "synthetic-one" {
		t.Fatalf("the second try ended with %v", got.err)
	} else {
		clearSidecarPrivateInputs(got.answer)
	}
	if next := view.GetSnapshot(); next.Unverified || next.Call != "behind" {
		t.Fatalf("after it the dialog shows %+v", next)
	}
}

// A field says where the person's value of the same name goes, on the field that asks for a new one alone.
func TestSidecarHumanInputNamesWhereASavedValueGoes(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	shown := make(chan *SidecarHumanInputSnapshot, 1)
	sub := view.AddListener(testSidecarInputListener(func() {
		if current := view.GetSnapshot(); current.CanSubmit {
			select {
			case shown <- current:
			default:
			}
		}
	}))
	defer sub.Close()
	view.Start()
	ended := make(chan error, 1)
	go func() {
		answer, err := source.prompt(t.Context(), &sidecar.HumanInputRequest{RequestId: sidecar.NewId(), Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"},
			NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Fields: []sidecar.HumanInputField{{Kind: "password", Label: "Registry"}, {Label: "Registry", Saved: true}, {Kind: "token", Label: "Other"}},
			SavedFor: map[string]string{"Registry": "https://mirror.example:443\u202e"}})
		clearSidecarPrivateInputs(answer)
		ended <- err
	}()
	current := <-shown
	savedFor := []string{}
	for _, field := range current.Fields.getAll() {
		savedFor = append(savedFor, field.SavedFor)
	}
	if want := []string{sidecar.ApprovalUntrustedText("https://mirror.example:443\u202e"), "", ""}; !slices.Equal(savedFor, want) || strings.Contains(savedFor[0], "\u202e") {
		t.Errorf("the fields' values are saved for %q", savedFor)
	}
	if err := view.Decline(current.RequestVersion); err != nil {
		t.Fatal(err)
	}
	if err := <-ended; !errors.Is(err, sidecar.ErrHumanInputDeclined) {
		t.Errorf("declined, and it ended with %v", err)
	}
}

// The core asks again at once for an answer whose check did not pass. The page says so with the request, and says no end
// in between; one that is not asked again has ended.
func TestSidecarHumanInputUnverifiedDoesNotEnd(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	check := source.checked(func([]byte) (*bridge.WebAuthnEvidence, error) { return nil, errSidecarPresenceNoSigner })
	request := &sidecar.HumanInputRequest{RequestId: sidecar.NewId(), Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"},
		NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Fields: []sidecar.HumanInputField{{Kind: "password", Label: "Registry"}}, Resembles: "demo.test"}
	answer := func(unverified bool) *SidecarHumanInputSnapshot {
		shown := make(chan *SidecarHumanInputSnapshot, 1)
		sub := view.AddListener(testSidecarInputListener(func() {
			if current := view.GetSnapshot(); current.CanSubmit {
				select {
				case shown <- current:
				default:
				}
			}
		}))
		defer sub.Close()
		ended := make(chan error, 1)
		go func() {
			asked := *request
			asked.Unverified = unverified
			answer, err := source.prompt(t.Context(), &asked)
			clearSidecarPrivateInputs(answer)
			ended <- err
		}()
		current := <-shown
		input := NewSidecarPrivateInputs()
		if err := errors.Join(input.Add([]byte("synthetic-one"), false, false), view.Submit(current.RequestVersion, input), <-ended); err != nil {
			t.Fatal(err)
		}
		return current
	}
	if first := answer(false); first.Unverified || first.DestinationFlag != SidecarHumanInputAddressLookalike || first.Resembles != "demo.test" {
		t.Fatalf("%+v", first)
	}
	if _, err := check(nil); err == nil || view.GetSnapshot().EndedReason != "" {
		t.Fatalf("a request that comes again was said to end: %v", err)
	}
	if again := answer(true); !again.Unverified || again.EndedReason != "" || again.EndedPresenceId != sidecarPresenceIdOf(errSidecarPresenceNoSigner) {
		t.Fatalf("%+v", again)
	}
	request.NotAfterMs = 1
	source.answered.request.NotAfterMs = 1
	if _, err := check(nil); err == nil || view.GetSnapshot().EndedReason != SidecarHumanInputNotConfirmed {
		t.Fatalf("the last try's end was not said: %v", err)
	}
}

// An app or a page that ends with a request open, or that has lost its key, is no person who declined: the agent is told
// that this device can't ask, and nothing counts against the field. Their Cancel stays their own word.
func TestSidecarHumanInputEndDeclinesNothing(t *testing.T) {
	for name, trial := range map[string]struct {
		end   func(source *sidecarInputDialogs, cancel func()) error
		wants error
	}{
		"the app ends": {wants: sidecar.ErrHumanInputUnavailable, end: func(source *sidecarInputDialogs, cancel func()) error {
			cancel()
			return nil
		}},
		"the person cancels": {wants: sidecar.ErrHumanInputDeclined, end: func(source *sidecarInputDialogs, cancel func()) error {
			view := newSidecarHumanInputViewController(source)
			defer view.Close()
			view.Start()
			return view.Decline(view.GetSnapshot().RequestVersion)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				source := &sidecarInputDialogs{ctx: ctx, listeners: connect.NewCallbackList[func()]()}
				request := &sidecar.HumanInputRequest{RequestId: sidecar.NewId(), Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"},
					NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Fields: []sidecar.HumanInputField{{Kind: "password", Label: "Registry"}}}
				ended := make(chan error, 1)
				go func() {
					_, err := source.prompt(t.Context(), request)
					ended <- err
				}()
				synctest.Wait()
				if err := trial.end(source, cancel); err != nil {
					t.Fatal(err)
				}
				if err := <-ended; !errors.Is(err, trial.wants) || errors.Is(err, sidecar.ErrHumanInputDeclined) != (trial.wants == sidecar.ErrHumanInputDeclined) {
					t.Errorf("it ended with %v", err)
				}
				if ctx.Err() == nil {
					source.lost = func() string { return SidecarPresenceKeyLost }
					if _, err := source.prompt(t.Context(), request); !errors.Is(err, sidecar.ErrHumanInputNotHere) || errors.Is(err, sidecar.ErrHumanInputDeclined) {
						t.Errorf("an app without its key asked: %v", err)
					}
				} else if _, err := source.prompt(t.Context(), request); !errors.Is(err, sidecar.ErrHumanInputUnavailable) || errors.Is(err, sidecar.ErrHumanInputDeclined) {
					t.Errorf("an app that ended asked: %v", err)
				}
				if len(source.queue) != 0 {
					t.Error("a request still waits")
				}
			})
		})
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
	if err := view.Submit(shown.RequestVersion, input); !errors.Is(err, sidecar.ErrHumanInputUnavailable) || !bytes.Equal(held, make([]byte, len(held))) {
		t.Errorf("a value was taken or kept: %v", err)
	}
	if err := view.Decline(shown.RequestVersion); err != nil {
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
	if shown.Destination != "https://demo\\u{202E}.example" || shown.DestinationFlag != SidecarHumanInputAddressUnreadable {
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

// Two requests of two agents. What the person types belongs to the first: the
// second one neither takes its place nor its answer, and each is answered in turn.
func TestSidecarHumanInputTwoRequests(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	signals := make(chan struct{}, 1)
	defer view.AddListener(testSidecarInputListener(func() {
		select {
		case signals <- struct{}{}:
		default:
		}
	})).Close()
	until := func(what string, shown func(snapshot *SidecarHumanInputSnapshot) bool) *SidecarHumanInputSnapshot {
		t.Helper()
		for {
			if snapshot := view.GetSnapshot(); shown(snapshot) {
				return snapshot
			}
			select {
			case <-signals:
			case <-time.After(20 * time.Second):
				t.Fatalf("%s: %+v", what, *view.GetSnapshot())
			}
		}
	}
	type asked struct {
		id     string
		cancel context.CancelFunc
		value  chan string
	}
	ask := func(agent string) *asked {
		ctx, cancel := context.WithCancel(t.Context())
		request := &sidecar.HumanInputRequest{RequestId: sidecar.NewId(), AgentName: agent, NotAfterMs: time.Now().Add(time.Hour).UnixMilli(),
			Fields: []sidecar.HumanInputField{{Kind: "password", Label: "demo"}}}
		result := &asked{id: request.RequestId.String(), cancel: cancel, value: make(chan string, 1)}
		go func() {
			answer, err := source.prompt(ctx, request)
			if err != nil {
				result.value <- "nothing"
				return
			}
			defer clearSidecarPrivateInputs(answer)
			result.value <- string(answer.Values[0])
		}()
		return result
	}
	count := func(count int) func(*SidecarHumanInputSnapshot) bool {
		return func(snapshot *SidecarHumanInputSnapshot) bool { return snapshot.PendingCount == count }
	}
	submit := func(snapshot *SidecarHumanInputSnapshot, value string) error {
		input := NewSidecarPrivateInputs()
		if err := input.Add([]byte(value), false, false); err != nil {
			t.Fatal(err)
		}
		return view.Submit(snapshot.RequestVersion, input)
	}

	// a second one comes while the person types, and goes again
	first := ask("first")
	typing := until("the first", count(1))
	second := ask("second")
	beside := until("the second behind it", count(2))
	if beside.RequestId != first.id || beside.RequestVersion != typing.RequestVersion || beside.Agent != "first" || beside.Version <= typing.Version {
		t.Fatalf("the second took its place: %+v, then %+v", *typing, *beside)
	}
	second.cancel()
	if alone := until("the second gone", count(1)); alone.RequestId != first.id || alone.RequestVersion != typing.RequestVersion || alone.EndedReason != "" {
		t.Fatalf("what never showed is said to have ended: %+v", *alone)
	}
	// and a third: the answer is the first's, by the version the person began with
	third := ask("third")
	until("the third behind it", count(2))
	if err := submit(typing, "synthetic-first"); err != nil {
		t.Fatal(err)
	}
	if value := <-first.value; value != "synthetic-first" {
		t.Fatalf("the first took %q", value)
	}
	turn := until("the third's turn", count(1))
	if turn.RequestId != third.id || turn.RequestVersion <= typing.RequestVersion || turn.EndedReason != "" {
		t.Fatalf("the third: %+v", *turn)
	}
	if err := submit(typing, "synthetic-late"); err == nil {
		t.Fatal("what was typed for the first went to the third")
	}
	if err := submit(turn, "synthetic-third"); err != nil {
		t.Fatal(err)
	}
	if value := <-third.value; value != "synthetic-third" {
		t.Fatalf("the third took %q", value)
	}

	// the first ends while the person types: the next one shows, with why, and takes nothing of it
	first, second = ask("first"), nil
	typing = until("the first again", count(1))
	second = ask("second")
	until("the second behind it", count(2))
	first.cancel()
	after := until("the second's turn", count(1))
	if after.RequestId != second.id || after.EndedReason != SidecarHumanInputWithdrawn || after.RequestVersion <= typing.RequestVersion {
		t.Fatalf("after the first ended: %+v", *after)
	}
	if err := submit(typing, "synthetic-first"); err == nil {
		t.Fatal("what was typed for the first went to the second")
	}
	if err := view.Decline(after.RequestVersion); err != nil {
		t.Fatal(err)
	}
	if value := <-second.value; value != "nothing" {
		t.Fatalf("the second took %q", value)
	}
	if value := <-first.value; value != "nothing" {
		t.Fatalf("the first took %q", value)
	}
}

// The request changes between the person's last key and Submit, and the app has
// not heard of it yet. What was typed goes nowhere, and least of all to the
// request that came up: it is refused and wiped, and that one waits on.
func TestSidecarHumanInputChangedBeforeSubmit(t *testing.T) {
	ask := func(agent string, ctx context.Context, field string) *sidecarInputPrompt {
		return &sidecarInputPrompt{ctx: ctx, ready: make(chan struct{}), request: sidecar.HumanInputRequest{RequestId: sidecar.NewId(), AgentName: agent,
			NotAfterMs: time.Now().Add(time.Hour).UnixMilli(), Fields: []sidecar.HumanInputField{{Kind: "password", Label: field}}}}
	}
	for _, test := range []struct {
		name string
		// what the queue holds by the time of Submit
		after func(first *sidecarInputPrompt, second *sidecarInputPrompt, endFirst func()) []*sidecarInputPrompt
	}{
		{"the first ended, and is still in the queue", func(first *sidecarInputPrompt, second *sidecarInputPrompt, endFirst func()) []*sidecarInputPrompt {
			endFirst()
			return []*sidecarInputPrompt{first, second}
		}},
		{"the second came up", func(_ *sidecarInputPrompt, second *sidecarInputPrompt, endFirst func()) []*sidecarInputPrompt {
			endFirst()
			return []*sidecarInputPrompt{second}
		}},
		{"none is left", func(_ *sidecarInputPrompt, _ *sidecarInputPrompt, endFirst func()) []*sidecarInputPrompt {
			endFirst()
			return nil
		}},
	} {
		source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
		view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
		view.Start()
		ctx, endFirst := context.WithCancel(t.Context())
		// the same field of the same agent, so that nothing but the request tells them apart
		first, second := ask("build-helper", ctx, "demo"), ask("build-helper", t.Context(), "demo")
		set := func(queue []*sidecarInputPrompt) {
			source.stateLock.Lock()
			defer source.stateLock.Unlock()
			source.queue = queue
			source.version += 1
		}
		set([]*sidecarInputPrompt{first, second})
		view.changed()
		typed := view.GetSnapshot()
		if !typed.CanSubmit || typed.RequestId != first.request.RequestId.String() {
			t.Fatalf("%s: shown as %+v", test.name, *typed)
		}
		// no change is told
		set(test.after(first, second, endFirst))
		for _, version := range []int64{typed.RequestVersion, typed.Version} {
			input := NewSidecarPrivateInputs()
			if err := input.Add([]byte("synthetic"), false, false); err != nil {
				t.Fatal(err)
			}
			held := input.answer.Values[0]
			if err := view.Submit(version, input); !errors.Is(err, sidecar.ErrHumanInputUnavailable) || !bytes.Equal(held, make([]byte, len(held))) {
				t.Errorf("%s: a secret typed for another request was taken or kept: %v", test.name, err)
			}
		}
		if first.sent || second.sent || first.answer != nil || second.answer != nil {
			t.Errorf("%s: a request was answered", test.name)
		}
		view.Close()
	}
}

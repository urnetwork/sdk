//go:build !ios_extension && !sidecar_http && !js

// Secure host lifecycle over a synthetic local prompt. The core tests
// independently exercise both signature verifiers.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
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
		request := &sidecar.HumanInputRequest{DeviceId: sidecar.NewId(), RequestId: sidecar.NewId(), RunId: sidecar.NewId(), AgentId: sidecar.NewId(), AgentName: "demo-helper",
			Tainted: true, Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"}, Call: "stand-in",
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
			!initial.Tainted || initial.Call != "stand-in" || initial.AgentName != "demo-helper" || initial.Agent != request.AgentId.String() {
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
	}
}

// A run that read outside content is asked each time, so its dialog neither offers nor takes a reuse for the run.
func TestSidecarHumanInputTaintedReuse(t *testing.T) {
	source := &sidecarInputDialogs{ctx: t.Context(), listeners: connect.NewCallbackList[func()]()}
	view := (&Sidecar{host: &sdkSidecarHost{human: source}}).OpenHumanInputViewController()
	defer view.Close()
	view.Start()
	source.queue = []*sidecarInputPrompt{{
		ctx: t.Context(), ready: make(chan struct{}),
		request: sidecar.HumanInputRequest{
			RequestId: sidecar.NewId(), Tainted: true, Destination: sidecar.HumanDestination{Origin: "studio", EnclaveId: sidecar.NewId()},
			Fields: []sidecar.HumanInputField{{Kind: "password", Label: "Registry"}},
		},
	}}
	shown := view.GetSnapshot()
	if shown.Fields.Len() != 1 || shown.Fields.Get(0).CanUseForRun || !shown.Fields.Get(0).CanSave {
		t.Fatalf("the dialog offers %+v", shown.Fields.Get(0))
	}
	for _, run := range []bool{true, false} {
		input := NewSidecarPrivateInputs()
		if err := input.Add([]byte("synthetic-one"), run, false); err != nil {
			t.Fatal(err)
		}
		if err := view.Submit(shown.Version, input); errors.Is(err, sidecar.ErrHumanInputField) != run {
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
	view.Start()
	source.queue = []*sidecarInputPrompt{{
		ctx: t.Context(), ready: make(chan struct{}),
		request: sidecar.HumanInputRequest{
			RequestId: sidecar.NewId(), Destination: sidecar.HumanDestination{Origin: "https://demo.example:443"},
			Fields: []sidecar.HumanInputField{{Kind: "token", Label: "taken"}, {Kind: "token", Label: "new"}}, SavedNames: []string{"taken"},
		},
	}}
	shown := view.GetSnapshot()
	if shown.Fields.Len() != 2 || shown.Fields.Get(0).CanSave || !shown.Fields.Get(0).CanUseForRun || !shown.Fields.Get(1).CanSave {
		t.Fatalf("the dialog offers %+v and %+v", shown.Fields.Get(0), shown.Fields.Get(1))
	}
	submit := func(save bool) error {
		input := NewSidecarPrivateInputs()
		if err := errors.Join(input.Add([]byte("synthetic-one"), !save, save), input.Add([]byte("synthetic-two"), false, true)); err != nil {
			t.Fatal(err)
		}
		return view.Submit(shown.Version, input)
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
		if err := view.Submit(current.Version, input); err != nil {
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

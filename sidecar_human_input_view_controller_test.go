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

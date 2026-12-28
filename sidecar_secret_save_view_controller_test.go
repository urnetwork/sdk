//go:build !ios_extension && !sidecar_http && !js && !ios && !android && !sdk_mobile_bind

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Connected services, with what was saved for them.
type testSecretSaveSource struct {
	stateLock sync.Mutex
	choices   []sidecar.HumanSecretChoice
	secrets   []sidecar.HumanSecret
	savedErr  error
	saveErr   error
	// a save that fails after it was made, as one whose answer is lost
	lost bool
	// what each save was given, by its name, and the buffers themselves
	values  map[string]string
	buffers [][]byte
}

func (self *testSecretSaveSource) current() bool { return true }

func (self *testSecretSaveSource) places(ctx context.Context) ([]sidecar.HumanSecretChoice, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.choices), nil
}

func (self *testSecretSaveSource) saved(ctx context.Context) ([]sidecar.HumanSecret, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.secrets), self.savedErr
}

func (self *testSecretSaveSource) save(ctx context.Context, name string, place sidecar.HumanSecretChoice, value []byte) error {
	time.Sleep(time.Second)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.buffers = append(self.buffers, value)
	if self.saveErr != nil && !self.lost {
		return self.saveErr
	}
	self.values[name] = string(value)
	self.secrets = append(self.secrets, sidecar.HumanSecret{Name: name, Kind: "text", Destination: place.Destination, SavedAtMs: 1})
	return self.saveErr
}

func (self *testSecretSaveSource) with(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func testSecretChoice(label string, host string) sidecar.HumanSecretChoice {
	return sidecar.HumanSecretChoice{Label: label, Destination: sidecar.HumanDestination{Origin: "https://" + host + ":443", ConnectionId: sidecar.NewId()}}
}

func testSecretSaveOpen(t *testing.T, ownerCtx context.Context, source *testSecretSaveSource) *SidecarSecretSaveViewController {
	source.values = map[string]string{}
	vc := newSidecarSecretSaveViewController(ownerCtx, source, defaultSidecarViewSettings())
	t.Cleanup(vc.Close)
	vc.Start()
	sidecarViewSettle()
	return vc
}

// The person chooses where it may go, names it, and saves it with one press. The app's buffer and the copies are cleared,
// and nothing that the app reads has the value.
func TestSecretSave(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testSecretSaveSource{choices: []sidecar.HumanSecretChoice{testSecretChoice("work", "demo.test"), testSecretChoice("home", "192.0.2.7")}}
		vc := testSecretSaveOpen(t, ownerCtx, source)
		snapshot := vc.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Places.Len() != 2 || snapshot.CanSave {
			t.Fatalf("opened: %+v", snapshot)
		}
		if flag := snapshot.Places.Get(1).AddressFlag; flag != SidecarHumanInputAddressIp {
			t.Errorf("a number for an address: %q", flag)
		}
		vc.Choose("no place")
		vc.Choose(snapshot.Places.Get(0).Key)
		vc.SetName(" registry ")
		sidecarViewSettle()
		if snapshot = vc.GetSnapshot(); !snapshot.CanSave || !snapshot.Places.Get(0).Chosen || snapshot.Places.Get(1).Chosen {
			t.Fatalf("filled in: %+v", snapshot)
		}
		typed := []byte("synthetic-value-one")
		vc.Save(typed)
		if !bytes.Equal(typed, make([]byte, len(typed))) {
			t.Error("the app's bytes were not cleared")
		}
		time.Sleep(500 * time.Millisecond)
		if snapshot = vc.GetSnapshot(); !snapshot.Saving || snapshot.CanSave || snapshot.Saved {
			t.Errorf("on its way: %+v", snapshot)
		}
		// a second press saves nothing more
		vc.Save([]byte("synthetic-value-two"))
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		if !snapshot.Saved || snapshot.Saving || snapshot.Name != "registry" || snapshot.ErrorId != "" || snapshot.NameErrorId != "" {
			t.Errorf("saved: %+v", snapshot)
		}
		connect.AssertEqual(t, map[string]string{"registry": "synthetic-value-one"}, source.values)
		connect.AssertEqual(t, source.choices[0].Destination, source.secrets[0].Destination)
		for _, buffer := range source.buffers {
			if !bytes.Equal(buffer, make([]byte, len(buffer))) {
				t.Error("a copy of the value was not cleared")
			}
		}
		if shown, err := json.Marshal(snapshot); err != nil || strings.Contains(string(shown), "synthetic-value") {
			t.Errorf("the snapshot has the value: %v", err)
		}
	})
}

// A name in use, one with other characters, no service, one place alone, and a text that is none.
func TestSecretSaveWhatCanBeSaved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		none := testSecretSaveOpen(t, ownerCtx, &testSecretSaveSource{})
		if snapshot := none.GetSnapshot(); snapshot.Read.State != SidecarReadEmpty || snapshot.CanSave {
			t.Errorf("no service: %+v", snapshot)
		}
		source := &testSecretSaveSource{
			choices: []sidecar.HumanSecretChoice{testSecretChoice("work", "demo.test")},
			secrets: []sidecar.HumanSecret{{Name: "registry"}},
		}
		vc := testSecretSaveOpen(t, ownerCtx, source)
		if snapshot := vc.GetSnapshot(); !snapshot.Places.Get(0).Chosen {
			t.Errorf("the one place isn't chosen: %+v", snapshot)
		}
		for _, c := range []struct {
			name    string
			errorId string
			can     bool
		}{
			{name: ""},
			{name: "registry", errorId: SidecarSecretSaveNameTaken},
			{name: "a:b", errorId: SidecarSecretSaveNameCharacters},
			{name: strings.Repeat("n", 49), errorId: SidecarSecretSaveNameCharacters},
			{name: "registry 2", can: true},
		} {
			vc.SetName(c.name)
			sidecarViewSettle()
			if snapshot := vc.GetSnapshot(); snapshot.NameErrorId != c.errorId || snapshot.CanSave != c.can {
				t.Errorf("%q: %+v", c.name, snapshot)
			}
		}
		for _, value := range [][]byte{nil, {0xff}, bytes.Repeat([]byte("v"), 64*1024+1)} {
			vc.Save(value)
			sidecarViewSettle()
			if snapshot := vc.GetSnapshot(); snapshot.ErrorId != SidecarSecretSaveErrorValue || snapshot.Saved || len(source.buffers) != 0 {
				t.Errorf("%d bytes: %+v", len(value), snapshot)
			}
		}
	})
}

// What a press came to when it saved nothing, and one whose answer was lost.
func TestSecretSaveFailures(t *testing.T) {
	for _, c := range []struct {
		name    string
		before  func(source *testSecretSaveSource)
		errorId string
		nameId  string
		saved   bool
	}{
		{name: "refused", errorId: SidecarSecretSaveErrorFailed, before: func(source *testSecretSaveSource) { source.saveErr = errors.New("no") }},
		{name: "no longer connected", errorId: SidecarSecretSaveErrorPlace, before: func(source *testSecretSaveSource) { source.choices = nil }},
		{name: "a name saved meanwhile", nameId: SidecarSecretSaveNameTaken, before: func(source *testSecretSaveSource) {
			source.secrets = []sidecar.HumanSecret{{Name: "registry"}}
		}},
		{name: "a lost answer", saved: true, before: func(source *testSecretSaveSource) { source.saveErr, source.lost = errSidecarRemoteOffline, true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := &testSecretSaveSource{choices: []sidecar.HumanSecretChoice{testSecretChoice("work", "demo.test")}}
				vc := testSecretSaveOpen(t, ownerCtx, source)
				vc.SetName("registry")
				source.with(func() { c.before(source) })
				vc.Save([]byte("synthetic-value"))
				sidecarViewSettle()
				if snapshot := vc.GetSnapshot(); snapshot.ErrorId != c.errorId || snapshot.NameErrorId != c.nameId || snapshot.Saved != c.saved || snapshot.Saving {
					t.Errorf("%+v", snapshot)
				}
			})
		})
	}
}

// Nothing of a lost answer is known while the saved secrets can't be read.
func TestSecretSaveUnsure(t *testing.T) {
	source := &testSecretSaveUnread{testSecretSaveSource: testSecretSaveSource{saveErr: errSidecarRemoteOffline}}
	vc := &SidecarSecretSaveViewController{source: source}
	place := testSecretChoice("work", "demo.test")
	source.choices, source.values = []sidecar.HumanSecretChoice{place}, map[string]string{}
	secret := newSidecarTeamSecret([]byte("synthetic-value"))
	connect.AssertEqual(t, SidecarSecretSaveErrorUnsure, vc.save(t.Context(), "registry", place, secret))
}

// The list reads once, before the save, and not after it.
type testSecretSaveUnread struct {
	testSecretSaveSource
	read bool
}

func (self *testSecretSaveUnread) saved(ctx context.Context) ([]sidecar.HumanSecret, error) {
	if self.read {
		return nil, errSidecarRemoteOffline
	}
	self.read = true
	return nil, nil
}

// The daemon's own methods, with the network it is paired with and the person's confirmation on the one that saves.
func TestSecretSaveAtADaemon(t *testing.T) {
	if sidecarControlMethodSecretsChoices != sidecar.HumanSecretsMethodChoices || sidecarControlMethodSecretsAdd != sidecar.HumanSecretsMethodAdd {
		t.Fatal("the daemon has other names for these")
	}
	place := testSecretChoice("work", "demo.test")
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.HumanSecretsMethodChoices: []sidecar.HumanSecretChoice{place},
		sidecar.HumanSecretsMethodList:    []sidecar.HumanSecret{},
		sidecar.HumanSecretsMethodAdd:     struct{}{},
	})
	source := &sidecarSecretSaveNetworkSource{sidecarNetworkMember: &sidecarNetworkMember{remote: daemon}, settings: defaultSidecarSecretSaveSettings()}
	places, err := source.places(t.Context())
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, []sidecar.HumanSecretChoice{place}, places)
	if saved, err := source.saved(t.Context()); err != nil || len(saved) != 0 {
		t.Fatalf("%v, %v", saved, err)
	}
	connect.AssertEqual(t, nil, source.save(t.Context(), "registry", place, []byte("synthetic-value")))
	calls := daemon.taken()
	var params sidecar.HumanSecretAddParams
	if len(calls) != 3 || calls[0].confirmed || calls[1].confirmed || !calls[2].confirmed || calls[2].method != sidecar.HumanSecretsMethodAdd ||
		json.Unmarshal(calls[2].params, &params) != nil {
		t.Fatalf("the calls: %d", len(calls))
	}
	if params.Network != "the paired network" || params.Name != "registry" || params.Choice != place || string(params.Value) != "synthetic-value" {
		t.Error("the save lost its network, its place or its value")
	}
}

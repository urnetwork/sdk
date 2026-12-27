//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The switches of the enclaves, by id.
type testBridgeKeys struct {
	keysLock  sync.Mutex
	switches  map[string]*sidecar.ProviderKeyEnclaveView
	keysTurns []string
	keysErr   error
	// the person closed the browser's question
	keysRefused bool
}

func (self *testBridgeKeys) enclaveKeys(ctx context.Context, enclaveId string) (*sidecar.ProviderKeyEnclaveView, error) {
	self.keysLock.Lock()
	defer self.keysLock.Unlock()
	view := self.switches[enclaveId]
	if view == nil {
		return nil, nil
	}
	read := *view
	return &read, nil
}

func (self *testBridgeKeys) setEnclaveKeys(ctx context.Context, enclaveId string, on bool, warning string) (bool, error) {
	self.keysLock.Lock()
	defer self.keysLock.Unlock()
	self.keysTurns = append(self.keysTurns, fmt.Sprintf("%s %v %s", enclaveId, on, warning))
	if self.keysErr != nil || self.keysRefused {
		return false, self.keysErr
	}
	self.switches[enclaveId].On = on
	return true, nil
}

func (self *testBridgeKeys) keys(change func(keys *testBridgeKeys)) {
	self.keysLock.Lock()
	defer self.keysLock.Unlock()
	change(self)
}

func testBridgeKeysPage(t *testing.T, ownerCtx context.Context, view *sidecar.ProviderKeyEnclaveView, card sidecarBridgeCard) (*testBridgeSource, *testBridgeView) {
	t.Helper()
	source := newTestBridgeSource(testBridgeList(testBridgeOwn("")))
	source.parts.cards = []sidecarBridgeCard{card}
	source.switches = map[string]*sidecar.ProviderKeyEnclaveView{card.id: view}
	page := openTestBridgeView(t, ownerCtx, source)
	page.OpenDevice("enclave:" + card.id)
	sidecarViewSettle()
	return source, page
}

// The switch goes on only after the question with its warning, for the enclave that was shown, and off at once.
func TestSidecarBridgeAsksBeforeAnEnclaveGetsProviderKeys(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, page := testBridgeKeysPage(t, ownerCtx, &sidecar.ProviderKeyEnclaveView{KeyCount: 1, Warning: sidecar.ProviderKeyCathedralWarning},
			sidecarBridgeCard{id: "e1", incarnation: 1, name: "build-box", stateId: SidecarBridgeEnclaveRunning, providerId: "cathedral", forAgents: true})
		turns := func() []string {
			var turns []string
			source.keys(func(keys *testBridgeKeys) { turns = slices.Clone(keys.keysTurns) })
			return turns
		}
		shown := page.GetSnapshot().Enclave
		if shown.ProviderKeys == nil || shown.ProviderKeys.IsOn || !shown.ProviderKeys.CanChange || shown.ProviderKeys.StepId != "" {
			t.Fatalf("at first %+v", shown.ProviderKeys)
		}
		page.ConfirmEnclaveProviderKeys("e1")
		page.SetEnclaveProviderKeys("e1", shown.Version+1, true)
		page.SetEnclaveProviderKeys("e2", shown.Version, true)
		page.SetEnclaveProviderKeys("e1", shown.Version, true)
		sidecarViewSettle()
		asked := page.GetSnapshot().Enclave
		if asked.ProviderKeys.StepId != SidecarBridgeStepConfirm || asked.ProviderKeys.WarningId != SidecarBridgeProviderKeysCathedral || asked.Version <= shown.Version || len(turns()) != 0 {
			t.Fatalf("asked %+v, %q", asked.ProviderKeys, turns())
		}
		page.CancelEnclaveProviderKeys("e1")
		page.ConfirmEnclaveProviderKeys("e1")
		sidecarViewSettle()
		if closed := page.GetSnapshot().Enclave.ProviderKeys; closed.StepId != "" || closed.IsOn || len(turns()) != 0 {
			t.Fatalf("closed %+v, %q", closed, turns())
		}

		source.keys(func(keys *testBridgeKeys) { keys.keysErr = errors.New("nobody answers") })
		page.SetEnclaveProviderKeys("e1", page.GetSnapshot().Enclave.Version, true)
		page.ConfirmEnclaveProviderKeys("e1")
		sidecarViewSettle()
		if failed := page.GetSnapshot().Enclave.ProviderKeys; failed.StepId != SidecarBridgeStepFailed || failed.ErrorId == "" || failed.IsOn {
			t.Fatalf("a change that failed %+v", failed)
		}
		source.keys(func(keys *testBridgeKeys) { keys.keysErr = nil })
		page.SetEnclaveProviderKeys("e1", page.GetSnapshot().Enclave.Version, true)
		page.ConfirmEnclaveProviderKeys("e1")
		sidecarViewSettle()
		on := page.GetSnapshot().Enclave
		if !on.ProviderKeys.IsOn || on.ProviderKeys.StepId != "" || on.ProviderKeys.ErrorId != "" {
			t.Fatalf("on %+v", on.ProviderKeys)
		}
		page.SetEnclaveProviderKeys("e1", on.Version, false)
		sidecarViewSettle()
		if off := page.GetSnapshot().Enclave.ProviderKeys; off.IsOn || off.StepId != "" {
			t.Fatalf("off %+v", off)
		}
		with := "e1 true " + sidecar.ProviderKeyCathedralWarning
		if !slices.Equal(turns(), []string{with, with, "e1 false "}) {
			t.Fatalf("turned %q", turns())
		}
	})
}

// Nobody is shown the switch without a key, an enclave without agents has none, and a warning this version can't say keeps it off.
func TestSidecarBridgeShowsNoProviderKeySwitch(t *testing.T) {
	agents := sidecarBridgeCard{id: "e1", incarnation: 1, name: "build-box", stateId: SidecarBridgeEnclaveRunning, providerId: "aws", forAgents: true}
	indexer := agents
	indexer.forAgents = false
	for _, test := range []struct {
		name   string
		view   *sidecar.ProviderKeyEnclaveView
		card   sidecarBridgeCard
		shown  bool
		change bool
	}{
		{name: "no key", view: &sidecar.ProviderKeyEnclaveView{}, card: agents},
		{name: "no key any more, but on", view: &sidecar.ProviderKeyEnclaveView{On: true}, card: agents, shown: true, change: true},
		{name: "no switch", card: agents},
		{name: "no agents", view: &sidecar.ProviderKeyEnclaveView{KeyCount: 1}, card: indexer},
		{name: "another warning", view: &sidecar.ProviderKeyEnclaveView{KeyCount: 1, Warning: "Something new."}, card: agents, shown: true},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			_, page := testBridgeKeysPage(t, ownerCtx, test.view, test.card)
			keys := page.GetSnapshot().Enclave.ProviderKeys
			if (keys != nil) != test.shown || keys != nil && keys.CanChange != test.change {
				t.Errorf("%s: %+v", test.name, keys)
			}
		})
	}
}

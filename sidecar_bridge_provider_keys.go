//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_provider_keys.go -- whether the agents of the enclave whose page is open
// may use the person's own provider keys, as a part of the Bridge controller.
//
//   - It is off at first, for each enclave by itself. The core says so, and keeps the
//     keys from an enclave whose switch is off.
//   - Turning it on is asked first, with the warning of the enclave's seller where it has
//     one. Turning it off isn't.
//   - The row is there for a person who has a key, and where the switch is on.

import (
	"context"
	"errors"
	"maps"

	"github.com/urnetwork/sidecar"
)

// The daemon's methods, as the core names them (provider_key_daemon.go).
const (
	sidecarControlMethodProviderKeyEnclave    = "provider_key.enclave"
	sidecarControlMethodProviderKeySetEnclave = "provider_key.enclave.set"
)

// What the person reads before the switch goes on, beside the question itself
// (SidecarBridgeProviderKeys.WarningId): URnetwork's account key and the seller's staff
// could read the keys.
const SidecarBridgeProviderKeysCathedral = "cathedral"

// The switch of an enclave.
type SidecarBridgeProviderKeys struct {
	IsOn bool `json:"is_on"`
	// it can be turned: not while a change is on its way
	CanChange bool `json:"can_change"`
	// "", SidecarBridgeStepConfirm, SidecarBridgeStepWorking or
	// SidecarBridgeStepFailed
	StepId string `json:"step_id"`
	// with SidecarBridgeStepConfirm: "" or SidecarBridgeProviderKeysCathedral
	WarningId string `json:"warning_id"`
	// why it failed: a SidecarComputeError* value, "" for none
	ErrorId string `json:"error_id"`
}

// Where the switch is read and turned.
type sidecarBridgeKeysSource interface {
	// Nil for an enclave that has none.
	enclaveKeys(ctx context.Context, enclaveId string) (*sidecar.ProviderKeyEnclaveView, error)
	// Turns it, with the warning that the person was shown. False where they didn't
	// confirm it.
	setEnclaveKeys(ctx context.Context, enclaveId string, on bool, warning string) (bool, error)
}

// One enclave's switch in the state. Immutable.
type sidecarBridgeKeys struct {
	version int64
	// nil until it was read, and for an enclave that has none
	view    *sidecar.ProviderKeyEnclaveView
	step    string
	errorId string
}

// What the controller holds of it, on the view's goroutine.
type sidecarBridgeKeysPart struct {
	// the enclave whose page is open, "" for none
	id   string
	asks sidecarViewAsks
	// by the enclave's id
	sends map[string]*sidecarViewSends
}

// Changes what is held of the enclave of id, and raises its version where it is another
// one then.
func (self *SidecarBridgeViewController) setKeys(id string, change func(keys *sidecarBridgeKeys)) {
	held := self.current().keys[id]
	next := held
	change(&next)
	if next == held {
		return
	}
	self.nextId += 1
	next.version = self.nextId
	self.change(func(state *sidecarBridgeState) {
		keys := maps.Clone(state.keys)
		if keys == nil {
			keys = map[string]sidecarBridgeKeys{}
		}
		keys[id] = next
		state.keys = keys
	})
}

// The enclave whose page is open, where agents work on it.
func (self *sidecarBridgeState) keysCard() *sidecarBridgeCard {
	if card := self.openCard(); self.endpointsOpen && card != nil && card.forAgents {
		return card
	}
	return nil
}

// Whether the switch can be turned from here. A warning that this version has no words for
// can't be shown, so there it only goes off.
func (self *sidecarBridgeKeys) canTurn() bool {
	return self.view != nil && (self.view.On || self.view.Warning == "" || self.view.Warning == sidecar.ProviderKeyCathedralWarning)
}

// Reads the switch of the enclave whose page opened.
func (self *SidecarBridgeViewController) followKeys() {
	id := ""
	if card := self.current().keysCard(); card != nil {
		id = card.id
	}
	if id == self.keysPart.id {
		return
	}
	self.keysPart.id = id
	self.keysPart.asks.drop()
	if id != "" {
		self.readKeys()
	}
}

// Reads it again with the screen.
func (self *SidecarBridgeViewController) startKeys() {
	self.keysPart.id = ""
	self.followKeys()
}

func (self *SidecarBridgeViewController) readKeys() {
	id := self.keysPart.id
	sidecarViewAskShown(self.sidecarView, &self.keysPart.asks, func(ctx context.Context) (*sidecar.ProviderKeyEnclaveView, error) {
		return self.source.enclaveKeys(ctx, id)
	}, func(view *sidecar.ProviderKeyEnclaveView, err error) {
		self.setKeys(id, func(keys *sidecarBridgeKeys) {
			switch {
			case err != nil:
				// what isn't known isn't offered
				keys.view = nil
			case view == nil || keys.view == nil || *view != *keys.view:
				keys.view = view
			}
		})
	})
}

// Turns the switch of the enclave of id, as it was shown at version. On is asked first
// (SidecarBridgeStepConfirm); off happens at once.
func (self *SidecarBridgeViewController) SetEnclaveProviderKeys(id string, version int64, on bool) {
	id = idTextOf(id)
	self.do(func() {
		state := self.current()
		card, keys := state.keysCard(), state.keys[id]
		if card == nil || card.id != id || state.cardVersion(card) != version || !keys.canTurn() || keys.view.On == on || keys.step == SidecarBridgeStepWorking {
			return
		}
		if on {
			self.setKeys(id, func(keys *sidecarBridgeKeys) {
				keys.step, keys.errorId = SidecarBridgeStepConfirm, ""
			})
			return
		}
		self.sendKeys(id, false, "")
	})
}

// Turns it on, as it was asked.
func (self *SidecarBridgeViewController) ConfirmEnclaveProviderKeys(id string) {
	id = idTextOf(id)
	self.do(func() {
		if keys := self.current().keys[id]; keys.step == SidecarBridgeStepConfirm && keys.view != nil {
			self.sendKeys(id, true, keys.view.Warning)
		}
	})
}

// Closes the question or a failure.
func (self *SidecarBridgeViewController) CancelEnclaveProviderKeys(id string) {
	id = idTextOf(id)
	self.do(func() {
		if self.current().keys[id].step != SidecarBridgeStepWorking {
			self.setKeys(id, func(keys *sidecarBridgeKeys) {
				keys.step, keys.errorId = "", ""
			})
		}
	})
}

func (self *SidecarBridgeViewController) sendKeys(id string, on bool, warning string) {
	self.setKeys(id, func(keys *sidecarBridgeKeys) {
		keys.step, keys.errorId = SidecarBridgeStepWorking, ""
	})
	if self.keysPart.sends == nil {
		self.keysPart.sends = map[string]*sidecarViewSends{}
	}
	sends := self.keysPart.sends[id]
	if sends == nil {
		sends = &sidecarViewSends{}
		self.keysPart.sends[id] = sends
	}
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (bool, error) {
		return self.source.setEnclaveKeys(ctx, id, on, warning)
	}, func(turned bool, err error) {
		self.setKeys(id, func(keys *sidecarBridgeKeys) {
			keys.step = ""
			if err != nil {
				keys.step = SidecarBridgeStepFailed
				keys.errorId, _ = sidecarComputeActErrorOf(err)
			} else if turned && keys.view != nil {
				view := *keys.view
				view.On = on
				keys.view = &view
			}
		})
		if id == self.keysPart.id && !self.stopped {
			self.readKeys()
		}
	})
}

// The open enclave's switch, null where there is none to show.
func (self *sidecarBridgeState) keysSnapshot() *SidecarBridgeProviderKeys {
	card := self.keysCard()
	if card == nil {
		return nil
	}
	keys := self.keys[card.id]
	if keys.view == nil || !keys.view.On && keys.view.KeyCount == 0 {
		return nil
	}
	shown := &SidecarBridgeProviderKeys{IsOn: keys.view.On, CanChange: keys.step != SidecarBridgeStepWorking && keys.canTurn(), StepId: keys.step, ErrorId: keys.errorId}
	if keys.step == SidecarBridgeStepConfirm && keys.view.Warning != "" {
		shown.WarningId = SidecarBridgeProviderKeysCathedral
	}
	return shown
}

// See sidecarBridgeKeysSource, over the core in this process or the daemon that owns it.
type sidecarBridgeKeyActs struct {
	keys *sidecarProviderKeysCoreSource
}

func newSidecarBridgeKeyActs(owner *Sidecar, api *Api) *sidecarBridgeKeyActs {
	return &sidecarBridgeKeyActs{keys: &sidecarProviderKeysCoreSource{sidecarNetworkMember: newSidecarNetworkMember(owner, api)}}
}

// See sidecarBridgeKeysSource.
func (self *sidecarBridgeKeyActs) enclaveKeys(ctx context.Context, enclaveId string) (*sidecar.ProviderKeyEnclaveView, error) {
	view, err := sidecarProviderKeyCall(ctx, self.keys, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyEnclaveView, error) {
		id, err := sidecar.ParseId(enclaveId)
		if err != nil {
			return nil, err
		}
		return core.ProviderKeyEnclave(ctx, id)
	}, sidecarControlMethodProviderKeyEnclave, false, func(network string) any {
		return &sidecar.ProviderKeyEnclaveArgs{Network: network, Id: enclaveId}
	})
	if err != nil && sidecarControlErrorIs(err, sidecar.ErrProviderKeyEnclave) {
		return nil, nil
	}
	return view, err
}

// See sidecarBridgeKeysSource. The person confirmed it on the page; in a browser the core
// has them confirm it with their passkey too.
func (self *sidecarBridgeKeyActs) setEnclaveKeys(ctx context.Context, enclaveId string, on bool, warning string) (bool, error) {
	args := &sidecar.ProviderKeyEnclaveArgs{Id: enclaveId, On: on, Warning: warning}
	_, err := sidecarProviderKeyCall(ctx, self.keys, func(core *sidecar.Sidecar) (*sidecar.ProviderKeyEnclaveView, error) {
		return core.SetProviderKeyEnclave(ctx, args, sidecar.SidecarActConfirmed)
	}, sidecarControlMethodProviderKeySetEnclave, true, func(network string) any {
		params := *args
		params.Network = network
		return &params
	})
	if errors.Is(err, sidecar.ErrSidecarActPresence) || errors.Is(err, errSidecarPresenceRefused) {
		return false, nil
	}
	return err == nil, err
}

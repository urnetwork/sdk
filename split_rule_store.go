//go:build !sidecar_page

package sdk

// split_rule_store.go -- where the two split tunnel view controllers read and
// write the rules: a device's, or, before any device exists, the space's
// local state (LocalState.OpenSplitRulesViewController and
// OpenAppSplitViewController).
//
// The rules are stored in the local state (.block_action_overrides), and a
// device reads them when it is created, so a rule written with no device is
// applied when one comes up. Without this, an app that creates its device
// only for a session (Windows' SdkHost, the Linux GUI) could not show or edit
// the rules before the first connect of a run, where it used to (owner,
// 2026-12-10: defaults need no user action). Android and Apple create their
// DeviceRemote when the app starts, connected or not, and keep using it.
//
// Use the device's view controllers while a device of the space runs in this
// process: the device keeps the rules in memory and writes its own list, so a
// write made here while one runs would not reach it.

import (
	"sync"

	"github.com/urnetwork/connect"
)

// What a split tunnel view controller needs of the rules' owner. Device has
// these.
type splitRuleStore interface {
	GetBlockActionOverrides() *BlockActionOverrideList
	AddBlockActionOverridesChangeListener(listener BlockActionOverridesChangeListener) Sub
	AddBlockActionOverride(override *BlockActionOverride)
	RemoveBlockActionOverride(overrideId *Id)
}

// The rules in a space's local state. Writes are per rule, as a device makes
// them: one rule per app (splitOneRulePerApp), and dropped while the space is
// signed out, so a late write cannot bring back rules a sign-out wiped.
// Safe for concurrent use.
type localStateSplitRuleStore struct {
	localState *LocalState

	// serializes the read-modify-write of the stored list with its
	// notification, so listeners hear the writes in order
	stateLock sync.Mutex
	listeners *connect.CallbackList[BlockActionOverridesChangeListener]
}

// The local state's one store, so every device-less view controller of the
// space hears the others' writes.
func (self *LocalState) splitRules() *localStateSplitRuleStore {
	self.splitRuleStoreLock.Lock()
	defer self.splitRuleStoreLock.Unlock()
	if self.splitRuleStore == nil {
		self.splitRuleStore = &localStateSplitRuleStore{
			localState: self,
			listeners:  connect.NewCallbackList[BlockActionOverridesChangeListener](),
		}
	}
	return self.splitRuleStore
}

func (self *localStateSplitRuleStore) GetBlockActionOverrides() *BlockActionOverrideList {
	if overrides := self.localState.GetBlockActionOverrides(); overrides != nil {
		return overrides
	}
	return NewBlockActionOverrideList()
}

func (self *localStateSplitRuleStore) AddBlockActionOverridesChangeListener(listener BlockActionOverridesChangeListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *localStateSplitRuleStore) AddBlockActionOverride(override *BlockActionOverride) {
	if override == nil || override.OverrideId == nil {
		return
	}
	added := newBlockActionOverrideRpc(override)
	self.change(func(current []*BlockActionOverrideRpc) []*BlockActionOverrideRpc {
		current = removeBlockActionOverrideRpc(current, added.OverrideId)
		current = append(current, added)
		return splitOneRulePerApp(current, added)
	})
}

func (self *localStateSplitRuleStore) RemoveBlockActionOverride(overrideId *Id) {
	if overrideId == nil {
		return
	}
	self.change(func(current []*BlockActionOverrideRpc) []*BlockActionOverrideRpc {
		return removeBlockActionOverrideRpc(current, overrideId.toConnectId())
	})
}

func (self *localStateSplitRuleStore) change(apply func(current []*BlockActionOverrideRpc) []*BlockActionOverrideRpc) {
	var changed *BlockActionOverrideList
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		_ = self.localState.writeSignedIn(func() error {
			next := toBlockActionOverrideList(apply(newBlockActionOverridesRpc(self.localState.GetBlockActionOverrides())))
			if err := self.localState.SetBlockActionOverrides(next); err != nil {
				return err
			}
			changed = next
			return nil
		})
	}()
	if changed == nil {
		return
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(func() {
			listener.BlockActionOverridesChanged(changed)
		})
	}
}

//go:build !sidecar_page

// The block action window over the device rpc as deltas. The device's window
// changes at each block action epoch (at most one a second while traffic
// flows): the epoch's actions enter at the newest end, and the ones past the
// window's age or count leave at the oldest end. An action never changes once
// it is in the window, and each has its own id. Sending the whole window each
// epoch cost the device process (on ios the packet tunnel extension) about
// 500 KiB an epoch with the window full, all garbage, for one new action.
//
// A remote that says it takes deltas (DeviceRemoteSyncRequest
// .BlockActionWindowDeltas) is sent, after the whole window once, only what
// changed since the window it last took: how many of its oldest actions left,
// and the actions that entered (DeviceRemoteBlockActionWindowDelta). The
// remote applies them to the window it holds and gives its listeners the whole
// window, as before, so what the screens see is unchanged. A window that
// changed in any other way, or whose actions lack ids, is sent whole; a window
// that did not change is not sent.
//
// Each side keeps its state per connection. The device numbers every window
// it sends (Sequence), and a delta names the window it applies to
// (BaseSequence); a remote that holds another window answers that it did not
// apply the delta, and the device sends the whole window instead. Sends are
// serial on the device's sendLoop and each waits for the remote's answer, so
// the remote takes them in order. A new connection, or a new reverse service
// on one, starts with the whole window.
//
// Compatible both ways: a device that predates deltas ignores the request and
// sends the whole window, numbered 0, which the remote takes as before; a
// remote that predates them never asks, and is sent the whole window as before.
package sdk

import (
	"slices"

	"github.com/urnetwork/connect"
)

// A change to the block action window the remote last took.
//
//gomobile:noexport
type DeviceRemoteBlockActionWindowDelta struct {
	// the window the delta applies to (DeviceRemoteBlockActionWindow.Sequence
	// or a previous delta's Sequence)
	BaseSequence uint64
	// numbers the window the delta makes
	Sequence uint64
	// how many of the base window's oldest actions left the window
	DropCount int
	// the actions that entered the window, oldest first, after the base
	// window's remaining actions
	BlockActions []*BlockActionRpc
}

// What the remote of a connection last took of the block action window: the
// reverse service it took it on, the sequence that numbers it, and its action
// ids, oldest first.
type blockActionWindowSent struct {
	service        *rpcClient
	sequence       uint64
	blockActionIds []connect.Id
}

// The change from the window the remote took to blockActions: blockActions is
// that window with its dropCount oldest actions gone and appended added after
// the rest. ok is false for a window that changed in any other way, or that
// has an action without an id.
func (self *blockActionWindowSent) delta(blockActions []*BlockAction) (dropCount int, appended []*BlockAction, ok bool) {
	for _, blockAction := range blockActions {
		if blockAction.BlockActionId == nil {
			return 0, nil, false
		}
	}
	dropCount = len(self.blockActionIds)
	if 0 < len(blockActions) {
		firstId := blockActions[0].BlockActionId.toConnectId()
		for i, blockActionId := range self.blockActionIds {
			if blockActionId == firstId {
				dropCount = i
				break
			}
		}
	}
	keptCount := len(self.blockActionIds) - dropCount
	if len(blockActions) < keptCount {
		return 0, nil, false
	}
	for i := range keptCount {
		if blockActions[i].BlockActionId.toConnectId() != self.blockActionIds[dropCount+i] {
			return 0, nil, false
		}
	}
	return dropCount, blockActions[keptCount:], true
}

// Takes the delta the remote applied: the ids are kept in place, so a window
// that keeps its size allocates nothing.
func (self *blockActionWindowSent) apply(sequence uint64, dropCount int, appended []*BlockAction) {
	keptCount := copy(self.blockActionIds, self.blockActionIds[dropCount:])
	self.blockActionIds = self.blockActionIds[:keptCount]
	for _, blockAction := range appended {
		self.blockActionIds = append(self.blockActionIds, blockAction.BlockActionId.toConnectId())
	}
	self.sequence = sequence
}

// The window's actions, oldest first, without nils (as newBlockActionWindowRpc
// sends them). A window and its actions are never changed once the device
// emits them, so the list is read in place.
func blockActionWindowActions(blockActionWindow *BlockActionWindow) []*BlockAction {
	if blockActionWindow == nil || blockActionWindow.BlockActions == nil {
		return nil
	}
	blockActions := blockActionWindow.BlockActions.values
	if !slices.Contains(blockActions, nil) {
		return blockActions
	}
	return slices.DeleteFunc(slices.Clone(blockActions), func(blockAction *BlockAction) bool {
		return blockAction == nil
	})
}

// Sends the window to a remote that takes deltas: what changed since the
// window the remote last took on the live service, else the whole window.
// Runs on sendLoop, which is the only reader and writer of
// blockActionWindowSent and blockActionWindowSequence.
func (self *DeviceLocalRpc) sendBlockActionWindow(blockActionWindow *BlockActionWindow) {
	self.stateLock.Lock()
	service := self.service
	self.stateLock.Unlock()

	if service == nil {
		return
	}

	blockActions := blockActionWindowActions(blockActionWindow)
	sent := self.blockActionWindowSent
	if sent != nil && sent.service == service {
		if dropCount, appended, ok := sent.delta(blockActions); ok {
			if dropCount == 0 && len(appended) == 0 {
				// the remote holds this window
				return
			}
			self.blockActionWindowSequence += 1
			delta := &DeviceRemoteBlockActionWindowDelta{
				BaseSequence: sent.sequence,
				Sequence:     self.blockActionWindowSequence,
				DropCount:    dropCount,
				BlockActions: make([]*BlockActionRpc, 0, len(appended)),
			}
			for _, blockAction := range appended {
				delta.BlockActions = append(delta.BlockActions, newBlockActionRpc(blockAction))
			}
			applied := false
			if !self.reverseCallOn(service, "DeviceRemoteRpc.BlockActionWindowDeltaChanged", delta, &applied) {
				self.blockActionWindowSent = nil
				return
			}
			if applied {
				sent.apply(delta.Sequence, dropCount, appended)
				return
			}
			// the remote holds another window than the one the delta names
		}
	}

	self.blockActionWindowSent = nil
	self.blockActionWindowSequence += 1
	event := &DeviceRemoteBlockActionWindow{
		BlockActionWindow: newBlockActionWindowRpc(blockActionWindow),
		Sequence:          self.blockActionWindowSequence,
	}
	var void RpcVoid
	if !self.reverseCallOn(service, "DeviceRemoteRpc.BlockActionWindowChanged", event, &void) {
		return
	}
	blockActionIds := make([]connect.Id, 0, len(blockActions))
	for _, blockAction := range blockActions {
		if blockAction.BlockActionId == nil {
			// a window whose actions cannot be told apart is sent whole
			return
		}
		blockActionIds = append(blockActionIds, blockAction.BlockActionId.toConnectId())
	}
	self.blockActionWindowSent = &blockActionWindowSent{
		service:        service,
		sequence:       event.Sequence,
		blockActionIds: blockActionIds,
	}
}

// Keeps the whole window a device that sends deltas sent, for the deltas that
// follow it. A window numbered 0 is from a device that sends none, so nothing
// is kept.
func (self *DeviceRemoteRpc) tookBlockActionWindow(event *DeviceRemoteBlockActionWindow) {
	self.blockActionWindowLock.Lock()
	defer self.blockActionWindowLock.Unlock()
	self.blockActionWindow = nil
	self.blockActionWindowSequence = 0
	if event == nil || event.Sequence == 0 {
		return
	}
	if event.BlockActionWindow != nil {
		self.blockActionWindow = event.BlockActionWindow.BlockActions
	}
	self.blockActionWindowSequence = event.Sequence
}

// BlockActionWindowDeltaChanged applies a change to the window the device last
// sent and re-emits the whole window, as BlockActionWindowChanged does.
// applied is false, and nothing changes, when the delta is not to the window
// held; the device then sends the whole window.
func (self *DeviceRemoteRpc) BlockActionWindowDeltaChanged(delta *DeviceRemoteBlockActionWindowDelta, applied *bool) error {
	self.deviceRemote.log.Infof("[drrpc]BlockActionWindowDeltaChanged")
	window, ok := self.applyBlockActionWindowDelta(delta)
	*applied = ok
	if !ok {
		return nil
	}
	self.dispatch(func() {
		self.deviceRemote.blockActionWindowChanged(window.toBlockActionWindow())
	})
	return nil
}

// The window the delta makes, now held. The window held is never changed in
// place, so a window handed out stays as it was.
func (self *DeviceRemoteRpc) applyBlockActionWindowDelta(delta *DeviceRemoteBlockActionWindowDelta) (*BlockActionWindowRpc, bool) {
	self.blockActionWindowLock.Lock()
	defer self.blockActionWindowLock.Unlock()
	if delta == nil ||
		self.blockActionWindowSequence == 0 ||
		delta.BaseSequence != self.blockActionWindowSequence ||
		delta.DropCount < 0 ||
		len(self.blockActionWindow) < delta.DropCount {
		return nil, false
	}
	kept := self.blockActionWindow[delta.DropCount:]
	blockActions := make([]*BlockActionRpc, 0, len(kept)+len(delta.BlockActions))
	blockActions = append(blockActions, kept...)
	for _, blockActionRpc := range delta.BlockActions {
		if blockActionRpc != nil {
			blockActions = append(blockActions, blockActionRpc)
		}
	}
	self.blockActionWindow = blockActions
	self.blockActionWindowSequence = delta.Sequence
	return &BlockActionWindowRpc{BlockActions: blockActions}, true
}

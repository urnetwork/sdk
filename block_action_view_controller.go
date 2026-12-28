//go:build !ios_extension && !sidecar_page

// view controller for the block/routing activity ui.
// Stores a time window of the most recent routing decisions (block actions),
// gated by an adjustable window duration, along with the latest block stats
// and the local-override app ids derived from the block action overrides.
// Each action it returns is a row: its own copy of the device's action, with
// the row's reading set (BlockAction.SafetyRule, BlockAction.OffersRouteLocal),
// so every app draws one rule instead of deriving it.
// All methods are safe for concurrent use.
package sdk

import (
	"context"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

const (
	defaultBlockActionWindowDuration = 5 * time.Minute
	// how often the run loop evicts expired block actions
	blockActionEvictInterval = 10 * time.Second
	// keep at most this many of the most recent block actions, dropping older,
	// so the list can't accumulate unbounded (in addition to the time window)
	defaultMaxBlockActions = 200
)

type BlockActionsListener interface {
	BlockActionsChanged()
}

type BlockActionStatsListener interface {
	BlockActionStatsChanged()
}

type LocalOverrideAppIdsListener interface {
	LocalOverrideAppIdsChanged()
}

type BlockActionViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	stateLock sync.Mutex

	blockActionWindowChangedSub    Sub
	blockStatsChangedSub           Sub
	blockActionOverridesChangedSub Sub

	windowDuration time.Duration
	// keep at most this many of the most recent block actions
	maxBlockActions int
	// newest last
	blockActions             []*BlockAction
	blockActionsRead         openingRead
	blockStats               *BlockStats
	blockStatsRead           openingRead
	localOverrideAppIds      *OverrideLocalAppIds
	blockActionOverridesRead openingRead

	blockActionsListeners        *connect.CallbackList[BlockActionsListener]
	blockActionStatsListeners    *connect.CallbackList[BlockActionStatsListener]
	localOverrideAppIdsListeners *connect.CallbackList[LocalOverrideAppIdsListener]
}

func newBlockActionViewController(ctx context.Context, device Device) *BlockActionViewController {
	cancelCtx, cancel := context.WithCancel(ctx)

	vc := &BlockActionViewController{
		ctx:    cancelCtx,
		cancel: cancel,
		device: device,

		windowDuration:  defaultBlockActionWindowDuration,
		maxBlockActions: defaultMaxBlockActions,
		blockActions:    []*BlockAction{},

		blockActionsListeners:        connect.NewCallbackList[BlockActionsListener](),
		blockActionStatsListeners:    connect.NewCallbackList[BlockActionStatsListener](),
		localOverrideAppIdsListeners: connect.NewCallbackList[LocalOverrideAppIdsListener](),
	}
	vc.blockActionWindowChangedSub = device.AddBlockActionWindowChangeListener(vc)
	vc.blockStatsChangedSub = device.AddBlockStatsChangeListener(vc)
	vc.blockActionOverridesChangedSub = device.AddBlockActionOverridesChangeListener(vc)

	// seed the initial state from the device; a change that lands during a
	// read stays
	vc.setBlockActionWindow(device.GetBlockActions(), false)
	vc.setBlockStats(device.GetBlockStats(), false)
	vc.setBlockActionOverrides(device.GetBlockActionOverrides(), false)

	go connect.HandleError(vc.run, cancel)

	return vc
}

// run evicts expired block actions on a fixed interval,
// so the window advances even when the device emits no new actions
func (self *BlockActionViewController) run() {
	defer self.cancel()

	for {
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(blockActionEvictInterval):
		}

		evicted := false
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			blockActions := self.trimBlockActionsWithLock(self.blockActions)
			if len(blockActions) != len(self.blockActions) {
				self.blockActions = blockActions
				evicted = true
			}
		}()
		if evicted {
			self.blockActionsChanged()
		}
	}
}

// must be called with `stateLock`.
// returns the block actions inside the window capped to the most recent
// maxBlockActions, preserving order (newest last)
func (self *BlockActionViewController) trimBlockActionsWithLock(blockActions []*BlockAction) []*BlockAction {
	windowStartTime := time.Now().Add(-self.windowDuration).UnixMilli()
	windowBlockActions := []*BlockAction{}
	for _, blockAction := range blockActions {
		if windowStartTime <= blockAction.Time {
			windowBlockActions = append(windowBlockActions, blockAction)
		}
	}
	// keep only the most recent maxBlockActions (the list is newest-last), so it
	// can't accumulate a very long history. Copy into a fresh slice so we don't
	// retain the (possibly large) incoming backing array.
	if 0 < self.maxBlockActions && self.maxBlockActions < len(windowBlockActions) {
		recent := make([]*BlockAction, self.maxBlockActions)
		copy(recent, windowBlockActions[len(windowBlockActions)-self.maxBlockActions:])
		windowBlockActions = recent
	}
	return windowBlockActions
}

// BlockActionWindowChangeListener
func (self *BlockActionViewController) BlockActionWindowChanged(blockActionWindow *BlockActionWindow) {
	self.setBlockActionWindow(blockActionWindow, true)
}

// Takes the device's block actions, from the listener or from the opening
// read.
func (self *BlockActionViewController) setBlockActionWindow(blockActionWindow *BlockActionWindow, heard bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.blockActionsRead.applies(heard) {
			return
		}
		blockActions := []*BlockAction{}
		if blockActionWindow != nil && blockActionWindow.BlockActions != nil {
			for _, blockAction := range blockActionWindow.BlockActions.getAll() {
				if blockAction != nil {
					blockActions = append(blockActions, blockActionRow(blockAction))
				}
			}
		}
		self.blockActions = self.trimBlockActionsWithLock(blockActions)
	}()
	self.blockActionsChanged()
}

// The split rules activity row for a device's action: a copy, since the
// device's action is shared, with the row's reading set. The offer is for
// traffic the safety rules blocked: everything they keep off the providers with
// the kill switch on, and most refused ports with it off; the rest is routed
// locally already. An action an override decided, or whose hosts an override
// matched, edits that rule from its row instead, and an action with no host
// value has nothing to put in a rule.
func blockActionRow(blockAction *BlockAction) *BlockAction {
	row := *blockAction
	row.SafetyRule = blockAction.IsSecurity()
	listEmpty := func(list *StringList) bool {
		return list == nil || list.Len() == 0
	}
	row.OffersRouteLocal = row.SafetyRule &&
		blockAction.Block &&
		!blockAction.Local &&
		blockAction.RouteLocalOverridable() &&
		blockAction.OverrideId == nil &&
		blockAction.BlockOverride == nil &&
		blockAction.RouteOverride == nil &&
		listEmpty(blockAction.MatchedHosts) &&
		listEmpty(blockAction.MatchedIps) &&
		!(listEmpty(blockAction.Hosts) && listEmpty(blockAction.Ips))
	return &row
}

// BlockStatsChangeListener
func (self *BlockActionViewController) BlockStatsChanged(blockStats *BlockStats) {
	self.setBlockStats(blockStats, true)
}

// Takes the device's block counts, from the listener or from the opening read.
func (self *BlockActionViewController) setBlockStats(blockStats *BlockStats, heard bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.blockStatsRead.applies(heard) {
			return
		}
		self.blockStats = blockStats
	}()
	self.blockActionStatsChanged()
}

// BlockActionOverridesChangeListener.
// recomputes the derived local-override app ids. An app id is included when
// its override routes local, excluded when its override routes remote.
// Emits only when the derived sets actually changed.
func (self *BlockActionViewController) BlockActionOverridesChanged(blockActionOverrides *BlockActionOverrideList) {
	self.setBlockActionOverrides(blockActionOverrides, true)
}

// Takes the device's rules, from the listener or from the opening read.
func (self *BlockActionViewController) setBlockActionOverrides(blockActionOverrides *BlockActionOverrideList, heard bool) {
	included := NewStringList()
	excluded := NewStringList()
	// dedup app ids across overrides, first wins
	seenAppIds := map[string]bool{}
	if blockActionOverrides != nil {
		for _, override := range blockActionOverrides.getAll() {
			if override.RouteOverride == nil || override.AppIds == nil {
				continue
			}
			if override.RouteOverride.Pin && !override.RouteOverride.Local {
				// a pin is exit placement inside the tunnel, never tunnel
				// membership. This must stay identical to
				// DeviceLocal.GetLocalOverrideAppIds's skip -- both derive the
				// same safety-critical set, and a pinned app landing in either
				// platform list is a vpn bypass or an allowlist flip.
				continue
			}
			for _, appId := range override.AppIds.getAll() {
				if seenAppIds[appId] {
					continue
				}
				seenAppIds[appId] = true
				if override.RouteOverride.Local {
					included.Add(appId)
				} else {
					excluded.Add(appId)
				}
			}
		}
	}

	// order-insensitive set comparison. both sides are deduped by construction.
	setEqual := func(a []string, b []string) bool {
		if len(a) != len(b) {
			return false
		}
		values := map[string]bool{}
		for _, v := range a {
			values[v] = true
		}
		for _, v := range b {
			if !values[v] {
				return false
			}
		}
		return true
	}

	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.blockActionOverridesRead.applies(heard) {
			return
		}
		if self.localOverrideAppIds == nil ||
			!setEqual(self.localOverrideAppIds.Included.getAll(), included.getAll()) ||
			!setEqual(self.localOverrideAppIds.Excluded.getAll(), excluded.getAll()) {
			self.localOverrideAppIds = &OverrideLocalAppIds{
				Included: included,
				Excluded: excluded,
			}
			changed = true
		}
	}()
	if changed {
		self.localOverrideAppIdsChanged()
	}
}

// returns a snapshot of the block actions inside the window, oldest first
func (self *BlockActionViewController) GetBlockActions() *BlockActionList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	blockActions := NewBlockActionList()
	blockActions.addAll(self.trimBlockActionsWithLock(self.blockActions)...)
	return blockActions
}

func (self *BlockActionViewController) GetBlockStats() *BlockStats {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.blockStats
}

func (self *BlockActionViewController) GetLocalOverrideAppIds() *OverrideLocalAppIds {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.localOverrideAppIds
}

func (self *BlockActionViewController) SetWindowDurationSeconds(seconds int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.windowDuration = time.Duration(seconds) * time.Second
}

func (self *BlockActionViewController) GetWindowDurationSeconds() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return int(self.windowDuration / time.Second)
}

// SetMaxBlockActions caps how many of the most recent block actions are kept
// (in addition to the time window); older actions beyond the cap are dropped so
// the list can't accumulate unbounded. <= 0 disables the count cap.
func (self *BlockActionViewController) SetMaxBlockActions(maxBlockActions int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.maxBlockActions = maxBlockActions
}

func (self *BlockActionViewController) GetMaxBlockActions() int {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.maxBlockActions
}

func (self *BlockActionViewController) blockActionsChanged() {
	for _, listener := range self.blockActionsListeners.Get() {
		connect.HandleError(func() {
			listener.BlockActionsChanged()
		})
	}
}

func (self *BlockActionViewController) blockActionStatsChanged() {
	for _, listener := range self.blockActionStatsListeners.Get() {
		connect.HandleError(func() {
			listener.BlockActionStatsChanged()
		})
	}
}

func (self *BlockActionViewController) localOverrideAppIdsChanged() {
	for _, listener := range self.localOverrideAppIdsListeners.Get() {
		connect.HandleError(func() {
			listener.LocalOverrideAppIdsChanged()
		})
	}
}

func (self *BlockActionViewController) AddBlockActionsListener(listener BlockActionsListener) Sub {
	callbackId := self.blockActionsListeners.Add(listener)
	return newSub(func() {
		self.blockActionsListeners.Remove(callbackId)
	})
}

func (self *BlockActionViewController) AddBlockActionStatsListener(listener BlockActionStatsListener) Sub {
	callbackId := self.blockActionStatsListeners.Add(listener)
	return newSub(func() {
		self.blockActionStatsListeners.Remove(callbackId)
	})
}

func (self *BlockActionViewController) AddLocalOverrideAppIdsListener(listener LocalOverrideAppIdsListener) Sub {
	callbackId := self.localOverrideAppIdsListeners.Add(listener)
	return newSub(func() {
		self.localOverrideAppIdsListeners.Remove(callbackId)
	})
}

func (self *BlockActionViewController) Start() {}

func (self *BlockActionViewController) Stop() {}

func (self *BlockActionViewController) Close() {
	deviceLog(self.device).Info("[bavc]close")
	self.cancel()
	self.blockActionWindowChangedSub.Close()
	self.blockStatsChangedSub.Close()
	self.blockActionOverridesChangedSub.Close()
}

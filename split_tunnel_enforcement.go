//go:build !ios_extension && !sidecar_page

package sdk

// split_tunnel_enforcement.go -- drives a platform's split tunnel adapter
// (SPLIT-TUNNEL.md, "The adapter"). The platform opens one where it enforces
// app rules (Android's VpnService, Windows' and Linux's daemons, the macOS
// app that configures the transparent proxy), gives it the capabilities and
// its adapter, and applies each plan it is handed. It never derives a set
// itself.
//
// A plan is made from the device's rules and the capabilities whenever either
// changes, and handed to the adapter when it differs from the last one handed,
// or the host rules changed, with the apps whose decision changed
// (SplitTunnelPlan.ChangedAppIds) so the adapter resets their open
// connections. Plans reach the adapter on one goroutine of the controller's,
// in order, never with a lock held; changes that come together may reach it
// as one. Safe for concurrent use.

import (
	"context"
	"sync"

	"github.com/urnetwork/connect"
)

// A platform's enforcement of the split tunnel rules. ApplySplitTunnelPlan
// gets each plan the rules make; it applies the app sets (VpnService
// allowed/disallowed apps, the driver's sets, the slice rules, the proxy's
// list), permits the apps outside the tunnel in its firewall in every state,
// and resets the changed apps' open connections. gomobile and cgo safe.
type SplitTunnelAdapter interface {
	ApplySplitTunnelPlan(plan *SplitTunnelPlan)
}

type SplitTunnelEnforcement struct {
	ctx    context.Context
	cancel context.CancelFunc
	device Device

	overridesSub Sub

	stateLock    sync.Mutex
	capabilities *SplitTunnelCapabilities
	adapter      SplitTunnelAdapter
	overrides    *BlockActionOverrideList
	// a rule changed while the enforcement opens is enforced, not replaced by
	// the rules read just before it
	overridesRead openingRead
	// the last plan handed to the adapter, nil before the first
	applied        *SplitTunnelPlan
	appliedHostKey string
	appliedAdapter SplitTunnelAdapter
	generation     int64
	dirty          chan struct{}
}

func newSplitTunnelEnforcement(ctx context.Context, device Device) *SplitTunnelEnforcement {
	cancelCtx, cancel := context.WithCancel(ctx)
	enforcement := &SplitTunnelEnforcement{
		ctx:          cancelCtx,
		cancel:       cancel,
		device:       device,
		capabilities: NewSplitTunnelCapabilities("", 0),
		overrides:    NewBlockActionOverrideList(),
		dirty:        make(chan struct{}, 1),
	}
	enforcement.overridesSub = device.AddBlockActionOverridesChangeListener(enforcement)
	enforcement.setOverrides(device.GetBlockActionOverrides(), false)
	go connect.HandleError(enforcement.run, cancel)
	return enforcement
}

func (self *SplitTunnelEnforcement) Start() {}

func (self *SplitTunnelEnforcement) Stop() {}

func (self *SplitTunnelEnforcement) Close() {
	self.cancel()
	self.overridesSub.Close()
}

// Sets what the platform can enforce, with the adapter's availability and its
// own app ids. A copy is kept.
func (self *SplitTunnelEnforcement) SetCapabilities(capabilities *SplitTunnelCapabilities) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.capabilities = capabilities.copy()
	}()
	self.markDirty()
}

// Sets the adapter the plans go to; nil stops handing them. A new adapter gets
// the current plan at once.
func (self *SplitTunnelEnforcement) SetAdapter(adapter SplitTunnelAdapter) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.adapter = adapter
	}()
	self.markDirty()
}

// The plan the rules make now. Its generation and changes are those of the
// last plan handed to the adapter when it is the same plan.
func (self *SplitTunnelEnforcement) GetPlan() *SplitTunnelPlan {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	plan := NewSplitTunnelPlan(self.overrides, self.capabilities)
	if self.applied != nil && splitPlanKey(plan) == splitPlanKey(self.applied) {
		return self.applied
	}
	plan.Generation = self.generation
	return plan
}

// BlockActionOverridesChangeListener
func (self *SplitTunnelEnforcement) BlockActionOverridesChanged(overrides *BlockActionOverrideList) {
	self.setOverrides(overrides, true)
}

// Takes the device's rules, from the listener or from the opening read.
func (self *SplitTunnelEnforcement) setOverrides(overrides *BlockActionOverrideList, heard bool) {
	owned := NewBlockActionOverrideList()
	if overrides != nil {
		owned.addAll(overrides.getAll()...)
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.overridesRead.applies(heard) {
			return
		}
		self.overrides = owned
	}()
	self.markDirty()
}

func (self *SplitTunnelEnforcement) markDirty() {
	select {
	case self.dirty <- struct{}{}:
	default:
	}
}

func (self *SplitTunnelEnforcement) run() {
	defer self.cancel()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.dirty:
		}
		adapter, plan := self.nextPlan()
		if adapter != nil && plan != nil {
			connect.HandleError(func() {
				adapter.ApplySplitTunnelPlan(plan)
			})
		}
	}
}

// The plan to hand and its adapter, or nil when there is nothing new for the
// adapter.
func (self *SplitTunnelEnforcement) nextPlan() (SplitTunnelAdapter, *SplitTunnelPlan) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.adapter == nil {
		self.appliedAdapter = nil
		return nil, nil
	}
	plan := NewSplitTunnelPlan(self.overrides, self.capabilities)
	hostKey := splitHostRulesKey(self.overrides)
	newAdapter := self.appliedAdapter != self.adapter
	planChanged := self.applied == nil || splitPlanKey(plan) != splitPlanKey(self.applied)
	hostRulesChanged := self.applied != nil && hostKey != self.appliedHostKey
	if !newAdapter && !planChanged && !hostRulesChanged {
		return nil, nil
	}
	if planChanged || hostRulesChanged {
		self.generation += 1
	}
	plan.Generation = self.generation
	if self.applied != nil {
		plan.ChangedAppIds.addAll(splitPlanChangedAppIds(self.applied, plan)...)
	}
	plan.HostRulesChanged = hostRulesChanged
	self.applied = plan
	self.appliedHostKey = hostKey
	self.appliedAdapter = self.adapter
	return self.adapter, plan
}

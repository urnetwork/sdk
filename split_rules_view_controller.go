//go:build !ios_extension && !sidecar_page

package sdk

// split_rules_view_controller.go -- the split rules screen, its rule editor,
// its presets and the connection inspector's quick actions, in one view
// controller (CODESTYLE, SDK; SPLIT-TUNNEL.md). Every app draws its snapshot
// with its own strings, keyed by the mode, origin, preset and label values
// here, and calls its actions. It replaces each app's own copy: Windows'
// SdkHost CreateSplitRule/CreateTunnelRule/CreateBlockRule and
// ConnectPage::QuickActionFor, Linux's QuickAction.hpp and its sheet filter,
// Android's and Apple's SplitRuleHostInput, Apple's presets.
//
// Host rules are the sdk's on every platform (connect applies them inside the
// tunnel), so every mode is offered everywhere. A rule is written to the
// device one rule at a time (AddBlockActionOverride, which replaces a rule of
// the same id, and RemoveBlockActionOverride), never as a whole list, so a
// DeviceRemote that has not heard the device's list yet adds to it rather
// than replacing it, and rules can be made while disconnected on every
// platform.
//
// The snapshot is built from the device's rules each time they change, and
// reaches the listeners on the device's listener goroutine, never with the
// controller's lock held. Safe for concurrent use.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// What a quick action's press leaves behind (SplitQuickAction.Label), for the
// button's label.
const (
	// a host rule of the inverse polarity would be made
	SplitQuickLabelBlock  = "block"
	SplitQuickLabelAllow  = "allow"
	SplitQuickLabelBypass = "bypass"
	SplitQuickLabelTunnel = "tunnel"
	// the rule in force would be removed
	SplitQuickLabelRemoveBlock  = "remove_block"
	SplitQuickLabelRemoveAllow  = "remove_allow"
	SplitQuickLabelRemoveBypass = "remove_bypass"
	SplitQuickLabelRemoveTunnel = "remove_tunnel"
)

// Which pair of quick actions (RunQuickAction).
const (
	SplitQuickKindBlock = "block"
	SplitQuickKindRoute = "route"
)

// Which note the split rules screen shows about apps (SplitRulesSnapshot.AppsNote).
const (
	// the platform has app rules: the screen links to them
	SplitAppsNoteAppRules = "app_rules"
	// app rules are not possible here (iOS, macOS before 15: per-app VPN is
	// MDM-only): route the sites an app uses, or start from a preset
	SplitAppsNoteHostsOnly = "hosts_only"
)

// One host rule, ready to draw.
type SplitHostRuleRow struct {
	RuleId string
	// the rule's values as they match (CollapseHostNames)
	Hosts *StringList
	// a SplitMode* value
	Mode string
	// a SplitRuleOrigin* value
	Origin string
	// the preset the rule is, "" for none
	PresetId string
	// unix epoch milliseconds, 0 when unknown
	ModifiedTime int64
}

type SplitHostRuleRowList struct {
	exportedList[*SplitHostRuleRow]
}

func NewSplitHostRuleRowList() *SplitHostRuleRowList {
	return &SplitHostRuleRowList{
		exportedList: *newExportedList[*SplitHostRuleRow](),
	}
}

// A preset, ready to draw.
type SplitPresetRow struct {
	PresetId string
	// in English; the apps show their own string for the preset id
	Name      string
	Hosts     *StringList
	SourceUrl string
	// a rule already holds every value
	Applied bool
}

type SplitPresetRowList struct {
	exportedList[*SplitPresetRow]
}

func NewSplitPresetRowList() *SplitPresetRowList {
	return &SplitPresetRowList{
		exportedList: *newExportedList[*SplitPresetRow](),
	}
}

// One readout of the split rules screen.
type SplitRulesSnapshot struct {
	// a later one for each change (CODESTYLE, SDK)
	Version int64
	// the device's rules were read
	Loaded bool
	// the host rules, newest first
	Rules *SplitHostRuleRowList
	// the modes the rule editor offers, in order
	EditorModes *StringList
	Presets     *SplitPresetRowList
	// a rule can be made now: always once loaded, connected or not
	CanCreateRule bool
	// a SplitAppsNote* value
	AppsNote string
	// the rules per mode
	BypassCount int
	TunnelCount int
	PinCount    int
	BlockCount  int
	AllowCount  int
}

// Hears each change of the snapshot.
type SplitRulesListener interface {
	SplitRulesChanged(snapshot *SplitRulesSnapshot)
}

// One quick action of a connection: its state and what a press does.
type SplitQuickAction struct {
	// there is something to rule on, or a rule to remove
	Enabled bool
	// a host rule of this kind covers the connection: a press removes it
	Active bool
	// the rule a press removes, while active
	RuleId string
	// a SplitQuickLabel* value: what a press leaves behind
	Label string
}

// A connection's quick actions (QuickActionsFor).
type SplitQuickActions struct {
	// the values a press rules on: the matched names, the names, the matched
	// addresses, the addresses, in that order (the rule editor's order)
	Hosts *StringList
	Block *SplitQuickAction
	Route *SplitQuickAction
}

// What the rule editor offers for an activity row (EditorChoicesFor).
type SplitEditorChoices struct {
	// the row's values, in the quick actions' order
	Hosts *StringList
	// the "*.<base>" choices beside them (HostWildcardChoices)
	WildcardChoices *StringList
	// the values selected when the editor opens: the names, else the
	// addresses
	Selected *StringList
}

type SplitRulesViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	store  splitRuleStore

	overridesSub Sub

	stateLock     sync.Mutex
	capabilities  *SplitTunnelCapabilities
	overrides     *BlockActionOverrideList
	overridesRead openingRead
	loaded        bool
	snapshot      *SplitRulesSnapshot
	versions      snapshotVersions

	listeners *connect.CallbackList[SplitRulesListener]
}

func newSplitRulesViewController(ctx context.Context, store splitRuleStore) *SplitRulesViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &SplitRulesViewController{
		ctx:          cancelCtx,
		cancel:       cancel,
		store:        store,
		capabilities: NewSplitTunnelCapabilities("", 0),
		overrides:    NewBlockActionOverrideList(),
		listeners:    connect.NewCallbackList[SplitRulesListener](),
	}
	vc.overridesSub = store.AddBlockActionOverridesChangeListener(vc)
	vc.setOverrides(store.GetBlockActionOverrides(), false)
	return vc
}

func (self *SplitRulesViewController) Start() {}

func (self *SplitRulesViewController) Stop() {}

func (self *SplitRulesViewController) Close() {
	self.cancel()
	self.overridesSub.Close()
}

func (self *SplitRulesViewController) AddListener(listener SplitRulesListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *SplitRulesViewController) GetSnapshot() *SplitRulesSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshot
}

// Sets what the platform can enforce (only the apps note reads it here).
func (self *SplitRulesViewController) SetCapabilities(capabilities *SplitTunnelCapabilities) {
	self.update(func() {
		self.capabilities = capabilities.copy()
	})
}

// BlockActionOverridesChangeListener
func (self *SplitRulesViewController) BlockActionOverridesChanged(overrides *BlockActionOverrideList) {
	self.setOverrides(overrides, true)
}

// Takes the rules, from the listener or from the opening read.
func (self *SplitRulesViewController) setOverrides(overrides *BlockActionOverrideList, heard bool) {
	self.update(func() {
		if !self.overridesRead.applies(heard) {
			return
		}
		owned := NewBlockActionOverrideList()
		if overrides != nil {
			owned.addAll(overrides.getAll()...)
		}
		self.overrides = owned
		self.loaded = true
	})
}

func (self *SplitRulesViewController) update(change func()) {
	var snapshot *SplitRulesSnapshot
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		change()
		next := self.snapshotWithLock()
		next.Version = self.versions.of(next)
		if self.snapshot != nil && self.snapshot.Version == next.Version {
			return
		}
		self.snapshot = next
		snapshot = next
	}()
	if snapshot != nil {
		for _, listener := range self.listeners.Get() {
			connect.HandleError(func() {
				listener.SplitRulesChanged(snapshot)
			})
		}
	}
}

// must be called with `stateLock`
func (self *SplitRulesViewController) snapshotWithLock() *SplitRulesSnapshot {
	overrides := self.overrides.getAll()
	snapshot := &SplitRulesSnapshot{
		Loaded:        self.loaded,
		Rules:         NewSplitHostRuleRowList(),
		EditorModes:   NewStringList(),
		Presets:       NewSplitPresetRowList(),
		CanCreateRule: self.loaded,
		AppsNote:      SplitAppsNoteHostsOnly,
	}
	if self.capabilities.HasAppRules() {
		snapshot.AppsNote = SplitAppsNoteAppRules
	}
	snapshot.EditorModes.addAll(SplitModeBypass, SplitModeTunnel, SplitModePin, SplitModeBlock)
	for i := len(overrides) - 1; 0 <= i; i -= 1 {
		override := overrides[i]
		if override == nil || override.OverrideId == nil || override.Hosts == nil || override.Hosts.Len() == 0 {
			continue
		}
		mode := splitHostModeOf(override)
		row := &SplitHostRuleRow{
			RuleId:       override.OverrideId.String(),
			Hosts:        CollapseHostNamesList(override.Hosts),
			Mode:         mode,
			Origin:       override.Origin,
			ModifiedTime: override.ModifiedTime,
		}
		if presetId, ok := strings.CutPrefix(override.Origin, SplitRuleOriginPresetPrefix); ok {
			row.PresetId = presetId
		} else {
			for _, preset := range splitPresets {
				if splitPresetApplied(preset.presetId, []*BlockActionOverride{override}) {
					row.PresetId = preset.presetId
					break
				}
			}
		}
		snapshot.Rules.Add(row)
		switch mode {
		case SplitModeBypass:
			snapshot.BypassCount += 1
		case SplitModeTunnel:
			snapshot.TunnelCount += 1
		case SplitModePin:
			snapshot.PinCount += 1
		case SplitModeBlock:
			snapshot.BlockCount += 1
		case SplitModeAllow:
			snapshot.AllowCount += 1
		}
	}
	for _, preset := range SplitPresets().getAll() {
		snapshot.Presets.Add(&SplitPresetRow{
			PresetId:  preset.PresetId,
			Name:      preset.Name,
			Hosts:     preset.Hosts,
			SourceUrl: preset.SourceUrl,
			Applied:   splitPresetApplied(preset.PresetId, overrides),
		})
	}
	return snapshot
}

// The device's rules as the controller last heard them.
func (self *SplitRulesViewController) currentOverrides() []*BlockActionOverride {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.overrides.getAll())
}

// Checks a typed value for a rule whose other values are `existing`
// (ValidateSplitRuleHost).
func (self *SplitRulesViewController) ValidateHost(raw string, existing *StringList) *SplitHostValidation {
	return ValidateSplitRuleHost(raw, existing)
}

// Which rule decides `host` now, and how (SplitHostDecision): the editor's
// "already bypassed by *.example.com".
func (self *SplitRulesViewController) CheckHost(host string) *SplitHostCheck {
	overrides := NewBlockActionOverrideList()
	overrides.addAll(self.currentOverrides()...)
	return SplitHostDecision(overrides, host)
}

// Makes a host rule of `mode` over `hosts`. Returns its id, "" when there is
// no host value or the mode is not a host mode. Each value must have passed
// ValidateHost; the rest are stored as typed and never match.
func (self *SplitRulesViewController) CreateHostRule(hosts *StringList, mode string) string {
	return self.createHostRule(hosts, mode, SplitRuleOriginUser)
}

func (self *SplitRulesViewController) createHostRule(hosts *StringList, mode string, origin string) string {
	rule := newSplitHostRule(NewId(), hosts, mode, origin, time.Now())
	if rule == nil {
		return ""
	}
	self.store.AddBlockActionOverride(rule)
	return rule.OverrideId.String()
}

// Changes a host rule's values and mode, keeping its id and origin. An empty
// value list removes the rule. False when there is no such host rule or the
// mode is not a host mode.
func (self *SplitRulesViewController) UpdateHostRule(ruleId string, hosts *StringList, mode string) bool {
	ruleId = idTextOf(ruleId)
	existing := self.ruleById(ruleId)
	if existing == nil || SplitRuleKindOf(existing) == SplitRuleKindApp || !isSplitHostMode(mode) {
		return false
	}
	if hosts == nil || hosts.Len() == 0 {
		self.store.RemoveBlockActionOverride(existing.OverrideId)
		return true
	}
	rule := newSplitHostRule(existing.OverrideId, hosts, mode, existing.Origin, time.Now())
	if rule == nil {
		return false
	}
	self.store.AddBlockActionOverride(rule)
	return true
}

// Removes a rule, host or app, by id.
func (self *SplitRulesViewController) RemoveRule(ruleId string) {
	ruleId = idTextOf(ruleId)
	if rule := self.ruleById(ruleId); rule != nil {
		self.store.RemoveBlockActionOverride(rule.OverrideId)
	}
}

// Makes the preset's bypass rule. Returns its id, "" for an unknown preset or
// one already applied.
func (self *SplitRulesViewController) ApplyPreset(presetId string) string {
	presetHosts := splitPresetHosts(presetId)
	if len(presetHosts) == 0 || splitPresetApplied(presetId, self.currentOverrides()) {
		return ""
	}
	hosts := NewStringList()
	hosts.addAll(presetHosts...)
	return self.createHostRule(hosts, SplitModeBypass, SplitRuleOriginPreset(presetId))
}

func (self *SplitRulesViewController) ruleById(ruleId string) *BlockActionOverride {
	for _, override := range self.currentOverrides() {
		if override != nil && override.OverrideId != nil && override.OverrideId.String() == ruleId {
			return override
		}
	}
	return nil
}

// The values a rule made from an activity row names, in order, each once.
func splitActionHosts(action *BlockAction) []string {
	var hosts []string
	seen := map[string]bool{}
	for _, list := range []*StringList{action.MatchedHosts, action.Hosts, action.MatchedIps, action.Ips} {
		if list == nil {
			continue
		}
		for _, value := range list.getAll() {
			if value != "" && !seen[value] {
				seen[value] = true
				hosts = append(hosts, value)
			}
		}
	}
	return hosts
}

// What the rule editor offers for an activity row.
func (self *SplitRulesViewController) EditorChoicesFor(action *BlockAction) *SplitEditorChoices {
	choices := &SplitEditorChoices{
		Hosts:           NewStringList(),
		WildcardChoices: NewStringList(),
		Selected:        NewStringList(),
	}
	if action == nil {
		return choices
	}
	hosts := splitActionHosts(action)
	choices.Hosts.addAll(hosts...)
	choices.WildcardChoices.addAll(HostWildcardChoices(hosts)...)
	var names []string
	for _, host := range hosts {
		if _, err := parseSplitAddrOrPrefix(host); err != nil {
			names = append(names, host)
		}
	}
	if 0 < len(names) {
		choices.Selected.addAll(names...)
	} else {
		choices.Selected.addAll(hosts...)
	}
	return choices
}

// A connection's quick actions, from the rules in force now (never the
// action's own snapshot of the decision, which a rule made afterwards does
// not change): a button is active while a host rule of its kind covers the
// connection, by one of its values or as the rule that decided it, and a press
// then removes that rule; otherwise a press makes the rule of the inverse
// polarity. Windows' ConnectPage::QuickActionFor and Linux's QuickAction.hpp.
func (self *SplitRulesViewController) QuickActionsFor(action *BlockAction) *SplitQuickActions {
	actions := &SplitQuickActions{
		Hosts: NewStringList(),
		Block: &SplitQuickAction{},
		Route: &SplitQuickAction{},
	}
	if action == nil {
		return actions
	}
	hosts := splitActionHosts(action)
	actions.Hosts.addAll(hosts...)
	overrides := self.currentOverrides()
	actions.Block = splitQuickAction(action, hosts, overrides, SplitQuickKindBlock)
	actions.Route = splitQuickAction(action, hosts, overrides, SplitQuickKindRoute)
	return actions
}

func splitQuickAction(action *BlockAction, hosts []string, overrides []*BlockActionOverride, kind string) *SplitQuickAction {
	quickAction := &SplitQuickAction{Enabled: 0 < len(hosts)}
	if kind == SplitQuickKindBlock {
		quickAction.Label = SplitQuickLabelBlock
		if action.Block {
			quickAction.Label = SplitQuickLabelAllow
		}
	} else {
		quickAction.Label = SplitQuickLabelBypass
		if action.Local {
			quickAction.Label = SplitQuickLabelTunnel
		}
	}
	actionOverrideId := ""
	if action.OverrideId != nil {
		actionOverrideId = action.OverrideId.String()
	}
	// the action carries one override id, and the block decision wins it:
	// the id names the route rule only when no block override shared the
	// decision
	idNamesKind := action.BlockOverride != nil
	if kind == SplitQuickKindRoute {
		idNamesKind = action.RouteOverride != nil && action.BlockOverride == nil
	}
	for _, override := range overrides {
		if override == nil || override.OverrideId == nil || override.Hosts == nil || override.Hosts.Len() == 0 {
			continue
		}
		if kind == SplitQuickKindBlock && override.BlockOverride == nil {
			continue
		}
		if kind == SplitQuickKindRoute && override.RouteOverride == nil {
			continue
		}
		ruleId := override.OverrideId.String()
		covers := false
		for _, value := range override.Hosts.getAll() {
			if slices.Contains(hosts, value) {
				covers = true
				break
			}
		}
		decided := idNamesKind && ruleId == actionOverrideId
		if !covers && !decided {
			continue
		}
		quickAction.Active = true
		quickAction.Enabled = true
		quickAction.RuleId = ruleId
		if kind == SplitQuickKindBlock {
			quickAction.Label = SplitQuickLabelRemoveAllow
			if override.BlockOverride.Block {
				quickAction.Label = SplitQuickLabelRemoveBlock
			}
		} else {
			quickAction.Label = SplitQuickLabelRemoveTunnel
			if override.RouteOverride.Local {
				quickAction.Label = SplitQuickLabelRemoveBypass
			}
		}
		return quickAction
	}
	return quickAction
}

// Presses a connection's quick action of `kind` (SplitQuickKind*): removes the
// rule in force, or makes the rule of the inverse polarity (a blocked
// connection an allow, a tunnelled one a block; a bypassed connection a tunnel
// rule, a tunnelled one a bypass). Returns the id of a rule made, for undo;
// "" when it removed one or did nothing.
func (self *SplitRulesViewController) RunQuickAction(action *BlockAction, kind string) string {
	if action == nil {
		return ""
	}
	actions := self.QuickActionsFor(action)
	quickAction := actions.Route
	if kind == SplitQuickKindBlock {
		quickAction = actions.Block
	}
	if !quickAction.Enabled {
		return ""
	}
	if quickAction.Active {
		self.RemoveRule(quickAction.RuleId)
		return ""
	}
	mode := ""
	switch quickAction.Label {
	case SplitQuickLabelBlock:
		mode = SplitModeBlock
	case SplitQuickLabelAllow:
		mode = SplitModeAllow
	case SplitQuickLabelBypass:
		mode = SplitModeBypass
	case SplitQuickLabelTunnel:
		mode = SplitModeTunnel
	default:
		return ""
	}
	return self.createHostRule(actions.Hosts, mode, SplitRuleOriginUser)
}

// The "Route locally" offer of a safety-rule activity row
// (BlockAction.OffersRouteLocal): a bypass rule over the row's values, which
// with the kill switch on routes them outside the tunnel too. Returns its id.
func (self *SplitRulesViewController) RouteLocally(action *BlockAction) string {
	if action == nil {
		return ""
	}
	hosts := NewStringList()
	hosts.addAll(splitActionHosts(action)...)
	return self.createHostRule(hosts, SplitModeBypass, SplitRuleOriginUser)
}

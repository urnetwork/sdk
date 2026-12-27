//go:build !ios_extension && !sidecar_page

package sdk

// app_split_view_controller.go -- the app rules screen in one view controller
// (CODESTYLE, SDK; SPLIT-TUNNEL.md). Android's AppSplitRulesScreen and
// AppSplitRulePolicy (its modes, its partition and "inclusions take
// precedence"), Windows' AppRulesSheet and AppSplitPresentation (its rows and
// its unavailable state) and macOS's Apps section, moved here. The apps draw
// the rows with their own strings and icons, and give it the installed apps
// they list (SetInstalledApps) and what the platform can enforce
// (SetCapabilities).
//
// The modes offered are the platform's (SplitTunnelCapabilities.AppModes):
// Android bypass, include and pin (pin from API 29); Windows and Linux bypass
// and include; macOS 15+ bypass; iOS none, where the screen is not shown. While
// the platform's mechanism is unavailable (Windows' unsigned driver), no rule
// can be added, and a row with a rule offers only its own mode and Default, so
// the rule is kept to apply once it can, or cleared.
//
// A row's rule is written one rule at a time (AddBlockActionOverride, which
// replaces a rule of the same id, and RemoveBlockActionOverride), so a
// DeviceRemote that has not heard the device's list adds to it rather than
// replacing it, and the rules can be changed while disconnected.
//
// The snapshot is built from the device's rules, the capabilities and the
// installed apps each time one changes, and reaches the listeners on the
// caller's goroutine, never with the controller's lock held. Safe for
// concurrent use.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/urnetwork/connect"
)

// An app the platform lists as installed.
type SplitInstalledApp struct {
	// in the platform's identity (SplitTunnelCapabilities.AppIdKind)
	AppId string
	// the name the platform shows
	Name string
}

type SplitInstalledAppList struct {
	exportedList[*SplitInstalledApp]
}

func NewSplitInstalledAppList() *SplitInstalledAppList {
	return &SplitInstalledAppList{
		exportedList: *newExportedList[*SplitInstalledApp](),
	}
}

// One app row, ready to draw.
type SplitAppRow struct {
	AppId string
	// the installed app's name, else the app id
	Name string
	// the platform lists it as installed
	Installed bool
	// a SplitMode* value, SplitModeDefault for no rule
	Mode string
	// the rule's origin: SplitRuleOriginDefault for a built-in default
	Origin string
	// the rule takes effect now: the platform can apply it, and a bypass
	// only while no app is included
	Active bool
	// the modes this row offers besides Default, in order
	Modes *StringList
}

type SplitAppRowList struct {
	exportedList[*SplitAppRow]
}

func NewSplitAppRowList() *SplitAppRowList {
	return &SplitAppRowList{
		exportedList: *newExportedList[*SplitAppRow](),
	}
}

// One readout of the app rules screen.
type AppSplitSnapshot struct {
	// a later one for each change (CODESTYLE, SDK)
	Version int64
	// the device's rules were read
	Loaded bool
	// the platform has app rules: the screen and its Settings row are shown
	Supported bool
	// a SplitAvailability* value and the adapter's reason code
	Availability      string
	UnavailableReason string
	// a new rule can be added: supported and not unavailable
	CanAddRule bool
	// the modes the platform offers, in order
	Modes *StringList
	// the plan's SplitAppMode* value
	AppMode string
	// allowlist mode is in force: "Included apps take precedence: only
	// included apps use the VPN, and bypass rules have no effect"
	IncludeNotice bool
	// an app's child processes or helpers follow its rule
	ChildProcesses bool
	// the apps with a rule first, then the other installed apps, each by
	// name
	Rows *SplitAppRowList
	// the rules per mode, of this platform's apps
	BypassCount  int
	IncludeCount int
	PinCount     int
}

// Hears each change of the snapshot.
type AppSplitListener interface {
	AppSplitChanged(snapshot *AppSplitSnapshot)
}

type AppSplitViewController struct {
	ctx    context.Context
	cancel context.CancelFunc
	store  splitRuleStore

	overridesSub Sub

	stateLock     sync.Mutex
	capabilities  *SplitTunnelCapabilities
	overrides     *BlockActionOverrideList
	overridesRead openingRead
	installedApps []*SplitInstalledApp
	// the platform has listed its installed apps (SetInstalledApps)
	installedListed bool
	loaded          bool
	snapshot        *AppSplitSnapshot
	versions        snapshotVersions

	listeners *connect.CallbackList[AppSplitListener]
}

func newAppSplitViewController(ctx context.Context, store splitRuleStore) *AppSplitViewController {
	cancelCtx, cancel := context.WithCancel(ctx)
	vc := &AppSplitViewController{
		ctx:          cancelCtx,
		cancel:       cancel,
		store:        store,
		capabilities: NewSplitTunnelCapabilities("", 0),
		overrides:    NewBlockActionOverrideList(),
		listeners:    connect.NewCallbackList[AppSplitListener](),
	}
	vc.overridesSub = store.AddBlockActionOverridesChangeListener(vc)
	vc.setOverrides(store.GetBlockActionOverrides(), false)
	return vc
}

func (self *AppSplitViewController) Start() {}

func (self *AppSplitViewController) Stop() {}

func (self *AppSplitViewController) Close() {
	self.cancel()
	self.overridesSub.Close()
}

func (self *AppSplitViewController) AddListener(listener AppSplitListener) Sub {
	callbackId := self.listeners.Add(listener)
	return newSub(func() {
		self.listeners.Remove(callbackId)
	})
}

func (self *AppSplitViewController) GetSnapshot() *AppSplitSnapshot {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.snapshot
}

// Sets what the platform can enforce, with the adapter's availability and its
// own app ids. A copy is kept.
func (self *AppSplitViewController) SetCapabilities(capabilities *SplitTunnelCapabilities) {
	self.update(func() {
		self.capabilities = capabilities.copy()
	})
}

// Sets the apps the platform lists as installed. A copy is kept.
func (self *AppSplitViewController) SetInstalledApps(apps *SplitInstalledAppList) {
	self.update(func() {
		self.installedApps = nil
		self.installedListed = apps != nil
		if apps != nil {
			for _, app := range apps.getAll() {
				if app != nil && app.AppId != "" {
					installed := *app
					self.installedApps = append(self.installedApps, &installed)
				}
			}
		}
	})
}

// BlockActionOverridesChangeListener
func (self *AppSplitViewController) BlockActionOverridesChanged(overrides *BlockActionOverrideList) {
	self.setOverrides(overrides, true)
}

// Takes the rules, from the listener or from the opening read.
func (self *AppSplitViewController) setOverrides(overrides *BlockActionOverrideList, heard bool) {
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

func (self *AppSplitViewController) update(change func()) {
	var snapshot *AppSplitSnapshot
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
				listener.AppSplitChanged(snapshot)
			})
		}
	}
}

// must be called with `stateLock`
func (self *AppSplitViewController) snapshotWithLock() *AppSplitSnapshot {
	capabilities := self.capabilities
	plan := NewSplitTunnelPlan(self.overrides, capabilities)
	snapshot := &AppSplitSnapshot{
		Loaded:            self.loaded,
		Supported:         capabilities.HasAppRules(),
		Availability:      capabilities.AppSplitAvailability,
		UnavailableReason: capabilities.AppSplitUnavailableReason,
		CanAddRule:        self.loaded && capabilities.AppRulesAvailable(),
		Modes:             capabilities.AppModes(),
		AppMode:           plan.AppMode,
		IncludeNotice:     plan.AppMode == SplitAppModeAllowlist,
		ChildProcesses:    capabilities.AppChildProcesses,
		Rows:              NewSplitAppRowList(),
	}
	if !snapshot.Supported {
		return snapshot
	}

	installedNames := map[string]string{}
	for _, app := range self.installedApps {
		installedNames[splitAppIdKey(capabilities.AppIdKind, app.AppId)] = app.Name
	}

	var ruled []*SplitAppRow
	ruledKeys := map[string]bool{}
	for _, decision := range splitAppDecisions(self.overrides, capabilities) {
		key := splitAppIdKey(capabilities.AppIdKind, decision.appId)
		ruledKeys[key] = true
		name, installed := installedNames[key]
		if !installed && self.installedListed && decision.origin == SplitRuleOriginDefault {
			// a built-in default for an app this device does not have: no row,
			// so no platform filters the defaults itself. The rule is kept,
			// and its row comes back when the app is installed. A user's rule
			// for an app since removed keeps its row, so it can be cleared
			continue
		}
		if !installed || name == "" {
			name = decision.appId
		}
		row := &SplitAppRow{
			AppId:     decision.appId,
			Name:      name,
			Installed: installed,
			Mode:      decision.mode,
			Origin:    decision.origin,
			Active:    splitAppRuleActive(plan, capabilities, decision),
			Modes:     self.rowModesWithLock(decision.mode),
		}
		ruled = append(ruled, row)
		switch decision.mode {
		case SplitModeBypass:
			snapshot.BypassCount += 1
		case SplitModeInclude:
			snapshot.IncludeCount += 1
		case SplitModePin:
			snapshot.PinCount += 1
		}
	}
	var others []*SplitAppRow
	for _, app := range self.installedApps {
		key := splitAppIdKey(capabilities.AppIdKind, app.AppId)
		if ruledKeys[key] || capabilities.isSelf(app.AppId) {
			continue
		}
		ruledKeys[key] = true
		name := app.Name
		if name == "" {
			name = app.AppId
		}
		others = append(others, &SplitAppRow{
			AppId:     app.AppId,
			Name:      name,
			Installed: true,
			Mode:      SplitModeDefault,
			Modes:     self.rowModesWithLock(SplitModeDefault),
		})
	}
	byName := func(a *SplitAppRow, b *SplitAppRow) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.AppId, b.AppId)
	}
	slices.SortStableFunc(ruled, byName)
	slices.SortStableFunc(others, byName)
	snapshot.Rows.addAll(ruled...)
	snapshot.Rows.addAll(others...)
	return snapshot
}

// The modes a row offers besides Default: the platform's while rules can be
// added; while unavailable, only the row's own mode, so it can be kept or
// cleared (Windows' RowControlsFor).
// must be called with `stateLock`
func (self *AppSplitViewController) rowModesWithLock(mode string) *StringList {
	if self.capabilities.AppRulesAvailable() {
		return self.capabilities.AppModes()
	}
	modes := NewStringList()
	if mode != SplitModeDefault {
		modes.Add(mode)
	}
	return modes
}

// Whether a rule takes effect: the platform can apply its mode now, and a
// bypass only while no app is included (inclusions take precedence).
func splitAppRuleActive(plan *SplitTunnelPlan, capabilities *SplitTunnelCapabilities, decision *splitAppDecision) bool {
	if !capabilities.AppRulesAvailable() || !capabilities.appModeOffered(decision.mode) {
		return false
	}
	if decision.mode == SplitModeBypass {
		return plan.AppMode == SplitAppModeDenylist
	}
	return true
}

// Sets an app's mode (a SplitMode* value; SplitModeDefault removes its rule).
// The app's existing rule keeps its id and takes the new mode, as a user rule;
// a rule naming other apps too keeps them. False when the mode is not one this
// row offers.
func (self *AppSplitViewController) SetAppMode(appId string, mode string) bool {
	appId = strings.TrimSpace(appId)
	if appId == "" {
		return false
	}
	var capabilities *SplitTunnelCapabilities
	var overrides []*BlockActionOverride
	var currentMode string
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		capabilities = self.capabilities
		overrides = slices.Clone(self.overrides.getAll())
		currentMode = SplitModeDefault
		for _, decision := range splitAppDecisions(self.overrides, capabilities) {
			if SplitAppIdMatches(capabilities.AppIdKind, decision.appId, appId) {
				currentMode = decision.mode
				break
			}
		}
	}()
	if capabilities.isSelf(appId) {
		return false
	}
	if mode != SplitModeDefault {
		offered := false
		if capabilities.AppRulesAvailable() {
			offered = capabilities.appModeOffered(mode)
		} else {
			offered = mode == currentMode
		}
		if !offered {
			return false
		}
	}

	// every rule naming the app: the first keeps its id with the new mode,
	// the app leaves the others
	var keepId *Id
	for _, override := range overrides {
		if override == nil || override.OverrideId == nil || override.AppIds == nil ||
			!capabilities.ownsAppIdKind(override.AppIdKind) {
			continue
		}
		var rest []string
		named := false
		for _, ruleAppId := range override.AppIds.getAll() {
			if SplitAppIdMatches(capabilities.AppIdKind, ruleAppId, appId) {
				named = true
			} else {
				rest = append(rest, ruleAppId)
			}
		}
		if !named {
			continue
		}
		if keepId == nil && len(rest) == 0 && (override.Hosts == nil || override.Hosts.Len() == 0) {
			keepId = override.OverrideId
			continue
		}
		if len(rest) == 0 && (override.Hosts == nil || override.Hosts.Len() == 0) {
			self.store.RemoveBlockActionOverride(override.OverrideId)
			continue
		}
		remaining := *override
		remaining.AppIds = NewStringList()
		remaining.AppIds.addAll(rest...)
		self.store.AddBlockActionOverride(&remaining)
	}

	if mode == SplitModeDefault {
		if keepId != nil {
			self.store.RemoveBlockActionOverride(keepId)
		}
		return true
	}
	if keepId == nil {
		keepId = NewId()
	}
	rule := newSplitAppRule(keepId, appId, capabilities.AppIdKind, mode, SplitRuleOriginUser, time.Now())
	if rule == nil {
		return false
	}
	self.store.AddBlockActionOverride(rule)
	return true
}

//go:build !ios_extension

package sdk

// The split tunnel view controllers', enforcement's and device's tests
// (SPLIT-TUNNEL.md, "Tests"), each naming the platform behaviour it pins, on a
// real DeviceLocal, which tells its rule changes synchronously.

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"
)

func testingSplitDevice(t *testing.T) *DeviceLocal {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	device, err := testing_newViewControllerDevice(t, ctx)
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	t.Cleanup(device.Close)
	return device
}

func testingSplitAction(block bool, local bool, hosts []string, ips []string) *BlockAction {
	return &BlockAction{
		BlockActionId: NewId(),
		Hosts:         testingSplitList(hosts...),
		Ips:           testingSplitList(ips...),
		MatchedHosts:  NewStringList(),
		MatchedIps:    NewStringList(),
		Block:         block,
		Local:         local,
	}
}

// Windows: the connection inspector's Block/Allow pair, from an activity row.
// A tunnelled connection's press blocks its hosts; the button then shows the
// rule in force and a press removes it; a connection the policy blocked gets
// an allow (the countermand). The state comes from the rules, not the row.
func TestSplitTunnelWindowsBlockAndAllowFromActivity(t *testing.T) {
	device := testingSplitDevice(t)
	vc := device.OpenSplitRulesViewController()
	defer device.CloseViewController(vc)

	tunnelled := testingSplitAction(false, false, []string{"app.example.com"}, []string{"192.0.2.20"})
	actions := vc.QuickActionsFor(tunnelled)
	if !actions.Block.Enabled || actions.Block.Active || actions.Block.Label != SplitQuickLabelBlock {
		t.Fatalf("block action = %+v", actions.Block)
	}
	if got := testingSplitStrings(actions.Hosts); !reflect.DeepEqual(got, []string{"app.example.com", "192.0.2.20"}) {
		t.Fatalf("hosts = %v", got)
	}
	ruleId := vc.RunQuickAction(tunnelled, SplitQuickKindBlock)
	if ruleId == "" {
		t.Fatal("no rule made")
	}
	if check := vc.CheckHost("app.example.com"); check.Mode != SplitModeBlock || check.RuleId != ruleId {
		t.Fatalf("after block = %+v", check)
	}
	actions = vc.QuickActionsFor(tunnelled)
	if !actions.Block.Active || actions.Block.RuleId != ruleId || actions.Block.Label != SplitQuickLabelRemoveBlock {
		t.Fatalf("block action in force = %+v", actions.Block)
	}
	if vc.RunQuickAction(tunnelled, SplitQuickKindBlock) != "" || vc.GetSnapshot().Rules.Len() != 0 {
		t.Fatal("the second press did not remove the rule")
	}

	blocked := testingSplitAction(true, false, []string{"ads.example.com"}, nil)
	if label := vc.QuickActionsFor(blocked).Block.Label; label != SplitQuickLabelAllow {
		t.Fatalf("a blocked connection's label = %q", label)
	}
	vc.RunQuickAction(blocked, SplitQuickKindBlock)
	snapshot := vc.GetSnapshot()
	if snapshot.Rules.Len() != 1 || snapshot.Rules.Get(0).Mode != SplitModeAllow || snapshot.AllowCount != 1 {
		t.Fatalf("rules after allow = %+v", snapshot.Rules.Get(0))
	}
}

// Linux: rules typed or picked from activity. The editor offers the row's
// values, the "*.<base>" choices and the names selected; the Bypass/Use tunnel
// pair makes a bypass for a tunnelled connection and a tunnel rule for a
// bypassed one.
func TestSplitTunnelLinuxActivityAndTypedHostRules(t *testing.T) {
	device := testingSplitDevice(t)
	vc := device.OpenSplitRulesViewController()
	defer device.CloseViewController(vc)

	action := testingSplitAction(false, false, []string{"cdn.video.example.com"}, []string{"198.51.100.4"})
	choices := vc.EditorChoicesFor(action)
	if got := testingSplitStrings(choices.WildcardChoices); !reflect.DeepEqual(got, []string{"*.example.com"}) {
		t.Fatalf("wildcard choices = %v", got)
	}
	if got := testingSplitStrings(choices.Selected); !reflect.DeepEqual(got, []string{"cdn.video.example.com"}) {
		t.Fatalf("selected = %v", got)
	}
	if label := vc.QuickActionsFor(action).Route.Label; label != SplitQuickLabelBypass {
		t.Fatalf("a tunnelled connection's route label = %q", label)
	}
	bypassId := vc.RunQuickAction(action, SplitQuickKindRoute)
	if check := vc.CheckHost("cdn.video.example.com"); check.Mode != SplitModeBypass || check.RuleId != bypassId || !check.Allowed {
		t.Fatalf("after bypass = %+v", check)
	}
	bypassed := testingSplitAction(false, true, []string{"login.example.org"}, nil)
	if label := vc.QuickActionsFor(bypassed).Route.Label; label != SplitQuickLabelTunnel {
		t.Fatalf("a bypassed connection's route label = %q", label)
	}

	typed := ValidateSplitRuleHost(" *.Example.NET ", nil)
	if !typed.Accepted {
		t.Fatalf("typed = %+v", typed)
	}
	typedId := vc.CreateHostRule(testingSplitList(typed.Normalized), SplitModeTunnel)
	if check := vc.CheckHost("a.example.net"); check.Mode != SplitModeTunnel || check.RuleId != typedId {
		t.Fatalf("typed rule = %+v", check)
	}
	if !vc.UpdateHostRule(typedId, testingSplitList("*.example.net", "203.0.113.0/24"), SplitModePin) {
		t.Fatal("update refused")
	}
	if check := vc.CheckHost("203.0.113.9"); check.Mode != SplitModePin || check.RuleId != typedId {
		t.Fatalf("updated rule = %+v", check)
	}
	if vc.CreateHostRule(testingSplitList("example.net"), SplitModeInclude) != "" {
		t.Fatal("a host rule took an app mode")
	}
}

// macOS: host Bypass, Use tunnel and Keep on one exit, and the Teams and Meet
// presets as bypass rules (Apple's, now every app's), each applied once.
func TestSplitTunnelMacosHostModesAndPresets(t *testing.T) {
	device := testingSplitDevice(t)
	vc := device.OpenSplitRulesViewController()
	defer device.CloseViewController(vc)
	vc.SetCapabilities(NewSplitTunnelCapabilities(SplitPlatformMacos, 15))

	snapshot := vc.GetSnapshot()
	if got := testingSplitStrings(snapshot.EditorModes); !reflect.DeepEqual(got, []string{SplitModeBypass, SplitModeTunnel, SplitModePin, SplitModeBlock}) {
		t.Fatalf("editor modes = %v", got)
	}
	if snapshot.AppsNote != SplitAppsNoteAppRules {
		t.Fatalf("apps note = %q", snapshot.AppsNote)
	}
	for _, mode := range []string{SplitModeBypass, SplitModeTunnel, SplitModePin} {
		if vc.CreateHostRule(testingSplitList(mode+".example.com"), mode) == "" {
			t.Fatalf("no %s rule", mode)
		}
	}
	teamsId := vc.ApplyPreset(SplitPresetMicrosoftTeams)
	if teamsId == "" || vc.ApplyPreset(SplitPresetMicrosoftTeams) != "" {
		t.Fatal("the Teams preset applied never, or twice")
	}
	if vc.ApplyPreset(SplitPresetGoogleMeet) == "" {
		t.Fatal("the Meet preset did not apply")
	}
	snapshot = vc.GetSnapshot()
	if snapshot.BypassCount != 3 || snapshot.TunnelCount != 1 || snapshot.PinCount != 1 {
		t.Fatalf("counts = %d %d %d", snapshot.BypassCount, snapshot.TunnelCount, snapshot.PinCount)
	}
	teams := snapshot.Rules.Get(1)
	if teams.RuleId != teamsId || teams.PresetId != SplitPresetMicrosoftTeams || teams.Origin != SplitRuleOriginPreset(SplitPresetMicrosoftTeams) {
		t.Fatalf("the Teams row = %+v", teams)
	}
	for _, preset := range snapshot.Presets.getAll() {
		if !preset.Applied {
			t.Fatalf("preset %s not marked applied", preset.PresetId)
		}
	}
	if mode := vc.CheckHost("52.113.0.9").Mode; mode != SplitModeBypass {
		t.Fatalf("a Teams media address = %q", mode)
	}
}

// Every platform: the app rules screen offers only what the platform can
// enforce, from the capabilities alone: Android and Windows bypass, include
// and pin; Linux bypass and include; macOS 15 bypass; iOS no screen.
func TestSplitTunnelViewControllerOptionsPerCapabilities(t *testing.T) {
	device := testingSplitDevice(t)
	for _, c := range []struct {
		platform  string
		version   int
		supported bool
		modes     []string
	}{
		{SplitPlatformAndroid, 33, true, []string{SplitModeBypass, SplitModeInclude, SplitModePin}},
		{SplitPlatformAndroid, 28, true, []string{SplitModeBypass, SplitModeInclude}},
		{SplitPlatformWindows, 10, true, []string{SplitModeBypass, SplitModeInclude, SplitModePin}},
		{SplitPlatformLinux, 0, true, []string{SplitModeBypass, SplitModeInclude}},
		{SplitPlatformMacos, 15, true, []string{SplitModeBypass}},
		{SplitPlatformMacos, 14, false, nil},
		{SplitPlatformIos, 18, false, nil},
	} {
		vc := device.OpenAppSplitViewController()
		vc.SetCapabilities(NewSplitTunnelCapabilities(c.platform, c.version))
		snapshot := vc.GetSnapshot()
		if snapshot.Supported != c.supported || !reflect.DeepEqual(testingSplitStrings(snapshot.Modes), c.modes) {
			t.Errorf("%s %d: supported %t modes %v", c.platform, c.version, snapshot.Supported, testingSplitStrings(snapshot.Modes))
		}
		if !c.supported && snapshot.Rows.Len() != 0 {
			t.Errorf("%s %d: rows on a platform with no app rules", c.platform, c.version)
		}
		rules := device.OpenSplitRulesViewController()
		rules.SetCapabilities(NewSplitTunnelCapabilities(c.platform, c.version))
		wantNote := SplitAppsNoteHostsOnly
		if c.supported {
			wantNote = SplitAppsNoteAppRules
		}
		if note := rules.GetSnapshot().AppsNote; note != wantNote {
			t.Errorf("%s %d: apps note %q", c.platform, c.version, note)
		}
		device.CloseViewController(rules)
		device.CloseViewController(vc)
	}
}

// Windows: app pin (owner 2026-12-21), now that the service's flow-owner
// lookup names each new flow's process at its first packet. A pin rule puts
// the exe in the plan's pinned apps without changing the app mode (a pin is
// placement, not membership), and, like bypass and include, pin is offered
// only while the split-tunnel driver loads: unavailable, no pin can be set
// and a kept pin rule shows inactive. Before, Windows offered no pin and its
// plan named no pinned app.
func TestSplitTunnelWindowsAppPinWhileTheDriverLoads(t *testing.T) {
	game := `C:\Apps\Game\game.exe`
	chat := `C:\Apps\Chat\chat.exe`
	capabilities := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	if !capabilities.AppPin {
		t.Fatal("windows offers no app pin")
	}
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule(game, SplitAppIdKindWindowsExePath, SplitModePin),
	), capabilities)
	if got := testingSplitStrings(plan.PinnedAppIds); !reflect.DeepEqual(got, []string{game}) {
		t.Fatalf("pinned apps = %v, want the pinned exe", got)
	}
	if plan.AppMode != SplitAppModeNone || SplitTunnelAppOutside(plan, game) {
		t.Fatalf("a pin changed membership: app mode %q, outside %t", plan.AppMode, SplitTunnelAppOutside(plan, game))
	}

	device := testingSplitDevice(t)
	vc := device.OpenAppSplitViewController()
	defer device.CloseViewController(vc)
	available := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	available.AppSplitAvailability = SplitAvailabilityAvailable
	vc.SetCapabilities(available)
	if !vc.SetAppMode(game, SplitModePin) {
		t.Fatal("the driver loads and the app screen refuses a pin")
	}
	rowOf := func(appId string) *SplitAppRow {
		for _, row := range vc.GetSnapshot().Rows.getAll() {
			if SplitAppIdMatches(SplitAppIdKindWindowsExePath, row.AppId, appId) {
				return row
			}
		}
		return nil
	}
	if row := rowOf(game); row == nil || row.Mode != SplitModePin || !row.Active {
		t.Fatalf("the pinned exe's row = %+v", row)
	}

	unavailable := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	unavailable.AppSplitAvailability = SplitAvailabilityUnavailable
	unavailable.AppSplitUnavailableReason = "not_signed"
	vc.SetCapabilities(unavailable)
	if vc.SetAppMode(chat, SplitModePin) {
		t.Fatal("a pin was set with no driver")
	}
	if vc.GetSnapshot().CanAddRule {
		t.Fatal("rules can be added with no driver")
	}
	if row := rowOf(game); row == nil || row.Mode != SplitModePin || row.Active {
		t.Fatalf("with no driver the kept pin row = %+v, want kept and inactive", row)
	}
}

// Android: the app rules screen. Rows list the ruled apps first, then the
// installed apps, by name; the built-in exclusions show as default bypass
// rows; an include turns on "inclusions take precedence", which makes the
// bypass rows inactive; the app's own package is never a row.
func TestSplitTunnelAndroidAppRulesScreen(t *testing.T) {
	device := testingSplitDevice(t)
	device.SetBlockActionOverrides(testingSplitOverrides(
		newSplitAppRule(NewId(), "com.discord", SplitAppIdKindAndroidPackage, SplitModeBypass, SplitRuleOriginDefault, time.Now()),
	))
	vc := device.OpenAppSplitViewController()
	defer device.CloseViewController(vc)
	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	capabilities.SelfAppIds.Add("com.bringyour.network")
	vc.SetCapabilities(capabilities)
	installed := NewSplitInstalledAppList()
	for _, app := range [][2]string{{"com.example.zeta", "Zeta"}, {"com.example.alpha", "alpha"}, {"com.discord", "Discord"}, {"com.bringyour.network", "URnetwork"}} {
		installed.Add(&SplitInstalledApp{AppId: app[0], Name: app[1]})
	}
	vc.SetInstalledApps(installed)

	rows := vc.GetSnapshot().Rows.getAll()
	var order []string
	for _, row := range rows {
		order = append(order, row.AppId)
	}
	if !reflect.DeepEqual(order, []string{"com.discord", "com.example.alpha", "com.example.zeta"}) {
		t.Fatalf("rows = %v", order)
	}
	if rows[0].Mode != SplitModeBypass || rows[0].Origin != SplitRuleOriginDefault || !rows[0].Active || rows[0].Name != "Discord" {
		t.Fatalf("the default row = %+v", rows[0])
	}

	if !vc.SetAppMode("com.example.zeta", SplitModeInclude) {
		t.Fatal("include refused")
	}
	snapshot := vc.GetSnapshot()
	if !snapshot.IncludeNotice || snapshot.AppMode != SplitAppModeAllowlist {
		t.Fatalf("include notice %t mode %s", snapshot.IncludeNotice, snapshot.AppMode)
	}
	if discord := snapshot.Rows.Get(0); discord.AppId != "com.discord" || discord.Active {
		t.Fatalf("a bypass row while an app is included = %+v", discord)
	}
	if !vc.SetAppMode("com.example.zeta", SplitModePin) {
		t.Fatal("pin refused")
	}
	if snapshot := vc.GetSnapshot(); snapshot.AppMode != SplitAppModeDenylist || snapshot.PinCount != 1 {
		t.Fatalf("after pin: mode %s pins %d", snapshot.AppMode, snapshot.PinCount)
	}
	if !vc.SetAppMode("com.example.zeta", SplitModeDefault) || vc.GetSnapshot().PinCount != 0 {
		t.Fatal("default did not remove the rule")
	}
	if vc.SetAppMode("com.bringyour.network", SplitModeBypass) {
		t.Fatal("a rule for the app itself")
	}
	if len(device.GetBlockActionOverrides().getAll()) != 1 {
		t.Fatal("a mode change left a second rule for an app")
	}
}

// Windows: while the split tunnel driver is unavailable (unsigned), no app
// rule can be added, and a row with a rule offers only its own mode, so the
// rule is kept to apply once the driver loads, or cleared.
func TestSplitTunnelWindowsUnavailableKeepsRules(t *testing.T) {
	device := testingSplitDevice(t)
	game := `C:\Apps\Game\game.exe`
	device.SetBlockActionOverrides(testingSplitOverrides(NewSplitAppRule(game, SplitAppIdKindWindowsExePath, SplitModeBypass)))
	vc := device.OpenAppSplitViewController()
	defer device.CloseViewController(vc)
	capabilities := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	capabilities.AppSplitAvailability = SplitAvailabilityUnavailable
	capabilities.AppSplitUnavailableReason = "not_signed"
	vc.SetCapabilities(capabilities)
	installed := NewSplitInstalledAppList()
	installed.Add(&SplitInstalledApp{AppId: `C:\Apps\Chat\chat.exe`, Name: "Chat"})
	installed.Add(&SplitInstalledApp{AppId: game, Name: "Game"})
	vc.SetInstalledApps(installed)

	snapshot := vc.GetSnapshot()
	if snapshot.CanAddRule || snapshot.UnavailableReason != "not_signed" {
		t.Fatalf("unavailable snapshot = %+v", snapshot)
	}
	gameRow := snapshot.Rows.Get(0)
	if gameRow.AppId != game || gameRow.Active || !reflect.DeepEqual(testingSplitStrings(gameRow.Modes), []string{SplitModeBypass}) {
		t.Fatalf("the ruled row = %+v %v", gameRow, testingSplitStrings(gameRow.Modes))
	}
	if snapshot.Rows.Get(1).Modes.Len() != 0 {
		t.Fatal("an app with no rule offers a mode")
	}
	if vc.SetAppMode(`C:\Apps\Chat\chat.exe`, SplitModeBypass) || vc.SetAppMode(game, SplitModeInclude) {
		t.Fatal("a rule was added while unavailable")
	}
	if !vc.SetAppMode(game, SplitModeDefault) || device.GetBlockActionOverrides().Len() != 0 {
		t.Fatal("a rule could not be cleared while unavailable")
	}
}

// Android: the device hands connect the flow owner lookup only while an app
// is pinned (Android installed its own only then; now the device does it for
// every platform), and again when the pinned apps change.
func TestSplitTunnelAndroidPinLookupInstalledOnlyWhilePinned(t *testing.T) {
	device := testingSplitDevice(t)
	platform := &testingSplitFlowOwnerLookup{answer: "com.example.pin"}
	device.SetFlowOwnerLookup(platform)
	installed := func() FlowOwnerLookup {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return pinnedOnlyFlowOwnerLookup(device.flowOwnerLookup, device.flowOwnerPinnedAppIds)
	}
	if installed() != nil {
		t.Fatal("a lookup with no app pinned")
	}
	pin := NewSplitAppRule("com.example.pin", SplitAppIdKindAndroidPackage, SplitModePin)
	device.AddBlockActionOverride(pin)
	lookup := installed()
	if lookup == nil || lookup.PinnedFlowAppId(4, 6, "192.0.2.1", 1, "198.51.100.1", 443) != "com.example.pin" {
		t.Fatal("no lookup for the pinned app")
	}
	platform.answer = "com.example.other"
	if lookup.PinnedFlowAppId(4, 6, "192.0.2.1", 2, "198.51.100.1", 443) != "" {
		t.Fatal("an unpinned app's flow was pinned")
	}
	device.RemoveBlockActionOverride(pin.OverrideId)
	if installed() != nil {
		t.Fatal("the lookup stayed after the pin was removed")
	}
}

type testingSplitAdapter struct {
	plans chan *SplitTunnelPlan
}

func (self *testingSplitAdapter) ApplySplitTunnelPlan(plan *SplitTunnelPlan) {
	self.plans <- plan
}

func (self *testingSplitAdapter) next(t *testing.T) *SplitTunnelPlan {
	t.Helper()
	select {
	case plan := <-self.plans:
		return plan
	case <-time.After(10 * time.Second):
		t.Fatal("no plan reached the adapter")
		return nil
	}
}

// Every platform: rule changes reach connections already open. The adapter
// gets a new plan at each change that names the apps whose decision changed,
// so it resets their open sockets (a driver redirects new sockets only), and
// says when the host rules changed; a change that changes nothing hands
// nothing.
func TestSplitTunnelRuleChangesReachOpenConnections(t *testing.T) {
	device := testingSplitDevice(t)
	enforcement := device.OpenSplitTunnelEnforcement()
	defer device.CloseViewController(enforcement)
	enforcement.SetCapabilities(NewSplitTunnelCapabilities(SplitPlatformWindows, 10))
	adapter := &testingSplitAdapter{plans: make(chan *SplitTunnelPlan, 8)}
	enforcement.SetAdapter(adapter)

	first := adapter.next(t)
	if first.AppMode != SplitAppModeNone {
		t.Fatalf("first plan = %+v", first)
	}
	chat := `C:\Apps\Chat\chat.exe`
	device.AddBlockActionOverride(NewSplitAppRule(chat, SplitAppIdKindWindowsExePath, SplitModeBypass))
	second := adapter.next(t)
	if second.Generation <= first.Generation || second.AppMode != SplitAppModeDenylist ||
		!reflect.DeepEqual(testingSplitStrings(second.ChangedAppIds), []string{chat}) {
		t.Fatalf("second plan = gen %d mode %s changed %v", second.Generation, second.AppMode, testingSplitStrings(second.ChangedAppIds))
	}
	device.AddBlockActionOverride(NewSplitHostRule(testingSplitList("example.com"), SplitModeBypass))
	third := adapter.next(t)
	if !third.HostRulesChanged || third.ChangedAppIds.Len() != 0 || third.Generation <= second.Generation {
		t.Fatalf("third plan = %+v", third)
	}
	if enforcement.GetPlan().Generation != third.Generation {
		t.Fatal("GetPlan is not the plan handed")
	}
	enforcement.SetCapabilities(NewSplitTunnelCapabilities(SplitPlatformWindows, 10))
	select {
	case plan := <-adapter.plans:
		t.Fatalf("an unchanged plan was handed again: %+v", plan)
	case <-time.After(200 * time.Millisecond):
	}
}

// Every platform: the snapshots carry a version that moves with every change,
// a list change alone included (CODESTYLE, SDK), and a listener hears each.
func TestSplitTunnelSnapshotsVersionEveryChange(t *testing.T) {
	device := testingSplitDevice(t)
	vc := device.OpenSplitRulesViewController()
	defer device.CloseViewController(vc)
	listener := &testingSplitRulesListener{}
	sub := vc.AddListener(listener)
	defer sub.Close()
	before := vc.GetSnapshot().Version
	ruleId := vc.CreateHostRule(testingSplitList("a.example.com"), SplitModeBypass)
	afterCreate := vc.GetSnapshot().Version
	vc.UpdateHostRule(ruleId, testingSplitList("b.example.com"), SplitModeBypass)
	afterUpdate := vc.GetSnapshot().Version
	if !(before < afterCreate && afterCreate < afterUpdate) {
		t.Fatalf("versions %d %d %d", before, afterCreate, afterUpdate)
	}
	if listener.count() < 2 {
		t.Fatalf("the listener heard %d changes", listener.count())
	}
}

type testingSplitRulesListener struct {
	lock    sync.Mutex
	changes int
}

func (self *testingSplitRulesListener) SplitRulesChanged(snapshot *SplitRulesSnapshot) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.changes += 1
}

func (self *testingSplitRulesListener) count() int {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.changes
}

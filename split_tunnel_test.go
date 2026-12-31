package sdk

// The shared split tunnel model's tests (SPLIT-TUNNEL.md, "Tests"). Each test
// names the platform behaviour it pins, run through the shared functions with
// that platform's capabilities. Synthetic app ids, RFC documentation
// addresses and .example hosts only.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

func testingSplitStrings(list *StringList) []string {
	if list == nil {
		return nil
	}
	return slices.Clone(list.getAll())
}

func testingSplitList(values ...string) *StringList {
	list := NewStringList()
	list.addAll(values...)
	return list
}

func testingSplitOverrides(overrides ...*BlockActionOverride) *BlockActionOverrideList {
	list := NewBlockActionOverrideList()
	list.addAll(overrides...)
	return list
}

func testingSplitAppRule(appId string, local bool, pin bool) *BlockActionOverride {
	return &BlockActionOverride{
		OverrideId:    NewId(),
		AppIds:        testingSplitList(appId),
		RouteOverride: &RouteOverride{Local: local, Pin: pin},
	}
}

// Windows: an included exe takes the tunnel to allowlist mode, where only the
// included apps use the tunnel and every other app, the bypassed one too,
// goes outside it; exe paths match ignoring case and slash direction; child
// processes follow their app.
func TestSplitTunnelWindowsIncludeAndBypassByExePathWithChildren(t *testing.T) {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	game := `C:\Apps\Game\game.exe`
	chat := `C:\Apps\Chat\chat.exe`
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule(game, SplitAppIdKindWindowsExePath, SplitModeInclude),
		NewSplitAppRule(chat, SplitAppIdKindWindowsExePath, SplitModeBypass),
	), capabilities)

	if plan.AppMode != SplitAppModeAllowlist {
		t.Fatalf("app mode = %q, want allowlist", plan.AppMode)
	}
	if got := testingSplitStrings(plan.TunnelAppIds); !reflect.DeepEqual(got, []string{game}) {
		t.Fatalf("tunnel apps = %v", got)
	}
	if !plan.AppChildProcesses {
		t.Fatal("windows children do not follow their app")
	}
	if SplitTunnelAppOutside(plan, "c:/apps/game/GAME.EXE") {
		t.Fatal("the included exe, spelled differently, is outside")
	}
	if !SplitTunnelAppOutside(plan, chat) || !SplitTunnelAppOutside(plan, `C:\Other\other.exe`) {
		t.Fatal("an app not included is in the tunnel in allowlist mode")
	}
}

// Windows: with only bypass rules, the bypassed exe goes outside and every
// other app uses the tunnel (the driver's denylist).
func TestSplitTunnelWindowsBypassByExePathDenylist(t *testing.T) {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	chat := `C:\Apps\Chat\chat.exe`
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule(chat, SplitAppIdKindWindowsExePath, SplitModeBypass),
	), capabilities)
	if plan.AppMode != SplitAppModeDenylist {
		t.Fatalf("app mode = %q, want denylist", plan.AppMode)
	}
	if !SplitTunnelAppOutside(plan, `c:\apps\chat\CHAT.exe`) {
		t.Fatal("the bypassed exe is in the tunnel")
	}
	if SplitTunnelAppOutside(plan, `C:\Other\other.exe`) {
		t.Fatal("another app is outside in denylist mode")
	}
}

// Windows: the kill switch holds only traffic meant for the tunnel. A bypassed
// exe goes out with the kill switch on and the tunnel down; in allowlist mode
// every app not included goes out direct, and only the included apps are held.
func TestSplitTunnelWindowsKillSwitchHoldsOnlyTunnelTraffic(t *testing.T) {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformWindows, 10)
	chat := `C:\Apps\Chat\chat.exe`
	other := `C:\Other\other.exe`
	denylist := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule(chat, SplitAppIdKindWindowsExePath, SplitModeBypass),
	), capabilities)
	if !denylist.KillSwitchHoldsTunnelOnly {
		t.Fatal("the plan does not say the kill switch holds tunnel traffic only")
	}
	if SplitTunnelAppHeldByKillSwitch(denylist, chat, true, false) {
		t.Fatal("the kill switch holds a bypassed exe")
	}
	if !SplitTunnelAppHeldByKillSwitch(denylist, other, true, false) {
		t.Fatal("the kill switch does not hold a tunnelled app while the tunnel is down")
	}
	if SplitTunnelAppHeldByKillSwitch(denylist, other, true, true) || SplitTunnelAppHeldByKillSwitch(denylist, other, false, false) {
		t.Fatal("an app is held while connected, or with the kill switch off")
	}

	game := `C:\Apps\Game\game.exe`
	allowlist := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule(game, SplitAppIdKindWindowsExePath, SplitModeInclude),
	), capabilities)
	if SplitTunnelAppHeldByKillSwitch(allowlist, other, true, false) {
		t.Fatal("the kill switch holds an app that is not included in allowlist mode")
	}
	if !SplitTunnelAppHeldByKillSwitch(allowlist, game, true, false) {
		t.Fatal("the kill switch does not hold the included app")
	}
}

// Windows: IPv6 follows the same decisions as IPv4 (a v4-only tun left host
// IPv6 on the physical network): the plan says so, the tunnel's routes cover
// IPv6, and host rules over IPv6 ranges decide IPv6 destinations.
func TestSplitTunnelWindowsIpv6FollowsDecisions(t *testing.T) {
	plan := NewSplitTunnelPlan(nil, NewSplitTunnelCapabilities(SplitPlatformWindows, 10))
	if !plan.Ipv6FollowsDecisions {
		t.Fatal("the plan does not carry IPv6 with the decisions")
	}
	if GetTunnelCaptureRoutesIpv6().Len() == 0 || GetTunnelExcludedRoutesIpv6().Len() == 0 {
		t.Fatal("no IPv6 capture or excluded routes")
	}
	overrides := testingSplitOverrides(NewSplitHostRule(testingSplitList("2001:db8:10::/48"), SplitModeBypass))
	if mode := SplitHostDecision(overrides, "2001:db8:10::7").Mode; mode != SplitModeBypass {
		t.Fatalf("an IPv6 address in a bypass range = %q", mode)
	}
	if mode := SplitHostDecision(overrides, "2001:db8:11::7").Mode; mode != SplitModeDefault {
		t.Fatalf("an IPv6 address outside the range = %q", mode)
	}
	validation := ValidateSplitRuleHost("::ffff:192.0.2.9", nil)
	if !validation.Accepted || validation.Normalized != "192.0.2.9" {
		t.Fatalf("an IPv4-mapped IPv6 address = %+v, want stored as IPv4", validation)
	}
	validation = ValidateSplitRuleHost("2001:DB8:10::1/48", nil)
	if !validation.Accepted || validation.Normalized != "2001:db8:10::/48" {
		t.Fatalf("an IPv6 range = %+v, want masked", validation)
	}
}

// Windows: the device hands connect a flow owner lookup only while an app is
// pinned, and keeps only answers that name a pinned app. The Windows lookup
// answered the owning exe of every flow it could attribute, so connect pinned
// every such flow to one exit per app (SPLIT-TUNNEL.md, R2).
func TestSplitTunnelWindowsFlowOwnerAnswersOnlyPinnedApps(t *testing.T) {
	game := `C:\Apps\Game\game.exe`
	everyFlow := &testingSplitFlowOwnerLookup{answer: `C:\Apps\Chat\chat.exe`}
	if pinnedOnlyFlowOwnerLookup(everyFlow, nil) != nil {
		t.Fatal("a lookup is installed with no app pinned")
	}
	lookup := pinnedOnlyFlowOwnerLookup(everyFlow, []string{game})
	if lookup == nil {
		t.Fatal("no lookup with an app pinned")
	}
	if appId := lookup.PinnedFlowAppId(4, 6, "192.0.2.1", 50000, "198.51.100.1", 443); appId != "" {
		t.Fatalf("an unpinned exe's flow = %q, want none", appId)
	}
	everyFlow.answer = `c:/apps/game/GAME.EXE`
	if appId := lookup.PinnedFlowAppId(4, 6, "192.0.2.1", 50001, "198.51.100.1", 443); appId != game {
		t.Fatalf("the pinned exe's flow = %q, want the rule's own spelling", appId)
	}
	if pinnedOnlyFlowOwnerLookup(nil, []string{game}) != nil {
		t.Fatal("a lookup is installed with no platform lookup")
	}
}

type testingSplitFlowOwnerLookup struct {
	answer string
}

func (self *testingSplitFlowOwnerLookup) PinnedFlowAppId(version int32, protocol int32, sourceIp string, sourcePort int32, destinationIp string, destinationPort int32) string {
	return self.answer
}

// Android: include, bypass and pin per package, read as Android's
// AppSplitMode.of(local, pin), and the sets Android built
// (MainService.tunnelAppSplit, vpnPacketFlowMode): an include goes to
// allowlist mode with the pinned apps in the allow set; pins need API 29.
func TestSplitTunnelAndroidIncludeBypassPinPerPackage(t *testing.T) {
	include := testingSplitAppRule("com.example.include", false, false)
	bypass := testingSplitAppRule("com.example.bypass", true, false)
	pin := testingSplitAppRule("com.example.pin", false, true)
	localPin := testingSplitAppRule("com.example.localpin", true, true)
	for _, c := range []struct {
		rule *BlockActionOverride
		mode string
	}{
		{include, SplitModeInclude},
		{bypass, SplitModeBypass},
		{pin, SplitModePin},
		// Android: local wins over pin
		{localPin, SplitModeBypass},
	} {
		if mode := SplitRuleModeOf(c.rule); mode != c.mode {
			t.Errorf("mode of %v = %q, want %q", testingSplitStrings(c.rule.AppIds), mode, c.mode)
		}
	}

	plan := NewSplitTunnelPlan(testingSplitOverrides(include, bypass, pin), NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
	if plan.AppMode != SplitAppModeAllowlist {
		t.Fatalf("app mode = %q", plan.AppMode)
	}
	if got := testingSplitStrings(plan.TunnelAppIds); !reflect.DeepEqual(got, []string{"com.example.include", "com.example.pin"}) {
		t.Fatalf("allow set = %v", got)
	}
	if got := testingSplitStrings(plan.PinnedAppIds); !reflect.DeepEqual(got, []string{"com.example.pin"}) {
		t.Fatalf("pinned = %v", got)
	}

	old := NewSplitTunnelPlan(testingSplitOverrides(include, bypass, pin), NewSplitTunnelCapabilities(SplitPlatformAndroid, 28))
	if old.PinnedAppIds.Len() != 0 || !old.TunnelAppIds.Contains("com.example.pin") {
		t.Fatalf("API 28: pinned %v, allow set %v; want no pin and the app still in the tunnel", testingSplitStrings(old.PinnedAppIds), testingSplitStrings(old.TunnelAppIds))
	}

	denylist := NewSplitTunnelPlan(testingSplitOverrides(bypass, pin), NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
	if denylist.AppMode != SplitAppModeDenylist || !reflect.DeepEqual(testingSplitStrings(denylist.BypassAppIds), []string{"com.example.bypass"}) {
		t.Fatalf("denylist plan = %s %v", denylist.AppMode, testingSplitStrings(denylist.BypassAppIds))
	}
	if SplitTunnelAppOutside(denylist, "com.example.pin") {
		t.Fatal("a pinned app is outside the tunnel")
	}
}

// Android's MainService.tunnelAppSplit and vpnPacketFlowMode as they were
// before the shared model, transcribed for the round trip test: the allow and
// deny sets the VpnService builder got, with the hard-coded exclusions.
func testingAndroidLegacyAppSplit(overrides []*BlockActionOverride, apiLevel int) (allowlist bool, allow []string, deny []string) {
	localIds := localOverrideAppIds(overrides)
	tunnelIncluded := testingSplitStrings(localIds.Excluded)
	tunnelExcluded := testingSplitStrings(localIds.Included)
	defaults := splitTunnelDefaultBypassApps[SplitAppIdKindAndroidPackage]
	if 0 < len(tunnelIncluded) {
		neverTunneled := append(slices.Clone(defaults), tunnelExcluded...)
		for _, pinned := range pinnedAppIdsOf(overrides) {
			if !slices.Contains(neverTunneled, pinned) && !slices.Contains(tunnelIncluded, pinned) {
				tunnelIncluded = append(tunnelIncluded, pinned)
			}
		}
		slices.Sort(tunnelIncluded)
		return true, tunnelIncluded, nil
	}
	deny = append(slices.Clone(defaults), tunnelExcluded...)
	slices.Sort(deny)
	return false, nil, slices.Compact(deny)
}

// Android: the decisions Android stored before the shared model migrate
// losslessly. Every stored rule reads back with the same id, apps, hosts,
// block and route; each app reads as Android read it; the sets the platform
// applies are the ones Android built, its hard-coded exclusions now explicit
// default rules; and a second migration changes nothing.
func TestSplitTunnelAndroidStoredDecisionsMigrateLosslessly(t *testing.T) {
	home := t.TempDir()
	localState := newLocalState(context.Background(), home)
	// the json the sdk wrote for Android's rules before the shared model's
	// fields: an include, a bypass, a pin, a typed host bypass and a "Route
	// locally" offer's rule
	legacyJson := `[
{"OverrideId":"01937a10-0000-7000-8000-000000000001","Hosts":null,"AppIds":["com.example.include"],"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":false}},
{"OverrideId":"01937a10-0000-7000-8000-000000000002","Hosts":null,"AppIds":["com.example.bypass"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a10-0000-7000-8000-000000000003","Hosts":null,"AppIds":["com.example.pin"],"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":true}},
{"OverrideId":"01937a10-0000-7000-8000-000000000004","Hosts":["**.example.com"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a10-0000-7000-8000-000000000005","Hosts":["192.0.2.10"],"AppIds":null,"BlockOverride":{"Block":false},"RouteOverride":{"Local":true,"Pin":false}}
]`
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, ".block_action_overrides"), []byte(legacyJson), 0600); err != nil {
		t.Fatal(err)
	}
	before := localState.GetBlockActionOverrides().getAll()
	if len(before) != 5 {
		t.Fatalf("read %d legacy rules", len(before))
	}
	beforeJson, _ := json.Marshal(before)

	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	after := localState.GetBlockActionOverrides().getAll()
	afterJson, _ := json.Marshal(after[:5])
	if string(beforeJson) != string(afterJson) {
		t.Fatalf("the stored rules changed:\n%s\n%s", beforeJson, afterJson)
	}
	wantModes := []string{SplitModeInclude, SplitModeBypass, SplitModePin, SplitModeBypass, SplitModeBypass}
	for i, rule := range after[:5] {
		if mode := SplitRuleModeOf(rule); mode != wantModes[i] {
			t.Errorf("rule %d mode = %q, want %q", i, mode, wantModes[i])
		}
	}
	defaults := splitTunnelDefaultBypassApps[SplitAppIdKindAndroidPackage]
	if len(after) != 5+len(defaults) {
		t.Fatalf("%d rules after the migration, want the 5 and %d defaults", len(after), len(defaults))
	}

	// the sets: Android's builder sets, from before and after
	for _, rules := range [][]*BlockActionOverride{before, before[1:]} {
		legacyAllowlist, legacyAllow, legacyDeny := testingAndroidLegacyAppSplit(rules, 33)
		migrated := testingSplitOverrides(rules...)
		for _, rule := range after[5:] {
			migrated.Add(rule)
		}
		plan := NewSplitTunnelPlan(migrated, capabilities)
		if legacyAllowlist != (plan.AppMode == SplitAppModeAllowlist) {
			t.Fatalf("allowlist mode: android %t, plan %s", legacyAllowlist, plan.AppMode)
		}
		allow := testingSplitStrings(plan.TunnelAppIds)
		slices.Sort(allow)
		deny := testingSplitStrings(plan.BypassAppIds)
		slices.Sort(deny)
		if legacyAllowlist && !reflect.DeepEqual(allow, legacyAllow) {
			t.Fatalf("allow set: android %v, plan %v", legacyAllow, allow)
		}
		if !legacyAllowlist && !reflect.DeepEqual(deny, legacyDeny) {
			t.Fatalf("deny set: android %v, plan %v", legacyDeny, deny)
		}
	}

	// idempotent
	afterAll, _ := json.Marshal(after)
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(localState.GetBlockActionOverrides().getAll())
	if string(again) != string(afterAll) {
		t.Fatal("a second migration changed the rules")
	}
}

// Android: the hard-coded exclusions (Discord, Session, Solana Mobile, Grass,
// the Spectrum apps) and Android Auto are explicit bypass rules with origin
// "default", so the app rules screen shows them. Added once: a
// default the user removed stays removed, and a user's own rule for one of
// the apps is kept.
func TestSplitTunnelAndroidBuiltInExclusionsAreExplicitDefaults(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	userRule := NewSplitAppRule("com.discord", SplitAppIdKindAndroidPackage, SplitModePin)
	if err := localState.SetBlockActionOverrides(testingSplitOverrides(userRule)); err != nil {
		t.Fatal(err)
	}
	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	rules := localState.GetBlockActionOverrides().getAll()
	defaults := splitTunnelDefaultBypassApps[SplitAppIdKindAndroidPackage]
	if len(defaults) != 13 {
		t.Fatalf("%d built-in exclusions, want Android's 12 and Android Auto", len(defaults))
	}
	if len(rules) != 13 {
		t.Fatalf("%d rules, want the user's and 12 defaults", len(rules))
	}
	if SplitRuleModeOf(rules[0]) != SplitModePin || rules[0].Origin != SplitRuleOriginUser {
		t.Fatal("the user's own rule for a default app was replaced")
	}
	for _, rule := range rules[1:] {
		if SplitRuleModeOf(rule) != SplitModeBypass || rule.Origin != SplitRuleOriginDefault || rule.AppIdKind != SplitAppIdKindAndroidPackage {
			t.Fatalf("default rule = %+v", rule)
		}
	}
	plan := NewSplitTunnelPlan(localState.GetBlockActionOverrides(), capabilities)
	if !SplitTunnelAppOutside(plan, "io.getgrass.www") || SplitTunnelAppOutside(plan, "com.discord") {
		t.Fatal("a default app is in the tunnel, or the user's pinned app is outside it")
	}

	// the user removes a default: it stays removed
	kept := testingSplitOverrides()
	for _, rule := range rules {
		if rule.AppIds.Contains("io.getgrass.www") {
			continue
		}
		kept.Add(rule)
	}
	if err := localState.SetBlockActionOverrides(kept); err != nil {
		t.Fatal(err)
	}
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	for _, rule := range localState.GetBlockActionOverrides().getAll() {
		if rule.AppIds.Contains("io.getgrass.www") {
			t.Fatal("a removed default came back")
		}
	}

	// another platform has no built-in exclusions
	windowsState := newLocalState(context.Background(), t.TempDir())
	if err := windowsState.MigrateSplitTunnelRules(NewSplitTunnelCapabilities(SplitPlatformWindows, 10), nil); err != nil {
		t.Fatal(err)
	}
	if windowsState.GetBlockActionOverrides() != nil {
		t.Fatal("windows got default rules")
	}
}

// Android: a bypassed app resolves with the device's own DNS (its network's
// resolver, Private DNS), as its traffic leaves; a tunnelled app keeps the
// tunnel's DNS. Every platform's plan says the same (owner, 2026-12-21).
func TestSplitTunnelAndroidBypassedAppsResolveNatively(t *testing.T) {
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		testingSplitAppRule("com.example.bypass", true, false),
	), NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
	if !plan.BypassDnsNative {
		t.Fatal("the plan does not say bypassed traffic resolves natively")
	}
	if !SplitTunnelAppResolvesNatively(plan, "com.example.bypass") {
		t.Fatal("the bypassed app resolves through the tunnel")
	}
	if SplitTunnelAppResolvesNatively(plan, "com.example.other") {
		t.Fatal("a tunnelled app resolves natively")
	}
	for _, platform := range []string{SplitPlatformWindows, SplitPlatformMacos, SplitPlatformLinux, SplitPlatformIos} {
		if !NewSplitTunnelPlan(nil, NewSplitTunnelCapabilities(platform, 15)).BypassDnsNative {
			t.Errorf("%s: bypassed traffic does not resolve natively", platform)
		}
	}
}

// macOS: bypass only, from macOS 15 (the split tunnel system extension); an
// include rule, which would need MDM per-app VPN, takes no effect; an excluded
// app covers its helpers.
func TestSplitTunnelMacosExcludeOnlyFrom15(t *testing.T) {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformMacos, 15)
	if got := testingSplitStrings(capabilities.AppModes()); !reflect.DeepEqual(got, []string{SplitModeBypass}) {
		t.Fatalf("macOS 15 modes = %v, want bypass only", got)
	}
	if NewSplitTunnelCapabilities(SplitPlatformMacos, 14).HasAppRules() {
		t.Fatal("macOS 14 has app rules")
	}
	browser := "com.example.Browser"
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule("com.example.Editor", SplitAppIdKindAppleSigningId, SplitModeInclude),
		NewSplitAppRule(browser, SplitAppIdKindAppleSigningId, SplitModeBypass),
	), capabilities)
	if plan.AppMode != SplitAppModeDenylist {
		t.Fatalf("app mode = %q: an include rule took effect on macOS", plan.AppMode)
	}
	if !SplitTunnelAppOutside(plan, "com.example.browser.helper.renderer") {
		t.Fatal("an excluded app's helper is in the tunnel")
	}
	if SplitTunnelAppOutside(plan, "com.example") || SplitAppIdMatches(SplitAppIdKindAppleSigningId, "com.example", "com.example.Other") {
		t.Fatal("a short identifier took a vendor out")
	}
}

// macOS: the kill switch lets excluded apps out. Before, the transparent proxy
// ran only while connected, so with the kill switch on and the VPN off the
// excluded apps fell into the capturing tunnel and were blocked; the plan now
// says the decisions apply whenever the tunnel captures.
func TestSplitTunnelMacosKillSwitchLetsExcludedTrafficOut(t *testing.T) {
	browser := "com.example.Browser"
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule(browser, SplitAppIdKindAppleSigningId, SplitModeBypass),
	), NewSplitTunnelCapabilities(SplitPlatformMacos, 15))
	if !plan.EnforceWhileCapturing || !plan.KillSwitchHoldsTunnelOnly {
		t.Fatal("the plan applies only while connected")
	}
	if SplitTunnelAppHeldByKillSwitch(plan, browser, true, false) {
		t.Fatal("the kill switch holds an excluded app")
	}
	if !SplitTunnelAppHeldByKillSwitch(plan, "com.example.Other", true, false) {
		t.Fatal("the kill switch does not hold a tunnelled app")
	}
}

// iOS: host rules only. Per-app VPN is MDM-only, so the platform has no app
// rule, and an app rule (from another device, later) takes no effect.
func TestSplitTunnelIosHostRulesOnly(t *testing.T) {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformIos, 18)
	if capabilities.HasAppRules() || capabilities.AppModes().Len() != 0 || !capabilities.HostRules {
		t.Fatalf("iOS capabilities = %+v", capabilities)
	}
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		NewSplitAppRule("com.example.App", SplitAppIdKindAppleSigningId, SplitModeBypass),
	), capabilities)
	if plan.AppMode != SplitAppModeNone {
		t.Fatalf("an app rule took effect on iOS: %s", plan.AppMode)
	}
}

// Linux: the "(outside VPN)" launchers, which kept excluded apps outside the
// model, come in once as bypass rules by desktop id; the app's own entry
// never does, and a launcher import is never repeated, so a rule the user
// removed stays removed.
func TestSplitTunnelLinuxLauncherExcludesMigrateIntoModel(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	capabilities := NewSplitTunnelCapabilities(SplitPlatformLinux, 0)
	capabilities.SelfAppIds.Add("com.bringyour.network.desktop")
	legacy := testingSplitList("org.example.Browser.desktop", "com.bringyour.network.desktop")
	if err := localState.MigrateSplitTunnelRules(capabilities, legacy); err != nil {
		t.Fatal(err)
	}
	rules := localState.GetBlockActionOverrides().getAll()
	if len(rules) != 1 || !rules[0].AppIds.Contains("org.example.Browser.desktop") ||
		SplitRuleModeOf(rules[0]) != SplitModeBypass || rules[0].Origin != SplitRuleOriginImport ||
		rules[0].AppIdKind != SplitAppIdKindLinuxDesktopId {
		t.Fatalf("imported rules = %+v", rules)
	}
	plan := NewSplitTunnelPlan(localState.GetBlockActionOverrides(), capabilities)
	if !SplitTunnelAppOutside(plan, "org.example.Browser") {
		t.Fatal("the imported app is in the tunnel")
	}

	if err := localState.SetBlockActionOverrides(testingSplitOverrides()); err != nil {
		t.Fatal(err)
	}
	if err := localState.MigrateSplitTunnelRules(capabilities, legacy); err != nil {
		t.Fatal(err)
	}
	if rules := localState.GetBlockActionOverrides(); rules.Len() != 0 {
		t.Fatal("the launcher import ran again")
	}
}

// Linux: typed host values are checked as strictly as connect's matcher, and
// a bypassed host resolves with the device's own DNS while a tunnelled or
// blocked one does not.
func TestSplitTunnelLinuxTypedHostsAndNativeDnsForBypass(t *testing.T) {
	for _, c := range []struct {
		raw        string
		normalized string
		err        string
	}{
		{"Example.COM", "example.com", SplitHostErrorNone},
		{"*.example.com", "*.example.com", SplitHostErrorNone},
		{"**.example.com", "**.example.com", SplitHostErrorNone},
		{"192.0.2.77/24", "192.0.2.0/24", SplitHostErrorNone},
		{"localhost", "", SplitHostErrorBadName},
		{"*.bad_name.example", "", SplitHostErrorBadWildcard},
		{"192.0.2.0/33", "", SplitHostErrorBadRange},
		{"exämple.com", "", SplitHostErrorNotAscii},
		{"-bad.example.com", "", SplitHostErrorBadName},
	} {
		validation := ValidateSplitRuleHost(c.raw, nil)
		if validation.Normalized != c.normalized || validation.Error != c.err {
			t.Errorf("%q = %+v, want %q %q", c.raw, validation, c.normalized, c.err)
		}
	}

	overrides := testingSplitOverrides(
		NewSplitHostRule(testingSplitList("**.bypass.example"), SplitModeBypass),
		NewSplitHostRule(testingSplitList("tunnel.bypass.example"), SplitModeTunnel),
		NewSplitHostRule(testingSplitList("block.example"), SplitModeBlock),
	)
	if !SplitHostResolvesNatively(overrides, "www.bypass.example.") {
		t.Fatal("a bypassed host resolves through the tunnel")
	}
	if SplitHostResolvesNatively(overrides, "block.example") || SplitHostResolvesNatively(overrides, "other.example") {
		t.Fatal("a blocked or unruled host resolves natively")
	}
}

// Every platform: the precedence connect applies. A block wins over a bypass;
// a local route wins over a pin, and a pin over a remote route, whatever the
// order; an app's first rule decides it.
func TestSplitTunnelPrecedenceLocalOverPinOverRemote(t *testing.T) {
	tunnel := NewSplitHostRule(testingSplitList("**.example.com"), SplitModeTunnel)
	pin := NewSplitHostRule(testingSplitList("*.example.com"), SplitModePin)
	bypass := NewSplitHostRule(testingSplitList("a.example.com"), SplitModeBypass)
	block := NewSplitHostRule(testingSplitList("b.a.example.com", "a.example.com"), SplitModeBlock)
	for _, order := range [][]*BlockActionOverride{{tunnel, pin, bypass}, {bypass, pin, tunnel}} {
		overrides := testingSplitOverrides(order...)
		for host, mode := range map[string]string{
			"a.example.com": SplitModeBypass,
			"b.example.com": SplitModePin,
			"example.com":   SplitModeTunnel,
			"example.net":   SplitModeDefault,
		} {
			if got := SplitHostDecision(overrides, host).Mode; got != mode {
				t.Errorf("%s = %q, want %q", host, got, mode)
			}
		}
	}
	check := SplitHostDecision(testingSplitOverrides(bypass, block), "a.example.com")
	if check.Mode != SplitModeBlock || check.RuleId != block.OverrideId.String() {
		t.Fatalf("a block and a bypass = %+v, want the block", check)
	}

	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	plan := NewSplitTunnelPlan(testingSplitOverrides(
		testingSplitAppRule("com.example.app", true, false),
		testingSplitAppRule("com.example.app", false, false),
	), capabilities)
	if plan.AppMode != SplitAppModeDenylist {
		t.Fatalf("an app's second rule decided it: %s", plan.AppMode)
	}
}

// Every platform: a typed value already in the rule, or covered by one of its
// wildcards, is refused with the value that covers it.
func TestSplitTunnelHostValidationRefusesConflicts(t *testing.T) {
	existing := testingSplitList("**.example.com", "192.0.2.0/24")
	if v := ValidateSplitRuleHost("192.0.2.0/24", existing); v.Error != SplitHostErrorDuplicate {
		t.Fatalf("a duplicate = %+v", v)
	}
	if v := ValidateSplitRuleHost("www.example.com", existing); v.Error != SplitHostErrorCovered || v.CoveredBy != "**.example.com" {
		t.Fatalf("a covered name = %+v", v)
	}
	if v := ValidateSplitRuleHost("example.com", testingSplitList("*.example.com")); !v.Accepted {
		t.Fatalf("a base name beside its subdomain wildcard = %+v, want accepted", v)
	}
}

// Every platform: the rules serialize so they can sync network-wide later with
// no format change. The identity, origin and time survive the store's json and
// the device rpc; a rule stored before them reads them as empty; and an app
// rule in another platform's identity is kept and not applied.
func TestSplitTunnelSyncReadySerializationRoundTrip(t *testing.T) {
	rule := newSplitAppRule(NewId(), `C:\Apps\Game\game.exe`, SplitAppIdKindWindowsExePath, SplitModeInclude, SplitRuleOriginDefault, time.UnixMilli(1766300000000))
	host := NewSplitHostRule(testingSplitList("example.com"), SplitModePin)
	list := testingSplitOverrides(rule, host)

	encoded, err := json.Marshal(list)
	if err != nil {
		t.Fatal(err)
	}
	decoded := NewBlockActionOverrideList()
	if err := json.Unmarshal(encoded, decoded); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded.getAll(), list.getAll()) {
		t.Fatalf("json round trip:\n%+v\n%+v", decoded.getAll()[0], list.getAll()[0])
	}
	viaRpc := toBlockActionOverrideList(newBlockActionOverridesRpc(list))
	if !reflect.DeepEqual(viaRpc.getAll(), list.getAll()) {
		t.Fatal("the device rpc dropped a field")
	}

	legacy := NewBlockActionOverrideList()
	if err := json.Unmarshal([]byte(`[{"OverrideId":"01937a10-0000-7000-8000-000000000009","AppIds":["com.example.app"],"RouteOverride":{"Local":true}}]`), legacy); err != nil {
		t.Fatal(err)
	}
	if r := legacy.getAll()[0]; r.AppIdKind != "" || r.Origin != "" || r.ModifiedTime != 0 {
		t.Fatalf("a legacy rule read %+v", r)
	}

	android := NewSplitTunnelPlan(list, NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
	if android.AppMode != SplitAppModeNone {
		t.Fatal("a windows app rule took effect on android")
	}
	windows := NewSplitTunnelPlan(list, NewSplitTunnelCapabilities(SplitPlatformWindows, 10))
	if windows.AppMode != SplitAppModeAllowlist {
		t.Fatal("a windows app rule did not take effect on windows")
	}
}

// Every platform: a sign-out removes the rules and the record of the defaults
// added (owner, 2026-10-02: logout wipes settings until rules sync), so the
// next sign-in starts from the defaults again.
func TestSplitTunnelLogoutWipesRules(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	if err := localState.SetBlockActionOverrides(testingSplitOverrides(NewSplitHostRule(testingSplitList("example.com"), SplitModeBypass))); err != nil {
		t.Fatal(err)
	}
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	if err := localState.Logout(); err != nil {
		t.Fatal(err)
	}
	if localState.GetBlockActionOverrides() != nil {
		t.Fatal("the rules survived the sign-out")
	}
	if _, err := os.Stat(filepath.Join(localState.localStorageDir, splitTunnelMigrationFileName)); !os.IsNotExist(err) {
		t.Fatalf("the migration record survived the sign-out: %v", err)
	}
	// signed out, the migration writes nothing
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	if localState.GetBlockActionOverrides() != nil {
		t.Fatal("the migration wrote while signed out")
	}
}

// Every platform: a rule with both hosts and apps, which no app writes but the
// model allowed, is split in two: connect applied its hosts to every app and
// the platform its apps, and the two rules do exactly that.
func TestSplitTunnelMixedRuleSplitsInTwo(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	mixed := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testingSplitList("example.com"),
		AppIds:        testingSplitList("com.example.app"),
		RouteOverride: &RouteOverride{Local: true},
	}
	if err := localState.SetBlockActionOverrides(testingSplitOverrides(mixed)); err != nil {
		t.Fatal(err)
	}
	if err := localState.MigrateSplitTunnelRules(NewSplitTunnelCapabilities(SplitPlatformWindows, 10), nil); err != nil {
		t.Fatal(err)
	}
	rules := localState.GetBlockActionOverrides().getAll()
	if len(rules) != 2 || SplitRuleKindOf(rules[0]) != SplitRuleKindHost || SplitRuleKindOf(rules[1]) != SplitRuleKindApp {
		t.Fatalf("split rules = %+v", rules)
	}
	if rules[0].OverrideId.Cmp(mixed.OverrideId) != 0 || SplitRuleModeOf(rules[0]) != SplitModeBypass || SplitRuleModeOf(rules[1]) != SplitModeBypass {
		t.Fatal("the split changed a rule's id or meaning")
	}
}

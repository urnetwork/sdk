package sdk

// The Windows app's stored split rules, read by the shared model (SPLIT-WIN,
// 2026-12-21). The Windows app wrote its rules as BlockActionOverrides from
// C++ before the sdk's view controllers (windows App/SdkHost.cpp): per-app
// Include and Bypass rules by exe path (UrstUpsertAppRule), and the
// inspector's host rules, Bypass, the "Route locally" offer, Use the tunnel,
// Block and Allow (CreateSplitRule, CreateRouteLocallyRule, CreateTunnelRule,
// CreateBlockRule). These pin that the migration keeps every stored byte, that
// each rule reads as the mode the Windows inspector and app sheet drew, and that
// the plan's sets are exactly the ones the C++ derivation (ComputeAppSplit, the
// driver's {paths, allowlist}) gave the split-tunnel driver. Synthetic exe paths,
// .example hosts and RFC documentation addresses only.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The json the sdk wrote for the Windows app's rules before the shared model's
// fields, one rule per shape the C++ code made.
const testingWindowsLegacyRulesJson = `[
{"OverrideId":"01937a21-0000-7000-8000-000000000001","Hosts":null,"AppIds":["C:\\Program Files\\Example Games\\game.exe"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a21-0000-7000-8000-000000000002","Hosts":null,"AppIds":["C:\\Program Files\\Example Browser\\browser.exe"],"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":false}},
{"OverrideId":"01937a21-0000-7000-8000-000000000003","Hosts":["**.example.com"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a21-0000-7000-8000-000000000004","Hosts":["192.0.2.10"],"AppIds":null,"BlockOverride":{"Block":false},"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a21-0000-7000-8000-000000000005","Hosts":["198.51.100.0/24"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":false}},
{"OverrideId":"01937a21-0000-7000-8000-000000000006","Hosts":["ads.example.net"],"AppIds":null,"BlockOverride":{"Block":true},"RouteOverride":null},
{"OverrideId":"01937a21-0000-7000-8000-000000000007","Hosts":["cdn.example.org"],"AppIds":null,"BlockOverride":{"Block":false},"RouteOverride":null}
]`

// The modes the Windows app drew for those rules: the app sheet's Bypass and
// Include, and the inspector's Bypass, the offer's rule (Bypass), Use the
// tunnel, Block and Allow.
var testingWindowsLegacyModes = []string{
	SplitModeBypass,
	SplitModeInclude,
	SplitModeBypass,
	SplitModeBypass,
	SplitModeTunnel,
	SplitModeBlock,
	SplitModeAllow,
}

// The C++ derivation the Windows app gave the driver before the plan
// (App/SdkHost.cpp ComputeAppSplit): app rules only; a rule with no route, or
// a pin that is not Local, skipped; any app through the tunnel makes the list
// an allowlist of those apps, else a denylist of the bypass apps.
func testingWindowsLegacyAppSplit(overrides []*BlockActionOverride) (paths []string, allowlist bool) {
	var bypass, tunnel []string
	for _, override := range overrides {
		if override.AppIds == nil || override.AppIds.Len() == 0 || override.RouteOverride == nil {
			continue
		}
		if override.RouteOverride.Pin && !override.RouteOverride.Local {
			continue
		}
		if override.RouteOverride.Local {
			bypass = append(bypass, override.AppIds.getAll()...)
		} else {
			tunnel = append(tunnel, override.AppIds.getAll()...)
		}
	}
	if 0 < len(tunnel) {
		return tunnel, true
	}
	return bypass, false
}

// The driver's {paths, allowlist} for a plan, as the Windows adapter sends it.
func testingWindowsDriverSets(plan *SplitTunnelPlan) (paths []string, allowlist bool) {
	switch plan.AppMode {
	case SplitAppModeAllowlist:
		return testingSplitStrings(plan.TunnelAppIds), true
	case SplitAppModeDenylist:
		return testingSplitStrings(plan.BypassAppIds), false
	}
	return nil, false
}

func testingWindowsLegacyLocalState(t *testing.T, rulesJson string) *LocalState {
	t.Helper()
	localState := newLocalState(context.Background(), t.TempDir())
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, ".block_action_overrides"), []byte(rulesJson), 0600); err != nil {
		t.Fatal(err)
	}
	return localState
}

func testingWindowsCapabilities() *SplitTunnelCapabilities {
	capabilities := NewSplitTunnelCapabilities(SplitPlatformWindows, 0)
	capabilities.AppSplitAvailability = SplitAvailabilityAvailable
	capabilities.SelfAppIds = testingSplitList(
		`C:\Program Files\URnetwork\URnetwork.exe`,
		`C:\Program Files\URnetwork\urnetworkd.exe`,
	)
	return capabilities
}

// The migration keeps every stored Windows rule as it is and adds none
// (Windows has no built-in exclusions), each rule reads as the mode the
// Windows app drew, and the plan gives the driver the sets the C++ derivation
// gave it: an included app makes an allowlist of the included apps.
func TestSplitTunnelWindowsStoredRulesMigrateLosslessly(t *testing.T) {
	localState := testingWindowsLegacyLocalState(t, testingWindowsLegacyRulesJson)
	before := localState.GetBlockActionOverrides().getAll()
	if len(before) != len(testingWindowsLegacyModes) {
		t.Fatalf("read %d legacy rules", len(before))
	}
	beforeJson, _ := json.Marshal(before)

	capabilities := testingWindowsCapabilities()
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	after := localState.GetBlockActionOverrides().getAll()
	afterJson, _ := json.Marshal(after)
	if string(beforeJson) != string(afterJson) {
		t.Fatalf("the stored rules changed:\n%s\n%s", beforeJson, afterJson)
	}
	for i, rule := range after {
		if mode := SplitRuleModeOf(rule); mode != testingWindowsLegacyModes[i] {
			t.Errorf("rule %d mode = %q, want %q", i, mode, testingWindowsLegacyModes[i])
		}
	}
	overrides := testingSplitOverrides(after...)

	// the hosts the inspector's rules decide, as connect merges them
	for host, want := range map[string]string{
		"www.example.com": SplitModeBypass,
		"192.0.2.10":      SplitModeBypass,
		"198.51.100.7":    SplitModeTunnel,
		"ads.example.net": SplitModeBlock,
		"cdn.example.org": SplitModeAllow,
		"203.0.113.1":     SplitModeDefault,
	} {
		if mode := SplitHostDecision(overrides, host).Mode; mode != want {
			t.Errorf("%s = %q, want %q", host, mode, want)
		}
	}
	// the inspector's plain Bypass rule is allowed like the offer's, so it
	// leaves with the kill switch on (owner, 2026-12-21)
	for _, host := range []string{"www.example.com", "192.0.2.10"} {
		if !SplitHostDecision(overrides, host).Allowed {
			t.Errorf("%s is bypassed but not allowed", host)
		}
	}

	plan := NewSplitTunnelPlan(overrides, capabilities)
	paths, allowlist := testingWindowsDriverSets(plan)
	wantPaths, wantAllowlist := testingWindowsLegacyAppSplit(before)
	if !reflect.DeepEqual(paths, wantPaths) || allowlist != wantAllowlist {
		t.Fatalf("driver sets = %v allowlist=%t, the C++ derivation gave %v allowlist=%t", paths, allowlist, wantPaths, wantAllowlist)
	}
	// Include mode: only the browser is meant for the VPN, whatever case or
	// slashes the driver or the flow table reads its path in; the game and
	// every other program go outside, and the kill switch holds the browser
	// alone
	for appId, outside := range map[string]bool{
		`c:/program files/example browser/BROWSER.EXE`: false,
		`C:\Program Files\Example Games\game.exe`:      true,
		`C:\Program Files\Example Mail\mail.exe`:       true,
		`C:\Program Files\Example Browser\browser.exe`: false,
	} {
		if got := SplitTunnelAppOutside(plan, appId); got != outside {
			t.Errorf("%s outside = %t, want %t", appId, got, outside)
		}
		if got := SplitTunnelAppHeldByKillSwitch(plan, appId, true, false); got == outside {
			t.Errorf("%s held by the kill switch with no tunnel = %t", appId, got)
		}
		if got := SplitTunnelAppResolvesNatively(plan, appId); got != outside {
			t.Errorf("%s resolves natively = %t, want %t", appId, got, outside)
		}
	}

	// idempotent
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	again, _ := json.Marshal(localState.GetBlockActionOverrides().getAll())
	if string(again) != string(afterJson) {
		t.Fatal("a second migration changed the rules")
	}
}

// Without the include rule the same store is a denylist of the bypass app, as
// the C++ derivation gave the driver, and the kill switch lets that app out.
func TestSplitTunnelWindowsStoredBypassRulesMigrateToADenylist(t *testing.T) {
	var rules []json.RawMessage
	if err := json.Unmarshal([]byte(testingWindowsLegacyRulesJson), &rules); err != nil {
		t.Fatal(err)
	}
	// every rule but the include
	withoutInclude := append([]json.RawMessage{rules[0]}, rules[2:]...)
	rulesJson, _ := json.Marshal(withoutInclude)
	localState := testingWindowsLegacyLocalState(t, string(rulesJson))
	before := localState.GetBlockActionOverrides().getAll()
	capabilities := testingWindowsCapabilities()
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	plan := NewSplitTunnelPlan(testingSplitOverrides(localState.GetBlockActionOverrides().getAll()...), capabilities)
	paths, allowlist := testingWindowsDriverSets(plan)
	wantPaths, wantAllowlist := testingWindowsLegacyAppSplit(before)
	if !reflect.DeepEqual(paths, wantPaths) || allowlist != wantAllowlist || allowlist {
		t.Fatalf("driver sets = %v allowlist=%t, the C++ derivation gave %v allowlist=%t", paths, allowlist, wantPaths, wantAllowlist)
	}
	game := `C:\Program Files\Example Games\game.exe`
	if !SplitTunnelAppOutside(plan, game) || SplitTunnelAppHeldByKillSwitch(plan, game, true, false) {
		t.Error("the bypass app is held")
	}
	if !SplitTunnelAppHeldByKillSwitch(plan, `C:\Program Files\Example Mail\mail.exe`, true, false) {
		t.Error("an app with no rule is not held by the kill switch with no tunnel")
	}
}

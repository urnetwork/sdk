package sdk

// The Apple apps' stored split rules, read by the shared model (SPLIT-APPLE,
// 2026-12-21). The macOS and iOS apps wrote their rules as
// BlockActionOverrides from Swift (apple BlockActionsStore, before the sdk's
// view controllers): host rules in three editor modes, the "Route locally"
// offer's rule, the Teams and Meet presets, and on macOS 15 one bypass rule
// per app by code signing identifier. These pin that the migration keeps
// every stored byte, that each rule reads as the mode the Apple editor drew,
// and that the plan excludes exactly the apps the Swift derivation
// (SplitTunnelAppRules.excludedApps) excluded. Synthetic signing ids, .example
// hosts and RFC documentation addresses only.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// The json the sdk wrote for the Apple apps' rules before the shared model's
// fields, one rule per shape the Swift editor made, in its order.
const testingAppleLegacyRulesJson = `[
{"OverrideId":"01937a20-0000-7000-8000-000000000001","Hosts":["**.example.com"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a20-0000-7000-8000-000000000002","Hosts":["cdn.example.net"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":true}},
{"OverrideId":"01937a20-0000-7000-8000-000000000003","Hosts":["198.51.100.0/24"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":false}},
{"OverrideId":"01937a20-0000-7000-8000-000000000004","Hosts":["192.0.2.10"],"AppIds":null,"BlockOverride":{"Block":false},"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a20-0000-7000-8000-000000000005","Hosts":["52.112.0.0/14","52.122.0.0/15","2603:1063::/38"],"AppIds":null,"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a20-0000-7000-8000-000000000006","Hosts":null,"AppIds":["com.example.Bank"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}}
]`

// The modes the Apple editor drew for those rules: "Route locally" (Local),
// "Keep on one provider" (Pinned), "Route through VPN" (Included), the offer's
// rule (Local), the Teams preset (Local), and the macOS app (Local).
var testingAppleLegacyModes = []string{
	SplitModeBypass,
	SplitModePin,
	SplitModeTunnel,
	SplitModeBypass,
	SplitModeBypass,
	SplitModeBypass,
}

// The Swift derivation the macOS app used before the plan
// (SplitTunnelAppRules.excludedApps): in rule order, a pin that stays in the
// tunnel skipped, the first rule naming an app deciding, the local ones
// excluded.
func testingAppleLegacyExcludedApps(overrides []*BlockActionOverride) []string {
	seen := map[string]bool{}
	var excluded []string
	for _, override := range overrides {
		if override.AppIds == nil || override.AppIds.Len() == 0 {
			continue
		}
		local := override.RouteOverride != nil && override.RouteOverride.Local
		pin := override.RouteOverride != nil && override.RouteOverride.Pin
		if pin && !local {
			continue
		}
		for _, appId := range override.AppIds.getAll() {
			if seen[appId] {
				continue
			}
			seen[appId] = true
			if local {
				excluded = append(excluded, appId)
			}
		}
	}
	return excluded
}

func testingAppleLegacyLocalState(t *testing.T) *LocalState {
	t.Helper()
	localState := newLocalState(context.Background(), t.TempDir())
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, ".block_action_overrides"), []byte(testingAppleLegacyRulesJson), 0600); err != nil {
		t.Fatal(err)
	}
	return localState
}

// macOS: the migration keeps every stored rule as it is and adds none (Apple
// has no built-in exclusions), each rule reads as the mode the Apple editor
// drew, the Teams rule reads as the Teams preset, and the plan excludes the
// app the Swift derivation excluded, its helpers too.
func TestSplitTunnelAppleStoredRulesMigrateLosslesslyOnMacos(t *testing.T) {
	localState := testingAppleLegacyLocalState(t)
	before := localState.GetBlockActionOverrides().getAll()
	if len(before) != len(testingAppleLegacyModes) {
		t.Fatalf("read %d legacy rules", len(before))
	}
	beforeJson, _ := json.Marshal(before)

	capabilities := NewSplitTunnelCapabilities(SplitPlatformMacos, 15)
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	after := localState.GetBlockActionOverrides().getAll()
	afterJson, _ := json.Marshal(after)
	if string(beforeJson) != string(afterJson) {
		t.Fatalf("the stored rules changed:\n%s\n%s", beforeJson, afterJson)
	}
	for i, rule := range after {
		if mode := SplitRuleModeOf(rule); mode != testingAppleLegacyModes[i] {
			t.Errorf("rule %d mode = %q, want %q", i, mode, testingAppleLegacyModes[i])
		}
	}
	overrides := testingSplitOverrides(after...)
	if !splitPresetApplied(SplitPresetMicrosoftTeams, after) {
		t.Error("the Teams preset rule does not read as the Teams preset")
	}

	// the hosts the rules decide, as connect merges them
	for host, want := range map[string]string{
		"www.example.com": SplitModeBypass,
		"example.com":     SplitModeBypass,
		"cdn.example.net": SplitModePin,
		"198.51.100.7":    SplitModeTunnel,
		"192.0.2.10":      SplitModeBypass,
		"52.113.0.9":      SplitModeBypass,
		"203.0.113.1":     SplitModeDefault,
	} {
		if mode := SplitHostDecision(overrides, host).Mode; mode != want {
			t.Errorf("%s = %q, want %q", host, mode, want)
		}
	}
	// every bypassed host is allowed, so it leaves with the kill switch on
	// (owner 2026-12-21), the plain local ones the Swift editor wrote too
	for _, host := range []string{"www.example.com", "192.0.2.10", "52.113.0.9"} {
		if !SplitHostDecision(overrides, host).Allowed {
			t.Errorf("%s is bypassed but not allowed", host)
		}
	}

	plan := NewSplitTunnelPlan(overrides, capabilities)
	if plan.AppMode != SplitAppModeDenylist {
		t.Fatalf("app mode = %q", plan.AppMode)
	}
	if got, want := testingSplitStrings(plan.BypassAppIds), testingAppleLegacyExcludedApps(before); !reflect.DeepEqual(got, want) {
		t.Fatalf("bypass apps = %v, the Swift derivation excluded %v", got, want)
	}
	for _, appId := range []string{"com.example.bank", "com.example.Bank.helper", "com.example.bank.helper.renderer"} {
		if !SplitTunnelAppOutside(plan, appId) {
			t.Errorf("%s is in the tunnel", appId)
		}
	}
	if SplitTunnelAppOutside(plan, "com.example.Browser") {
		t.Error("an app with no rule is outside the tunnel")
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

// iOS, and macOS before 15: the same stored rules are kept as they are, the
// host rules read as on macOS 15, and the app rule is kept for a device that
// can apply it but takes no effect here.
func TestSplitTunnelAppleStoredRulesKeepTheirAppRuleWithoutApps(t *testing.T) {
	for _, capabilities := range []*SplitTunnelCapabilities{
		NewSplitTunnelCapabilities(SplitPlatformIos, 18),
		NewSplitTunnelCapabilities(SplitPlatformMacos, 14),
	} {
		localState := testingAppleLegacyLocalState(t)
		beforeJson, _ := json.Marshal(localState.GetBlockActionOverrides().getAll())
		if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
			t.Fatal(err)
		}
		after := localState.GetBlockActionOverrides().getAll()
		afterJson, _ := json.Marshal(after)
		if string(beforeJson) != string(afterJson) {
			t.Fatalf("%s %+v: the stored rules changed", capabilities.Platform, capabilities)
		}
		for i, rule := range after {
			if mode := SplitRuleModeOf(rule); mode != testingAppleLegacyModes[i] {
				t.Errorf("%s rule %d mode = %q, want %q", capabilities.Platform, i, mode, testingAppleLegacyModes[i])
			}
		}
		plan := NewSplitTunnelPlan(testingSplitOverrides(after...), capabilities)
		if plan.AppMode != SplitAppModeNone || plan.BypassAppIds.Len() != 0 {
			t.Fatalf("%s: an app rule took effect: %s", capabilities.Platform, plan.AppMode)
		}
		if !strings.Contains(string(afterJson), `"AppIds":["com.example.Bank"]`) {
			t.Fatalf("%s: the app rule was dropped", capabilities.Platform)
		}
	}
}

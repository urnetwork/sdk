//go:build !ios_extension

package sdk

// The Android app's stored split rules, the shapes beyond one rule per app,
// migrate losslessly into the shared model (SPLIT-TUNNEL.md, "Storage and
// migration"). TestSplitTunnelAndroidStoredDecisionsMigrateLosslessly pins one
// rule per app; these pin the rest Android can have stored: a rule naming
// several apps, an app rule with no route, a rule both local and pinned, two
// rules for one app, and a rule with hosts and apps. Each reads back byte for
// byte (or splits in two where it must), reads as Android read it, and the
// plan's sets are the ones Android's MainService.tunnelAppSplit built
// (testingAndroidLegacyAppSplit). Synthetic package names and RFC
// documentation addresses only.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// The plan's builder sets for `rules` after the migration's default rules,
// sorted, as testingAndroidLegacyAppSplit returns Android's.
func testingAndroidPlanAppSplit(rules []*BlockActionOverride, defaults []*BlockActionOverride, capabilities *SplitTunnelCapabilities) (allowlist bool, allow []string, deny []string) {
	overrides := testingSplitOverrides(rules...)
	for _, rule := range defaults {
		overrides.Add(rule)
	}
	plan := NewSplitTunnelPlan(overrides, capabilities)
	allow = testingSplitStrings(plan.TunnelAppIds)
	slices.Sort(allow)
	deny = testingSplitStrings(plan.BypassAppIds)
	slices.Sort(deny)
	return plan.AppMode == SplitAppModeAllowlist, allow, deny
}

func TestSplitTunnelAndroidEdgeRulesMigrateLosslessly(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	// rules the sdk wrote for Android before the shared model's fields:
	// 1 a rule naming two apps, bypassed; 2 an app rule with no route; 3 an
	// app rule both local and pinned; 4 and 5 two rules for one app, the
	// include first; 6 an included app, so the tunnel is an allowlist
	legacyJson := `[
{"OverrideId":"01937a10-0000-7000-8000-000000000011","Hosts":null,"AppIds":["com.example.multi.one","com.example.multi.two"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a10-0000-7000-8000-000000000012","Hosts":null,"AppIds":["com.example.noroute"],"BlockOverride":null,"RouteOverride":null},
{"OverrideId":"01937a10-0000-7000-8000-000000000013","Hosts":null,"AppIds":["com.example.localpin"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":true}},
{"OverrideId":"01937a10-0000-7000-8000-000000000014","Hosts":null,"AppIds":["com.example.twice"],"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":false}},
{"OverrideId":"01937a10-0000-7000-8000-000000000015","Hosts":null,"AppIds":["com.example.twice"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}},
{"OverrideId":"01937a10-0000-7000-8000-000000000016","Hosts":null,"AppIds":["com.example.include"],"BlockOverride":null,"RouteOverride":{"Local":false,"Pin":false}}
]`
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, ".block_action_overrides"), []byte(legacyJson), 0600); err != nil {
		t.Fatal(err)
	}
	before := localState.GetBlockActionOverrides().getAll()
	if len(before) != 6 {
		t.Fatalf("read %d legacy rules", len(before))
	}
	beforeJson, _ := json.Marshal(before)

	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	capabilities.SelfAppIds.Add("com.example.vpn")
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	after := localState.GetBlockActionOverrides().getAll()
	afterJson, _ := json.Marshal(after[:6])
	if string(beforeJson) != string(afterJson) {
		t.Fatalf("the stored rules changed:\n%s\n%s", beforeJson, afterJson)
	}
	// as Android's AppSplitMode.of and localOverrideAppIds read them: no route
	// is no rule (Android drew it Included, and applied nothing)
	wantModes := []string{SplitModeBypass, SplitModeDefault, SplitModeBypass, SplitModeInclude, SplitModeBypass, SplitModeInclude}
	for i, rule := range after[:6] {
		if mode := SplitRuleModeOf(rule); mode != wantModes[i] {
			t.Errorf("rule %d mode = %q, want %q", i, mode, wantModes[i])
		}
	}
	defaults := after[6:]
	if len(defaults) != len(splitTunnelDefaultBypassApps[SplitAppIdKindAndroidPackage]) {
		t.Fatalf("%d default rules", len(defaults))
	}

	// the builder sets, with the include (allowlist) and without it (denylist)
	for _, rules := range [][]*BlockActionOverride{before, before[:5]} {
		legacyAllowlist, legacyAllow, legacyDeny := testingAndroidLegacyAppSplit(rules, 33)
		allowlist, allow, deny := testingAndroidPlanAppSplit(rules, defaults, capabilities)
		if legacyAllowlist != allowlist {
			t.Fatalf("allowlist: android %t, plan %t", legacyAllowlist, allowlist)
		}
		if allowlist && !reflect.DeepEqual(allow, legacyAllow) {
			t.Fatalf("allow set: android %v, plan %v", legacyAllow, allow)
		}
		if !allowlist && !reflect.DeepEqual(deny, legacyDeny) {
			t.Fatalf("deny set: android %v, plan %v", legacyDeny, deny)
		}
	}

	// the app rules screen draws one row per app, the first rule's mode
	device := testingSplitDevice(t)
	device.SetBlockActionOverrides(localState.GetBlockActionOverrides())
	vc := device.OpenAppSplitViewController()
	defer device.CloseViewController(vc)
	vc.SetCapabilities(capabilities)
	modes := map[string]string{}
	for _, row := range vc.GetSnapshot().Rows.getAll() {
		if _, ok := modes[row.AppId]; ok {
			t.Fatalf("two rows for %s", row.AppId)
		}
		modes[row.AppId] = row.Mode
	}
	for appId, mode := range map[string]string{
		"com.example.multi.one": SplitModeBypass,
		"com.example.multi.two": SplitModeBypass,
		"com.example.localpin":  SplitModeBypass,
		"com.example.twice":     SplitModeInclude,
		"com.example.include":   SplitModeInclude,
	} {
		if modes[appId] != mode {
			t.Errorf("row %s mode = %q, want %q", appId, modes[appId], mode)
		}
	}
	if _, ok := modes["com.example.noroute"]; ok {
		t.Error("an app rule with no route is drawn as a rule")
	}
}

// A rule with hosts and apps, which Android never wrote but could have stored
// (connect applied its hosts to every app), splits into a host rule that
// keeps the id and an app rule, and the two do what the one did.
func TestSplitTunnelAndroidMixedRuleSplitsAndKeepsItsEffect(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	legacyJson := `[
{"OverrideId":"01937a10-0000-7000-8000-000000000021","Hosts":["**.example.com","192.0.2.0/24"],"AppIds":["com.example.mixed"],"BlockOverride":null,"RouteOverride":{"Local":true,"Pin":false}}
]`
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, ".block_action_overrides"), []byte(legacyJson), 0600); err != nil {
		t.Fatal(err)
	}
	before := localState.GetBlockActionOverrides().getAll()
	capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, 33)
	if err := localState.MigrateSplitTunnelRules(capabilities, nil); err != nil {
		t.Fatal(err)
	}
	after := localState.GetBlockActionOverrides().getAll()
	if len(after) < 2 {
		t.Fatalf("%d rules after the migration", len(after))
	}
	host, app := after[0], after[1]
	if host.OverrideId.String() != before[0].OverrideId.String() || SplitRuleKindOf(host) != SplitRuleKindHost ||
		!reflect.DeepEqual(testingSplitStrings(host.Hosts), []string{"**.example.com", "192.0.2.0/24"}) || SplitRuleModeOf(host) != SplitModeBypass {
		t.Fatalf("host rule = %+v", host)
	}
	if SplitRuleKindOf(app) != SplitRuleKindApp || !reflect.DeepEqual(testingSplitStrings(app.AppIds), []string{"com.example.mixed"}) || SplitRuleModeOf(app) != SplitModeBypass {
		t.Fatalf("app rule = %+v", app)
	}
	// the hosts reach connect as before; the app bypasses as before
	if decision := SplitHostDecision(localState.GetBlockActionOverrides(), "www.example.com"); !decision.Matched || decision.Mode != SplitModeBypass {
		t.Fatalf("host decision = %+v", decision)
	}
	legacyAllowlist, _, legacyDeny := testingAndroidLegacyAppSplit(before, 33)
	allowlist, _, deny := testingAndroidPlanAppSplit(after, nil, capabilities)
	if legacyAllowlist || allowlist || !reflect.DeepEqual(deny, legacyDeny) {
		t.Fatalf("deny set: android %v, plan %v", legacyDeny, deny)
	}
}

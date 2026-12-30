package sdk

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// Android Auto is outside the VPN by default (owner, 2026-12-30): without a
// cable it ties its connection to the car's Wi-Fi, which Android refuses an app
// inside a VPN. The rule is a default like Android's others: visible, added
// once, removed for good, and nothing but Android Auto follows it.

const testingAndroidAuto = "com.google.android.projection.gearhead"

// The defaults an install has from before Android Auto was one.
func testingEarlierAndroidDefaults() []string {
	return slices.DeleteFunc(
		slices.Clone(splitTunnelDefaultBypassApps[SplitAppIdKindAndroidPackage]),
		func(appId string) bool { return appId == testingAndroidAuto },
	)
}

func testingMigratedRules(t *testing.T, localState *LocalState, apiLevel int) *BlockActionOverrideList {
	t.Helper()
	if err := localState.MigrateSplitTunnelRules(NewSplitTunnelCapabilities(SplitPlatformAndroid, apiLevel), nil); err != nil {
		t.Fatal(err)
	}
	return localState.GetBlockActionOverrides()
}

func testingRulesNaming(rules *BlockActionOverrideList, appId string) []*BlockActionOverride {
	named := []*BlockActionOverride{}
	for _, rule := range rules.getAll() {
		if rule.AppIds != nil && rule.AppIds.Contains(appId) {
			named = append(named, rule)
		}
	}
	return named
}

func testingRulesWithout(rules *BlockActionOverrideList, appId string) *BlockActionOverrideList {
	kept := testingSplitOverrides()
	for _, rule := range rules.getAll() {
		if rule.AppIds == nil || !rule.AppIds.Contains(appId) {
			kept.Add(rule)
		}
	}
	return kept
}

// With any rules of the user and on every Android version, Android Auto is
// outside and every other app is where it is without its rule. Without the rule
// it is inside, but for an allowlist, where every app that is not named is out.
func TestSplitTunnelAndroidAutoIsOutsideWithAnyRules(t *testing.T) {
	const include, bypass, pin, other = "com.example.include", "com.example.bypass", "com.example.pin", "com.example.other"
	host := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testingSplitList("**.example.com"),
		RouteOverride: &RouteOverride{Local: true},
	}
	ruleSets := []struct {
		name      string
		rules     []*BlockActionOverride
		allowlist bool
	}{
		{"no rules", nil, false},
		{"an app outside", []*BlockActionOverride{testingSplitAppRule(bypass, true, false)}, false},
		{"a pinned app", []*BlockActionOverride{testingSplitAppRule(pin, false, true)}, false},
		{"a host outside", []*BlockActionOverride{host}, false},
		{"only one app inside", []*BlockActionOverride{testingSplitAppRule(include, false, false)}, true},
		{"every kind", []*BlockActionOverride{
			testingSplitAppRule(include, false, false), testingSplitAppRule(bypass, true, false), testingSplitAppRule(pin, false, true), host,
		}, true},
	}
	for _, ruleSet := range ruleSets {
		for _, apiLevel := range []int{26, 28, 29, 32, 33, 36} {
			localState := newLocalState(context.Background(), t.TempDir())
			if ruleSet.rules != nil {
				if err := localState.SetBlockActionOverrides(testingSplitOverrides(ruleSet.rules...)); err != nil {
					t.Fatal(err)
				}
			}
			rules := testingMigratedRules(t, localState, apiLevel)
			capabilities := NewSplitTunnelCapabilities(SplitPlatformAndroid, apiLevel)
			plan := NewSplitTunnelPlan(rules, capabilities)
			without := NewSplitTunnelPlan(testingRulesWithout(rules, testingAndroidAuto), capabilities)

			if !SplitTunnelAppOutside(plan, testingAndroidAuto) {
				t.Errorf("%s, API %d: Android Auto is inside", ruleSet.name, apiLevel)
			}
			if outside := SplitTunnelAppOutside(without, testingAndroidAuto); outside != ruleSet.allowlist {
				t.Errorf("%s, API %d: without its rule Android Auto is outside %t, want %t", ruleSet.name, apiLevel, outside, ruleSet.allowlist)
			}
			if plan.AppMode != without.AppMode ||
				!reflect.DeepEqual(testingSplitStrings(plan.TunnelAppIds), testingSplitStrings(without.TunnelAppIds)) ||
				!reflect.DeepEqual(testingSplitStrings(plan.PinnedAppIds), testingSplitStrings(without.PinnedAppIds)) ||
				!reflect.DeepEqual(testingSplitStrings(plan.BypassHostRoutes), testingSplitStrings(without.BypassHostRoutes)) {
				t.Errorf("%s, API %d: the rule changed more than its app: %+v, without it %+v", ruleSet.name, apiLevel, plan, without)
			}
			for _, appId := range append(testingEarlierAndroidDefaults(), include, bypass, pin, other) {
				if SplitTunnelAppOutside(plan, appId) != SplitTunnelAppOutside(without, appId) {
					t.Errorf("%s, API %d: the rule moved %s", ruleSet.name, apiLevel, appId)
				}
				for _, killSwitch := range []bool{false, true} {
					if SplitTunnelAppHeldByKillSwitch(plan, appId, killSwitch, false) != SplitTunnelAppHeldByKillSwitch(without, appId, killSwitch, false) {
						t.Errorf("%s, API %d, kill switch %t: the rule changed what holds %s", ruleSet.name, apiLevel, killSwitch, appId)
					}
				}
			}
		}
	}
}

// An install that has the earlier defaults gets this one at its next start,
// once. Its own rules stay byte for byte, and a default it removed stays gone.
func TestSplitTunnelAndroidAutoComesOnceToAnInstallWithRules(t *testing.T) {
	home := t.TempDir()
	localState := newLocalState(context.Background(), home)
	earlier := testingEarlierAndroidDefaults()
	recordBytes, err := json.Marshal(&splitTunnelMigrationRecord{SeededAppIds: map[string][]string{SplitAppIdKindAndroidPackage: earlier}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localState.localStorageDir, splitTunnelMigrationFileName), recordBytes, 0600); err != nil {
		t.Fatal(err)
	}
	// the user removed every default but the first, and has a rule of their own
	stored := testingSplitOverrides(
		testingSplitAppRule(earlier[0], true, false),
		testingSplitAppRule("com.example.pin", false, true),
	)
	if err := localState.SetBlockActionOverrides(stored); err != nil {
		t.Fatal(err)
	}
	before, _ := json.Marshal(localState.GetBlockActionOverrides().getAll())

	rules := testingMigratedRules(t, localState, 33)
	if rules.Len() != 3 {
		t.Fatalf("%d rules, want the two there were and Android Auto's", rules.Len())
	}
	kept, _ := json.Marshal(rules.getAll()[:2])
	if string(kept) != string(before) {
		t.Fatalf("the stored rules changed:\n%s\n%s", before, kept)
	}
	named := testingRulesNaming(rules, testingAndroidAuto)
	if len(named) != 1 || SplitRuleModeOf(named[0]) != SplitModeBypass || named[0].Origin != SplitRuleOriginDefault || named[0].AppIdKind != SplitAppIdKindAndroidPackage {
		t.Fatalf("Android Auto's rules = %+v", named)
	}

	// the next starts, on the same storage, add nothing
	first, _ := json.Marshal(rules.getAll())
	for range 2 {
		again, _ := json.Marshal(testingMigratedRules(t, newLocalState(context.Background(), home), 33).getAll())
		if string(again) != string(first) {
			t.Fatalf("a later start changed the rules:\n%s\n%s", first, again)
		}
	}
}

// The user takes the rule away in the app rules screen: Android Auto is inside
// the VPN, now and after every later start.
func TestSplitTunnelAndroidAutoRuleRemovedStaysRemoved(t *testing.T) {
	home := t.TempDir()
	localState := newLocalState(context.Background(), home)
	device := testingSplitDevice(t)
	device.SetBlockActionOverrides(testingMigratedRules(t, localState, 33))
	vc := device.OpenAppSplitViewController()
	defer device.CloseViewController(vc)
	vc.SetCapabilities(NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
	installed := NewSplitInstalledAppList()
	installed.Add(&SplitInstalledApp{AppId: testingAndroidAuto, Name: "Android Auto"})
	vc.SetInstalledApps(installed)

	rowOf := func() *SplitAppRow {
		for _, row := range vc.GetSnapshot().Rows.getAll() {
			if row.AppId == testingAndroidAuto {
				return row
			}
		}
		return nil
	}
	if row := rowOf(); row == nil || row.Mode != SplitModeBypass || row.Origin != SplitRuleOriginDefault {
		t.Fatalf("Android Auto's row = %+v, want the default bypass", row)
	}
	vc.SetAppMode(testingAndroidAuto, SplitModeDefault)
	if row := rowOf(); row != nil && row.Mode != SplitModeDefault {
		t.Fatalf("Android Auto's row after its rule was removed = %+v", row)
	}

	if err := localState.SetBlockActionOverrides(device.GetBlockActionOverrides()); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rules := testingMigratedRules(t, newLocalState(context.Background(), home), 33)
		if named := testingRulesNaming(rules, testingAndroidAuto); len(named) != 0 {
			t.Fatalf("the removed rule came back: %+v", named)
		}
		plan := NewSplitTunnelPlan(rules, NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
		if plan.AppMode != SplitAppModeDenylist || SplitTunnelAppOutside(plan, testingAndroidAuto) {
			t.Fatalf("Android Auto is outside with its rule removed (%s)", plan.AppMode)
		}
	}
}

// A rule the user already has for Android Auto stays the only one.
func TestSplitTunnelAndroidAutoKeepsTheUsersRule(t *testing.T) {
	for _, mode := range []string{SplitModeInclude, SplitModePin, SplitModeBypass} {
		localState := newLocalState(context.Background(), t.TempDir())
		userRule := NewSplitAppRule(testingAndroidAuto, SplitAppIdKindAndroidPackage, mode)
		if err := localState.SetBlockActionOverrides(testingSplitOverrides(userRule)); err != nil {
			t.Fatal(err)
		}
		rules := testingMigratedRules(t, localState, 33)
		named := testingRulesNaming(rules, testingAndroidAuto)
		if len(named) != 1 || SplitRuleModeOf(named[0]) != mode || named[0].Origin != SplitRuleOriginUser {
			t.Fatalf("%s: Android Auto's rules = %+v", mode, named)
		}
		plan := NewSplitTunnelPlan(rules, NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))
		if outside := SplitTunnelAppOutside(plan, testingAndroidAuto); outside != (mode == SplitModeBypass) {
			t.Fatalf("%s: outside %t", mode, outside)
		}
	}
}

// The rule is Android's: no other platform has it.
func TestSplitTunnelAndroidAutoIsNoDefaultElsewhere(t *testing.T) {
	for kind, appIds := range splitTunnelDefaultBypassApps {
		if contains := slices.Contains(appIds, testingAndroidAuto); contains != (kind == SplitAppIdKindAndroidPackage) {
			t.Errorf("%s: default %t", kind, contains)
		}
	}
	if !SplitTunnelDefaultBypassApps(SplitAppIdKindAndroidPackage).Contains(testingAndroidAuto) {
		t.Error("the apps read no default for Android Auto")
	}
}

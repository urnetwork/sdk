//go:build !ios_extension

// A split tunnel rule changed just as the enforcement or a rules screen opens
// counts: each listens for the device's changes and then asks for the rules,
// and a change in between was replaced by the older answer until the next
// change. The app then used the VPN, or went past it, against its rule, and
// the screens showed the old rule.
package sdk

import (
	"reflect"
	"testing"
)

// A device whose rules change once while they are being read: the change is
// told first, and the answer is the rules before it.
type testingRuleChangeDuringReadDevice struct {
	*DeviceLocal
	rule *BlockActionOverride
}

func (self *testingRuleChangeDuringReadDevice) GetBlockActionOverrides() *BlockActionOverrideList {
	overrides := self.DeviceLocal.GetBlockActionOverrides()
	if rule := self.rule; rule != nil {
		self.rule = nil
		self.DeviceLocal.AddBlockActionOverride(rule)
	}
	return overrides
}

func TestSplitTunnelRuleChangedAsTheEnforcementOpensIsEnforced(t *testing.T) {
	chat := `C:\Apps\Chat\chat.exe`
	device := &testingRuleChangeDuringReadDevice{
		DeviceLocal: testingSplitDevice(t),
		rule:        NewSplitAppRule(chat, SplitAppIdKindWindowsExePath, SplitModeBypass),
	}
	enforcement := newSplitTunnelEnforcement(t.Context(), device)
	defer enforcement.Close()
	enforcement.SetCapabilities(NewSplitTunnelCapabilities(SplitPlatformWindows, 10))
	adapter := &testingSplitAdapter{plans: make(chan *SplitTunnelPlan, 8)}
	enforcement.SetAdapter(adapter)

	first := adapter.next(t)
	if first.AppMode != SplitAppModeDenylist || !reflect.DeepEqual(testingSplitStrings(first.BypassAppIds), []string{chat}) {
		t.Fatalf("the first plan has mode %s, bypass %v, without the changed rule", first.AppMode, testingSplitStrings(first.BypassAppIds))
	}
}

func TestSplitTunnelRuleChangedAsTheRulesScreenOpensIsShown(t *testing.T) {
	device := &testingRuleChangeDuringReadDevice{
		DeviceLocal: testingSplitDevice(t),
		rule:        NewSplitHostRule(testingSplitList("example.com"), SplitModeBypass),
	}
	vc := newSplitRulesViewController(t.Context(), device)
	defer vc.Close()

	if snapshot := vc.GetSnapshot(); !snapshot.Loaded || snapshot.Rules.Len() != 1 || snapshot.BypassCount != 1 {
		t.Fatalf("the screen shows loaded=%t rules=%d bypass=%d, without the changed rule", snapshot.Loaded, snapshot.Rules.Len(), snapshot.BypassCount)
	}
}

func TestSplitTunnelRuleChangedAsTheAppsScreenOpensIsShown(t *testing.T) {
	device := &testingRuleChangeDuringReadDevice{
		DeviceLocal: testingSplitDevice(t),
		rule:        NewSplitAppRule("com.example.chat", SplitAppIdKindAndroidPackage, SplitModeBypass),
	}
	vc := newAppSplitViewController(t.Context(), device)
	defer vc.Close()
	vc.SetCapabilities(NewSplitTunnelCapabilities(SplitPlatformAndroid, 33))

	if snapshot := vc.GetSnapshot(); !snapshot.Loaded || snapshot.Rows.Len() != 1 || snapshot.BypassCount != 1 {
		t.Fatalf("the screen shows loaded=%t rows=%d bypass=%d, without the changed rule", snapshot.Loaded, snapshot.Rows.Len(), snapshot.BypassCount)
	}
}

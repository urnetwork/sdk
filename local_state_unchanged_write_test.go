//go:build !ios_extension

package sdk

// The apps mirror the device's settings into their own local state on every
// read and report: each listener report (provide mode, the rating and referral
// flags, the default location, ...), each re-read of a connected device's dns
// settings, each split rule report. And the app's DeviceRemote saves the dns
// settings, split rules and blocker for the next remote on every report and
// every getter answer of its device (device_remote_saved_settings.go). Most of
// these carry the value the file already holds.
//
// iOS 2026.11.28, the first App Store version with the remote's saves, wrote
// 1.1 GB in 24 hours on three iPhones in the app's Go code (Apple's
// DISK_WRITES diagnostics: open, write, close and rename, the two write
// shapes here). A value the file already holds must not be written again.

import (
	"bytes"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

// A time no write made by the test can carry: a file still dated so after a
// setter ran was not written by it.
var testingUnchangedWriteMarkTime = time.Unix(1_000_000_000, 0)

// Each setter the apps call to mirror a device report, given the value its
// file holds, leaves the file unwritten; given another value, writes it.
func TestLocalStateSettersDoNotRewriteTheValueTheFileHolds(t *testing.T) {
	networkSpace, _ := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()

	splitRules := []*BlockActionOverrideList{
		newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("bank.example", true)),
		newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("mail.example", false)),
	}
	dnsSettings := []*DnsResolverSettings{
		newSavedSettingsTestCustomDnsSettings(),
		GetDefaultDnsResolverSettings(),
	}
	locations := []*ConnectLocation{
		{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "first.example"},
		{ConnectLocationId: &ConnectLocationId{LocationId: NewId()}, Name: "second.example"},
	}
	provideModes := []ProvideMode{ProvideModePublic, ProvideModeNone}
	provideNetworkModes := []ProvideNetworkMode{ProvideNetworkModeAll, ProvideNetworkModeWiFi}
	provideControlModes := []ProvideControlMode{ProvideControlModeAlways, ProvideControlModeNever}

	cases := []struct {
		setter string
		file   string
		// sets the case's first (0) or second (1) value
		set func(value int) error
	}{
		{"SetProvideMode", ".provide_mode", func(value int) error {
			return localState.SetProvideMode(provideModes[value])
		}},
		{"SetProvideNetworkMode", ".provide_network_mode", func(value int) error {
			return localState.SetProvideNetworkMode(provideNetworkModes[value])
		}},
		{"SetProvideControlMode", provideControlModeFileName, func(value int) error {
			return localState.SetProvideControlMode(provideControlModes[value])
		}},
		{"SetProvideControlMode (default version)", provideControlModeDefaultVersionFileName, func(value int) error {
			return localState.SetProvideControlMode(provideControlModes[0])
		}},
		{"SetRouteLocal", ".route_local-2", func(value int) error {
			return localState.SetRouteLocal(value == 0)
		}},
		{"SetBlockerEnabled", ".blocker_enabled", func(value int) error {
			return localState.SetBlockerEnabled(value == 0)
		}},
		{"SetBlockActionOverrides", ".block_action_overrides", func(value int) error {
			return localState.SetBlockActionOverrides(splitRules[value])
		}},
		{"SetDnsResolverSettings", ".dns_resolver_settings", func(value int) error {
			return localState.SetDnsResolverSettings(dnsSettings[value])
		}},
		{"SetDefaultLocation", ".default_location", func(value int) error {
			return localState.SetDefaultLocation(locations[value])
		}},
		{"SetConnectLocation", ".connect_location", func(value int) error {
			return localState.SetConnectLocation(locations[value])
		}},
		{"SetLogVerbosity", ".log_verbosity", func(value int) error {
			return localState.SetLogVerbosity(1 + value)
		}},
		{"SetRoutingTier", ".routing_tier", func(value int) error {
			return localState.SetRoutingTier(1 + value)
		}},
		{"SetCanShowRatingDialog", ".can_show_rating_dialog", func(value int) error {
			return localState.SetCanShowRatingDialog(value == 0)
		}},
		{"SetCanPromptIntroFunnel", ".can_prompt_intro_funnel", func(value int) error {
			return localState.SetCanPromptIntroFunnel(value == 0)
		}},
		{"SetCanRefer", ".can_refer", func(value int) error {
			return localState.SetCanRefer(value == 0)
		}},
		{"SetVpnInterfaceWhileOffline", ".vpn_interface_while_offline", func(value int) error {
			return localState.SetVpnInterfaceWhileOffline(value == 0)
		}},
		{"SetAllowForeground", ".allow_foreground", func(value int) error {
			return localState.SetAllowForeground(value == 0)
		}},
	}
	for _, c := range cases {
		path := filepath.Join(localState.localStorageDir, c.file)
		if err := c.set(0); err != nil {
			t.Errorf("%s: %v", c.setter, err)
			continue
		}
		saved, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s did not write %s: %v", c.setter, c.file, err)
			continue
		}
		if err := os.Chtimes(path, testingUnchangedWriteMarkTime, testingUnchangedWriteMarkTime); err != nil {
			t.Fatal(err)
		}

		// the mirror of a report that carries the value the file holds
		if err := c.set(0); err != nil {
			t.Errorf("%s: %v", c.setter, err)
			continue
		}
		if info, err := os.Stat(path); err != nil || !info.ModTime().Equal(testingUnchangedWriteMarkTime) {
			t.Errorf("%s wrote %s again with the value it holds", c.setter, c.file)
		}
		if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, saved) {
			t.Errorf("%s changed %s with the value it holds", c.setter, c.file)
		}

		if c.file == provideControlModeDefaultVersionFileName {
			// the version is the same for every mode
			continue
		}
		// a change is written
		if err := c.set(1); err != nil {
			t.Errorf("%s: %v", c.setter, err)
			continue
		}
		if after, err := os.ReadFile(path); err != nil || bytes.Equal(after, saved) {
			t.Errorf("%s did not write a changed value to %s", c.setter, c.file)
		}
	}
}

// The app's DeviceRemote saves what its device reports for the next remote. A
// device reports its dns settings, split rules and blocker again and again
// with the same values (each sync, each attach, each getter answer): only the
// first report of a value is written.
func TestDeviceRemoteWritesARepeatedReportOfTheSameSettingsOnce(t *testing.T) {
	testingWithDnsPresetCatalog(t)
	networkSpace, byJwt := newSavedSettingsTestSpace(t)
	localState := networkSpace.GetAsyncLocalState().GetLocalState()
	var commits atomic.Int64
	localState.testingBeforePreferenceCommit = func(string) error {
		commits.Add(1)
		return nil
	}

	deviceRemote := newTestDeviceRemoteWithNoServiceInSpace(t, networkSpace, byJwt)
	dnsSettings := ownDnsResolverSettings(newSavedSettingsTestPresetDnsSettings(t))
	splitRules := newSavedSettingsTestSplitRules(newSavedSettingsTestSplitRule("bank.example", true))
	for range 4 {
		reportSavedSettingsTestDnsSettings(t, deviceRemote, dnsSettings)
		reportSavedSettingsTestSplitRules(t, deviceRemote, splitRules)
		reportSavedSettingsTestBlocker(t, deviceRemote, true)
		waitForSavedSettingsTestSaves(t, networkSpace)
	}
	if n := commits.Load(); n != 3 {
		t.Fatalf("four reports of the same three settings wrote %d times, want 3", n)
	}
	if !sameSavedSettingsTestDnsSettings(localState.GetDnsResolverSettings(), dnsSettings) {
		t.Fatal("the dns settings the device reported were not saved")
	}

	// a changed report is written
	reportSavedSettingsTestBlocker(t, deviceRemote, false)
	waitForSavedSettingsTestSaves(t, networkSpace)
	if n := commits.Load(); n != 4 {
		t.Fatalf("a changed blocker report brought the writes to %d, want 4", n)
	}
}

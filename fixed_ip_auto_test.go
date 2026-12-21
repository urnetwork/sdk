//go:build !ios_extension

package sdk

// Fixed IP in Auto (owner 2026-12-08: "Allow it in Auto"): the drawer's Fixed
// IP switch in Auto makes a profile of one exit, chosen by Auto's criteria,
// read back as Fixed IP, with the backup applying as in Web and Streaming;
// Unique IP still wins.

import (
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Auto with Fixed IP builds a Fixed IP profile that stays Auto for the drawer,
// with no window size limit of Auto's own, and the device installs it as
// connect's Fixed IP: one exit in the window Auto sends most flows to first,
// the quality window (connect selectWindowTypes).
func TestAutoFixedIpBuildsAFixedIpProfile(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	// a chosen most is Auto's window size limit, which one exit has no use for
	if err := localState.SetMaxProviders(6); err != nil {
		t.Fatal(err)
	}
	for _, windowType := range []string{WindowTypeAuto, ""} {
		profile := localState.BuildPerformanceProfile(windowType, true, false, true)
		if profile.WindowType != WindowTypeAuto {
			t.Fatalf("%q: built window type %q, want auto for the drawer", windowType, profile.WindowType)
		}
		if !IsFixedIpPerformanceProfile(profile) {
			t.Fatalf("%q: Auto with Fixed IP does not read back as Fixed IP: %+v %+v", windowType, profile, profile.WindowSize)
		}
		if profile.AutoWindowSizeLimit != 0 {
			t.Fatalf("%q: Auto with Fixed IP is limited to %d", windowType, profile.AutoWindowSizeLimit)
		}
		if err := validatePerformanceProfile(profile); err != nil {
			t.Fatalf("%q: the device refuses the built profile: %v", windowType, err)
		}
		installed := toConnectPerformanceProfile(profile)
		fixedWindowType, fixedWindowSize, fixed := installed.FixedWindow()
		if !fixed || fixedWindowType != connect.WindowTypeQuality || fixedWindowSize.FixedWindowSize != 1 {
			t.Fatalf("%q: installed %+v, want one exit in the quality window", windowType, installed)
		}
	}
	// a Fixed IP profile in Auto that carries Auto's limit anyway, as a
	// caller that builds its own could: one exit takes no window size limit
	// from the profile, as Web's and Streaming's windows take none
	limited := localState.BuildPerformanceProfile(WindowTypeAuto, true, false, true)
	limited.AutoWindowSizeLimit = 3
	if limit := deviceWindowSizeLimit(9, limited); limit != 9 {
		t.Fatalf("Auto's Fixed IP took a window size limit of %d from the profile", limit)
	}
	// without Fixed IP Auto stays Auto, limited by the chosen most
	auto := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true)
	if IsFixedIpPerformanceProfile(auto) || auto.AutoWindowSizeLimit != 6 {
		t.Fatalf("Auto without Fixed IP built %+v", auto)
	}
	if _, _, fixed := toConnectPerformanceProfile(auto).FixedWindow(); fixed {
		t.Fatal("Auto without Fixed IP installed a fixed window")
	}
}

// The backup applies to Auto's Fixed IP exactly as to Web's and Streaming's:
// carried on the profile and installed on the connection as the same spec.
func TestAutoFixedIpInstallsTheBackup(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	backup := testingNewExitPlaces().region
	if err := localState.SetFixedIpBackup(backup); err != nil {
		t.Fatal(err)
	}
	auto := localState.BuildPerformanceProfile(WindowTypeAuto, true, false, true)
	web := localState.BuildPerformanceProfile(WindowTypeQuality, true, false, true)
	if auto.FixedIpBackup == nil || *auto.FixedIpBackup != *web.FixedIpBackup {
		t.Fatalf("Auto's Fixed IP carries %+v, Web's %+v", auto.FixedIpBackup, web.FixedIpBackup)
	}
	installed := toConnectPerformanceProfile(auto).FixedIpBackup
	want := &connect.ProviderSpec{LocationId: ptr(backup.ConnectLocationId.LocationId.toConnectId())}
	if !providerSpecsMatch(installed, want) {
		t.Fatalf("Auto's Fixed IP installs %+v, want %+v", installed, want)
	}
	// without Fixed IP Auto carries none
	if profile := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true); profile.FixedIpBackup != nil {
		t.Fatalf("Auto without Fixed IP carries %+v", profile.FixedIpBackup)
	}
}

// Turning Fixed IP on or off in Auto, or changing its backup, is a change of
// the connection, which the device hands the live windows; Auto's Fixed IP and
// Web's install the same connection, so moving between them is not.
func TestAutoFixedIpIsAChangeForTheConnection(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().country); err != nil {
		t.Fatal(err)
	}
	auto := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true)
	autoFixed := localState.BuildPerformanceProfile(WindowTypeAuto, true, false, true)
	webFixed := localState.BuildPerformanceProfile(WindowTypeQuality, true, false, true)
	if performanceProfilesEqual(auto, autoFixed) {
		t.Fatal("Fixed IP on in Auto is no change for the connection")
	}
	if !performanceProfilesEqual(autoFixed, webFixed) {
		t.Fatal("Auto's Fixed IP and Web's install different connections")
	}
	if performanceProfileValuesEqual(autoFixed, webFixed) {
		t.Fatal("Auto's Fixed IP and Web's are the same value for the drawer")
	}
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().city); err != nil {
		t.Fatal(err)
	}
	if performanceProfilesEqual(autoFixed, localState.BuildPerformanceProfile(WindowTypeAuto, true, false, true)) {
		t.Fatal("a new backup for Auto's Fixed IP is no change for the connection")
	}
}

// Unique IP wins over Auto's Fixed IP as over Web's: the backup is not
// installed.
func TestUniqueIpWinsOverAutoFixedIp(t *testing.T) {
	localState := testingAdvancedLocalState(t)
	if err := localState.SetFixedIpBackup(testingNewExitPlaces().country); err != nil {
		t.Fatal(err)
	}
	if err := localState.SetUniqueIp(true); err != nil {
		t.Fatal(err)
	}
	profile := localState.BuildPerformanceProfile(WindowTypeAuto, true, false, true)
	if !profile.UniqueIp {
		t.Fatal("the built profile does not carry Unique IP")
	}
	if installed := toConnectPerformanceProfile(profile).FixedIpBackup; installed != nil {
		t.Fatalf("Unique IP installed the backup %+v", installed)
	}
}

// On the composed path: a device in Auto with Fixed IP holds exactly one exit
// of its destination, and moves to the backup when that exit goes offline,
// as Web's Fixed IP does.
func TestAutoFixedIpHoldsOneExitAndMovesToTheBackup(t *testing.T) {
	testingFixedIpBubble(t, func(t *testing.T, network *testingFixedIpNetwork) {
		fixedExit := network.addProvider()
		backup := network.addProvider()
		other := network.addProvider()
		network.setDiscovered(fixedExit)

		device := newTestingFixedIpDevice(t, network)
		if err := device.localState.SetFixedIpBackup(testingFixedIpExitBackup(backup)); err != nil {
			t.Fatal(err)
		}
		device.applyProfile(WindowTypeAuto, true)
		device.connect(t)
		device.waitConnectedTo(t, "the fixed exit", time.Minute, fixedExit)
		// discovery has another provider: Auto's Fixed IP keeps its one exit
		network.setDiscovered(fixedExit, other)
		device.requireStillConnectedTo(t, "one exit", time.Minute, fixedExit)

		device.loseFixedExit(t, fixedExit)
		device.waitConnectedTo(t, "the backup", testingFixedIpFailoverBound(), backup)
	})
}

// The rule every app enables its Fixed IP switch from: Auto, Web and
// Streaming, and an unset window type, which is Auto.
func TestCanUseFixedIpInEveryMode(t *testing.T) {
	for _, windowType := range []string{WindowTypeAuto, WindowTypeQuality, WindowTypeSpeed, ""} {
		if !CanUseFixedIp(windowType) {
			t.Errorf("%q cannot use Fixed IP", windowType)
		}
	}
	if CanUseFixedIp("not-a-window-type") {
		t.Error("an unknown window type can use Fixed IP")
	}
	// an unknown window type builds Auto without Fixed IP
	localState := testingAdvancedLocalState(t)
	if profile := localState.BuildPerformanceProfile("not-a-window-type", true, false, true); IsFixedIpPerformanceProfile(profile) {
		t.Fatalf("an unknown window type built Fixed IP: %+v", profile)
	}
}

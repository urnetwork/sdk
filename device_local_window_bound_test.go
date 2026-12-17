package sdk

import (
	"testing"
)

// A Web or Streaming window of a memory-targeted device is held to the
// providers the mobile memory policy gives Auto's quality window: 5 at the
// 32 MiB target of iOS and the hosted proxies, 10 at Android's 64 MiB. The
// profiles every app built before the advanced settings (2 to 4, Fixed IP's
// one), Auto, and a desktop keep their window as set.
func TestProfileWindowIsHeldToTheMobileMemoryPolicy(t *testing.T) {
	window := func(windowType string, min int, max int) *PerformanceProfile {
		return &PerformanceProfile{
			WindowType: windowType,
			WindowSize: &WindowSizeSettings{WindowSizeMin: min, WindowSizeMax: max},
		}
	}
	const mib = 1024 * 1024
	cases := []struct {
		name    string
		profile *PerformanceProfile
		target  ByteCount
		mobile  bool
		wantMin int
		wantMax int
	}{
		{name: "web 3-8 at 32 MiB", profile: window(WindowTypeQuality, 3, 8), target: 32 * mib, mobile: true, wantMin: 3, wantMax: 5},
		{name: "streaming 6-8 at 32 MiB", profile: window(WindowTypeSpeed, 6, 8), target: 32 * mib, mobile: true, wantMin: 5, wantMax: 5},
		{name: "web 3-8 at 64 MiB", profile: window(WindowTypeQuality, 3, 8), target: 64 * mib, mobile: true, wantMin: 3, wantMax: 8},
		{name: "web 2-6 at 24 MiB", profile: window(WindowTypeQuality, 2, 6), target: 24 * mib, mobile: true, wantMin: 2, wantMax: 4},
		{name: "today's web at 24 MiB", profile: window(WindowTypeQuality, 2, 4), target: 24 * mib, mobile: true, wantMin: 2, wantMax: 4},
		{name: "fixed ip at 24 MiB", profile: window(WindowTypeSpeed, 1, 1), target: 24 * mib, mobile: true, wantMin: 1, wantMax: 1},
		{name: "desktop web 3-8", profile: window(WindowTypeQuality, 3, 8), target: 0, mobile: false, wantMin: 3, wantMax: 8},
		{name: "a desktop target", profile: window(WindowTypeQuality, 3, 8), target: 32 * mib, mobile: false, wantMin: 3, wantMax: 8},
	}
	for _, c := range cases {
		bounded := boundPerformanceProfileWindow(c.profile, c.target, c.mobile)
		if bounded.WindowSize.WindowSizeMin != c.wantMin || bounded.WindowSize.WindowSizeMax != c.wantMax {
			t.Errorf("%s: %d to %d, want %d to %d", c.name,
				bounded.WindowSize.WindowSizeMin, bounded.WindowSize.WindowSizeMax, c.wantMin, c.wantMax)
		}
		if c.profile.WindowSize.WindowSizeMax < c.wantMax || (bounded != c.profile) != (c.wantMax < c.profile.WindowSize.WindowSizeMax) {
			t.Errorf("%s: the profile as set changed, or a cut kept it", c.name)
		}
	}
	auto := &PerformanceProfile{WindowType: WindowTypeAuto, WindowSize: &WindowSizeSettings{WindowSizeMax: 9}}
	if bounded := boundPerformanceProfileWindow(auto, 32*mib, true); bounded != auto {
		t.Error("an auto profile was cut")
	}
	if boundPerformanceProfileWindow(nil, 32*mib, true) != nil {
		t.Error("no profile became one")
	}
}

// The device installs the held window and keeps reporting the profile as set:
// a phone device's connect profile for Web 6 to 8 is a fixed window of the
// policy's 5, not a sticky one.
func TestDeviceInstallsTheHeldWindow(t *testing.T) {
	device := &DeviceLocal{settings: DefaultLowMemoryDeviceLocalSettings()}
	profile := &PerformanceProfile{
		WindowType:            WindowTypeQuality,
		WindowSize:            &WindowSizeSettings{WindowSizeMin: 6, WindowSizeMax: 8},
		PostQuantumEncryption: true,
	}
	installed := device.installedPerformanceProfile(profile)
	if installed.WindowSize.WindowSizeMin != 5 || installed.WindowSize.WindowSizeMax != 5 ||
		installed.WindowSize.FixedWindowSize != 5 || !installed.PostQuantumEncryption {
		t.Fatalf("installed %+v", installed.WindowSize)
	}
	if stickyLike := installed.WindowSize.FixedWindowSize == 1; stickyLike {
		t.Fatal("the held window is Fixed IP's")
	}
	if profile.WindowSize.WindowSizeMin != 6 || profile.WindowSize.WindowSizeMax != 8 {
		t.Fatalf("the profile as set changed: %+v", profile.WindowSize)
	}
	desktop := &DeviceLocal{settings: DefaultDeviceLocalSettings()}
	if installed := desktop.installedPerformanceProfile(profile); installed.WindowSize.WindowSizeMax != 8 {
		t.Fatalf("a desktop device cut the window: %+v", installed.WindowSize)
	}
}

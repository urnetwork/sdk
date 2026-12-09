package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/connect"
)

// The spaces of the platform's own hosts check their api and connect names,
// and their family names, once the device is PQ-on; another operator's space
// has no policy, and an overridden url is not checked.
func TestSpacePlatformAuthPolicyChecksThePlatformsOwnNames(t *testing.T) {
	for _, hostName := range []string{"bringyour.com", "ur.network"} {
		key := NewNetworkSpaceKey(hostName, "main")
		values := &NetworkSpaceValues{}
		policy := newSpacePlatformAuthPolicy(key, values, ServiceUrl(key, values, "https", "api"), ServiceUrl(key, values, "wss", "connect"), nil)
		if policy == nil {
			t.Fatalf("%s has no policy", hostName)
		}
		names := []string{"api", "api-v4", "api-v6", "connect", "connect-v4", "connect-v6"}
		for _, name := range names {
			if policy.Applies(name + "." + hostName) {
				t.Errorf("%s.%s is checked while PQ-off", name, hostName)
			}
		}
		policy.SetPostQuantum(true)
		for _, name := range names {
			if !policy.Applies(name + "." + hostName) {
				t.Errorf("%s.%s is not checked while PQ-on", name, hostName)
			}
		}
		for _, name := range []string{"gossip." + hostName, hostName, "example.com"} {
			if policy.Applies(name) {
				t.Errorf("%s is checked", name)
			}
		}
	}
	key := NewNetworkSpaceKey("ur.network", "main")
	overridden := newSpacePlatformAuthPolicy(key, &NetworkSpaceValues{}, "https://api.other.example", ServiceUrl(key, &NetworkSpaceValues{}, "wss", "connect"), nil)
	overridden.SetPostQuantum(true)
	if overridden.Applies("api.other.example") || !overridden.Applies("connect.ur.network") {
		t.Error("an overridden url is checked, or a kept one is not")
	}
	for _, hostName := range []string{"space.example", "notur.network", ""} {
		key := NewNetworkSpaceKey(hostName, "main")
		if policy := newSpacePlatformAuthPolicy(key, &NetworkSpaceValues{}, ServiceUrl(key, &NetworkSpaceValues{}, "https", "api"), ServiceUrl(key, &NetworkSpaceValues{}, "wss", "connect"), nil); policy != nil {
			t.Errorf("a space of %q has a policy", hostName)
		}
	}
}

// A device checks only while its profile is PQ-on, and a hosted device never
// does.
func TestDevicePlatformAuthFollowsThePostQuantumProfile(t *testing.T) {
	settings := connect.DefaultClientStrategySettings()
	policy := connect.NewPlatformAuthPolicy(nil, []string{"api.space.example"}, []string{"connect.space.example"}, "", connect.DefaultPlatformAuthSettings())
	settings.PlatformAuthPolicy = policy
	strategy := connect.NewClientStrategy(t.Context(), settings)
	defer strategy.Close()

	device := &DeviceLocal{clientStrategy: strategy, settings: &DeviceLocalSettings{}}
	device.applyPlatformAuthProfile(DefaultPerformanceProfile())
	if !policy.PostQuantum() {
		t.Fatal("the default profile is PQ-on, and the device does not check")
	}
	off := DefaultPerformanceProfile()
	off.PostQuantumEncryption = false
	device.applyPlatformAuthProfile(off)
	if policy.PostQuantum() {
		t.Fatal("a PQ-off profile checks")
	}
	device.applyPlatformAuthProfile(DefaultPerformanceProfile())
	device.applyPlatformAuthProfile(nil)
	if policy.PostQuantum() {
		t.Fatal("no profile checks")
	}

	hosted := &DeviceLocal{clientStrategy: strategy, settings: &DeviceLocalSettings{HostedIncompatible: true}}
	hosted.applyPlatformAuthProfile(DefaultPerformanceProfile())
	if policy.PostQuantum() {
		t.Fatal("a hosted device checks")
	}
}

// The line in the logs a user sends with feedback has every outcome count
// and no name.
func TestLogPlatformAuthStats(t *testing.T) {
	lines := []string{}
	log := testKeyExchangeLogger{Logger: connect.DefaultLogger(), lines: &lines}
	settings := connect.DefaultClientStrategySettings()
	policy := connect.NewPlatformAuthPolicy(nil, []string{"api.space.example"}, nil, "", connect.DefaultPlatformAuthSettings())
	settings.PlatformAuthPolicy = policy
	strategy := connect.NewClientStrategy(t.Context(), settings)
	defer strategy.Close()
	policy.SetPostQuantum(true)
	logPlatformAuthStats(strategy, log)
	if len(lines) != 1 || !strings.Contains(lines[0], "post quantum=true") || strings.Contains(lines[0], "space.example") {
		t.Errorf("lines %q", lines)
	}
	logPlatformAuthStats(nil, log)
	if len(lines) != 1 {
		t.Errorf("lines %q", lines)
	}
}

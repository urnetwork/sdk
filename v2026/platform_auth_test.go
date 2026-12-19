package sdk

import (
	"context"
	"strings"
	"testing"

	"github.com/urnetwork/connect/v2026"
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

// The space's check follows its devices' post quantum setting with its key
// exchange policy: on while any device has it on, off when all are off, the
// default's with no device (NetworkSpace.setDevicePostQuantumEncryption).
func TestNetworkSpacePlatformAuthFollowsItsDevices(t *testing.T) {
	testingPostQuantumHeldHosts(t, "held.invalid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	space := newNetworkSpace(ctx, *NewNetworkSpaceKey("held.invalid", "main"), NetworkSpaceValues{}, t.TempDir())
	policy := space.clientStrategy.PlatformAuthPolicy()
	if policy == nil {
		t.Fatal("the space has no platform-auth policy")
	}
	check := func(when string, want bool) {
		t.Helper()
		if policy.PostQuantum() != want || policy.Applies("api.held.invalid") != want {
			t.Errorf("%s: the check is on %t, want %t", when, policy.PostQuantum(), want)
		}
	}
	check("no device", DefaultPostQuantumEncryption)
	offDevice, onDevice := new(int), new(int)
	space.setDevicePostQuantumEncryption(offDevice, false)
	check("one device off", false)
	space.setDevicePostQuantumEncryption(onDevice, true)
	check("one off, one on", true)
	space.removeDevicePostQuantumEncryption(onDevice)
	check("the one on closed", false)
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

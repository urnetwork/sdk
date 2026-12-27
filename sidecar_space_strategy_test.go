//go:build !ios_extension && !js

// The app's Sidecar dials as its network space does (network_space_strategy.go).

package sdk

import (
	"context"
	"net/netip"
	"slices"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A world whose space is a real one of a host that is nobody's, so nothing is dialed.
func newTestSpaceStrategyWorld(t *testing.T) *testSidecarWorld {
	t.Helper()
	world := newTestSidecarWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	world.space = newNetworkSpace(ctx, *NewNetworkSpaceKey("space.invalid", "main"), NetworkSpaceValues{}, t.TempDir())
	return world
}

// The core's strategy is made from the space's settings in force and takes each later change of the space's: before,
// the core dialed by connect's defaults whatever the person had set, so extenders, a VLESS server, a proxy or DoH
// servers of their own carried the app and not its Sidecar.
func TestSidecarDialsAsItsNetworkSpace(t *testing.T) {
	world := newTestSpaceStrategyWorld(t)
	space := world.space
	before := netip.MustParseAddr("192.0.2.7")
	space.setCustomExtenders(map[netip.Addr]string{before: "first"})

	var dial *connect.ClientStrategySettings
	local := world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			dial = settings.Connect.ClientStrategySettings
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore {
			return nil
		},
	})
	if dial.ExtenderDirectory != space.extenderDirectory || dial.EchConfigStore != space.clientStrategySettings.EchConfigStore ||
		!slices.Equal(dial.InternalDohDomains, space.clientStrategySettings.InternalDohDomains) || len(dial.InternalDohDomains) == 0 {
		t.Error("the core's strategy settings are not the space's")
	}
	followers := space.strategyFollowers.list()
	if len(followers) != 1 || followers[0] == space.clientStrategy {
		t.Fatalf("%d strategies follow the space, not the core's own", len(followers))
	}
	strategy := followers[0]
	if custom := strategy.CustomExtenders(); len(custom) != 1 || custom[before] != "first" {
		t.Errorf("the custom extenders set before the Sidecar opened: %v", custom)
	}
	if strategy.AlwaysUseExtenders() {
		t.Error("always use extenders is on before anybody turned it on")
	}

	after := netip.MustParseAddr("192.0.2.8")
	space.setCustomExtenders(map[netip.Addr]string{after: "second"})
	if custom := strategy.CustomExtenders(); len(custom) != 1 || custom[after] != "second" {
		t.Errorf("the custom extenders set since: %v", custom)
	}
	space.setAlwaysUseExtenders(true)
	if !strategy.AlwaysUseExtenders() || !space.clientStrategy.AlwaysUseExtenders() {
		t.Error("always use extenders did not reach both strategies")
	}
	if !space.applyControlDohValues(&NetworkSpaceValues{ControlDohUrlsIpv4: testControlDohUrlsIpv4}) {
		t.Fatal("the DoH servers did not change")
	}
	want := space.clientStrategy.DohSettings().DnsResolverSettings.RemoteDohUrlsIpv4
	if got := strategy.DohSettings().DnsResolverSettings.RemoteDohUrlsIpv4; !slices.Equal(got, want) || !slices.Contains(got, testControlDohUrlsIpv4[0]) {
		t.Errorf("the Sidecar resolves by %v, the space by %v", got, want)
	}

	world.close(t, local)
	awaitCondition(t, "a closed Sidecar's strategy still follows the space", func() bool {
		return len(space.strategyFollowers.list()) == 0
	})
	// the space's own goes on without it
	space.setAlwaysUseExtenders(false)
	if space.clientStrategy.AlwaysUseExtenders() {
		t.Error("the space's strategy no longer takes a change")
	}
}

// DoH servers the person sets while the Sidecar opens are its own too: the settings its strategy is made from are taken
// before it waits for its state directory and its key store, and the servers set since were the app's alone until the
// next change.
func TestSidecarTakesTheDohServersSetWhileItOpens(t *testing.T) {
	world := newTestSpaceStrategyWorld(t)
	space := world.space
	world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			// the settings are taken by now, and the strategy is not made
			if !space.applyControlDohValues(&NetworkSpaceValues{ControlDohUrlsIpv4: testControlDohUrlsIpv4}) {
				t.Error("the DoH servers did not change")
			}
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore {
			return nil
		},
	})
	followers := space.strategyFollowers.list()
	if len(followers) != 1 {
		t.Fatalf("%d strategies follow the space", len(followers))
	}
	if got := followers[0].DohSettings().DnsResolverSettings.RemoteDohUrlsIpv4; !slices.Contains(got, testControlDohUrlsIpv4[0]) {
		t.Errorf("the Sidecar resolves by %v", got)
	}
}

// A strategy that follows the space's ends with what the space's holds, also where a change comes between the read of a
// setting and its put, as two changes at once do.
func TestAFollowingStrategyTakesTheChangeThatCameBetween(t *testing.T) {
	space := newTestSpaceStrategyWorld(t).space
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	strategy := connect.NewClientStrategy(ctx, space.derivedClientStrategySettings())
	t.Cleanup(strategy.Close)
	space.followClientStrategy(ctx, strategy)

	after := netip.MustParseAddr("192.0.2.8")
	puts := 0
	space.putInForce(strategy, func(strategy *connect.ClientStrategy) {
		puts += 1
		custom := space.clientStrategy.CustomExtenders()
		if puts == 1 {
			space.setCustomExtenders(map[netip.Addr]string{after: "second"})
		}
		strategy.SetCustomExtenders(custom)
	})
	if custom := strategy.CustomExtenders(); puts != 2 || len(custom) != 1 || custom[after] != "second" {
		t.Errorf("after %d puts the strategy holds %v", puts, custom)
	}
}

// A core that a test gave a strategy of its own takes nothing of the space's.
func TestSidecarWithItsOwnDialLeavesTheSpace(t *testing.T) {
	world := newTestSpaceStrategyWorld(t)
	world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Connect.ClientStrategySettings = connect.DefaultClientStrategySettings()
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore {
			return nil
		},
	})
	if followers := world.space.strategyFollowers.list(); len(followers) != 0 {
		t.Errorf("%d strategies follow the space", len(followers))
	}
}

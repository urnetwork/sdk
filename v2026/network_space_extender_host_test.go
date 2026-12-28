package sdk

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"golang.org/x/net/proxy"

	"github.com/urnetwork/connect/v2026"
)

// Spaces on an extender host (NewNetworkSpaceWithUrlsOnExtenderHost): one
// process that runs many providers on one host, each through its own proxy --
// the sn miner's slots -- runs one extender stack, the host's, and the other
// spaces read it (connect#227).

// Counts the extender directories, the root of every stack, that spaces build
// until the test ends. The suite runs no test in parallel, so every build
// counted is this test's.
func testCountExtenderDirectoryBuilds(t *testing.T) *atomic.Int64 {
	t.Helper()
	count := &atomic.Int64{}
	hook := func() {
		count.Add(1)
	}
	testingExtenderDirectoryBuilt.Store(&hook)
	t.Cleanup(func() {
		testingExtenderDirectoryBuilt.Store(nil)
	})
	return count
}

// A url-only space's settings that resolve and dial in the process.
func testExtenderHostStrategySettings() *connect.ClientStrategySettings {
	settings := testOfflineClientStrategySettings()
	settings.Log = connect.NewNoopLogger()
	return settings
}

// Whether a space runs any part of an extender stack of its own.
func testRunsAnExtenderStack(networkSpace *NetworkSpace) bool {
	return networkSpace.extenderDirectory != nil ||
		networkSpace.getExtenderNetworkClient() != nil ||
		networkSpace.getExtenderNode() != nil ||
		networkSpace.extenderRelease.fetcher.Load() != nil ||
		networkSpace.extenderRelease.blockReporter.Load() != nil ||
		networkSpace.extenderCamouflageReport.reporter.Load() != nil ||
		networkSpace.getExtenderSeed() != nil ||
		networkSpace.extenderWebRtcDial != nil
}

// Of a host and the spaces built on it, the host alone runs a stack: one
// directory, network client, node, release fetch, camouflage report, seed
// bootstrap, webrtc dial side and status watch for all of them. Each space on
// the host reads the host's directory through its strategy, read only, and
// closing one leaves the host's stack running.
func TestNetworkSpacesOnAnExtenderHostRunOneStack(t *testing.T) {
	testEnableUrlSpaceExtenderNetwork(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	directoryBuilds := testCountExtenderDirectoryBuilds(t)

	host := NewNetworkSpaceWithUrls(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings())
	defer host.close()
	if host.extenderDirectory == nil || host.getExtenderNetworkClient() == nil || host.getExtenderNode() == nil ||
		host.extenderRelease.fetcher.Load() == nil || host.extenderCamouflageReport.reporter.Load() == nil ||
		host.getExtenderSeed() == nil || host.extenderWebRtcDial == nil {
		t.Fatal("the host does not run the whole stack a url-only space runs")
	}
	spaces := []*NetworkSpace{}
	for range 3 {
		networkSpace := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), host)
		defer networkSpace.close()
		spaces = append(spaces, networkSpace)
	}

	if count := directoryBuilds.Load(); count != 1 {
		t.Fatalf("a host and %d spaces on it built %d extender stacks, expected one", len(spaces), count)
	}
	if host.clientStrategySettings.ExtenderDirectoryReadOnly {
		t.Fatal("the host only reads its own directory")
	}
	for _, networkSpace := range spaces {
		if !networkSpace.readsExtenderHost() || networkSpace.extenderHost != host {
			t.Fatal("a space built on the host does not read it")
		}
		if testRunsAnExtenderStack(networkSpace) {
			t.Fatal("a space on the host runs a stack part of its own")
		}
		if networkSpace.clientStrategy.ExtenderDirectory() != host.extenderDirectory {
			t.Fatal("a space on the host draws its extenders from another directory")
		}
		if !networkSpace.clientStrategySettings.ExtenderDirectoryReadOnly {
			t.Fatal("a space on the host writes the outcomes of its dials into the host's directory")
		}
		if networkSpace.clientStrategySettings.ConnectSettings.WebRtcExtenderCarrier != nil {
			t.Fatal("a space on the host has a webrtc carrier of its own")
		}
	}

	spaces[0].close()
	if host.getExtenderNetworkClient() == nil || host.getExtenderNode() == nil {
		t.Fatal("closing a space on the host took the host's stack down")
	}
}

// A space on a host has no extender identity: it runs no node and no role,
// so it makes none, takes none an embedder offers, and leaves the host's alone.
func TestNetworkSpaceOnAnExtenderHostPresentsNoExtenderIdentity(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host := NewNetworkSpaceWithUrls(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings())
	defer host.close()
	hostKeySeed := host.extenderIdentityKeySeed()
	if len(hostKeySeed) == 0 {
		t.Fatal("the host has no extender identity")
	}
	networkSpace := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), host)
	defer networkSpace.close()

	if seed := networkSpace.extenderIdentityKeySeed(); seed != nil {
		t.Fatal("a space on the host made an extender identity")
	}
	offeredKeySeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	networkSpace.setExtenderKeySeed(offeredKeySeed)
	networkSpace.setExtenderMeasurementKeyFile("/synthetic/measurement.key")
	if seed := networkSpace.extenderIdentityKeySeed(); seed != nil {
		t.Fatal("a space on the host took an embedder's extender identity")
	}
	if file := networkSpace.suppliedExtenderMeasurementKeyFile(); file != "" {
		t.Fatal("a space on the host took an embedder's measurement key file")
	}
	if !slices.Equal(host.extenderIdentityKeySeed(), hostKeySeed) {
		t.Fatal("a space on the host changed the host's identity")
	}
}

// A space runs its own stack, as NewNetworkSpaceWithUrls builds it, when its
// host cannot host it: no host, a closed one, or one for another extender
// network. A space built on a space that is itself on a host reads that host.
func TestNetworkSpaceOnAnExtenderHostRunsItsOwnWithoutAHost(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host := NewNetworkSpaceWithUrls(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings())
	defer host.close()

	onHost := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), host)
	defer onHost.close()
	chained := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), onHost)
	defer chained.close()
	if chained.extenderHost != host || testRunsAnExtenderStack(chained) {
		t.Fatal("a space built on a space on a host does not read that host")
	}

	otherNetwork := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, "https://api.other.example", "wss://platform.other.example", testExtenderHostStrategySettings(), host)
	defer otherNetwork.close()
	closedHost := NewNetworkSpaceWithUrls(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings())
	closedHost.close()
	afterClose := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), closedHost)
	defer afterClose.close()
	noHost := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, testExtenderHostStrategySettings(), nil)
	defer noHost.close()
	for name, networkSpace := range map[string]*NetworkSpace{"another network": otherNetwork, "a closed host": afterClose, "no host": noHost} {
		if networkSpace.readsExtenderHost() || networkSpace.extenderDirectory == nil {
			t.Errorf("with %s the space runs no stack of its own", name)
		}
		if networkSpace.clientStrategySettings.ExtenderDirectoryReadOnly {
			t.Errorf("with %s the space only reads its own directory", name)
		}
	}
}

// Every provider of a space on a host attests (B5), always on its own dial
// path: a space that dials as the host does -- here both direct, through the
// same dialer -- hands its provider's attestor to the host's space, whose
// network client attests it beside the host's own; a space behind a proxy the
// host does not use attests through a runner of its own, over the host's
// directory and its own strategy, and never through the host's client, whose
// probes measure the host's path. A device in the host attests as every
// provider does.
func TestDeviceOnAnExtenderHostAttestsOnItsOwnPath(t *testing.T) {
	testEnableUrlSpaceExtenderNetwork(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	hostSettings := testExtenderHostStrategySettings()
	host := NewNetworkSpaceWithUrls(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, hostSettings)
	defer host.close()
	hostClient := host.getExtenderNetworkClient()
	if hostClient == nil {
		t.Fatal("the host runs no network client")
	}
	// the same dialer and no proxy: the host's path
	samePathSettings := testExtenderHostStrategySettings()
	samePathSettings.DialContextSettings = hostSettings.DialContextSettings
	samePath := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, samePathSettings, host)
	defer samePath.close()
	// the same dialer through a proxy of its own
	proxiedSettings := testExtenderHostStrategySettings()
	proxiedSettings.DialContextSettings = hostSettings.DialContextSettings
	proxiedSettings.ProxySettings = &connect.ProxySettings{
		Network: "tcp",
		Address: "198.51.100.7:1080",
		Auth:    &proxy.Auth{User: "slot-1", Password: "synthetic"},
	}
	proxied := NewNetworkSpaceWithUrlsOnExtenderHost(ctx, testUrlSpaceApiUrl, testUrlSpacePlatformUrl, proxiedSettings, host)
	defer proxied.close()
	if samePath.extenderHost != host || proxied.extenderHost != host {
		t.Fatal("a space built on the host does not read it")
	}

	provide := func(networkSpace *NetworkSpace) *connect.ExtenderProbeAttestor {
		t.Helper()
		settings := testExtenderStatusDeviceSettings()
		settings.AllowProvider = true
		settings.ProvideExtenderEnabled = false
		device, err := newDeviceLocalWithOverrides(networkSpace, "", "", "", "", NewId(), settings, connect.NewId())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(device.Close)
		device.SetProvideMode(ProvideModePublic)
		provider := func() *deviceLocalProvider {
			device.stateLock.Lock()
			defer device.stateLock.Unlock()
			return device.provider
		}()
		if provider == nil {
			t.Fatal("the device runs no provider")
		}
		attestor := func() *connect.ExtenderProbeAttestor {
			provider.stateLock.Lock()
			defer provider.stateLock.Unlock()
			return provider.probeAttestor
		}()
		if attestor == nil {
			t.Fatal("a providing device installed no attestor")
		}
		return attestor
	}
	hostAttestor := provide(host)
	samePathAttestor := provide(samePath)
	proxiedAttestor := provide(proxied)

	// the host's client attests the host's provider and the one that dials
	// alike, and not the one behind its own proxy
	expected := []*connect.ExtenderProbeAttestor{hostAttestor, samePathAttestor}
	if attestors := hostClient.ProbeAttestors(); !slices.Equal(attestors, expected) {
		t.Fatalf("the host's network client attests %v, expected the host's and the same path's %v", attestors, expected)
	}
	if samePath.extenderProbeAttestation != nil {
		t.Fatal("a space on the host's path runs a runner of its own")
	}
	// the proxied space attests through its own runner, on its own path
	proxied.stateLock.Lock()
	proxiedAttestation := proxied.extenderProbeAttestation
	proxied.stateLock.Unlock()
	if proxiedAttestation == nil {
		t.Fatal("a space behind its own proxy attests nowhere")
	}
	if attestors := proxiedAttestation.Attestors(); !slices.Equal(attestors, []*connect.ExtenderProbeAttestor{proxiedAttestor}) {
		t.Fatalf("the proxied space's runner attests %v, expected its own provider", attestors)
	}

	// a provider that stops leaves the others attesting
	samePath.clearExtenderProbeAttestor(samePathAttestor)
	proxied.clearExtenderProbeAttestor(proxiedAttestor)
	if attestors := hostClient.ProbeAttestors(); !slices.Equal(attestors, []*connect.ExtenderProbeAttestor{hostAttestor}) {
		t.Fatalf("after the guests stopped the host's network client attests %v, expected the host's alone", attestors)
	}
	if attestors := proxiedAttestation.Attestors(); len(attestors) != 0 {
		t.Fatalf("after its provider stopped the proxied space's runner attests %v", attestors)
	}
}

// Two strategies dial along one path only with the same proxy -- network,
// address and credentials -- or none for both, through the same dialer.
func TestSpaceDialPathsMatch(t *testing.T) {
	dialer := &connect.DialContextSettings{}
	otherDialer := &connect.DialContextSettings{}
	proxySettings := func(address string, user string) *connect.ProxySettings {
		settings := &connect.ProxySettings{Network: "tcp", Address: address}
		if user != "" {
			settings.Auth = &proxy.Auth{User: user, Password: "synthetic"}
		}
		return settings
	}
	strategySettings := func(dialContextSettings *connect.DialContextSettings, proxySettings *connect.ProxySettings) *connect.ClientStrategySettings {
		settings := connect.DefaultClientStrategySettings()
		settings.DialContextSettings = dialContextSettings
		settings.ProxySettings = proxySettings
		return settings
	}
	for _, c := range []struct {
		name  string
		a     *connect.ClientStrategySettings
		b     *connect.ClientStrategySettings
		match bool
	}{
		{name: "both direct", a: strategySettings(dialer, nil), b: strategySettings(dialer, nil), match: true},
		{name: "one proxy", a: strategySettings(dialer, proxySettings("198.51.100.7:1080", "")), b: strategySettings(dialer, proxySettings("198.51.100.7:1080", "")), match: true},
		{name: "one proxy and user", a: strategySettings(dialer, proxySettings("198.51.100.7:1080", "slot-1")), b: strategySettings(dialer, proxySettings("198.51.100.7:1080", "slot-1")), match: true},
		{name: "direct and proxied", a: strategySettings(dialer, nil), b: strategySettings(dialer, proxySettings("198.51.100.7:1080", "")), match: false},
		{name: "two proxies", a: strategySettings(dialer, proxySettings("198.51.100.7:1080", "")), b: strategySettings(dialer, proxySettings("198.51.100.8:1080", "")), match: false},
		{name: "two proxy users", a: strategySettings(dialer, proxySettings("198.51.100.7:1080", "slot-1")), b: strategySettings(dialer, proxySettings("198.51.100.7:1080", "slot-2")), match: false},
		{name: "a user and none", a: strategySettings(dialer, proxySettings("198.51.100.7:1080", "slot-1")), b: strategySettings(dialer, proxySettings("198.51.100.7:1080", "")), match: false},
		{name: "two dialers", a: strategySettings(dialer, nil), b: strategySettings(otherDialer, nil), match: false},
	} {
		if match := spaceDialPathsMatch(c.a, c.b); match != c.match {
			t.Errorf("%s: match = %t, expected %t", c.name, match, c.match)
		}
	}
}

package sdk

// The gated preference's default (connect/EXTENDER.md R1, R3; owner
// 2026-12-12, "let's turn on gated extenders" and "Half gated, then more"): on
// for the official main space a build bundles, so every app's next release
// asks for gated records with no app code, and off for every other space. It
// turns the preference, the release fetch and the block reports on together;
// the camouflage report sender follows the space's own value alone.

import (
	"context"
	"crypto/ed25519"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

func TestExtenderGatedPreferenceInForce(t *testing.T) {
	for _, c := range []struct {
		name   string
		key    NetworkSpaceKey
		values NetworkSpaceValues
		want   bool
	}{
		{"the bundled main space", NetworkSpaceKey{HostName: "bringyour.com", EnvName: "main"}, NetworkSpaceValues{Bundled: true}, true},
		{"a bundled space with no env, which is main", NetworkSpaceKey{HostName: "bringyour.com"}, NetworkSpaceValues{Bundled: true}, true},
		{"a bundled space of another env", NetworkSpaceKey{HostName: "bringyour.com", EnvName: "beta"}, NetworkSpaceValues{Bundled: true}, false},
		{"a main space no build bundles: the sn miner, a custom deployment", NetworkSpaceKey{HostName: "bringyour.com", EnvName: "main"}, NetworkSpaceValues{}, false},
		{"any space whose own value is on", NetworkSpaceKey{HostName: "example.com", EnvName: "beta"}, NetworkSpaceValues{ExtenderGatedPreference: true}, true},
	} {
		if got := extenderGatedPreferenceInForce(&c.key, &c.values); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// A space over a real directory with the key and values given, whose release
// fetch asks nothing of anyone, with its sender started.
func newTestGatedDefaultSpace(t *testing.T, key NetworkSpaceKey, values NetworkSpaceValues, hosted bool) (*NetworkSpace, *connect.ExtenderDirectory) {
	t.Helper()
	rootSeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		t.Fatal(err)
	}
	rootPrivateKey, err := connect.ExtenderPrivateKeyFromSeed(rootSeed)
	if err != nil {
		t.Fatal(err)
	}
	directorySettings := connect.DefaultExtenderDirectorySettings()
	directorySettings.NetworkHosts = []string{testReleaseNetworkHost}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	directory := connect.NewExtenderDirectory(ctx, directorySettings)
	t.Cleanup(directory.Close)
	directory.SetRootKeys(connect.NewExtenderRootKeySet(rootPrivateKey.Public().(ed25519.PublicKey)))

	previousConfigure := extenderReleaseConfigure
	extenderReleaseConfigure = func(settings *extenderReleaseSettings) {
		settings.IpVersions = func() []int { return []int{4} }
		settings.Post = func(ctx context.Context, requestUrl string, requestBodyBytes []byte, byJwt string) ([]byte, error) {
			return []byte(testReleaseAnswer("empty", 0)), nil
		}
	}
	t.Cleanup(func() {
		extenderReleaseConfigure = previousConfigure
	})
	space := &NetworkSpace{
		ctx:                    ctx,
		key:                    key,
		apiUrl:                 "https://api." + testReleaseNetworkHost,
		extenderDirectory:      directory,
		clientStrategySettings: connect.DefaultClientStrategySettings(),
		values:                 values,
		hostedIncompatible:     hosted,
	}
	space.startExtenderRelease()
	t.Cleanup(space.closeExtenderRelease)
	space.startExtenderCamouflageReport()
	t.Cleanup(space.closeExtenderCamouflageReport)
	return space, directory
}

// Whether the space's release fetch and block reports are on.
func testGatedDefaultEnabled(space *NetworkSpace) (fetch bool, blockReports bool) {
	if fetcher := space.extenderRelease.fetcher.Load(); fetcher != nil {
		fetcher.stateLock.Lock()
		fetch = fetcher.enabled
		fetcher.stateLock.Unlock()
	}
	if blockReporter := space.extenderRelease.blockReporter.Load(); blockReporter != nil {
		blockReporter.stateLock.Lock()
		blockReports = blockReporter.enabled
		blockReporter.stateLock.Unlock()
	}
	return
}

// Root cause guarded: the default must not add the camouflage report's hourly
// post to every main client. The bundled main space turns the preference, the
// fetch and the block reports on with no value of its own and sends no report;
// its own value turns the sender on and off, and the default keeps the rest
// on throughout.
func TestExtenderGatedPreferenceDefaultLeavesTheCamouflageReportToTheSpace(t *testing.T) {
	seams := newTestCamouflageSpaceSeams(t)
	space, directory := newTestGatedDefaultSpace(t, NetworkSpaceKey{HostName: testReleaseNetworkHost, EnvName: "main"}, NetworkSpaceValues{Bundled: true}, false)
	byJwt := testReleaseByJwt(t, connect.NewId(), connect.NewId())
	defer space.bindExtenderRelease(func() string { return byJwt })()

	if fetch, blockReports := testGatedDefaultEnabled(space); !directory.GatedPreferenceEnabled() || !fetch || !blockReports {
		t.Fatalf("the bundled main space: preference %v, fetch %v, block reports %v; want all on", directory.GatedPreferenceEnabled(), fetch, blockReports)
	}
	seams.requireIdle("the default alone")

	space.applyExtenderGatedPreference(true)
	seams.requireParked("the space's own value on")

	space.applyExtenderGatedPreference(false)
	seams.requireIdle("the space's own value off")
	if fetch, blockReports := testGatedDefaultEnabled(space); !directory.GatedPreferenceEnabled() || !fetch || !blockReports {
		t.Fatal("turning the space's own value off turned the default off")
	}
}

// Every other space keeps the preference, the fetch and the block reports off:
// a main space no build bundles (the sn miner's, a custom deployment's), a
// bundled space of another env, and a hosted space.
func TestExtenderGatedPreferenceDefaultIsOffForEveryOtherSpace(t *testing.T) {
	mainKey := NetworkSpaceKey{HostName: testReleaseNetworkHost, EnvName: "main"}
	for _, c := range []struct {
		name   string
		key    NetworkSpaceKey
		values NetworkSpaceValues
		hosted bool
	}{
		{"a main space no build bundles", mainKey, NetworkSpaceValues{}, false},
		{"a bundled space of another env", NetworkSpaceKey{HostName: testReleaseNetworkHost, EnvName: "beta"}, NetworkSpaceValues{Bundled: true}, false},
		{"a hosted bundled main space", mainKey, NetworkSpaceValues{Bundled: true}, true},
	} {
		space, directory := newTestGatedDefaultSpace(t, c.key, c.values, c.hosted)
		if fetch, blockReports := testGatedDefaultEnabled(space); directory.GatedPreferenceEnabled() || fetch || blockReports {
			t.Fatalf("%s: preference %v, fetch %v, block reports %v; want all off", c.name, directory.GatedPreferenceEnabled(), fetch, blockReports)
		}
	}
}

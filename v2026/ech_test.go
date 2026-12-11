package sdk

// ech_test.go — a space's ECH state (ech.go): the names its list is for, a
// space with nothing stored and nothing bundled, persistence across a
// restart, and the bundled lists' precedence. The lists are of the hybrid
// kem MLKEM768-X25519, as the edge's are, about 1.2 KiB each.

import (
	"context"
	"slices"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A test config list for a synthetic public name, of the hybrid kem
// MLKEM768-X25519 (0x647a), as the edge's keys are generated.
func testEchConfigList(t *testing.T, configId uint8) []byte {
	t.Helper()
	config, _, err := connect.GenerateEchKey(configId, "public.ech-test.example", 32)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := connect.ParseEchConfig(config)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.KemId != 0x647a || len(parsed.PublicKey) != 1216 {
		t.Fatalf("the edge's config is of kem %#04x with a %d byte public key, want MLKEM768-X25519 (0x647a) with 1216 bytes", parsed.KemId, len(parsed.PublicKey))
	}
	configList, err := connect.MarshalEchConfigList([][]byte{config})
	if err != nil {
		t.Fatal(err)
	}
	return configList
}

// Waits until every local state write queued before this call has run.
func testWaitAsyncLocalState(t *testing.T, asyncLocalState *AsyncLocalState) {
	t.Helper()
	done := make(chan struct{})
	asyncLocalState.serialAsync(func() error {
		close(done)
		return nil
	})
	<-done
}

// A space's list is for its api and platform names, their family names and
// its gossip name: the names the edge serves for it, under the space host.
func TestSpaceEchEdgeHostsAreTheEdgeNames(t *testing.T) {
	key := NewNetworkSpaceKey("space.example", "main")
	values := &NetworkSpaceValues{}
	edgeHosts := spaceEchEdgeHosts(key, values, ServiceUrl(key, values, "https", "api"), ServiceUrl(key, values, "wss", "connect"))
	slices.Sort(edgeHosts)
	want := []string{
		"api-v4.space.example",
		"api-v6.space.example",
		"api.space.example",
		"connect-v4.space.example",
		"connect-v6.space.example",
		"connect.space.example",
		"gossip.space.example",
	}
	if !slices.Equal(edgeHosts, want) {
		t.Fatalf("edge hosts %q, want %q", edgeHosts, want)
	}

	// a url overridden to another domain is not the edge's
	overridden := &NetworkSpaceValues{GossipUrl: "wss://gossip.elsewhere.example"}
	edgeHosts = spaceEchEdgeHosts(key, overridden, "https://api.other.example", ServiceUrl(key, overridden, "wss", "connect"))
	slices.Sort(edgeHosts)
	want = []string{"connect-v4.space.example", "connect-v6.space.example", "connect.space.example"}
	if !slices.Equal(edgeHosts, want) {
		t.Fatalf("edge hosts with overrides %q, want %q", edgeHosts, want)
	}
}

// A space with nothing stored and nothing bundled for its host holds no
// list, so its strategy plans no ECH dial and dials as before.
func TestSpaceWithoutEchStateHoldsNoList(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace := newNetworkSpace(ctx, *NewNetworkSpaceKey("space.example", "main"), NetworkSpaceValues{}, t.TempDir())
	defer networkSpace.close()
	store := networkSpace.clientStrategy.EchConfigStore()
	if store == nil {
		t.Fatal("the space's strategy has no ech store")
	}
	if !store.EdgeHost("api.space.example") || !store.EdgeHost("connect.space.example") {
		t.Fatal("the store is not for the space's edge names")
	}
	if state := store.State(); len(state.ConfigList) != 0 || state.Source != "" {
		t.Fatalf("a space with nothing stored holds %+v", state)
	}
	if _, ok := bundledEchConfigLists["space.example"]; ok {
		t.Fatal("the test host has a bundled list")
	}
}

// A list the edge sent is stored and starts the next space on the same
// storage, and the edge's later word that it has none is stored as well.
func TestSpaceEchStatePersistsAcrossRestart(t *testing.T) {
	storagePath := t.TempDir()
	key := *NewNetworkSpaceKey("space.example", "main")
	configList := testEchConfigList(t, 1)

	ctx, cancel := context.WithCancel(context.Background())
	networkSpace := newNetworkSpace(ctx, key, NetworkSpaceValues{}, storagePath)
	if changed, err := networkSpace.clientStrategy.EchConfigStore().SetConfigList(configList, connect.EchConfigSourceEdge); !changed || err != nil {
		t.Fatalf("set: %t %v", changed, err)
	}
	testWaitAsyncLocalState(t, networkSpace.asyncLocalState)
	networkSpace.close()
	cancel()

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	restarted := newNetworkSpace(ctx, key, NetworkSpaceValues{}, storagePath)
	defer restarted.close()
	state := restarted.clientStrategy.EchConfigStore().State()
	if !slices.Equal(state.ConfigList, configList) || state.Source != connect.EchConfigSourceEdge {
		t.Fatalf("restarted with %+v, want the stored edge list", state)
	}
}

// A bundled list starts a space that stored none, and does not replace a
// stored list or the edge's stored word that it has none.
func TestSpaceBundledEchConfigListStartsOnlyAnEmptySpace(t *testing.T) {
	key := *NewNetworkSpaceKey("space.example", "main")
	bundledList := testEchConfigList(t, 2)
	bundledEchConfigLists["space.example"] = connect.EncodeEchConfigList(bundledList)
	defer delete(bundledEchConfigLists, "space.example")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	storagePath := t.TempDir()
	networkSpace := newNetworkSpace(ctx, key, NetworkSpaceValues{}, storagePath)
	state := networkSpace.clientStrategy.EchConfigStore().State()
	if !slices.Equal(state.ConfigList, bundledList) || state.Source != connect.EchConfigSourceBundle {
		t.Fatalf("an empty space started with %+v, want the bundled list", state)
	}
	// the edge says it has none, which is stored after the bundle's write
	testWaitAsyncLocalState(t, networkSpace.asyncLocalState)
	if err := networkSpace.asyncLocalState.GetLocalState().setEchConfigState(connect.EchConfigState{Source: connect.EchConfigSourceEdge}); err != nil {
		t.Fatal(err)
	}
	networkSpace.close()

	restarted := newNetworkSpace(ctx, key, NetworkSpaceValues{}, storagePath)
	defer restarted.close()
	if state := restarted.clientStrategy.EchConfigStore().State(); len(state.ConfigList) != 0 || state.Source != connect.EchConfigSourceEdge {
		t.Fatalf("the bundle replaced the edge's stored word: %+v", state)
	}
}

// Every list built into the app is one a Go client can use.
func TestBundledEchConfigListsAreUsable(t *testing.T) {
	for host, encodedConfigList := range bundledEchConfigLists {
		if _, err := connect.DecodeEchConfigList(encodedConfigList); err != nil {
			t.Fatalf("bundled list for %s: %s", host, err)
		}
	}
}

package sdk

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/connect/protocol"
)

func newTestIdentityStore(t *testing.T) (*localStateWindowIdentityStore, *LocalState, connect.Id) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	localState := newLocalState(ctx, t.TempDir())
	ownerClientId := connect.NewId()
	return newLocalStateWindowIdentityStore(localState, ownerClientId), localState, ownerClientId
}

func testWindowIdentity(t *testing.T) *connect.WindowClientIdentity {
	destination, err := connect.NewMultiHopId(connect.NewId())
	if err != nil {
		t.Fatal(err)
	}
	return &connect.WindowClientIdentity{
		ClientId:    connect.NewId(),
		ByJwt:       "test.jwt.value",
		InstanceId:  connect.NewId(),
		Destination: destination,
	}
}

// TestWindowIdentityStoreRoundTrip pins the persistence: identities stored
// under a (owner, specs fingerprint) scope load back identically within it,
// and never load under a different owner, fingerprint, or after the ttl.
func TestWindowIdentityStoreRoundTrip(t *testing.T) {
	store, localState, _ := newTestIdentityStore(t)
	specsAStore := store.ForSpecsFingerprint("specs-a")

	identity := testWindowIdentity(t)
	specsAStore.StoreWindowClientIdentities([]*connect.WindowClientIdentity{identity})

	loaded := specsAStore.LoadWindowClientIdentities()
	if len(loaded) != 1 {
		t.Fatalf("expected 1 identity, got %d", len(loaded))
	}
	if loaded[0].ClientId != identity.ClientId ||
		loaded[0].ByJwt != identity.ByJwt ||
		loaded[0].InstanceId != identity.InstanceId ||
		loaded[0].Destination != identity.Destination {
		t.Fatalf("round trip mismatch: %+v vs %+v", loaded[0], identity)
	}

	// a different destination fingerprint must not restore (restored
	// identities are dialed first — cross-location restore would steer the
	// connect to the wrong providers)
	if identities := store.ForSpecsFingerprint("specs-b").LoadWindowClientIdentities(); identities != nil {
		t.Fatalf("fingerprint mismatch must not load, got %v", identities)
	}

	// a different owner (new login) must not restore
	otherStore := newLocalStateWindowIdentityStore(localState, connect.NewId())
	if identities := otherStore.ForSpecsFingerprint("specs-a").LoadWindowClientIdentities(); identities != nil {
		t.Fatalf("owner mismatch must not load, got %v", identities)
	}

	// an empty store call replaces the snapshot (all identities torn down)
	specsAStore.StoreWindowClientIdentities(nil)
	if identities := specsAStore.LoadWindowClientIdentities(); 0 < len(identities) {
		t.Fatalf("emptied snapshot must not load identities, got %v", identities)
	}
}

// A destination change retires the old multi-client asynchronously while the
// replacement starts immediately. The old generator may therefore enter its
// identity-store call before the change but reach the shared store after it.
// Its snapshot must retain the OLD destination scope: relabeling that snapshot
// with the new fingerprint lets the replacement restore the same client id,
// after which old-generation cleanup deactivates the row underneath it and
// both platform auth and /connect/control return 401.
func TestWindowIdentityStoreLatePriorDestinationWriteKeepsPriorScope(t *testing.T) {
	store, _, _ := newTestIdentityStore(t)
	priorStore := store.ForSpecsFingerprint("prior-destination")
	nextStore := store.ForSpecsFingerprint("next-destination")

	priorIdentity := testWindowIdentity(t)
	latePriorWrite := func() {
		priorStore.StoreWindowClientIdentities([]*connect.WindowClientIdentity{priorIdentity})
	}

	latePriorWrite()

	if identities := nextStore.LoadWindowClientIdentities(); 0 < len(identities) {
		t.Fatalf("late prior-generation snapshot was relabeled and restored by next destination: %v", identities)
	}
}

// Persistence bridges process restarts, not two overlapping destination
// generations in one DeviceLocal. Reusing the old client id in-process lets
// predecessor cleanup revoke the replacement's server row. The first
// generation may consume the saved snapshot; every later one must start fresh
// and must ignore late writes from its predecessor.
func TestWindowIdentityStoreRestoresOnlyFirstDestinationGeneration(t *testing.T) {
	store, _, _ := newTestIdentityStore(t)
	identity := testWindowIdentity(t)
	scopedStore := store.ForSpecsFingerprint("same-destination")
	scopedStore.StoreWindowClientIdentities([]*connect.WindowClientIdentity{identity})

	generations := newWindowIdentityStoreGenerations()
	first := generations.Next(scopedStore)
	if identities := first.LoadWindowClientIdentities(); len(identities) != 1 || identities[0].ClientId != identity.ClientId {
		t.Fatalf("first destination generation did not restore prior-process identity: %v", identities)
	}

	second := generations.Next(store.ForSpecsFingerprint("same-destination"))
	if identities := second.LoadWindowClientIdentities(); len(identities) != 0 {
		t.Fatalf("second in-process generation restored predecessor identity: %v", identities)
	}

	lateIdentity := testWindowIdentity(t)
	first.StoreWindowClientIdentities([]*connect.WindowClientIdentity{lateIdentity})
	if identities := store.ForSpecsFingerprint("same-destination").LoadWindowClientIdentities(); len(identities) != 0 {
		t.Fatalf("stale first generation rewrote the replacement snapshot: %v", identities)
	}
}

// A replacement load can still be waiting when the device joins. The previous
// snapshot stays, as for any window closed before it loaded, and a new owner's
// write must stand.
func TestDeviceLocalJoinLeavesWindowIdentitiesToTheNextOwner(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	fixture.startLocal(t)
	device := fixture.localDevice
	store := device.windowIdentityStore.ForSpecsFingerprint("same-destination")
	store.StoreWindowClientIdentities([]*connect.WindowClientIdentity{testWindowIdentity(t)})
	generations := device.windowIdentityStoreGenerations
	first := generations.Next(store)
	if identities := first.LoadWindowClientIdentities(); len(identities) != 1 {
		t.Fatal("missing first destination snapshot")
	}
	replacement := generations.Next(store)

	join, cancel := context.WithTimeout(t.Context(), testingScaled(5*time.Second))
	defer cancel()
	if err := device.CloseAndWait(join); err != nil {
		t.Fatal(err)
	}
	if identities := store.LoadWindowClientIdentities(); len(identities) != 1 {
		t.Error("device join cleared a snapshot that no window replaced")
	}
	next := testWindowIdentity(t)
	store.StoreWindowClientIdentities([]*connect.WindowClientIdentity{next})
	replacement.LoadWindowClientIdentities()
	if identities := store.LoadWindowClientIdentities(); len(identities) != 1 || identities[0].ClientId != next.ClientId {
		t.Fatal("a delayed load cleared the next owner's snapshot after device join")
	}
}

// A load that lost the race to the first live write must not erase it.
func TestWindowIdentityStoreDelayedLoadKeepsLiveSnapshot(t *testing.T) {
	store, _, _ := newTestIdentityStore(t)
	scoped := store.ForSpecsFingerprint("same-destination")
	generations := newWindowIdentityStoreGenerations()
	generations.Next(scoped)
	replacement := generations.Next(scoped)
	live := testWindowIdentity(t)
	replacement.StoreWindowClientIdentities([]*connect.WindowClientIdentity{live})
	if identities := replacement.LoadWindowClientIdentities(); len(identities) != 0 {
		t.Fatal("replacement restored a live identity")
	}
	if identities := scoped.LoadWindowClientIdentities(); len(identities) != 1 || identities[0].ClientId != live.ClientId {
		t.Fatal("a delayed load cleared its own live snapshot")
	}
}

// A window closed before it loaded leaves the saved snapshot alone; one that
// loads clears it for its own identities.
func TestWindowIdentityStoreClosedWindowClearsNothing(t *testing.T) {
	store, _, _ := newTestIdentityStore(t)
	identity := testWindowIdentity(t)
	generations := newWindowIdentityStoreGenerations()
	generations.Next(store.ForSpecsFingerprint("prior-destination"))
	saved := store.ForSpecsFingerprint("same-destination")
	saved.StoreWindowClientIdentities([]*connect.WindowClientIdentity{identity})
	next, ok := generations.Next(store.ForSpecsFingerprint("same-destination")).(connect.MultiClientIdentityStoreContext)
	if !ok {
		t.Fatal("the store's load takes no context")
	}

	closedCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if identities := next.LoadWindowClientIdentitiesContext(closedCtx); len(identities) != 0 {
		t.Fatalf("a closed window loaded %v", identities)
	}
	if identities := saved.LoadWindowClientIdentities(); len(identities) != 1 || identities[0].ClientId != identity.ClientId {
		t.Fatalf("a closed window left %v saved, want the one identity", identities)
	}

	if identities := next.LoadWindowClientIdentitiesContext(t.Context()); len(identities) != 0 {
		t.Fatalf("a later destination loaded %v", identities)
	}
	if identities := saved.LoadWindowClientIdentities(); len(identities) != 0 {
		t.Fatalf("a later destination left %v saved", identities)
	}
}

// TestProviderSpecsFingerprint pins the canonical fingerprint: order
// independent, spec sensitive.
func TestProviderSpecsFingerprint(t *testing.T) {
	locationId := connect.NewId()
	clientId := connect.NewId()
	specA := &connect.ProviderSpec{LocationId: &locationId}
	specB := &connect.ProviderSpec{ClientId: &clientId}
	specC := &connect.ProviderSpec{BestAvailable: true}

	fp1 := providerSpecsFingerprint([]*connect.ProviderSpec{specA, specB})
	fp2 := providerSpecsFingerprint([]*connect.ProviderSpec{specB, specA})
	if fp1 != fp2 {
		t.Fatalf("fingerprint must be order independent")
	}
	fp3 := providerSpecsFingerprint([]*connect.ProviderSpec{specA, specC})
	if fp1 == fp3 {
		t.Fatalf("different specs must fingerprint differently")
	}
	if providerSpecsFingerprint(nil) != "" {
		t.Fatalf("empty specs must fingerprint empty")
	}
}

// TestDohServerScoresPersistence pins the score snapshot used to seed the
// resolver ordering across sessions, including the staleness cutoff.
func TestDohServerScoresPersistence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	localState := newLocalState(ctx, t.TempDir())

	if scores := localState.getDohServerScores(); scores != nil {
		t.Fatalf("no persisted scores must read nil, got %v", scores)
	}

	scores := map[string]float64{
		"https://1.1.1.1/dns-query": 7.5,
		"https://9.9.9.9/dns-query": 2.25,
	}
	if err := localState.setDohServerScores(scores); err != nil {
		t.Fatal(err)
	}
	loaded := localState.getDohServerScores()
	if len(loaded) != 2 || loaded["https://1.1.1.1/dns-query"] != 7.5 {
		t.Fatalf("score round trip mismatch: %v", loaded)
	}

	// clearing removes the snapshot
	if err := localState.setDohServerScores(nil); err != nil {
		t.Fatal(err)
	}
	if scores := localState.getDohServerScores(); scores != nil {
		t.Fatalf("cleared scores must read nil, got %v", scores)
	}
}

// A provider's location persists with its window identity, so the provider
// resumed after a restart shows where it is; a snapshot saved before
// locations were kept still loads, with no location (owner, 2026-12-07: two
// providers read "Location unknown" after a restart).
func TestWindowIdentityStoreKeepsTheLocation(t *testing.T) {
	store, _, ownerClientId := newTestIdentityStore(t)
	scoped := store.ForSpecsFingerprint("specs-a")
	located := testWindowIdentity(t)
	located.Location = &connect.ProviderLocation{
		Country:         "Testland",
		CountryCode:     "tl",
		Region:          "North",
		City:            "Savedville",
		CityCoordinates: &connect.LocationCoordinates{Lat: 12.5, Lon: -45.25},
	}
	unlocated := testWindowIdentity(t)
	scoped.StoreWindowClientIdentities([]*connect.WindowClientIdentity{located, unlocated})
	loaded := scoped.LoadWindowClientIdentities()
	if len(loaded) != 2 {
		t.Fatalf("loaded %d identities", len(loaded))
	}
	location := loaded[0].Location
	if location == nil || *location.CityCoordinates != *located.Location.CityCoordinates ||
		location.Country != "Testland" || location.CountryCode != "tl" || location.Region != "North" || location.City != "Savedville" {
		t.Fatalf("loaded location %+v", location)
	}
	if loaded[1].Location != nil {
		t.Fatalf("an identity without a location loaded %+v", loaded[1].Location)
	}

	// the level a provider was found at, so one outside the chosen location is
	// not resumed once nearby locations are off
	nearby := testWindowIdentity(t)
	nearby.LocationMatch = connect.LocationMatchRegion
	scoped.StoreWindowClientIdentities([]*connect.WindowClientIdentity{nearby, unlocated})
	loaded = scoped.LoadWindowClientIdentities()
	if len(loaded) != 2 || loaded[0].LocationMatch != connect.LocationMatchRegion || loaded[1].LocationMatch != connect.LocationMatchExact {
		t.Fatalf("the levels loaded as %+v", loaded)
	}

	// a snapshot from before locations were kept
	older := fmt.Sprintf(`{"owner_client_id":%q,"specs_fingerprint":"specs-a","saved_at":%q,"identities":[{"client_id":%q,"by_jwt":"test.jwt.value","instance_id":%q,"destination":[%q]}]}`,
		ownerClientId.String(), time.Now().UTC().Format(time.RFC3339Nano), connect.NewId().String(), connect.NewId().String(), connect.NewId().String())
	if err := os.WriteFile(store.path(), []byte(older), LocalStorageFilePermissions); err != nil {
		t.Fatal(err)
	}
	loaded = scoped.LoadWindowClientIdentities()
	if len(loaded) != 1 || loaded[0].Location != nil || loaded[0].LocationMatch != connect.LocationMatchExact {
		t.Fatalf("an older snapshot loaded %+v", loaded)
	}
}

// Registers a new window client on every request, as the platform does.
type testWindowClientCredentials struct{ t *testing.T }

func (self *testWindowClientCredentials) AuthNetworkClient(context.Context, *connect.AuthNetworkClientArgs) (*connect.AuthNetworkClientResult, error) {
	byClientJwt, err := gojwt.NewWithClaims(gojwt.SigningMethodHS256, gojwt.MapClaims{
		"client_id": connect.NewId().String(),
	}).SignedString([]byte("synthetic-window-client-key"))
	if err != nil {
		self.t.Error(err)
	}
	return &connect.AuthNetworkClientResult{ByClientJwt: byClientJwt}, err
}

func (self *testWindowClientCredentials) RemoveNetworkClient(context.Context, *connect.RemoveNetworkClientArgs) (*connect.RemoveNetworkClientResult, error) {
	return &connect.RemoveNetworkClientResult{}, nil
}

// After a restart the app goes back to the exit it had, with its location and
// with a new client, so pages load right away. Its file keeps none of the
// client's provide secret keys, whatever connect hands it.
func TestAppGoesBackToItsExitWithANewClient(t *testing.T) {
	store, _, _ := newTestIdentityStore(t)
	scoped := store.ForSpecsFingerprint("specs-a")
	exit := connect.NewId()
	destination := connect.RequireMultiHopId(exit)
	// one run of the app: the client it dials its exit with. The app is ended
	// with the file written, and the platform keeps the client.
	run := func() connect.Id {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		settings := connect.DefaultApiMultiClientGeneratorSettings()
		settings.ClientCredentials = &testWindowClientCredentials{t: t}
		source := connect.NewId()
		generator := connect.NewApiMultiClientGenerator(ctx, []*connect.ProviderSpec{{ClientId: &exit}},
			connect.NewClientStrategyWithDefaults(ctx), nil,
			"https://api.window.example", "synthetic-parent-token", "wss://platform.window.example",
			"synthetic window", "synthetic", "test", &source, connect.DefaultClientSettings, settings)
		generator.SetIdentityStore(scoped)
		args, err := generator.NewClientArgsForDestinationContext(ctx, destination)
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := generator.CloseAndWait(t.Context()); err != nil {
			t.Fatal(err)
		}
		return args.ClientId
	}

	first := run()
	stored := scoped.LoadWindowClientIdentities()
	if len(stored) != 1 || stored[0].ClientId != first {
		t.Fatalf("%d exits in the file, want the one the app had", len(stored))
	}
	// as connect hands a found exit to the store, with keys the test knows
	stored[0].Location = &connect.ProviderLocation{Country: "Switzerland", CountryCode: "ch"}
	stored[0].ProvideSecretKeys = map[protocol.ProvideMode][]byte{
		protocol.ProvideMode_Network: bytes.Repeat([]byte{3}, 32),
		protocol.ProvideMode_Stream:  bytes.Repeat([]byte{4}, 32),
	}
	scoped.StoreWindowClientIdentities(stored)
	file, err := os.ReadFile(store.path())
	if err != nil {
		t.Fatal(err)
	}
	for provideMode, key := range stored[0].ProvideSecretKeys {
		if bytes.Contains(file, []byte(base64.StdEncoding.EncodeToString(key))) {
			t.Errorf("the file has the client's %s key", provideMode)
		}
	}
	restored := scoped.LoadWindowClientIdentities()
	if len(restored) != 1 || restored[0].Destination != destination || restored[0].Location == nil || *restored[0].Location != *stored[0].Location {
		t.Fatal("the app did not get its exit back with its location")
	}

	if second := run(); second == first {
		t.Error("the app came back with the client it had")
	}
}

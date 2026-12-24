//go:build !ios

package sdk

// A device that does not provide runs one provider carrier, and its windows
// keep their carriers (owner 2026-12-17, "one carrier, keep windows"). The
// provider builds its family group (connect/IPV6.md A4) only while its provide
// mode provides for discovery, rebuilds make-before-break across that line,
// and while it runs one carrier the device withholds the group's pinned
// carriers' claims from its carrier budget.

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The root cause: a provider that does not provide, under the iOS memory
// policy at 32/32, built its whole family group, a v4 and a v6 pinned carrier
// and a standby, and claimed three carriers of the device's budget beside the
// windows' (the phone's idle census: 3 provider carriers beside 5 window
// carriers). The platform discards a non-provider's family proof, so it now
// builds one carrier, which claims one carrier, and the windows keep the 9
// carriers the budget gives them beside the provider.
func TestDeviceLocalProviderNotProvidingBuildsOneCarrierUnderIosPolicy(t *testing.T) {
	settings := defaultDeviceLocalSettingsForPlatformPolicy("ios", false)
	target := settings.MemoryTargetByteCount
	if target != 32*1024*1024 {
		t.Fatalf("the iOS policy's target is %d, want 32 MiB", target)
	}
	budget := connect.NewMobilePlatformTransportBudgetForMemoryTarget(target)
	provider := newTestFamilyProvider(t, "wss://connect-v4.test.invalid", "wss://connect-v6.test.invalid")
	platformTransportSettings := newDeviceLocalPlatformTransportSettingsForProfile(target, budget, nil, "", "", true, nil)
	platformTransportSettings.PlatformTransportBudgetPriority = connect.PlatformTransportBudgetPriorityBackground
	provider.platformTransportSettings = platformTransportSettings
	provider.provideMode = ProvideModeNone

	transport := provider.newProviderPlatformTransport(provider.auth, provider.targetMode, platformTransportSettings)
	defer waitTransportDone(t, transport)
	group, ok := transport.(*connect.FamilyPlatformTransportGroup)
	if !ok {
		t.Fatalf("provider transport is %T, want a family transport group", transport)
	}
	if n := len(group.Transports()); n != 1 {
		t.Fatalf("a provider that does not provide built %d carriers, want 1", n)
	}
	if group.Ipv4Transport() != nil || group.Ipv6Transport() != nil {
		t.Fatal("a provider that does not provide built a family-pinned carrier")
	}

	// every claim the provider registered is acquired: one carrier's
	timeout := time.After(10 * time.Second)
	for {
		notify := budget.CapacityNotify()
		stats := budget.Stats()
		if stats.PendingH1Count == 0 && 0 < stats.UsedTransportCount {
			if stats.UsedTransportCount != 1 {
				t.Fatalf("the provider claimed %d carriers of the budget, want 1: %+v", stats.UsedTransportCount, stats)
			}
			break
		}
		select {
		case <-notify:
		case <-timeout:
			t.Fatalf("the provider's claims did not settle: %+v", stats)
		}
	}

	// beside it, the windows' carriers the device gives its multi client
	windowTransport := newDeviceLocalPlatformTransportSettingsForProfile(target, nil, nil, "", "", true, nil)
	controlBytes, controlSlots := deviceProviderControlCarriers(
		settings, DefaultProviderTransportSettings(), budget, "", provider, true)
	windows := windowCarrierCapacityForBudget(
		budget.Stats(), windowTransport.H1MemoryReservationByteCount(), controlBytes, controlSlots)
	if windows != 9 {
		t.Fatalf("the windows hold %d carriers beside the provider, want 9", windows)
	}
}

// Whether each device provide mode provides for discovery, which decides the
// provider's carriers: the modes that register public or network, as the
// server's providesForDiscovery reads them.
func TestProvideModeProvidesForDiscovery(t *testing.T) {
	for _, c := range []struct {
		provideMode ProvideMode
		providing   bool
	}{
		{ProvideModeNone, false},
		{ProvideModeStream, false},
		{ProvideModeNetwork, true},
		{ProvideModeFriendsAndFamily, true},
		{ProvideModePublic, true},
	} {
		if providing := provideModeProvidesForDiscovery(c.provideMode); providing != c.providing {
			t.Errorf("provide mode %d provides for discovery: %t, want %t", c.provideMode, providing, c.providing)
		}
	}
}

// A fake generation of the provider's carriers, recorded as the migration
// builds it, with the shape the provide mode wanted and the capacity the
// budget withheld when it was built.
type carrierShapeBuild struct {
	family    bool
	withheld  connect.PlatformTransportBudgetStats
	transport *fakeMigratablePlatformTransport
}

// A provider with family urls that runs one connected carrier, on a carrier
// budget that withholds the pinned carriers' claims, and records each
// generation its migrations build as a fake that connects when the test says.
func newCarrierShapeProvider(t *testing.T) (*deviceLocalProvider, *connect.PlatformTransportBudget, *fakeMigratablePlatformTransport, chan carrierShapeBuild) {
	t.Helper()
	provider := newTestFamilyProvider(t, "wss://connect-v4.test.invalid", "wss://connect-v6.test.invalid")
	budget := connect.NewPlatformTransportBudget(64*1024*1024, 16)
	provider.platformTransportBudget = budget
	provider.platformTransportMonitor = connect.NewMonitor()
	current := newFakeMigratablePlatformTransport(provider.auth, true)
	provider.platformTransport = current
	provider.platformTransportFamily = false
	provider.setFamilyCarriersWithheld(true)

	builds := make(chan carrierShapeBuild, 8)
	provider.newPlatformTransport = func(
		auth *connect.ClientAuth,
		targetMode connect.TransportMode,
		settings *connect.PlatformTransportSettings,
	) migratablePlatformTransport {
		next := newFakeMigratablePlatformTransport(auth, false)
		// read where the production builder reads them
		builds <- carrierShapeBuild{
			family:    provider.familyTransportsWanted(),
			withheld:  budget.Stats(),
			transport: next,
		}
		return next
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := provider.CloseAndWait(ctx); err != nil {
			t.Error(err)
		}
	})
	return provider, budget, current, builds
}

func receiveCarrierShapeBuild(t *testing.T, builds chan carrierShapeBuild, what string) carrierShapeBuild {
	t.Helper()
	select {
	case build := <-builds:
		return build
	case <-time.After(15 * time.Second):
		t.Fatalf("%s: no generation was built", what)
		return carrierShapeBuild{}
	}
}

func receiveMigrationWait(t *testing.T, transport *fakeMigratablePlatformTransport, what string) {
	t.Helper()
	select {
	case <-transport.waitStarted:
	case <-time.After(15 * time.Second):
		t.Fatalf("%s: the migration never waited for the new generation to connect", what)
	}
}

func fakeTransportClosed(transport *fakeMigratablePlatformTransport) bool {
	transport.mutex.Lock()
	defer transport.mutex.Unlock()
	return transport.closed
}

// Turning provide on rebuilds the family group make-before-break: the
// pinned carriers' claims are given back to the budget before the group is
// built, and the one carrier stays installed, open and connected until the
// group connects. Turning it off rebuilds one carrier the same way, and the
// claims are withheld again only once the group is closed. At every barrier
// the provider client has a connected control path.
func TestDeviceLocalProviderProvideToggleRebuildsCarriersMakeBeforeBreak(t *testing.T) {
	provider, budget, single, builds := newCarrierShapeProvider(t)
	h1ByteCount := provider.platformTransportSettings.H1MemoryReservationByteCount()
	if stats := budget.Stats(); stats.WithheldByteCount != 2*h1ByteCount || stats.WithheldTransportCount != 2 {
		t.Fatalf("one carrier withholds %d bytes and %d slots, want the pinned carriers' %d and 2", stats.WithheldByteCount, stats.WithheldTransportCount, 2*h1ByteCount)
	}
	installed := func() (migratablePlatformTransport, bool) {
		provider.stateLock.Lock()
		defer provider.stateLock.Unlock()
		return provider.platformTransport, provider.platformTransportFamily
	}

	provider.setProvideMode(ProvideModeNetwork)
	group := receiveCarrierShapeBuild(t, builds, "provide on")
	if !group.family {
		t.Fatal("provide on rebuilt one carrier, want the family group")
	}
	if group.withheld.WithheldByteCount != 0 || group.withheld.WithheldTransportCount != 0 {
		t.Fatalf("the group was built while the budget withheld its pinned carriers' claims: %+v", group.withheld)
	}
	receiveMigrationWait(t, group.transport, "provide on")
	// barrier: the group has not connected
	if current, _ := installed(); current != single || fakeTransportClosed(single) || !provider.IsConnected() {
		t.Fatal("the one carrier stopped carrying the provider before the group connected")
	}
	group.transport.connect()
	if !waitProviderCondition(15*time.Second, func() bool {
		current, family := installed()
		return current == group.transport && family && !provider.migrating.Load()
	}) {
		t.Fatal("the connected group was not installed")
	}
	if !fakeTransportClosed(single) {
		t.Fatal("the one carrier was not closed once the group carried the provider")
	}
	if stats := budget.Stats(); stats.WithheldByteCount != 0 || stats.WithheldTransportCount != 0 {
		t.Fatalf("the installed group's pinned carriers' claims are withheld: %+v", stats)
	}

	provider.setProvideMode(ProvideModeNone)
	next := receiveCarrierShapeBuild(t, builds, "provide off")
	if next.family {
		t.Fatal("provide off rebuilt the family group, want one carrier")
	}
	receiveMigrationWait(t, next.transport, "provide off")
	// barrier: the one carrier has not connected, and the group still claims
	if current, _ := installed(); current != group.transport || fakeTransportClosed(group.transport) || !provider.IsConnected() {
		t.Fatal("the group stopped carrying the provider before the one carrier connected")
	}
	if stats := budget.Stats(); stats.WithheldByteCount != 0 {
		t.Fatalf("the pinned carriers' claims were withheld while the group still runs: %+v", stats)
	}
	next.transport.connect()
	if !waitProviderCondition(15*time.Second, func() bool {
		current, family := installed()
		return current == next.transport && !family && !provider.migrating.Load()
	}) {
		t.Fatal("the connected one carrier was not installed")
	}
	if !fakeTransportClosed(group.transport) {
		t.Fatal("the group was not closed once one carrier carried the provider")
	}
	if stats := budget.Stats(); stats.WithheldByteCount != 2*h1ByteCount || stats.WithheldTransportCount != 2 {
		t.Fatalf("one carrier again withholds %d bytes and %d slots, want %d and 2", stats.WithheldByteCount, stats.WithheldTransportCount, 2*h1ByteCount)
	}
}

// A provide mode change that stays on one side of the line rebuilds nothing:
// network to friends and family, and none to stream, keep their carriers.
func TestDeviceLocalProviderProvideModeWithinTheLineKeepsItsCarriers(t *testing.T) {
	provider, _, _, builds := newCarrierShapeProvider(t)
	for _, c := range []struct {
		from ProvideMode
		to   ProvideMode
	}{
		{ProvideModeNone, ProvideModeStream},
		{ProvideModeNetwork, ProvideModeFriendsAndFamily},
	} {
		provider.stateLock.Lock()
		provider.provideMode = c.from
		policyVersion := provider.transportPolicyVersion
		provider.stateLock.Unlock()
		provider.setProvideMode(c.to)
		provider.stateLock.Lock()
		bumped := provider.transportPolicyVersion != policyVersion
		provider.stateLock.Unlock()
		if bumped {
			t.Errorf("provide mode %d -> %d bumped the policy version", c.from, c.to)
		}
		select {
		case <-builds:
			t.Errorf("provide mode %d -> %d rebuilt the carriers", c.from, c.to)
		default:
		}
	}
}

// A rebuild across the provide line whose group does not connect within the
// migrate timeout keeps the one carrier, withholds its claims again, and asks
// for the group again after the retry timeout, until a group connects.
func TestDeviceLocalProviderCarrierRebuildRetriesUntilTheGroupConnects(t *testing.T) {
	provider, budget, single, builds := newCarrierShapeProvider(t)
	provider.migrateConnectTimeout = 200 * time.Millisecond
	provider.carrierRebuildRetryTimeout = 100 * time.Millisecond
	provider.carrierRebuildRetryMaxTimeout = time.Second
	// the retry's group waits in its builder until the test has read what
	// carries the provider without it, then connects, so the connect timeout
	// never runs against the test
	checked := make(chan struct{})
	release := sync.OnceFunc(func() { close(checked) })
	defer release()
	build := provider.newPlatformTransport
	buildCount := 0
	provider.newPlatformTransport = func(
		auth *connect.ClientAuth,
		targetMode connect.TransportMode,
		settings *connect.PlatformTransportSettings,
	) migratablePlatformTransport {
		next := build(auth, targetMode, settings)
		buildCount += 1
		if 1 < buildCount {
			<-checked
			next.(*fakeMigratablePlatformTransport).connect()
		}
		return next
	}

	provider.setProvideMode(ProvideModePublic)
	first := receiveCarrierShapeBuild(t, builds, "provide on")
	if !first.family {
		t.Fatal("provide on rebuilt one carrier, want the family group")
	}
	// the first group never connects: the retry builds another
	second := receiveCarrierShapeBuild(t, builds, "the retry")
	if !second.family {
		t.Fatal("the retry rebuilt one carrier, want the family group")
	}
	if !fakeTransportClosed(first.transport) {
		t.Fatal("the group that did not connect was not closed")
	}
	provider.stateLock.Lock()
	current := provider.platformTransport
	provider.stateLock.Unlock()
	if current != single || fakeTransportClosed(single) {
		t.Fatal("the one carrier stopped carrying the provider while no group connected")
	}
	if second.withheld.WithheldByteCount != 0 {
		t.Fatalf("the retried group was built while its claims were withheld: %+v", second.withheld)
	}
	release()
	if !waitProviderCondition(15*time.Second, func() bool {
		provider.stateLock.Lock()
		defer provider.stateLock.Unlock()
		return provider.platformTransport == second.transport && provider.platformTransportFamily &&
			!provider.carrierRebuildRetryPending && provider.carrierRebuildRetryWait == 0
	}) {
		t.Fatal("the retried group was not installed, or the retries did not settle")
	}
	if stats := budget.Stats(); stats.WithheldByteCount != 0 {
		t.Fatalf("the installed group's claims are withheld: %+v", stats)
	}
}

// With ProviderFamilyTransportsWhileNotProviding the provider builds its family
// group whatever the provide mode, withholds nothing, and a provide change
// across the line rebuilds nothing, as before 2026-12-17.
func TestDeviceLocalProviderBuildsTheGroupWhileNotProvidingWhenConfigured(t *testing.T) {
	provider := newTestFamilyProvider(t, "wss://connect-v4.test.invalid", "wss://connect-v6.test.invalid")
	provider.familyTransportsWhileNotProviding = true
	budget := connect.NewPlatformTransportBudget(64*1024*1024, 16)
	provider.platformTransportBudget = budget
	if !provider.familyTransportsWanted() {
		t.Fatal("the configured provider does not want its group while not providing")
	}
	provider.setFamilyCarriersWithheld(!provider.familyTransportsWanted())
	if stats := budget.Stats(); stats.WithheldByteCount != 0 || stats.WithheldTransportCount != 0 {
		t.Fatalf("the configured provider withholds capacity: %+v", stats)
	}
	var mutex sync.Mutex
	builds := 0
	provider.newPlatformTransport = func(
		auth *connect.ClientAuth,
		targetMode connect.TransportMode,
		settings *connect.PlatformTransportSettings,
	) migratablePlatformTransport {
		mutex.Lock()
		defer mutex.Unlock()
		builds += 1
		return newFakeMigratablePlatformTransport(auth, true)
	}
	provider.platformTransport = newFakeMigratablePlatformTransport(provider.auth, true)
	provider.platformTransportFamily = true
	provider.setProvideMode(ProvideModeNetwork)
	provider.stateLock.Lock()
	policyVersion := provider.transportPolicyVersion
	provider.stateLock.Unlock()
	if policyVersion != 1 {
		t.Fatalf("provide on bumped the policy version to %d for a provider that keeps its group", policyVersion)
	}
	mutex.Lock()
	defer mutex.Unlock()
	if builds != 0 {
		t.Fatal("provide on rebuilt the carriers of a provider that keeps its group")
	}
}

// Every tier's windows keep the carriers they have beside the provider's
// whole family group while the provider runs one carrier, and what the
// pinned carriers claimed is withheld from the budget, so the carriers can
// claim no more than the windows' and the one carrier's: at 32/32 the windows
// keep 9 carriers (quality 5, speed 1, limited 2 and a candidate) and the
// budget withholds 2 h1 claims and 2 slots (1,386,968 bytes at the phone's
// claim of 693,484). A tier's freed claims follow its memory target alone.
func TestDeviceWindowCarriersKeepTheirShareWithOneProviderCarrier(t *testing.T) {
	fixture := testingAuthClientShapeSpace(t)
	for _, c := range []struct {
		name    string
		target  ByteCount
		mobile  bool
		windows int
	}{
		{"desktop", 20 * 1024 * 1024, false, 4},
		{"macOS", 128 * 1024 * 1024, false, 13},
		{"iOS and low 32 MiB", 32 * 1024 * 1024, true, 9},
		{"Android", 64 * 1024 * 1024, true, 13},
	} {
		device, provider := newWindowCarrierTierDevice(t, fixture, c.target, c.mobile)
		capacity := func() int {
			device.preferenceMutationLock.Lock()
			defer device.preferenceMutationLock.Unlock()
			return device.windowCarrierCapacityWithLock()
		}
		group := capacity()
		provider.setFamilyCarriersWithheld(true)
		single := capacity()
		stats := device.platformTransportBudget.Stats()
		providerTransport := newDeviceLocalPlatformTransportSettingsForProfile(c.target, nil, nil, "", "",
			mobileRuntime() || device.transferMemory != nil, nil)
		h1 := providerTransport.H1MemoryReservationByteCount()
		window := newDeviceLocalPlatformTransportSettingsForProfile(c.target, nil, nil, "", "", device.settings.LowMemoryProfile, nil)
		windowClaim := window.H1MemoryReservationByteCount()
		if group != c.windows || single != c.windows {
			t.Errorf("%s: the windows hold %d carriers beside the group and %d beside one carrier, want %d", c.name, group, single, c.windows)
		}
		if stats.WithheldByteCount != 2*h1 || stats.WithheldTransportCount != 2 {
			t.Errorf("%s: one carrier withholds %d bytes and %d slots, want %d and 2", c.name, stats.WithheldByteCount, stats.WithheldTransportCount, 2*h1)
		}
		// what the carriers may claim: the windows' and the one carrier's, and
		// not another window carrier
		admission := stats.TotalByteCount - stats.WithheldByteCount
		claimed := connect.ByteCount(single)*windowClaim + h1
		if admission < claimed {
			t.Errorf("%s: the budget admits %d, less than the windows' and one carrier's %d", c.name, admission, claimed)
		}
		if 0 < stats.MaxTransportCount && stats.MaxTransportCount-stats.WithheldTransportCount < single+1 {
			t.Errorf("%s: the budget admits %d slots, fewer than the windows' and one carrier's %d", c.name, stats.MaxTransportCount-stats.WithheldTransportCount, single+1)
		}
		t.Logf("%s: budget %d bytes, %d slots; provider h1 claim %d; window claim %d; windows %d with the group and with one carrier; withheld %d bytes, %d slots",
			c.name, stats.TotalByteCount, stats.MaxTransportCount, h1, windowClaim, single, stats.WithheldByteCount, stats.WithheldTransportCount)
		if c.target == 32*1024*1024 && c.mobile {
			if 0 < admission-claimed && windowClaim <= admission-claimed {
				t.Errorf("%s: the budget left room for another window carrier: %d free of %d", c.name, admission-claimed, windowClaim)
			}
			multiClientSettings := connect.DefaultMultiClientSettings()
			applyMobileLowMemoryMultiClientSettingsForPlatform(multiClientSettings, c.target, c.mobile)
			if quality := multiClientSettings.WindowSizes[connect.WindowTypeQuality]; quality.WindowSizeMax != 5 || quality.WindowSizeHardMax != 5 {
				t.Errorf("%s: the quality window is %d (hard max %d), want 5", c.name, quality.WindowSizeMax, quality.WindowSizeHardMax)
			}
		}
	}
}

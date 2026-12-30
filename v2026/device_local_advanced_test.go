//go:build !ios

package sdk

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The advanced settings ride the profile every app builds: Auto takes only a
// most the user chose, as its window size limit; Fixed IP carries its backup;
// residential exits only and the carrier apply in every mode.
func TestBuildPerformanceProfileCarriesTheAdvancedSettings(t *testing.T) {
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)

	if profile := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true); profile.AutoWindowSizeLimit != 0 {
		t.Fatalf("auto with nothing chosen is limited to %d", profile.AutoWindowSizeLimit)
	}
	if err := localState.SetMinProviders(3); err != nil {
		t.Fatal(err)
	}
	if profile := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true); profile.AutoWindowSizeLimit != 0 {
		t.Fatalf("a chosen fewest limited auto to %d", profile.AutoWindowSizeLimit)
	}
	backupClientId := NewId()
	steps := []func() error{
		func() error { return localState.SetMaxProviders(6) },
		func() error { return localState.SetResidentialOnly(true) },
		func() error { return localState.SetCarrier("carrier-a", "Carrier A") },
		func() error {
			return localState.SetFixedIpBackup(&ConnectLocation{ConnectLocationId: &ConnectLocationId{ClientId: backupClientId}})
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}

	auto := localState.BuildPerformanceProfile(WindowTypeAuto, false, false, true)
	if auto.AutoWindowSizeLimit != 6 || auto.WindowSize != nil || !auto.ResidentialOnly ||
		auto.CarrierId != "carrier-a" || auto.FixedIpBackup != nil {
		t.Fatalf("auto %+v", auto)
	}
	web := localState.BuildPerformanceProfile(WindowTypeQuality, false, false, true)
	if web.AutoWindowSizeLimit != 0 || web.WindowSize.WindowSizeMin != 3 || web.WindowSize.WindowSizeMax != 6 ||
		!web.ResidentialOnly || web.CarrierId != "carrier-a" || web.FixedIpBackup != nil {
		t.Fatalf("web %+v %+v", web, web.WindowSize)
	}
	fixed := localState.BuildPerformanceProfile(WindowTypeSpeed, true, false, true)
	if !IsFixedIpPerformanceProfile(fixed) || fixed.FixedIpBackup == nil ||
		fixed.FixedIpBackup.ClientId != backupClientId.String() || !fixed.ResidentialOnly {
		t.Fatalf("fixed ip %+v %+v", fixed, fixed.FixedIpBackup)
	}
	for _, profile := range []*PerformanceProfile{auto, web, fixed} {
		if err := validatePerformanceProfile(profile); err != nil {
			t.Fatalf("the device refuses %+v: %v", profile, err)
		}
		// the saved record and the device rpc carry every field
		data, err := encodePerformanceProfileRecord(profile)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := decodePerformanceProfileRecord(data)
		if err != nil {
			t.Fatal(err)
		}
		if !performanceProfileValuesEqual(decoded, profile) {
			t.Fatalf("the record lost a field: %+v", decoded)
		}
		if cloned := clonePerformanceProfile(profile); !performanceProfileValuesEqual(cloned, profile) ||
			(profile.FixedIpBackup != nil && cloned.FixedIpBackup == profile.FixedIpBackup) {
			t.Fatal("the clone shares or lost the backup")
		}
	}
}

// The window size limit: Auto's chosen most under the carrier capacity, either
// alone when the other is none; Web and Streaming take none from the profile.
func TestDeviceWindowSizeLimitComposesAutoAndCarrier(t *testing.T) {
	auto := func(limit int) *PerformanceProfile {
		return &PerformanceProfile{WindowType: WindowTypeAuto, AutoWindowSizeLimit: limit}
	}
	cases := []struct {
		name         string
		carrierLimit int
		profile      *PerformanceProfile
		want         int
	}{
		{name: "nothing", carrierLimit: 0, profile: nil, want: 0},
		{name: "today's auto", carrierLimit: 9, profile: auto(0), want: 9},
		{name: "auto under carrier", carrierLimit: 9, profile: auto(3), want: 3},
		{name: "carrier under auto", carrierLimit: 2, profile: auto(6), want: 2},
		{name: "auto alone", carrierLimit: 0, profile: auto(4), want: 4},
		{name: "unset window type is auto", carrierLimit: 0, profile: &PerformanceProfile{AutoWindowSizeLimit: 5}, want: 5},
		{name: "web ignores it", carrierLimit: 9, profile: &PerformanceProfile{WindowType: WindowTypeQuality, AutoWindowSizeLimit: 3}, want: 9},
		{name: "streaming ignores it", carrierLimit: 0, profile: &PerformanceProfile{WindowType: WindowTypeSpeed, AutoWindowSizeLimit: 3}, want: 0},
	}
	for _, c := range cases {
		if got := deviceWindowSizeLimit(c.carrierLimit, c.profile); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// Auto applies the chosen most to a live connection through the real device:
// a 32 MiB phone's Auto windows (quality 5, speed 1) shrink to a most of 3
// (quality 3, speed 1) and return when the most is no longer chosen, without a
// new connection.
func TestDeviceAppliesAutosMostToTheLiveWindows(t *testing.T) {
	testingH3PolicyBubble(t, testingDeviceAppliesAutosMostToTheLiveWindows)
}

func testingDeviceAppliesAutosMostToTheLiveWindows(t *testing.T) {
	device := newH3PolicyBubbleDevice(t, 32*1024*1024)
	device.SetTransportSettings(&TransportSettings{Mode: TransportModeH1})
	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	baseline := mobileTargetScaledCount(mobileQualityWindowSize, 32*1024*1024) +
		mobileTargetScaledCount(mobileSpeedWindowSize, 32*1024*1024)
	multi := requireH3PolicyTarget(t, device, baseline)
	generation := device.GetWindowStatus().ConnectionGeneration

	device.SetPerformanceProfile(&PerformanceProfile{
		WindowType: WindowTypeAuto, PostQuantumEncryption: true, AutoWindowSizeLimit: 3,
	})
	if requireH3PolicyTarget(t, device, 3+1) != multi {
		t.Fatal("a most rebuilt the connection")
	}
	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto, PostQuantumEncryption: true})
	if requireH3PolicyTarget(t, device, baseline) != multi ||
		device.GetWindowStatus().ConnectionGeneration != generation {
		t.Fatal("dropping the most rebuilt the connection")
	}
}

type testingExitFilterStatusListener struct {
	statuses chan string
}

func newTestingExitFilterStatusListener() *testingExitFilterStatusListener {
	return &testingExitFilterStatusListener{statuses: make(chan string, 16)}
}

func (self *testingExitFilterStatusListener) ExitFilterStatusChanged(status string) {
	self.statuses <- status
}

func (self *testingExitFilterStatusListener) next(t *testing.T) string {
	t.Helper()
	select {
	case status := <-self.statuses:
		return status
	case <-time.After(15 * time.Second):
		t.Fatal("no exit filter status arrived")
		return ""
	}
}

// The status follows the latest answer of the current filter: a refusal for
// UR Pro, a server that ignored the carrier, a residential discovery that found
// nothing while the window holds no exit. An observation of an earlier filter
// or connection is dropped, and a reset starts over at none.
func TestExitFilterStatusFollowsTheLatestAnswer(t *testing.T) {
	status := newDeviceLocalExitFilterStatus()
	listener := newTestingExitFilterStatusListener()
	status.listeners.Add(listener)

	residential := connect.ExitFilter{ExitClass: connect.ExitClassResidential, Carrier: "carrier-a"}
	generation, notify := status.reset(residential)
	if notify != nil {
		t.Fatal("a reset from none notified")
	}
	connected := false
	isConnected := func() bool { return connected }
	steps := []struct {
		name        string
		generation  uint64
		observation connect.ExitFilterObservation
		connected   bool
		want        string
	}{
		{name: "refused", generation: generation, observation: connect.ExitFilterObservation{Filter: residential, UpgradeRequired: true}, want: ExitFilterStatusUpgradeRequired},
		{name: "carrier ignored", generation: generation, observation: connect.ExitFilterObservation{Filter: residential, CarrierIgnored: true}, want: ExitFilterStatusCarrierUnsupported},
		{name: "no supply", generation: generation, observation: connect.ExitFilterObservation{Filter: residential, NoProviders: true}, want: ExitFilterStatusNoResidentialSupply},
		{name: "no more supply, but connected", generation: generation, observation: connect.ExitFilterObservation{Filter: residential, NoProviders: true}, connected: true, want: ExitFilterStatusNone},
		{name: "stale generation", generation: generation - 1, observation: connect.ExitFilterObservation{Filter: residential, UpgradeRequired: true}, want: ExitFilterStatusNone},
		{name: "another filter", generation: generation, observation: connect.ExitFilterObservation{Filter: connect.ExitFilter{Carrier: "carrier-b"}, UpgradeRequired: true}, want: ExitFilterStatusNone},
		{name: "refused again", generation: generation, observation: connect.ExitFilterObservation{Filter: residential, UpgradeRequired: true}, want: ExitFilterStatusUpgradeRequired},
		{name: "served", generation: generation, observation: connect.ExitFilterObservation{Filter: residential}, want: ExitFilterStatusNone},
	}
	last := ExitFilterStatusNone
	for _, step := range steps {
		connected = step.connected
		status.observe(step.generation, step.observation, isConnected)
		if got := status.get(); got != step.want {
			t.Fatalf("%s: %q, want %q", step.name, got, step.want)
		}
		if step.want != last {
			if heard := listener.next(t); heard != step.want {
				t.Fatalf("%s: heard %q", step.name, heard)
			}
			last = step.want
		}
	}
	select {
	case heard := <-listener.statuses:
		t.Fatalf("an unchanged status was heard: %q", heard)
	default:
	}

	// carrier only: an empty discovery is not "no residential supply"
	carrierOnly := connect.ExitFilter{Carrier: "carrier-a"}
	generation, _ = status.reset(carrierOnly)
	status.observe(generation, connect.ExitFilterObservation{Filter: carrierOnly, NoProviders: true}, isConnected)
	if got := status.get(); got != ExitFilterStatusNone {
		t.Fatalf("carrier only, empty discovery: %q", got)
	}
}

// Without nearby locations a discovery that finds nothing says so, while the
// window holds no exit. With residential exits only as well, the status names
// those. With nearby locations the same answer says nothing.
func TestExitFilterStatusWithoutNearbyLocations(t *testing.T) {
	strict := connect.ExitFilter{Strict: true}
	residential := connect.ExitFilter{ExitClass: connect.ExitClassResidential, Strict: true}
	for _, c := range []struct {
		name       string
		filter     connect.ExitFilter
		found      bool
		connected  bool
		uniqueNone bool
		want       string
	}{
		{name: "nothing in the location", filter: strict, want: ExitFilterStatusNoLocationSupply},
		{name: "a provider in the location", filter: strict, found: true, want: ExitFilterStatusNone},
		{name: "no more, but connected", filter: strict, connected: true, want: ExitFilterStatusNone},
		{name: "a carrier", filter: connect.ExitFilter{Carrier: "carrier-a", Strict: true}, want: ExitFilterStatusNoLocationSupply},
		{name: "residential exits only", filter: residential, want: ExitFilterStatusNoResidentialSupply},
		{name: "unique ip has its own", filter: strict, uniqueNone: true, want: ExitFilterStatusNoUniqueSupply},
		{name: "with nearby locations", filter: connect.ExitFilter{Carrier: "carrier-a"}, want: ExitFilterStatusNone},
	} {
		status := newDeviceLocalExitFilterStatus()
		generation, _ := status.reset(c.filter)
		if c.uniqueNone {
			status.setUniqueStatus(ExitFilterStatusNoUniqueSupply)
		}
		status.observe(generation, connect.ExitFilterObservation{Filter: c.filter, NoProviders: !c.found}, func() bool { return c.connected })
		if got := status.get(); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The device puts the profile's filter on its connection's generator, reports
// the server's refusal, and on a changed filter asks with the new one and
// starts the status over.
func TestDeviceExitFilterFromTheProfile(t *testing.T) {
	var refuse sync.Mutex
	refused := true
	discovery := connectLocalDiscovery(func(args *connect.FindProviders2Args) *connect.FindProviders2Result {
		refuse.Lock()
		defer refuse.Unlock()
		if refused && args.ExitClass != "" {
			return &connect.FindProviders2Result{
				Providers: []*connect.FindProvidersProvider{},
				Error:     &connect.FindProviders2Error{UpgradeRequired: true, Message: "pro"},
			}
		}
		return &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{}, Carrier: args.Carrier}
	})
	// as newH3PolicyDevice builds its device, with this discovery
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = discovery
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	upgrade := connect.DefaultUpgradeMuxSettings()
	upgrade.Dns = nil
	device.SetUpgradeMuxSettings(upgrade)
	listener := newTestingExitFilterStatusListener()
	sub := device.AddExitFilterStatusChangeListener(listener)
	defer sub.Close()

	device.SetPerformanceProfile(&PerformanceProfile{
		WindowType: WindowTypeAuto, PostQuantumEncryption: true, ResidentialOnly: true,
	})
	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	device.stateLock.Lock()
	generator := device.apiMultiClientGenerator
	device.stateLock.Unlock()
	if generator == nil || generator.ExitFilter() != (connect.ExitFilter{ExitClass: connect.ExitClassResidential}) {
		t.Fatal("the connection's generator did not take the profile's filter")
	}
	if heard := listener.next(t); heard != ExitFilterStatusUpgradeRequired {
		t.Fatalf("heard %q", heard)
	}
	if device.GetExitFilterStatus() != ExitFilterStatusUpgradeRequired {
		t.Fatal("the refusal did not read back")
	}

	// the carrier instead: the same connection asks with the new filter, and
	// the status starts over. The residential requests stay refused, so a
	// retry of the old filter that lands before the change changes nothing
	// (an empty answer there would read no residential supply)
	device.SetPerformanceProfile(&PerformanceProfile{
		WindowType: WindowTypeAuto, PostQuantumEncryption: true, CarrierId: "carrier-a",
	})
	if generator.ExitFilter() != (connect.ExitFilter{Carrier: "carrier-a"}) {
		t.Fatal("the live generator kept the old filter")
	}
	if heard := listener.next(t); heard != ExitFilterStatusNone {
		t.Fatalf("a new filter did not start over: %q", heard)
	}

	// disconnected: none
	if err := device.SetConnectLocationChecked(nil); err != nil {
		t.Fatal(err)
	}
	if device.GetExitFilterStatus() != ExitFilterStatusNone {
		t.Fatal("a disconnected device kept a status")
	}
}

// The user chose residential exits only, there is none, and they turn it off
// while the windows still wait out the search it left empty: the device asks
// for any exit at once, and for a carrier's as soon as they choose one.
func TestDeviceAsksAtOnceForAChangedExitFilter(t *testing.T) {
	testingH3PolicyBubble(t, testingDeviceAsksAtOnceForAChangedExitFilter)
}

func testingDeviceAsksAtOnceForAChangedExitFilter(t *testing.T) {
	var requestsLock sync.Mutex
	asked := map[connect.ExitFilter]int{}
	askedCount := func(exitFilter connect.ExitFilter) int {
		requestsLock.Lock()
		defer requestsLock.Unlock()
		return asked[exitFilter]
	}
	discovery := connectLocalDiscovery(func(args *connect.FindProviders2Args) *connect.FindProviders2Result {
		requestsLock.Lock()
		defer requestsLock.Unlock()
		asked[connect.ExitFilter{ExitClass: args.ExitClass, Carrier: args.Carrier, Strict: args.Strict}] += 1
		return &connect.FindProviders2Result{Providers: []*connect.FindProvidersProvider{}, Carrier: args.Carrier}
	})
	// as newH3PolicyBubbleDevice builds its device, with this discovery
	fixture := testingAuthClientShapeSpace(t)
	settings := DefaultLowMemoryDeviceLocalSettings()
	settings.AllowProvider = false
	settings.DisableLogging = true
	settings.ProviderDiscovery = discovery
	device := newSettingsOwnershipDevice(t, fixture, settings, true)
	device.SetUpgradeMuxSettings(nil)

	device.SetPerformanceProfile(&PerformanceProfile{WindowType: WindowTypeAuto, ResidentialOnly: true})
	location := &ConnectLocation{ConnectLocationId: &ConnectLocationId{BestAvailable: true}}
	if err := device.SetConnectLocationChecked(location); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if askedCount(connect.ExitFilter{ExitClass: connect.ExitClassResidential}) == 0 {
		t.Fatal("the device did not ask for residential exits")
	}
	for _, step := range []struct {
		profile *PerformanceProfile
		want    connect.ExitFilter
	}{
		{profile: &PerformanceProfile{WindowType: WindowTypeAuto}, want: connect.ExitFilter{}},
		{
			profile: &PerformanceProfile{WindowType: WindowTypeAuto, CarrierId: "carrier-a"},
			want:    connect.ExitFilter{Carrier: "carrier-a"},
		},
	} {
		before := askedCount(step.want)
		device.SetPerformanceProfile(step.profile)
		time.Sleep(time.Second)
		if askedCount(step.want) == before {
			t.Fatalf("a second after the change the device has not asked with %+v", step.want)
		}
	}
}

// A connect.NetworkProviderDiscovery answering every request with answer.
type connectLocalDiscovery func(*connect.FindProviders2Args) *connect.FindProviders2Result

func (self connectLocalDiscovery) FindProviders2(_ context.Context, _ string, args *connect.FindProviders2Args) (*connect.FindProviders2Result, error) {
	return self(args), nil
}

// The status crosses the device rpc: the remote's listener and getter report
// the device process's status, and the getter keeps the last one while the
// device process is gone.
func TestDeviceRemoteExitFilterStatus(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, _, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deviceLocal, deviceRemote := testExtenderStatusSyncedDeviceLocalRemoteWithSettings(t, networkSpace, nil)
	listener := newTestingExitFilterStatusListener()
	sub := deviceRemote.AddExitFilterStatusChangeListener(listener)
	defer sub.Close()
	if status := deviceRemote.GetExitFilterStatus(); status != ExitFilterStatusNone {
		t.Fatalf("a new remote reads %q", status)
	}
	// the listener's registration reaches the device process with a sync
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(15 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	residential := connect.ExitFilter{ExitClass: connect.ExitClassResidential}
	generation, _ := deviceLocal.exitFilterStatus.reset(residential)
	deviceLocal.exitFilterStatus.observe(generation, connect.ExitFilterObservation{Filter: residential, UpgradeRequired: true}, nil)

	// the sync may push the current none when the listener attaches
	status := ExitFilterStatusNone
	for status == ExitFilterStatusNone {
		status = listener.next(t)
	}
	if status != ExitFilterStatusUpgradeRequired || deviceRemote.GetExitFilterStatus() != ExitFilterStatusUpgradeRequired {
		t.Fatalf("the remote reads %q", status)
	}

	deviceLocal.Close()
	testWaitRemoteDisconnected(t, deviceRemote)
	if status := deviceRemote.GetExitFilterStatus(); status != ExitFilterStatusUpgradeRequired {
		t.Fatalf("a disconnected remote reads %q", status)
	}
}

// Fixed IP's backup reaches connect as its spec, and a new backup is a change
// the device hands the live connection.
func TestFixedIpBackupReachesConnect(t *testing.T) {
	fixed := func(backup *FixedIpBackupSpec) *PerformanceProfile {
		return &PerformanceProfile{
			WindowType:    WindowTypeSpeed,
			WindowSize:    &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
			FixedIpBackup: backup,
		}
	}
	exit := NewId()
	place := NewId()
	group := NewId()
	cases := []struct {
		backup *FixedIpBackupSpec
		want   *connect.ProviderSpec
	}{
		{backup: nil, want: nil},
		{backup: &FixedIpBackupSpec{ClientId: exit.String()}, want: &connect.ProviderSpec{ClientId: ptr(exit.toConnectId())}},
		{backup: &FixedIpBackupSpec{LocationId: place.String()}, want: &connect.ProviderSpec{LocationId: ptr(place.toConnectId())}},
		{backup: &FixedIpBackupSpec{LocationGroupId: group.String()}, want: &connect.ProviderSpec{LocationGroupId: ptr(group.toConnectId())}},
		{backup: &FixedIpBackupSpec{ClientId: "not an id"}, want: nil},
	}
	for _, c := range cases {
		got := toConnectPerformanceProfile(fixed(c.backup)).FixedIpBackup
		if (got == nil) != (c.want == nil) {
			t.Fatalf("%+v: %+v", c.backup, got)
		}
		if got != nil && !reflect.DeepEqual(got, c.want) {
			t.Fatalf("%+v: %+v, want %+v", c.backup, got, c.want)
		}
	}
	if performanceProfilesEqual(fixed(&FixedIpBackupSpec{ClientId: exit.String()}), fixed(&FixedIpBackupSpec{LocationId: place.String()})) {
		t.Fatal("a new backup is not a change for the connection")
	}
	if !performanceProfilesEqual(fixed(&FixedIpBackupSpec{ClientId: exit.String()}), fixed(&FixedIpBackupSpec{ClientId: exit.String()})) {
		t.Fatal("the same backup is a change for the connection")
	}
}

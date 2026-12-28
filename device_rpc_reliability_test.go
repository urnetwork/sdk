package sdk

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The reliability bridge round trips. Wire fidelity follows the mirror-test
// convention (fill every field non-zero, cross the gob wire, compare), and
// the live tests run a DeviceRemote against a DeviceLocal whose multi client
// is built from the stub generator, so the settings round trip is observable
// end to end: remote -> rpc -> DeviceLocal -> connect multi client -> back.
//
// These are ordinary build-tag-free tests in the default compile set, and
// run on Windows as well as on Linux.

// gob wire fidelity for the whole-struct payloads

func TestRpcGobReliabilitySettingsComplete(t *testing.T) {
	seed := 0
	reliabilitySettings := &ReliabilitySettings{}
	fillNonZero(t, reflect.ValueOf(reliabilitySettings), &seed)

	wired := gobRoundTrip(t, &DeviceRemoteReliabilitySettingsRpc{
		ReliabilitySettings: reliabilitySettings,
	})
	connect.AssertEqual(t, wired.ReliabilitySettings, reliabilitySettings)
}

func TestRpcGobReliabilityMetricsComplete(t *testing.T) {
	seed := 0
	reliabilityMetrics := &ReliabilityMetrics{}
	fillNonZero(t, reflect.ValueOf(reliabilityMetrics), &seed)

	wired := gobRoundTrip(t, &DeviceRemoteReliabilityMetricsRpc{
		ReliabilityMetrics: reliabilityMetrics,
	})
	connect.AssertEqual(t, wired.ReliabilityMetrics, reliabilityMetrics)
}

// hand-mirror completeness (Exit and DestinationExit carry an *Id whose uuid
// bytes are unexported; a forgotten mirror field would be dropped silently)

func TestRpcMirrorExitComplete(t *testing.T) {
	seed := 0
	exit := &Exit{}
	fillNonZero(t, reflect.ValueOf(exit), &seed)

	wired := gobRoundTrip(t, newExitRpc(exit))
	connect.AssertEqual(t, wired.toExit(), exit)
}

func TestExitFromConnectPublishesProviderDiagnostics(t *testing.T) {
	clientId := connect.NewId()
	exit := exitFromConnect(&connect.ExitInfo{
		ClientId:                         clientId,
		ProviderDiagnosticsAvailable:     true,
		ProviderBuildVersion:             "provider-build-27",
		ProviderSecurityPolicyHash:       "policy-hash-27",
		ProviderSecurityPolicyGeneration: 2,
		ProviderBlockIngressPackets:      11,
		ProviderBlockIngressBytes:        1100,
		ProviderBlockEgressPackets:       7,
		ProviderBlockEgressBytes:         700,
		ProviderDiagnosticsSequence:      27,
	})
	if exit == nil || exit.ClientId == nil || exit.ClientId.toConnectId() != clientId {
		t.Fatal("connect exit identity did not cross the SDK boundary")
	}
	if !exit.ProviderDiagnosticsAvailable ||
		exit.ProviderBuildVersion != "provider-build-27" ||
		exit.ProviderSecurityPolicyHash != "policy-hash-27" ||
		exit.ProviderSecurityPolicyGeneration != 2 ||
		exit.ProviderBlockIngressPacketCount != 11 ||
		exit.ProviderBlockIngressByteCount != 1100 ||
		exit.ProviderBlockEgressPacketCount != 7 ||
		exit.ProviderBlockEgressByteCount != 700 ||
		exit.ProviderDiagnosticsSequence != 27 {
		t.Fatalf("provider diagnostics were not preserved: %+v", exit)
	}
}

// The provider's generation arrives as any uint64 off the wire and crosses as
// an int64. A value past int64 must stay the newest generation, not wrap to a
// negative one that would read as older than every real generation.
func TestExitFromConnectSaturatesProviderSecurityPolicyGeneration(t *testing.T) {
	cases := []struct {
		providerSecurityPolicyGeneration uint64
		want                             int64
	}{
		{providerSecurityPolicyGeneration: 0, want: 0},
		{providerSecurityPolicyGeneration: 2, want: 2},
		{providerSecurityPolicyGeneration: math.MaxInt64, want: math.MaxInt64},
		{providerSecurityPolicyGeneration: math.MaxInt64 + 1, want: math.MaxInt64},
		{providerSecurityPolicyGeneration: math.MaxUint64, want: math.MaxInt64},
	}
	for _, c := range cases {
		exit := exitFromConnect(&connect.ExitInfo{
			ProviderDiagnosticsAvailable:     true,
			ProviderSecurityPolicyGeneration: c.providerSecurityPolicyGeneration,
		})
		if exit.ProviderSecurityPolicyGeneration != c.want {
			t.Errorf("generation %d crossed as %d, want %d", c.providerSecurityPolicyGeneration, exit.ProviderSecurityPolicyGeneration, c.want)
		}
	}
}

// Every connect ExitInfo field reaches the sdk Exit, or is named in
// leftOutFieldReasons with the reason it stays behind. exitFromConnect copies
// the fields one by one, so a field connect adds later is dropped without a
// trace until this fails: ProviderSecurityPolicyGeneration never reached a
// developer readout that way. Each field is set alone to a non-zero value, and
// the Exit it gives must differ from the one an all-zero ExitInfo gives.
func TestExitFromConnectCarriesEveryExitInfoField(t *testing.T) {
	leftOutFieldReasons := map[string]string{
		"IpFamily": "the sdk shows the address family per provider (grid points, connected-provider rows, window status counts; connect IPV6.md D1), not per exit",
		"Retiring": "the exit's WarningCause says it, and Optimize, which reads the field, runs where the exits are (device_local_optimize.go)",
	}

	zeroExit := exitFromConnect(&connect.ExitInfo{})
	exitInfoType := reflect.TypeOf(connect.ExitInfo{})
	for i := 0; i < exitInfoType.NumField(); i += 1 {
		field := exitInfoType.Field(i)
		if !field.IsExported() {
			continue
		}
		exitInfo := &connect.ExitInfo{}
		value := reflect.ValueOf(exitInfo).Elem().Field(i)
		switch field.Type {
		case reflect.TypeOf(connect.Id{}):
			value.Set(reflect.ValueOf(connect.NewId()))
		case reflect.TypeOf(connect.WindowTypeAuto):
			value.Set(reflect.ValueOf(connect.WindowTypeQuality))
		case reflect.TypeOf(time.Duration(0)):
			// the sdk carries whole seconds
			value.Set(reflect.ValueOf(time.Second))
		default:
			switch value.Kind() {
			case reflect.Bool:
				value.SetBool(true)
			case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
				value.SetInt(1)
			case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
				value.SetUint(1)
			case reflect.String:
				value.SetString("v")
			case reflect.Float32, reflect.Float64:
				value.SetFloat(1)
			default:
				t.Fatalf("ExitInfo.%s: no non-zero value for %s here, add one", field.Name, field.Type)
			}
		}

		carried := !reflect.DeepEqual(exitFromConnect(exitInfo), zeroExit)
		reason, leftOut := leftOutFieldReasons[field.Name]
		if leftOut && carried {
			t.Errorf("connect ExitInfo.%s reaches the sdk Exit now: remove it from leftOutFieldReasons (%s)", field.Name, reason)
		} else if !leftOut && !carried {
			t.Errorf("connect ExitInfo.%s does not reach the sdk Exit: carry it in exitFromConnect and the rpc mirror, or name it in leftOutFieldReasons", field.Name)
		}
	}
	for name := range leftOutFieldReasons {
		if _, ok := exitInfoType.FieldByName(name); !ok {
			t.Errorf("leftOutFieldReasons names %s, which connect ExitInfo no longer has", name)
		}
	}
}

func TestSdkVersionStampsConnectProviderBuild(t *testing.T) {
	previousSdkVersion := Version
	previousConnectVersion := connect.BuildVersion()
	t.Cleanup(func() {
		Version = previousSdkVersion
		connect.SetBuildVersion(previousConnectVersion)
	})

	Version = "mobile-provider-build-41"
	stampConnectBuildVersion()
	if got := connect.BuildVersion(); got != Version {
		t.Fatalf("Connect provider build = %q, want %q", got, Version)
	}
}

func TestSdkStickyRecoverySettingsAndMetricsComplete(t *testing.T) {
	connectSettings := &connect.ReliabilitySettings{
		MaxStickyFlowsPerExit:    73,
		StickyFlowIdleTimeout:    41 * time.Second,
		AffinityMaxTime:          37 * time.Second,
		PerformanceAwareAffinity: true,
	}
	sdkSettings := reliabilitySettingsFromConnect(connectSettings)
	if sdkSettings.MaxStickyFlowsPerExit != 73 || sdkSettings.StickyFlowIdleTimeoutMillis != 41_000 ||
		sdkSettings.AffinityMaxTimeMillis != 37_000 || !sdkSettings.PerformanceAwareAffinity {
		t.Fatalf("Connect -> SDK sticky settings = %+v", sdkSettings)
	}
	roundTripSettings := sdkSettings.toConnect()
	if roundTripSettings.MaxStickyFlowsPerExit != 73 || roundTripSettings.StickyFlowIdleTimeout != 41*time.Second ||
		roundTripSettings.AffinityMaxTime != 37*time.Second || !roundTripSettings.PerformanceAwareAffinity {
		t.Fatalf("SDK -> Connect sticky settings = %+v", roundTripSettings)
	}

	sdkMetrics := reliabilityMetricsFromConnect(&connect.ReliabilityMetricsSnapshot{
		QuarantineTcpResets:                   5,
		QuarantineAffinityInvalidations:       9,
		StickyFlowsRetired:                    3,
		AffinityPerformanceSamples:            11,
		AffinityPerformanceDonorBypasses:      7,
		AffinityPerformanceCandidatesFiltered: 4,
	})
	if sdkMetrics.QuarantineTcpResets != 5 ||
		sdkMetrics.QuarantineAffinityInvalidations != 9 ||
		sdkMetrics.StickyFlowsRetired != 3 ||
		sdkMetrics.AffinityPerformanceSamples != 11 ||
		sdkMetrics.AffinityPerformanceDonorBypasses != 7 ||
		sdkMetrics.AffinityPerformanceCandidatesFiltered != 4 {
		t.Fatalf("Connect -> SDK recovery metrics = %+v", sdkMetrics)
	}
}

func TestRpcMirrorDestinationExitComplete(t *testing.T) {
	seed := 0
	destinationExit := &DestinationExit{}
	fillNonZero(t, reflect.ValueOf(destinationExit), &seed)

	wired := gobRoundTrip(t, newDestinationExitRpc(destinationExit))
	connect.AssertEqual(t, wired.toDestinationExit(), destinationExit)
}

// populated list payloads across the wire (empty is covered live below)

func TestRpcMirrorExitListPopulated(t *testing.T) {
	seed := 0
	exits := NewExitList()
	sourceExits := []*Exit{}
	for range 3 {
		exit := &Exit{}
		fillNonZero(t, reflect.ValueOf(exit), &seed)
		exits.Add(exit)
		sourceExits = append(sourceExits, exit)
	}
	// a nil row must be skipped, not crash the encoder
	exits.Add(nil)

	wired := gobRoundTrip(t, &DeviceRemoteExitListRpc{
		Exits: newExitListRpc(exits),
	})
	exitList := toExitList(wired.Exits)
	connect.AssertEqual(t, exitList.Len(), 3)
	for i, exit := range sourceExits {
		connect.AssertEqual(t, exitList.Get(i), exit)
	}
}

func TestRpcMirrorDestinationExitListPopulated(t *testing.T) {
	seed := 0
	destinationExits := NewDestinationExitList()
	sourceDestinationExits := []*DestinationExit{}
	for range 3 {
		destinationExit := &DestinationExit{}
		fillNonZero(t, reflect.ValueOf(destinationExit), &seed)
		destinationExits.Add(destinationExit)
		sourceDestinationExits = append(sourceDestinationExits, destinationExit)
	}
	destinationExits.Add(nil)

	wired := gobRoundTrip(t, &DeviceRemoteDestinationExitListRpc{
		DestinationExits: newDestinationExitListRpc(destinationExits),
	})
	destinationExitList := toDestinationExitList(wired.DestinationExits)
	connect.AssertEqual(t, destinationExitList.Len(), 3)
	for i, destinationExit := range sourceDestinationExits {
		connect.AssertEqual(t, destinationExitList.Get(i), destinationExit)
	}
}

// the site-pin route override crosses the existing block-action bridge; the
// `Pin` mode must survive the payload conversion and the gob wire in both
// the single-override and the synced-list forms (the WP3 site pinning path)

func TestRpcBlockActionOverridePinRouteOverride(t *testing.T) {
	override := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         stringListFromStrings([]string{"example.com"}),
		BlockOverride: &BlockOverride{Block: false},
		RouteOverride: &RouteOverride{Local: false, Pin: true},
	}

	wired := gobRoundTrip(t, newBlockActionOverrideRpc(override))
	roundTripped := wired.toBlockActionOverride()
	connect.AssertEqual(t, roundTripped.RouteOverride.Pin, true)
	connect.AssertEqual(t, roundTripped.RouteOverride.Local, false)

	// the sync-state list form (what a reconnect re-applies)
	overrides := NewBlockActionOverrideList()
	overrides.Add(override)
	wiredList := gobRoundTrip(t, newBlockActionOverridesRpc(overrides))
	roundTrippedList := toBlockActionOverrideList(wiredList)
	connect.AssertEqual(t, roundTrippedList.Len(), 1)
	connect.AssertEqual(t, roundTrippedList.Get(0).RouteOverride.Pin, true)
}

// TestReliabilitySettingsNilWithoutMultiClient pins the zero-value-off trap
// shut at every layer of the settings path.
//
// Settings is a read-modify-WRITE surface: a caller reads the effective
// settings, changes one field, and writes the WHOLE struct back. If any
// layer answers a disconnected read with a zero struct, that loop turns one
// toggle into an override with every reliability fix off -- and on ios the
// override then outlives the disconnected moment, because the DeviceRemote
// exists from login and its queued override is re-applied when the extension
// comes up. nil is what makes the disconnected read unusable by construction.
//
// The nil-able contract is settings-only and deliberately asymmetric:
// metrics and the list readouts still degrade, since zeros and empty lists
// are honest answers there and are not written back to anything.
func TestReliabilitySettingsNilWithoutMultiClient(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	// the DeviceLocal layer (shared with android): no multi client, no
	// effective config to report
	settings := DefaultDeviceLocalSettings()
	settings.DisableLogging = true
	settings.AllowProvider = false
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		NewId(),
		settings,
		connect.NewId(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), nil)
	// the writes a disconnected caller might still make are safe no-ops
	deviceLocal.SetReliabilitySettings(&ReliabilitySettings{})
	deviceLocal.ResetReliabilitySettings()
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), nil)

	// the readouts on the same disconnected device still degrade, never nil
	connect.AssertNotEqual(t, deviceLocal.GetReliabilityMetrics(), nil)
	connect.AssertEqual(t, deviceLocal.GetExits().Len(), 0)
	connect.AssertEqual(t, deviceLocal.GetDestinationExits().Len(), 0)

	// the DeviceRemote layer with no service at all (the ios cold launch:
	// the remote exists from login, the extension is not up)
	deviceRemote := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), nil)

	// a queued RESET carries no values, so it must not read back as a struct
	deviceRemote.state.ReliabilitySettings.Set(nil)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), nil)

	// last known state from a local that had no multi client is nil too: the
	// fallback must not resurrect settings the local stopped reporting
	deviceRemote.state.ReliabilitySettings.Unset()
	deviceRemote.lastKnownState.ReliabilitySettings.Set(nil)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), nil)

	// and a POPULATED last known state must not read back as in force
	// either. Non-nil means "these are in force right now" -- the developer
	// screen enables its controls on it and presents the values as
	// effective. Last session's settings are not in force while the local is
	// unreachable, and on ios the extension holding the local is stopped on
	// every disconnect, so serving them would leave the screen live-looking
	// with every action a silent no-op.
	deviceRemote.lastKnownState.ReliabilitySettings.Set(&ReliabilitySettings{
		HeartbeatIntervalMillis: 60000,
		SoftVerdictDemote:       true,
	})
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), nil)

	// and a nil argument can never become a queued override
	deviceRemote.SetReliabilitySettings(nil)
	queued := deviceRemote.state.ReliabilitySettings
	connect.AssertEqual(t, queued.IsSet, false)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), nil)

	// the remote readouts still degrade with no service, never nil
	connect.AssertNotEqual(t, deviceRemote.GetReliabilityMetrics(), nil)
	connect.AssertEqual(t, deviceRemote.GetExits().Len(), 0)
	connect.AssertEqual(t, deviceRemote.GetDestinationExits().Len(), 0)
}

// TestRpcGobReliabilitySettingsNilCrossesWire covers the two directions a
// nil settings value travels: the payload wrapper (the local reporting "no
// multi client") and the sync state (the remote queueing a reset). gob omits
// nil pointer fields, so both must decode back to nil rather than a zero
// struct -- a zero struct arriving as an override is the trap by another
// route.
func TestRpcGobReliabilitySettingsNilCrossesWire(t *testing.T) {
	wired := gobRoundTrip(t, &DeviceRemoteReliabilitySettingsRpc{ReliabilitySettings: nil})
	connect.AssertEqual(t, wired.ReliabilitySettings, nil)

	state := DeviceRemoteState{}
	state.ReliabilitySettings.Set(nil)
	wiredState := gobRoundTrip(t, state)
	connect.AssertEqual(t, wiredState.ReliabilitySettings.IsSet, true)
	connect.AssertEqual(t, wiredState.ReliabilitySettings.Value, nil)
}

// live rpc helpers

func testingReliabilityWaitFor(t *testing.T, description string, cond func() bool) {
	endTime := time.Now().Add(30 * time.Second)
	for !cond() {
		if endTime.Before(time.Now()) {
			t.Fatalf("timeout waiting for %s", description)
		}
		select {
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// testingNewReliabilityDeviceLocal builds an rpc-enabled DeviceLocal whose
// multi client comes from the stub generator, so `SetConnectLocation` gives
// it a real `connect.RemoteUserNatMultiClient` without any network. Retries
// briefly so a restart test does not race the previous local releasing the
// rpc port.
func testingNewReliabilityDeviceLocal(
	t *testing.T,
	networkSpace *NetworkSpace,
	byJwt string,
	instanceId *Id,
	clientId connect.Id,
) *DeviceLocal {
	endTime := time.Now().Add(15 * time.Second)
	for {
		settings := testDeviceLocalSettingsRpc()
		settings.DisableLogging = true
		settings.AllowProvider = false
		settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
			return &rpcLeakTestGenerator{}
		}
		deviceLocal, err := newDeviceLocalWithOverrides(
			networkSpace,
			byJwt,
			"",
			"",
			"",
			instanceId,
			settings,
			clientId,
		)
		if err == nil {
			upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
			upgradeMuxSettings.Dns = nil
			deviceLocal.SetUpgradeMuxSettings(upgradeMuxSettings)
			return deviceLocal
		}
		if endTime.Before(time.Now()) {
			t.Fatalf("new device local: %v", err)
		}
		select {
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// testingReliabilityHeartbeatMillis reads the local's effective heartbeat,
// reporting -1 when there is no effective config (nil settings). Settings
// are nil-able on this path, so no assertion may dereference them blindly.
func testingReliabilityHeartbeatMillis(deviceLocal *DeviceLocal) int64 {
	settings := deviceLocal.GetReliabilitySettings()
	if settings == nil {
		return -1
	}
	return settings.HeartbeatIntervalMillis
}

func testingReliabilityConnectLocation(name string) *ConnectLocation {
	return &ConnectLocation{
		ConnectLocationId: &ConnectLocationId{BestAvailable: true},
		Name:              name,
	}
}

// testingForceDeviceRpcResync drops the live rpc connection (if any) and
// wakes the reconnect loop, so the next sync happens promptly and against
// the local's CURRENT state (e.g. after its multi client was built).
func testingForceDeviceRpcResync(deviceRemote *DeviceRemote) {
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.closeService()
	}()
	deviceRemote.Sync()
}

// TestDeviceRemoteReliabilityBridge covers the connected surface end to end:
// the getters read through to the local device (settings equality across the
// bridge, empty exits and destination exits, zero metrics), a settings
// override set on the remote lands on the local's multi client (set -> get
// across the bridge), and ResetReliabilitySettings -- the action assertion
// -- observably runs on the DeviceLocal side, restoring the defaults.
func TestDeviceRemoteReliabilityBridge(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	clientId := connect.NewId()
	instanceId := NewId()

	deviceLocal := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// no multi client: settings are nil on BOTH ends (never a zero struct --
	// see TestReliabilitySettingsNilWithoutMultiClient), while the readouts
	// degrade to zeros and empty
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), nil)
	testingReliabilityWaitFor(t, "remote reports nil settings with no multi client", func() bool {
		return deviceRemote.GetReliabilitySettings() == nil
	})

	remoteExits := deviceRemote.GetExits()
	connect.AssertNotEqual(t, remoteExits, nil)
	connect.AssertEqual(t, remoteExits.Len(), 0)
	remoteDestinationExits := deviceRemote.GetDestinationExits()
	connect.AssertNotEqual(t, remoteDestinationExits, nil)
	connect.AssertEqual(t, remoteDestinationExits.Len(), 0)
	remoteMetrics := deviceRemote.GetReliabilityMetrics()
	connect.AssertNotEqual(t, remoteMetrics, nil)
	connect.AssertEqual(t, remoteMetrics.FlowsOpened, int64(0))

	// bring up the multi client on the local; the effective settings become
	// the shipped defaults
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("reliability bridge"))
	defaultSettings := deviceLocal.GetReliabilitySettings()
	connect.AssertNotEqual(t, defaultSettings, nil)
	connect.AssertNotEqual(t, defaultSettings.HeartbeatIntervalMillis, int64(0))
	connect.AssertEqual(t, defaultSettings.AffinityMaxTimeMillis, int64(60_000))

	// the remote reads the same effective settings through the bridge
	testingReliabilityWaitFor(t, "remote reads the local effective settings", func() bool {
		remoteSettings := deviceRemote.GetReliabilitySettings()
		return remoteSettings != nil && remoteSettings.HeartbeatIntervalMillis == defaultSettings.HeartbeatIntervalMillis
	})
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), defaultSettings)

	// read-modify-write from the effective settings (the ui pattern): the
	// override lands on the local multi client through the bridge
	override := deviceRemote.GetReliabilitySettings()
	if override == nil {
		t.Fatal("connected effective settings became unavailable before override")
	}
	override.HeartbeatIntervalMillis = 123456
	override.AffinityMaxTimeMillis = 45_000
	deviceRemote.SetReliabilitySettings(override)
	testingReliabilityWaitFor(t, "override lands on the local", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal.GetReliabilitySettings, 123456, 45_000)
	})

	// set -> get across the bridge, full struct fidelity through
	// remote -> gob -> DeviceLocal -> connect -> back
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), override)
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), override)

	// exits stay a live readout over the bridge (the stub window has no
	// admitted clients)
	connect.AssertNotEqual(t, deviceRemote.GetExits(), nil)
	connect.AssertNotEqual(t, deviceRemote.GetDestinationExits(), nil)

	// the action assertion: ResetReliabilitySettings invoked on the remote
	// observably runs on the DeviceLocal side (the local's effective
	// settings return to the shipped defaults)
	deviceRemote.ResetReliabilitySettings()
	testingReliabilityWaitFor(t, "reset restores the local defaults", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal.GetReliabilitySettings, defaultSettings.HeartbeatIntervalMillis, defaultSettings.AffinityMaxTimeMillis)
	})
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), defaultSettings)

	// dev action smokes: safe no-ops against the stub window, and a
	// malformed exit id is a client-side no-op
	deviceRemote.ProbeAllExits()
	deviceRemote.SimulateNetworkChange()
	deviceRemote.MigrateExit(NewId().IdStr)
	deviceRemote.MigrateExit("not-an-id")
	deviceRemote.ResetReliabilityMetrics()
	connect.AssertNotEqual(t, deviceRemote.GetReliabilityMetrics(), nil)
}

// A read the device answers while a write of the settings is on its way, with
// the settings from before that write, does not put them back: the getter
// answers the write from the call on. A controls screen that reads after it
// writes would otherwise show the old value until the write's rpc ended. The
// test holds the write's rpc before it reaches the device, and lets a whole
// read pass it.
func TestDeviceRemoteReliabilitySettingsAnswerAWriteOnItsWay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	clientId := connect.NewId()
	instanceId := NewId()

	deviceLocal := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("reliability write on its way"))
	testingReliabilityWaitFor(t, "remote reads the local effective settings", func() bool {
		return deviceRemote.GetReliabilitySettings() != nil
	})
	defaultSettings := deviceLocal.GetReliabilitySettings()
	connect.AssertNotEqual(t, defaultSettings, nil)
	override := cloneReliabilitySettings(defaultSettings)
	override.HeartbeatIntervalMillis = 123456

	delivering := make(chan struct{})
	deliver := make(chan struct{})
	release := sync.OnceFunc(func() {
		close(deliver)
	})
	defer release()
	func() {
		// the writer takes no write while the test holds the command lock
		deviceRemote.commandLock.Lock()
		defer deviceRemote.commandLock.Unlock()
		deviceRemote.SetReliabilitySettings(override)

		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		if len(deviceRemote.writes.queue) != 1 {
			t.Fatalf("%d writes are queued, want the settings' one", len(deviceRemote.writes.queue))
		}
		write := deviceRemote.writes.queue[0]
		call := write.call
		write.call = func(rpcService *rpcClient, rpcCleanup func()) error {
			close(delivering)
			<-deliver
			return call(rpcService, rpcCleanup)
		}
	}()
	select {
	case <-delivering:
	case <-time.After(30 * time.Second):
		t.Fatal("the writer did not take the write")
	}

	// this call answers the write and starts a read, which the device answers
	// with the settings still in force there
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), override)
	testingReliabilityWaitFor(t, "the read that passed the write ends", func() bool {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		_, reading := deviceRemote.backgroundKeyAgains["DeviceLocalRpc.GetReliabilitySettings"]
		return !reading
	})
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), defaultSettings)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), override)

	release()
	testingDeviceRemoteWritesDelivered(t, deviceRemote)
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), override)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), override)
}

// testingReliabilityActionLogger captures the connect-side `[rel]` action
// lines. Every dev action logs one (see `RemoteUserNatMultiClient.logAction`),
// which is the only observable the action bridges have: the DeviceLocal
// methods return nothing through the bridge, and against a stub window they
// change no state.
type testingReliabilityActionLogger struct {
	lock  sync.Mutex
	lines []string
}

func (self *testingReliabilityActionLogger) record(line string) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.lines = append(self.lines, line)
}

// count reports how many captured lines contain every fragment
func (self *testingReliabilityActionLogger) count(fragments ...string) int {
	self.lock.Lock()
	defer self.lock.Unlock()
	matches := 0
	for _, line := range self.lines {
		matched := true
		for _, fragment := range fragments {
			if !strings.Contains(line, fragment) {
				matched = false
				break
			}
		}
		if matched {
			matches += 1
		}
	}
	return matches
}

func (self *testingReliabilityActionLogger) contains(fragments ...string) bool {
	return 0 < self.count(fragments...)
}

func (self *testingReliabilityActionLogger) Info(args ...any) {
	self.record(fmt.Sprint(args...))
}

func (self *testingReliabilityActionLogger) Infof(format string, args ...any) {
	self.record(fmt.Sprintf(format, args...))
}

func (self *testingReliabilityActionLogger) Warningf(format string, args ...any) {
	self.record(fmt.Sprintf(format, args...))
}

func (self *testingReliabilityActionLogger) Errorf(format string, args ...any) {
	self.record(fmt.Sprintf(format, args...))
}

func (self *testingReliabilityActionLogger) V(level int32) connect.Verbose {
	return connect.NewNoopLogger().V(level)
}

// TestDeviceRemoteReliabilityActionsReachTheLocal asserts each action bridge
// actually reached the DeviceLocal side, rather than merely returning without
// error. No-oping any of the three DeviceLocalRpc handlers must fail this.
//
// The observable is the connect-side action log every dev action emits:
// against a stub window with no admitted clients the actions change no
// readable state, and the counts MigrateExit and ProbeAllExits now return
// (see device_rpc_advanced_mode_test.go) are their "nothing to do" sentinels
// here, which a dead rpc would also produce. For MigrateExit the log also
// carries the exit id, which is what pins the ARGUMENT crossing the wire
// (string -> connect.Id -> *Id -> connect).
func TestDeviceRemoteReliabilityActionsReachTheLocal(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	clientId := connect.NewId()
	instanceId := NewId()

	actionLogger := &testingReliabilityActionLogger{}
	settings := testDeviceLocalSettingsRpc()
	// the capturing logger only reaches connect when logging is enabled
	settings.DisableLogging = false
	settings.ClientSettings.Log = actionLogger
	settings.AllowProvider = false
	settings.GeneratorFunc = func(specs []*connect.ProviderSpec) connect.MultiClientGenerator {
		return &rpcLeakTestGenerator{}
	}
	deviceLocal, err := newDeviceLocalWithOverrides(
		networkSpace,
		byJwt,
		"",
		"",
		"",
		instanceId,
		settings,
		clientId,
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceLocal", deviceLocal)

	upgradeMuxSettings := connect.DefaultUpgradeMuxSettings()
	upgradeMuxSettings.Dns = nil
	deviceLocal.SetUpgradeMuxSettings(upgradeMuxSettings)

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// the actions need a multi client to act on
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("reliability actions"))
	testingReliabilityWaitFor(t, "the remote reaches the local", func() bool {
		return deviceRemote.GetReliabilitySettings() != nil
	})

	// MigrateExit: the action ran AND the exit id arrived intact. The `[rel]`
	// grammar renders a client id whole, so the id is what pins the argument
	// crossing string -> connect.Id -> *Id -> connect
	exitClientId := NewId()
	deviceRemote.MigrateExit(exitClientId.IdStr)
	testingReliabilityWaitFor(t, "migrate_exit reached the local with its exit id", func() bool {
		return actionLogger.contains("migrate_exit", "exit="+exitClientId.IdStr)
	})

	deviceRemote.ProbeAllExits()
	testingReliabilityWaitFor(t, "probe_all reached the local", func() bool {
		return actionLogger.contains("probe_all")
	})

	deviceRemote.SimulateNetworkChange()
	testingReliabilityWaitFor(t, "network_change reached the local", func() bool {
		return actionLogger.contains("network_change")
	})

	// a malformed exit id is rejected client-side and never reaches the local
	migrateCount := actionLogger.count("migrate_exit")
	deviceRemote.MigrateExit("not-an-id")
	select {
	case <-time.After(500 * time.Millisecond):
	}
	connect.AssertEqual(t, actionLogger.count("migrate_exit"), migrateCount)
}

// TestDeviceRemoteReliabilityConnectedOverrideSurvivesRestart pins the
// deliberate deviation from the ordinary setter convention.
//
// Every other DeviceRemote setter unsets its queued state once the call
// succeeds, because DeviceLocal persists the value. The reliability override
// is runtime-only on the local, so it stays queued even on success and is
// re-applied by every later sync. The distinguishing case is setting while
// CONNECTED (the success path) and then losing the local: with the ordinary
// Unset()-on-success convention the queue would be empty and the override
// would never come back.
func TestDeviceRemoteReliabilityConnectedOverrideSurvivesRestart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	clientId := connect.NewId()
	instanceId := NewId()

	deviceLocal := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	firstLocalClosed := false
	defer func() {
		if !firstLocalClosed {
			testingCloseAndJoin(t, "deviceLocal", deviceLocal)
		}
	}()
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("connected override"))

	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// set while CONNECTED: the rpc call succeeds, so an ordinary setter
	// would clear its queued state here
	testingReliabilityWaitFor(t, "the remote reaches the local", func() bool {
		return deviceRemote.GetReliabilitySettings() != nil
	})
	override := deviceRemote.GetReliabilitySettings()
	if override == nil {
		t.Fatal("connected effective settings became unavailable before override")
	}
	override.HeartbeatIntervalMillis = 654321
	override.AffinityMaxTimeMillis = -1
	deviceRemote.SetReliabilitySettings(override)
	testingReliabilityWaitFor(t, "the override lands while connected", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal.GetReliabilitySettings, 654321, -1)
	})

	// the extension restarts: a fresh local with no memory of the override
	testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	firstLocalClosed = true

	deviceLocal2 := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	defer testingCloseAndJoin(t, "deviceLocal2", deviceLocal2)
	testingForceDeviceRpcResync(deviceRemote)
	testingReliabilityWaitFor(t, "the remote syncs to the restarted local", func() bool {
		return deviceRemote.GetRemoteConnected()
	})
	deviceLocal2.SetConnectLocation(testingReliabilityConnectLocation("connected override restart"))

	// only the retained queue can put it back
	testingReliabilityWaitFor(t, "the connected-set override is re-applied", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal2.GetReliabilitySettings, 654321, -1)
	})
}

// TestDeviceRemoteReliabilityOfflineQueueAndRestartReapply covers the two
// sync-state traps by name:
//   - an override set while the rpc is DOWN is queued and applied on the
//     first sync (offline -> connected), and
//   - an override set while CONNECTED survives the local being torn down and
//     recreated (the extension restart), because the remote keeps it queued
//     and re-applies it on every sync instead of unsetting it after success.
func TestDeviceRemoteReliabilityOfflineQueueAndRestartReapply(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	networkSpace, byJwt, err := testing_newNetworkSpace(t, ctx)
	connect.AssertEqual(t, err, nil)

	clientId := connect.NewId()
	instanceId := NewId()

	// the remote starts with NO local: the override queues
	deviceRemote, err := newDeviceRemoteWithOverrides(
		networkSpace,
		byJwt,
		instanceId,
		defaultDeviceRpcSettings(),
		clientId,
		testing_deviceRpcDialerDefault(),
	)
	connect.AssertEqual(t, err, nil)
	defer testingCloseAndJoin(t, "deviceRemote", deviceRemote)

	// no service and nothing queued: nil, so a caller has nothing to
	// read-modify-write (see TestReliabilitySettingsNilWithoutMultiClient)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), nil)

	override := &ReliabilitySettings{
		UdpTeardownSignal:       true,
		DialFailureRerace:       true,
		HeartbeatIntervalMillis: 123456,
		AffinityMaxTimeMillis:   45_000,
	}
	deviceRemote.SetReliabilitySettings(override)

	// the offline getter reports the queued override, and the caller's
	// struct was copied (mutating it must not corrupt the queue)
	connect.AssertEqual(t, deviceRemote.GetReliabilitySettings(), override)
	override.HeartbeatIntervalMillis = 999
	override.AffinityMaxTimeMillis = 999
	queuedSettings := deviceRemote.GetReliabilitySettings()
	if queuedSettings == nil {
		t.Fatal("offline queued override became unavailable")
	}
	connect.AssertEqual(t, queuedSettings.HeartbeatIntervalMillis, int64(123456))
	connect.AssertEqual(t, queuedSettings.AffinityMaxTimeMillis, int64(45_000))
	override.HeartbeatIntervalMillis = 123456
	override.AffinityMaxTimeMillis = 45_000

	// offline readouts degrade to empty/zero, never nil
	connect.AssertEqual(t, deviceRemote.GetExits().Len(), 0)
	connect.AssertEqual(t, deviceRemote.GetDestinationExits().Len(), 0)
	connect.AssertEqual(t, deviceRemote.GetReliabilityMetrics().FlowsOpened, int64(0))

	// the local appears WITHOUT a multi client -- the real ios ordering: the
	// extension starts, the rpc syncs, and only later does the tunnel come
	// up. The sync delivers the override to a device that has no multi
	// client to apply it to, so it must be held on the device and applied
	// when the window is built. Syncing FIRST and connecting SECOND is the
	// ordering that catches a bridge which only writes through to the
	// current multi client.
	deviceLocal := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	firstLocalClosed := false
	defer func() {
		if !firstLocalClosed {
			testingCloseAndJoin(t, "deviceLocal", deviceLocal)
		}
	}()
	testingForceDeviceRpcResync(deviceRemote)
	testingReliabilityWaitFor(t, "the remote syncs to the multi-less local", func() bool {
		return deviceRemote.GetRemoteConnected()
	})
	// nothing is in force yet: there is no multi client
	connect.AssertEqual(t, deviceLocal.GetReliabilitySettings(), nil)

	// the tunnel comes up; the held override is applied to the new window
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("reliability restart 1"))
	testingReliabilityWaitFor(t, "queued override lands on the first local", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal.GetReliabilitySettings, 123456, 45_000)
	})

	// a reconnect rebuilds the multi client; the override must survive it
	deviceLocal.SetConnectLocation(testingReliabilityConnectLocation("reliability reconnect"))
	testingReliabilityWaitFor(t, "override survives the multi client rebuild", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal.GetReliabilitySettings, 123456, 45_000)
	})

	// the extension restart: tear the local down and recreate it. The
	// override is runtime-only state -- nothing on the local persists it --
	// so only the remote's sync-state re-apply can restore it. Again the
	// sync lands before the tunnel is up.
	testingCloseAndJoin(t, "deviceLocal", deviceLocal)
	firstLocalClosed = true

	deviceLocal2 := testingNewReliabilityDeviceLocal(t, networkSpace, byJwt, instanceId, clientId)
	defer testingCloseAndJoin(t, "deviceLocal2", deviceLocal2)
	testingForceDeviceRpcResync(deviceRemote)
	testingReliabilityWaitFor(t, "the remote syncs to the restarted local", func() bool {
		return deviceRemote.GetRemoteConnected()
	})
	deviceLocal2.SetConnectLocation(testingReliabilityConnectLocation("reliability restart 2"))
	testingReliabilityWaitFor(t, "override re-applied after the local restart", func() bool {
		return testingReliabilitySettingsMatch(deviceLocal2.GetReliabilitySettings, 123456, 45_000)
	})

	// reset with the rpc DOWN: the reset queues as the nil sentinel, the next
	// sync delivers it, and -- unlike an override -- it is NOT carried across
	// the sync, so it stops being re-applied. Both the direct and the queued
	// path converge on the same end state, so this does not race the
	// reconnect loop.
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.closeService()
	}()
	deviceRemote.ResetReliabilitySettings()
	deviceRemote.Sync()
	testingReliabilityWaitFor(t, "reset restores the second local", func() bool {
		settings := deviceLocal2.GetReliabilitySettings()
		return settings != nil && settings.HeartbeatIntervalMillis != -1 &&
			settings.HeartbeatIntervalMillis != 123456 && settings.AffinityMaxTimeMillis == 60_000
	})
	testingReliabilityWaitFor(t, "the queued reset is cleared by the sync", func() bool {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return !deviceRemote.state.ReliabilitySettings.IsSet
	})

	// and the override does not come back on a later reconnect
	testingForceDeviceRpcResync(deviceRemote)
	testingReliabilityWaitFor(t, "remote reconnects after the reset", func() bool {
		return deviceRemote.GetReliabilitySettings() != nil
	})
	resetSettings := deviceLocal2.GetReliabilitySettings()
	if resetSettings == nil {
		t.Fatal("reset settings became unavailable after reconnect")
	}
	connect.AssertNotEqual(t, resetSettings.HeartbeatIntervalMillis, int64(123456))
	connect.AssertEqual(t, resetSettings.AffinityMaxTimeMillis, int64(60_000))
}

// The removal counters reach the sdk's metrics cell for cell: each of the 24
// (reason, destinations, signal) cells lands in its own field. Beside a connect
// that does not count unhealthy removals, those six read zero.
func TestReliabilityMetricsCarryVerdictRemovals(t *testing.T) {
	snapshot := &connect.ReliabilityMetricsSnapshot{}
	reasons := []connect.VerdictRemovalReason{
		connect.VerdictRemovalNoSendAck,
		connect.VerdictRemovalNoReceiveAck,
		connect.VerdictRemovalNoReceiveSyn,
	}
	if int(verdictRemovalUnhealthy) < len(snapshot.VerdictRemovals) {
		reasons = append(reasons, verdictRemovalUnhealthy)
	}
	// a distinct value per cell
	value := uint64(1)
	for _, reason := range reasons {
		for bucket := range 3 {
			for signal := range 2 {
				snapshot.VerdictRemovals[reason][bucket][signal] = value
				value += 1
			}
		}
	}
	metrics := reliabilityMetricsFromConnect(snapshot)
	got := []int64{
		metrics.NoSendAckRemovals1Silent, metrics.NoSendAckRemovals1Signaled,
		metrics.NoSendAckRemovals2Silent, metrics.NoSendAckRemovals2Signaled,
		metrics.NoSendAckRemovals3Silent, metrics.NoSendAckRemovals3Signaled,
		metrics.NoReceiveAckRemovals1Silent, metrics.NoReceiveAckRemovals1Signaled,
		metrics.NoReceiveAckRemovals2Silent, metrics.NoReceiveAckRemovals2Signaled,
		metrics.NoReceiveAckRemovals3Silent, metrics.NoReceiveAckRemovals3Signaled,
		metrics.NoReceiveSynRemovals1Silent, metrics.NoReceiveSynRemovals1Signaled,
		metrics.NoReceiveSynRemovals2Silent, metrics.NoReceiveSynRemovals2Signaled,
		metrics.NoReceiveSynRemovals3Silent, metrics.NoReceiveSynRemovals3Signaled,
		metrics.UnhealthyRemovals1Silent, metrics.UnhealthyRemovals1Signaled,
		metrics.UnhealthyRemovals2Silent, metrics.UnhealthyRemovals2Signaled,
		metrics.UnhealthyRemovals3Silent, metrics.UnhealthyRemovals3Signaled,
	}
	for i, count := range got {
		want := int64(i + 1)
		if int64(value) <= want {
			want = 0
		}
		if count != want {
			t.Fatalf("removal field %d = %d, want %d: %+v", i, count, want, metrics)
		}
	}
}

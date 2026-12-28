//go:build !js

package sdk

// What the device rpc serves on a hosted device (device_rpc_hosted_methods.go).

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The methods a hosted device refuses: the tools for studying and steering
// exits, the log upload, the diagnostic answers, a miner's fleet signing, and what
// sets up forwarding, listed ports and a harness's route on a device of one's own.
// No app of ours calls one on a hosted device.
var testingHostedRpcRefusedMethodNames = []string{
	"DeviceLogText",
	"DiagnosticManifestJson",
	"DropExit",
	"ForwardingCommunity",
	"ForwardingHandOff",
	"ForwardingKeys",
	"ForwardingNameZones",
	"ForwardingWitness",
	"GetControlIpFamilyStatus",
	"GetDeviceStats",
	"GetProbeResults",
	"GetSnClientKey",
	"HarnessRoute",
	"MigrateExit",
	"ProbeAllExits",
	"ProbeSuiteRunning",
	"RemoveBridgeListedPorts",
	"ResetReliabilityMetrics",
	"ResetReliabilitySettings",
	"SetBridgeListedPorts",
	"SetReliabilitySettings",
	"ShuffleExits",
	"SignSnFleetBinding",
	"SignSnFleetRevoke",
	"StallExit",
	"StartProbeSuite",
	"StopProbeSuite",
	"UploadLogs",
	"UploadLogsWithResult",
}

// The state of a sync that a hosted device drops.
var testingHostedDroppedStateFieldNames = []string{
	"AlwaysUseExtenders",
	"ConnectEnabled",
	"ContractStatus",
	"ControlIpFamilyPolicy",
	"DnsResolverSettings",
	"EgressSecurityPolicyStats",
	"ExtenderReset",
	"HotspotProxyEnabled",
	"HotspotProxyNotifyOnJoin",
	"IngressDns",
	"IngressSecurityPolicyStats",
	"InitProvideSecretKeys",
	"LoadProvideSecretKeys",
	"LogVerbosity",
	"MeasurementsEnabled",
	"ProvideControlMode",
	"ProvideEnabled",
	"ProvideExtender",
	"ProvideExtenderPortMapping",
	"ProvideMode",
	"ProvideNetworkMode",
	"ProvidePaused",
	"ProvideShareLimits",
	"ProviderTransportSettings",
	"ProviderTransportStatus",
	"ReliabilitySettings",
	"RouteLocal",
	"TransportSettings",
	"TransportStatus",
	"TunnelStarted",
	"VpnInterfaceWhileOffline",
	"WindowStatus",
}

// The state that a hosted device leaves out of its answer to a sync: its provide
// secret keys, and what isn't queryable state.
var testingHostedUntoldStateFieldNames = []string{
	"ControlIpFamilyPolicy",
	"Destination",
	"ExtenderReset",
	"HotspotProxyEnabled",
	"HotspotProxyNotifyOnJoin",
	"IngressDns",
	"InitProvideSecretKeys",
	"LoadProvideSecretKeys",
	"LogVerbosity",
	"RemoveDestination",
	"ResetEgressSecurityPolicyStats",
	"ResetIngressSecurityPolicyStats",
	"Shuffle",
}

// The names that aren't in exactly one of the lists.
func testingNotInOneList(names []string, lists ...[]string) []string {
	unsorted := []string{}
	for _, name := range names {
		listCount := 0
		for _, list := range lists {
			for _, listed := range list {
				if listed == name {
					listCount += 1
				}
			}
		}
		if listCount != 1 {
			unsorted = append(unsorted, name)
		}
	}
	return unsorted
}

// A new method must be sorted before it's served: into one of the lists of
// device_rpc_hosted_methods.go, or into the refused ones above.
func TestHostedDeviceRpcMethodsAreSorted(t *testing.T) {
	lists := [][]string{
		hostedDeviceRpcSessionMethodNames,
		hostedDeviceRpcControlMethodNames,
		hostedDeviceRpcReadMethodNames,
		hostedDeviceRpcListenerMethodNames,
		hostedDeviceRpcNoEffectMethodNames,
		testingHostedRpcRefusedMethodNames,
	}
	methodNames := slices.Sorted(maps.Keys(deviceLocalRpcMethods()))
	for _, methodName := range testingNotInOneList(methodNames, lists...) {
		t.Errorf("DeviceLocalRpc.%s must be in one list: does a hosted device serve it, answer it without effect, or refuse it?", methodName)
	}
	for _, list := range lists {
		for _, methodName := range list {
			if !slices.Contains(methodNames, methodName) {
				t.Errorf("%s is listed but isn't a method of DeviceLocalRpc", methodName)
			}
		}
	}
	if unsorted := testingNotInOneList([]string{"SyntheticNewMethod"}, lists...); len(unsorted) != 1 {
		t.Error("a method in no list passed")
	}
}

func TestHostedDeviceRpcServesTheListedMethods(t *testing.T) {
	methods := deviceLocalRpcMethods()
	hostedMethods := hostedDeviceLocalRpcMethods()
	for methodName, method := range methods {
		if method.noEffect {
			t.Errorf("%s has no effect on a device that is not hosted", methodName)
		}
		hostedMethod, ok := hostedMethods[methodName]
		if slices.Contains(testingHostedRpcRefusedMethodNames, methodName) {
			if ok {
				t.Errorf("%s is served", methodName)
			}
		} else if slices.Contains(hostedDeviceRpcNoEffectMethodNames, methodName) {
			if !ok || !hostedMethod.noEffect {
				t.Errorf("%s has an effect, or no answer", methodName)
			}
			if method.replyType != reflect.TypeFor[RpcVoid]() {
				t.Errorf("%s has a reply, which an answer without effect leaves empty", methodName)
			}
		} else if hostedMethod != method {
			t.Errorf("%s isn't served as on another device", methodName)
		}
	}
	if len(methods) < len(hostedMethods) {
		t.Errorf("a hosted device serves %d methods of %d", len(hostedMethods), len(methods))
	}
}

func TestDeviceRpcNoEffectMethodAnswersWithoutRunning(t *testing.T) {
	methods := testingDeviceRpcWireMethods()
	methods["Fail"].noEffect = true
	clientConn, serverConn := net.Pipe()
	defer serverConn.Close()
	served := make(chan struct{})
	go func() {
		defer close(served)
		newDeviceRpcServer("Wire", testingNewDeviceRpcWireService(), methods).ServeConn(serverConn)
	}()
	client := newDeviceRpcClient(clientConn)

	reply := new(TestingDeviceRpcWireReply)
	if err := client.Call("Wire.Fail", 1, reply); err != nil || reply.Value != 0 {
		t.Errorf("a method without effect answered %d, %v", reply.Value, err)
	}
	if err := client.Call("Wire.Pointer", &TestingDeviceRpcWireArgs{Value: 1}, reply); err != nil || reply.Value != 2 {
		t.Errorf("the next call answered %d, %v", reply.Value, err)
	}

	if err := client.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	<-served
}

func TestHostedDeviceRemoteStateFieldsAreSorted(t *testing.T) {
	var state DeviceRemoteState
	stateValue := reflect.ValueOf(&state).Elem()
	fieldNames := []string{}
	for i := range stateValue.NumField() {
		fieldNames = append(fieldNames, stateValue.Type().Field(i).Name)
		stateValue.Field(i).FieldByName("IsSet").SetBool(true)
	}

	for _, direction := range []struct {
		name              string
		fieldNames        []string
		omittedFieldNames []string
	}{
		{name: "applied", fieldNames: hostedDeviceRemoteStateFieldNames, omittedFieldNames: testingHostedDroppedStateFieldNames},
		{name: "told", fieldNames: hostedDeviceToldStateFieldNames, omittedFieldNames: testingHostedUntoldStateFieldNames},
	} {
		for _, fieldName := range testingNotInOneList(fieldNames, direction.fieldNames, direction.omittedFieldNames) {
			t.Errorf("DeviceRemoteState.%s must be in one list: is it %s on a hosted device?", fieldName, direction.name)
		}
		for _, fieldName := range slices.Concat(direction.fieldNames, direction.omittedFieldNames) {
			if !slices.Contains(fieldNames, fieldName) {
				t.Errorf("%s is listed but isn't a field of DeviceRemoteState", fieldName)
			}
		}

		hostedState := deviceRemoteStateOfFields(state, direction.fieldNames)
		hostedStateValue := reflect.ValueOf(&hostedState).Elem()
		for _, fieldName := range fieldNames {
			isSet := hostedStateValue.FieldByName(fieldName).FieldByName("IsSet").Bool()
			if omitted := slices.Contains(direction.omittedFieldNames, fieldName); isSet == omitted {
				t.Errorf("%s: %s = %t", fieldName, direction.name, isSet)
			}
		}
	}
}

// A synced remote that keeps its rpc service for its own calls, as a native
// app's does.
func testing_newSyncedHostedRemote(t *testing.T, hosted *testingHostedRpcDevice) (*DeviceRemote, *rpcClient) {
	t.Helper()
	deviceRemote := hosted.newRemoteWithSettings(t, func(settings *deviceRpcSettings) {
		settings.BrowserStateOnly = false
	})
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	service := deviceRemote.getService()
	if service == nil {
		t.Fatal("the remote has no rpc service after its sync")
	}
	return deviceRemote, service
}

// Calls a method with its zero argument.
func testingCallRpcMethod(service *rpcClient, methodName string) error {
	method := deviceLocalRpcMethods()[methodName]
	var arg any
	if method.argType.Kind() == reflect.Pointer {
		arg = reflect.New(method.argType.Elem()).Interface()
	} else {
		arg = reflect.Zero(method.argType).Interface()
	}
	if method.replyType == reflect.TypeFor[RpcVoid]() {
		var void RpcVoid
		return service.Call("DeviceLocalRpc."+methodName, arg, &void)
	}
	return service.Call("DeviceLocalRpc."+methodName, arg, reflect.New(method.replyType.Elem()).Interface())
}

// Each refused method answers as a missing one, which leaves the session up.
func TestHostedDeviceRefusesUnlistedMethods(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted := testing_newHostedRpcDevice(t, ctx)
	hosted.serveGeneration("generation-1")
	deviceRemote, service := testing_newSyncedHostedRemote(t, hosted)

	for _, methodName := range testingHostedRpcRefusedMethodNames {
		if err := testingCallRpcMethod(service, methodName); !rpcMissingMethodError(err) {
			t.Errorf("%s answered %v, want a missing method", methodName, err)
		}
	}
	if err := testingCallRpcMethod(service, "GetOffline"); err != nil {
		t.Fatalf("a read after the refused calls = %v", err)
	}
	if deviceRemote.getService() != service {
		t.Error("the refused calls ended the rpc session")
	}
}

func testingProvideSecretKeyTexts(device *DeviceLocal) []string {
	texts := []string{}
	provideSecretKeys := device.GetProvideSecretKeys()
	for i := range provideSecretKeys.Len() {
		provideSecretKey := provideSecretKeys.Get(i)
		texts = append(texts, fmt.Sprintf("%d %x", provideSecretKey.ProvideMode, provideSecretKey.ProvideSecretKey))
	}
	return texts
}

func testingProvideSecretKeyList(text string) *ProvideSecretKeyList {
	provideSecretKeys := NewProvideSecretKeyList()
	for _, provideMode := range []ProvideMode{ProvideModeNetwork, ProvideModePublic} {
		provideSecretKeys.Add(&ProvideSecretKey{
			ProvideMode:      provideMode,
			ProvideSecretKey: text,
		})
	}
	return provideSecretKeys
}

// The device here has no guard of its own (DeviceLocalSettings.HostedIncompatible),
// so what it keeps, the rpc kept.
func TestHostedDeviceKeepsItsSettingsOnCallsWithoutEffect(t *testing.T) {
	restoreTestingLogVerbosity(t)
	defer SetControlIpFamilyPolicy(IpFamilyPolicyAuto)
	SetControlIpFamilyPolicy(IpFamilyPolicyAuto)
	if err := setLogVerbosityFlag(LogVerbosityDefault); err != nil {
		t.Fatalf("setLogVerbosityFlag: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted := testing_newHostedRpcDevice(t, ctx)
	device := hosted.deviceLocal
	device.LoadProvideSecretKeys(testingProvideSecretKeyList("synthetic-key-1"))
	provideSecretKeyTexts := testingProvideSecretKeyTexts(device)
	if len(provideSecretKeyTexts) == 0 {
		t.Fatal("the device has no provide secret keys, so this test compares nothing")
	}
	routeLocal := device.GetRouteLocal()
	hosted.serveGeneration("generation-1")
	deviceRemote, service := testing_newSyncedHostedRemote(t, hosted)

	for _, call := range []struct {
		methodName string
		arg        any
	}{
		{methodName: "SetLogVerbosity", arg: LogVerbosityTrace},
		{methodName: "SetControlIpFamilyPolicy", arg: IpFamilyPolicyForce4},
		{methodName: "LoadProvideSecretKeys", arg: testingProvideSecretKeyList("synthetic-key-2").getAll()},
		{methodName: "SetRouteLocal", arg: !routeLocal},
	} {
		if !slices.Contains(hostedDeviceRpcNoEffectMethodNames, call.methodName) {
			t.Errorf("%s isn't listed as without effect", call.methodName)
		}
		if err := rpcCallVoid(service, "DeviceLocalRpc."+call.methodName, call.arg, func() {}); err != nil {
			t.Fatalf("%s = %v, want success", call.methodName, err)
		}
	}

	if level := GetLogVerbosity(); level != LogVerbosityDefault {
		t.Errorf("the log verbosity is %d, want %d", level, LogVerbosityDefault)
	}
	if policy := GetControlIpFamilyPolicy(); policy != IpFamilyPolicyAuto {
		t.Errorf("the address family policy is %d, want %d", policy, IpFamilyPolicyAuto)
	}
	if texts := testingProvideSecretKeyTexts(device); !slices.Equal(texts, provideSecretKeyTexts) {
		t.Errorf("the provide secret keys are %v, want %v", texts, provideSecretKeyTexts)
	}
	if device.GetRouteLocal() != routeLocal {
		t.Error("route local changed")
	}
	if deviceRemote.getService() != service {
		t.Error("a call without effect ended the rpc session")
	}
}

// A remote of an earlier release still sends the state that a hosted device
// drops, with the state it applies.
func TestHostedDeviceAppliesTheListedSyncState(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted := testing_newHostedRpcDevice(t, ctx)
	device := hosted.deviceLocal
	device.LoadProvideSecretKeys(testingProvideSecretKeyList("synthetic-key-1"))
	provideSecretKeyTexts := testingProvideSecretKeyTexts(device)
	if len(provideSecretKeyTexts) == 0 {
		t.Fatal("the device has no provide secret keys, so this test compares nothing")
	}
	// nothing serves the remote yet, so its first sync takes each write
	deviceRemote := hosted.newRemoteWithSettings(t, func(settings *deviceRpcSettings) {
		settings.BrowserStateOnly = false
		settings.DisableHostedIncompatible = false
	})
	deviceRemote.SetReliabilitySettings(&ReliabilitySettings{DialFailureRerace: true})
	deviceRemote.LoadProvideSecretKeys(testingProvideSecretKeyList("synthetic-key-2"))
	deviceRemote.SetOffline(true)
	hosted.serveGeneration("generation-1")
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}

	if !device.GetOffline() {
		t.Error("the sync did not apply the offline setting")
	}
	reliabilitySettings := func() *connect.ReliabilitySettings {
		device.stateLock.Lock()
		defer device.stateLock.Unlock()
		return device.reliabilitySettings
	}()
	if reliabilitySettings != nil {
		t.Errorf("the sync set the reliability settings to %+v", reliabilitySettings)
	}
	if texts := testingProvideSecretKeyTexts(device); !slices.Equal(texts, provideSecretKeyTexts) {
		t.Errorf("the provide secret keys are %v, want %v", texts, provideSecretKeyTexts)
	}
}

type testingProvideSecretKeysCounter struct {
	count atomic.Int64
}

func (self *testingProvideSecretKeysCounter) ProvideSecretKeysChanged(provideSecretKeys *ProvideSecretKeyList) {
	self.count.Add(1)
}

type testingOfflineSignal struct {
	offline chan struct{}
}

func (self *testingOfflineSignal) OfflineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	if offline {
		select {
		case self.offline <- struct{}{}:
		default:
		}
	}
}

// A remote with a listener for the keys, added before its sync and after it. The
// device tells its changes in order, so once the later one is here, the one of the
// keys would be.
func TestHostedDeviceTellsNoProvideSecretKeys(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted := testing_newHostedRpcDevice(t, ctx)
	device := hosted.deviceLocal
	device.LoadProvideSecretKeys(testingProvideSecretKeyList("synthetic-key-1"))
	if len(testingProvideSecretKeyTexts(device)) == 0 {
		t.Fatal("the device has no provide secret keys, so this test tells nothing")
	}
	deviceRemote := hosted.newRemoteWithSettings(t, func(settings *deviceRpcSettings) {
		settings.BrowserStateOnly = false
	})
	provideSecretKeys := &testingProvideSecretKeysCounter{}
	defer deviceRemote.AddProvideSecretKeysListener(provideSecretKeys).Close()
	signal := &testingOfflineSignal{offline: make(chan struct{}, 1)}
	defer deviceRemote.AddOfflineChangeListener(signal).Close()
	hosted.serveGeneration("generation-1")
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	defer deviceRemote.AddProvideSecretKeysListener(provideSecretKeys).Close()
	service := deviceRemote.getService()

	device.LoadProvideSecretKeys(testingProvideSecretKeyList("synthetic-key-2"))
	device.SetOffline(true)
	select {
	case <-signal.offline:
	case <-time.After(30 * time.Second):
		t.Fatal("the remote did not hear the device's change")
	}

	if count := provideSecretKeys.count.Load(); count != 0 {
		t.Errorf("the device told its provide secret keys %d times", count)
	}
	known := func() bool {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		return deviceRemote.lastKnownState.LoadProvideSecretKeys.IsSet
	}()
	if known {
		t.Error("the sync's answer has the provide secret keys")
	}
	if service == nil || deviceRemote.getService() != service {
		t.Error("a listener for the keys ended the rpc session")
	}
}

// A remote of a hosted device answers for what the device refuses itself, so its
// session stays up.
func TestHostedDeviceRemoteAnswersRefusedCalls(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted := testing_newHostedRpcDevice(t, ctx)
	hosted.serveGeneration("generation-1")
	deviceRemote, service := testing_newSyncedHostedRemote(t, hosted)
	exitClientId := NewId().IdStr

	// the reads the remote makes in the background, each once it has ended
	var readMethodNamesLock sync.Mutex
	readMethodNames := map[string]bool{}
	func() {
		deviceRemote.stateLock.Lock()
		defer deviceRemote.stateLock.Unlock()
		deviceRemote.testingAfterBackground = func(key string) {
			readMethodNamesLock.Lock()
			defer readMethodNamesLock.Unlock()
			readMethodNames[strings.TrimPrefix(key, "DeviceLocalRpc.")] = true
		}
	}()
	// one the device serves, so that a read is known to be noticed
	deviceRemote.GetSupportsExtenderPin()

	deviceRemote.SetReliabilitySettings(&ReliabilitySettings{DialFailureRerace: true})
	deviceRemote.ResetReliabilitySettings()
	deviceRemote.ResetReliabilityMetrics()
	deviceRemote.ShuffleExits()
	deviceRemote.StopProbeSuite()
	deviceRemote.FlushGlog()
	deviceRemote.LoadProvideSecretKeys(testingProvideSecretKeyList("synthetic-key-2"))
	deviceRemote.InitProvideSecretKeys()
	connect.AssertEqual(t, deviceRemote.MigrateExit(exitClientId), int32(-1))
	connect.AssertEqual(t, deviceRemote.ProbeAllExits(), int32(0))
	connect.AssertEqual(t, deviceRemote.DropExit(exitClientId), false)
	connect.AssertEqual(t, deviceRemote.StallExit(exitClientId, true), false)
	connect.AssertEqual(t, deviceRemote.StartProbeSuite(GetDefaultProbeSuiteConfig()), false)
	connect.AssertEqual(t, deviceRemote.ProbeSuiteRunning(), false)
	connect.AssertEqual(t, deviceRemote.GetProbeResults().Len(), 0)
	connect.AssertEqual(t, deviceRemote.GetSnClientKey(), "")
	if stats := deviceRemote.GetStats(); stats != nil {
		t.Errorf("GetStats = %v, want none", stats)
	}
	connect.AssertEqual(t, deviceRemote.GetControlIpFamilyStatus(), GetControlIpFamilyStatus())
	connect.AssertNotEqual(t, deviceRemote.DiagnosticManifestJson(), "")
	if _, err := deviceRemote.SignSnFleetBinding("{}"); !errors.Is(err, errSignSnFleetHosted) {
		t.Errorf("SignSnFleetBinding = %v, want %v", err, errSignSnFleetHosted)
	}
	if _, err := deviceRemote.SignSnFleetRevoke("{}"); !errors.Is(err, errSignSnFleetHosted) {
		t.Errorf("SignSnFleetRevoke = %v, want %v", err, errSignSnFleetHosted)
	}
	if err := deviceRemote.UploadLogs(NewId().String(), nil); !errors.Is(err, errUploadLogsHosted) {
		t.Errorf("UploadLogs = %v, want %v", err, errUploadLogsHosted)
	}
	record := newTestingUploadLogsCallbackRecord()
	if err := deviceRemote.UploadLogs(NewId().String(), record.callback()); err != nil {
		t.Errorf("UploadLogs with a callback = %v", err)
	}
	record.waitCall(t, "the upload's answer")
	if results, errs := record.calls(); results[0] != nil || !errors.Is(errs[0], errUploadLogsHosted) {
		t.Errorf("the upload's callback got %+v, %v, want %v", results[0], errs[0], errUploadLogsHosted)
	}

	// the writes made above are delivered
	deviceRemote.lockCommandAfterWrites()()
	if deviceRemote.getService() != service {
		t.Error("a refused call ended the rpc session")
	}

	// A getter starts its read in the background and answers at once, so a read
	// the device refuses would end the session only later. A closed remote
	// starts none, so all have ended after the wait.
	deviceRemote.Close()
	deviceRemote.backgroundWorkers.Wait()
	readMethodNamesLock.Lock()
	defer readMethodNamesLock.Unlock()
	if !readMethodNames["GetSupportsExtenderPin"] {
		t.Error("the test doesn't notice the remote's reads")
	}
	for _, methodName := range testingHostedRpcRefusedMethodNames {
		if readMethodNames[methodName] {
			t.Errorf("the remote sent %s, which a hosted device refuses", methodName)
		}
	}
}

// The remotes that control a hosted device: the page's own, the extension's and
// a native app's.
func TestHostedDeviceServesItsRemotes(t *testing.T) {
	for _, remote := range []struct {
		name      string
		configure func(settings *deviceRpcSettings)
	}{
		{name: "page", configure: func(settings *deviceRpcSettings) {}},
		{name: "extension", configure: func(settings *deviceRpcSettings) {
			settings.RequireRemoteApi = true
		}},
		{name: "native", configure: func(settings *deviceRpcSettings) {
			settings.BrowserStateOnly = false
		}},
	} {
		func() {
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			hosted := testing_newHostedRpcDevice(t, ctx)
			hosted.serveGeneration("generation-1")
			deviceRemote := hosted.newRemoteWithSettings(t, remote.configure)
			deviceRemote.Sync()
			if !deviceRemote.waitForSync(30 * time.Second) {
				t.Fatalf("%s: the remote did not sync", remote.name)
			}
			hosts := NewStringList()
			hosts.Add("blocked.example")
			overrides := NewBlockActionOverrideList()
			overrides.Add(&BlockActionOverride{
				OverrideId:    NewId(),
				Hosts:         hosts,
				BlockOverride: &BlockOverride{Block: true},
			})

			deviceRemote.SetPerformanceProfile(&PerformanceProfile{
				WindowType: WindowTypeQuality,
				WindowSize: &WindowSizeSettings{WindowSizeMin: 1, WindowSizeMax: 1},
			})
			deviceRemote.SetDefaultLocation(&ConnectLocation{
				ConnectLocationId: &ConnectLocationId{ClientId: NewId()},
				Name:              "synthetic default location",
			})
			deviceRemote.SetBlockActionOverrides(overrides)
			deviceRemote.SetCanRefer(true)
			deviceRemote.SetOffline(true)
			// as the page's binding does after each setter
			deviceRemote.Sync()

			device := hosted.deviceLocal
			applied := testing_waitFor(30*time.Second, func() bool {
				performanceProfile := device.GetPerformanceProfile()
				defaultLocation := device.GetDefaultLocation()
				return performanceProfile != nil && performanceProfile.WindowType == WindowTypeQuality &&
					defaultLocation != nil && defaultLocation.Name == "synthetic default location" &&
					device.GetBlockActionOverrides().Len() == 1 &&
					device.GetCanRefer() &&
					device.GetOffline()
			})
			if !applied {
				t.Errorf("%s: the device did not take the remote's settings", remote.name)
			}
		}()
	}
}

// Every read without an argument is answered, for a native app and the proxy's own
// acceptance run.
func TestHostedDeviceAnswersReads(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	hosted := testing_newHostedRpcDevice(t, ctx)
	hosted.serveGeneration("generation-1")
	deviceRemote, service := testing_newSyncedHostedRemote(t, hosted)

	readCount := 0
	for _, methodName := range hostedDeviceRpcReadMethodNames {
		if deviceLocalRpcMethods()[methodName].argType != reflect.TypeFor[RpcNoArg]() {
			continue
		}
		readCount += 1
		if err := testingCallRpcMethod(service, methodName); err != nil {
			t.Errorf("%s = %v", methodName, err)
		}
	}
	if readCount == 0 {
		t.Error("no read was made")
	}
	if deviceRemote.getService() != service {
		t.Error("a read ended the rpc session")
	}
}

// The page's binding, which is what the extension's page uses too, offers no
// refused call.
func TestJsBindingMakesNoRefusedCall(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("js", "*.go"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("the binding's sources: %v, %v", paths, err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		for _, methodName := range testingHostedRpcRefusedMethodNames {
			if strings.Contains(string(source), "."+methodName+"(") {
				t.Errorf("%s calls %s, which a hosted device refuses", path, methodName)
			}
		}
	}
}

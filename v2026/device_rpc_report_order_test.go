// Two changes a device makes at once report in either order: the device hands
// each change to its listeners after it releases its lock
// (device_rpc.go, reverse notification delivery). The last report is still the
// device's value.
package sdk

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Hears every setting of a device, or of a remote of it, and the contract
// status, each value spelled as the tests below write it.
type testingDeviceSettingListener struct {
	heard func(value string)
}

func (self *testingDeviceSettingListener) heardBool(value bool) {
	self.heard(fmt.Sprintf("%t", value))
}

func (self *testingDeviceSettingListener) heardLocation(location *ConnectLocation) {
	if location == nil {
		self.heard("none")
	} else {
		self.heard(location.Name)
	}
}

func (self *testingDeviceSettingListener) CanShowRatingDialogChanged(canShowRatingDialog bool) {
	self.heardBool(canShowRatingDialog)
}

func (self *testingDeviceSettingListener) CanPromptIntroFunnelChanged(canPromptIntroFunnel bool) {
	self.heardBool(canPromptIntroFunnel)
}

func (self *testingDeviceSettingListener) AllowForegroundChanged(allowForeground bool) {
	self.heardBool(allowForeground)
}

func (self *testingDeviceSettingListener) CanReferChanged(canRefer bool) {
	self.heardBool(canRefer)
}

func (self *testingDeviceSettingListener) ProvideModeChanged(provideMode ProvideMode) {
	self.heard(testingProvideModeName(provideMode))
}

func (self *testingDeviceSettingListener) ProvideChanged(provideEnabled bool) {
	self.heardBool(provideEnabled)
}

func (self *testingDeviceSettingListener) ProvideControlModeChanged(provideControlMode ProvideControlMode) {
	self.heard(provideControlMode)
}

func (self *testingDeviceSettingListener) ProvidePausedChanged(providePaused bool) {
	self.heardBool(providePaused)
}

func (self *testingDeviceSettingListener) PerformanceProfileChanged(performanceProfile *PerformanceProfile) {
	if testingPostQuantumOn(performanceProfile) {
		self.heard("pq")
	} else {
		self.heard("classical")
	}
}

func (self *testingDeviceSettingListener) ProvideNetworkModeChanged(provideNetworkMode ProvideNetworkMode) {
	self.heard(provideNetworkMode)
}

func (self *testingDeviceSettingListener) OfflineChanged(offline bool, vpnInterfaceWhileOffline bool) {
	self.heardBool(offline)
}

func (self *testingDeviceSettingListener) VpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline bool) {
	self.heardBool(vpnInterfaceWhileOffline)
}

func (self *testingDeviceSettingListener) ConnectChanged(connectEnabled bool) {
	self.heardBool(connectEnabled)
}

func (self *testingDeviceSettingListener) RouteLocalChanged(routeLocal bool) {
	self.heardBool(routeLocal)
}

func (self *testingDeviceSettingListener) BlockerEnabledChanged(blockerEnabled bool) {
	self.heardBool(blockerEnabled)
}

func (self *testingDeviceSettingListener) ConnectLocationChanged(location *ConnectLocation) {
	self.heardLocation(location)
}

func (self *testingDeviceSettingListener) DefaultLocationChanged(location *ConnectLocation) {
	self.heardLocation(location)
}

func (self *testingDeviceSettingListener) ProvideSecretKeysChanged(provideSecretKeyList *ProvideSecretKeyList) {
	for i := range provideSecretKeyList.Len() {
		if provideSecretKey := provideSecretKeyList.Get(i); provideSecretKey.ProvideMode == ProvideModeNetwork {
			self.heard(provideSecretKey.ProvideSecretKey)
		}
	}
}

func (self *testingDeviceSettingListener) TunnelChanged(tunnelStarted bool) {
	self.heardBool(tunnelStarted)
}

func (self *testingDeviceSettingListener) BlockActionOverridesChanged(overrides *BlockActionOverrideList) {
	self.heard(testingValueSettingSplitRulesValue(overrides))
}

func (self *testingDeviceSettingListener) TransportSettingsChanged(transportSettings *TransportSettings) {
	self.heard(testingValueSettingTransportValue(transportSettings))
}

func (self *testingDeviceSettingListener) ProviderTransportSettingsChanged(transportSettings *TransportSettings) {
	self.heard(testingValueSettingTransportValue(transportSettings))
}

func (self *testingDeviceSettingListener) DnsResolverSettingsChanged(dnsResolverSettings *DnsResolverSettings) {
	self.heard(testingValueSettingDnsValue(dnsResolverSettings))
}

func (self *testingDeviceSettingListener) ContractStatusChanged(contractStatus *ContractStatus) {
	self.heardBool(contractStatus != nil && contractStatus.InsufficientBalance)
}

// Returns once the remote has handled every report the device has queued: the
// barrier goes out on the live session after them, and the remote handles them
// in the order they arrive.
func testingDeviceReportsHandled(t *testing.T, deviceLocal *DeviceLocal, deviceRemote *DeviceRemote) {
	t.Helper()
	manager := deviceLocal.deviceLocalRpcManager
	session := func() *DeviceLocalRpc {
		manager.stateLock.Lock()
		defer manager.stateLock.Unlock()
		return manager.liveSessions[len(manager.liveSessions)-1]
	}()
	sent := make(chan struct{})
	session.enqueueReverse("testing barrier", func() { close(sent) })
	select {
	case <-sent:
	case <-time.After(30 * time.Second):
		t.Fatal("the device did not send its reports")
	}
	deviceRemote.stateLock.Lock()
	reports := deviceRemote.reports
	deviceRemote.stateLock.Unlock()
	if reports == nil || !reports.drain() {
		t.Fatal("the remote's connection ended")
	}
}

// The first change is held at a listener ahead of the remote's session while
// the second is made and reported, so the first reports last. The remote's
// listeners then held the first value, with the device at the second.
func TestDeviceLocalRpcLastReportIsTheDevicesValue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	networkSpace, byJwt, err := testing_newNetworkSpace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	clientId := connect.NewId()
	instanceId := NewId()
	deviceLocalSettings := testDeviceLocalSettingsRpc()
	deviceLocalSettings.DisableLogging = true
	deviceLocal, err := newDeviceLocalWithOverrides(networkSpace, byJwt, "", "", "", instanceId, deviceLocalSettings, clientId)
	if err != nil {
		t.Fatal(err)
	}
	defer deviceLocal.Close()

	location := func(name string) *ConnectLocation {
		if name == "none" {
			return nil
		}
		return testingConnectStateLocation(name)
	}
	boolSetting := func(write func(deviceLocal *DeviceLocal, value bool)) func(value string) {
		return func(value string) {
			write(deviceLocal, value == "true")
		}
	}
	type deviceSetting struct {
		name string
		// not the device's value at the start, then another one
		first       string
		second      string
		write       func(value string)
		addListener func(device Device, listener *testingDeviceSettingListener) Sub
		// what the remote's listeners heard
		recorder *testingSettingRecorder
		holdOnce sync.Once
		armed    chan struct{}
		entered  chan struct{}
		release  chan struct{}
	}
	settings := []*deviceSetting{
		{
			name: "CanShowRatingDialog", first: "false", second: "true",
			write: boolSetting((*DeviceLocal).SetCanShowRatingDialog),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddCanShowRatingDialogChangeListener(listener)
			},
		},
		{
			name: "CanPromptIntroFunnel", first: "false", second: "true",
			write: boolSetting((*DeviceLocal).SetCanPromptIntroFunnel),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddCanPromptIntroFunnelChangeListener(listener)
			},
		},
		{
			name: "AllowForeground", first: "true", second: "false",
			write: boolSetting((*DeviceLocal).SetAllowForeground),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddAllowForegroundChangeListener(listener)
			},
		},
		{
			name: "CanRefer", first: "true", second: "false",
			write: boolSetting((*DeviceLocal).SetCanRefer),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddCanReferChangeListener(listener)
			},
		},
		{
			name: "ProvideMode", first: "public", second: "network",
			write: func(value string) { deviceLocal.SetProvideMode(testingProvideMode(value)) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProvideModeChangeListener(listener)
			},
		},
		{
			// the setting before left the device providing
			name: "Provide", first: "false", second: "true",
			write: func(value string) {
				if value == "true" {
					deviceLocal.SetProvideMode(ProvideModePublic)
				} else {
					deviceLocal.SetProvideMode(ProvideModeNone)
				}
			},
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProvideChangeListener(listener)
			},
		},
		{
			name: "ProvideControlMode", first: ProvideControlModeAlways, second: ProvideControlModeNetwork,
			write: func(value string) { deviceLocal.SetProvideControlMode(value) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProvideControlModeChangeListener(listener)
			},
		},
		{
			name: "ProvidePaused", first: "true", second: "false",
			write: boolSetting((*DeviceLocal).SetProvidePaused),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProvidePausedChangeListener(listener)
			},
		},
		{
			name: "PerformanceProfile", first: "classical", second: "pq",
			write: func(value string) { deviceLocal.SetPerformanceProfile(testingValueSettingProfile(value)) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddPerformanceProfileChangeListener(listener)
			},
		},
		{
			name: "ProvideNetworkMode", first: ProvideNetworkModeAll, second: ProvideNetworkModeWiFi,
			write: func(value string) { deviceLocal.SetProvideNetworkMode(value) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProvideNetworkModeChangeListener(listener)
			},
		},
		{
			name: "Offline", first: "false", second: "true",
			write: boolSetting((*DeviceLocal).SetOffline),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddOfflineChangeListener(listener)
			},
		},
		{
			name: "VpnInterfaceWhileOffline", first: "true", second: "false",
			write: boolSetting((*DeviceLocal).SetVpnInterfaceWhileOffline),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddVpnInterfaceWhileOfflineChangeListener(listener)
			},
		},
		{
			name: "Connect", first: "true", second: "false",
			write: func(value string) {
				if value == "true" {
					deviceLocal.SetConnectLocation(location("connect"))
				} else {
					deviceLocal.SetConnectLocation(nil)
				}
			},
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddConnectChangeListener(listener)
			},
		},
		{
			name: "ConnectLocation", first: "first", second: "none",
			write: func(value string) { deviceLocal.SetConnectLocation(location(value)) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddConnectLocationChangeListener(listener)
			},
		},
		{
			name: "RouteLocal", first: "false", second: "true",
			write: boolSetting((*DeviceLocal).SetRouteLocal),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddRouteLocalChangeListener(listener)
			},
		},
		{
			name: "BlockerEnabled", first: "true", second: "false",
			write: boolSetting((*DeviceLocal).SetBlockerEnabled),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddBlockerEnabledChangeListener(listener)
			},
		},
		{
			name: "DefaultLocation", first: "first", second: "second",
			write: func(value string) { deviceLocal.SetDefaultLocation(location(value)) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddDefaultLocationChangeListener(listener)
			},
		},
		{
			name: "ProvideSecretKeys", first: "first", second: "second",
			write: func(value string) {
				provideSecretKeyList := NewProvideSecretKeyList()
				provideSecretKeyList.Add(&ProvideSecretKey{
					ProvideMode:      ProvideModeNetwork,
					ProvideSecretKey: value,
				})
				deviceLocal.LoadProvideSecretKeys(provideSecretKeyList)
			},
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProvideSecretKeysListener(listener)
			},
		},
		{
			name: "TunnelStarted", first: "true", second: "false",
			write: boolSetting((*DeviceLocal).SetTunnelStarted),
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddTunnelChangeListener(listener)
			},
		},
		{
			name: "BlockActionOverrides", first: "first.example", second: "second.example",
			write: func(value string) { deviceLocal.SetBlockActionOverrides(testingValueSettingSplitRules(value)) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddBlockActionOverridesChangeListener(listener)
			},
		},
		{
			name: "TransportSettings", first: string(TransportModeH3), second: string(TransportModeH1),
			write: func(value string) {
				deviceLocal.SetTransportSettings(&TransportSettings{Mode: TransportMode(value)})
			},
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddTransportSettingsChangeListener(listener)
			},
		},
		{
			name: "ProviderTransportSettings", first: string(TransportModeH3), second: string(TransportModeH1),
			write: func(value string) {
				deviceLocal.SetProviderTransportSettings(&TransportSettings{Mode: TransportMode(value)})
			},
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddProviderTransportSettingsChangeListener(listener)
			},
		},
		{
			name: "DnsResolverSettings", first: "fallback", second: "tunnel",
			write: func(value string) { deviceLocal.SetDnsResolverSettings(testingValueSettingDns(value)) },
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddDnsResolverSettingsChangeListener(listener)
			},
		},
		{
			// as the device publishes a status it computed from its contracts
			name: "ContractStatus", first: "true", second: "false",
			write: func(value string) {
				deviceLocal.netContractStatus.Store(&ContractStatus{InsufficientBalance: value == "true"})
				deviceLocal.contractStatusChanged(deviceLocal.GetContractStatus())
			},
			addListener: func(device Device, listener *testingDeviceSettingListener) Sub {
				return device.AddContractStatusChangeListener(listener)
			},
		},
	}

	// ahead of the remote's session, which subscribes as the remote syncs, or
	// as the remote adds its listener: the first change waits here once armed
	for _, setting := range settings {
		setting.recorder = &testingSettingRecorder{}
		setting.armed = make(chan struct{})
		setting.entered = make(chan struct{})
		setting.release = make(chan struct{})
		holdSub := setting.addListener(deviceLocal, &testingDeviceSettingListener{heard: func(value string) {
			select {
			case <-setting.armed:
			default:
				return
			}
			if value == setting.first {
				setting.holdOnce.Do(func() {
					close(setting.entered)
					<-setting.release
				})
			}
		}})
		defer holdSub.Close()
	}

	remoteSettings := defaultDeviceRpcSettings()
	remoteSettings.DisableLogging = true
	deviceRemote, err := newDeviceRemoteWithOverrides(networkSpace, byJwt, instanceId, remoteSettings, clientId, testing_deviceRpcDialer(remoteSettings))
	if err != nil {
		t.Fatal(err)
	}
	defer deviceRemote.Close()
	deviceRemote.Sync()
	if !deviceRemote.waitForSync(30 * time.Second) {
		t.Fatal("the remote did not sync")
	}
	for _, setting := range settings {
		sub := setting.addListener(deviceRemote, &testingDeviceSettingListener{heard: setting.recorder.add})
		defer sub.Close()
	}
	testingDeviceReportsHandled(t, deviceLocal, deviceRemote)

	for _, setting := range settings {
		close(setting.armed)
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			setting.write(setting.first)
		}()
		select {
		case <-setting.entered:
		case <-time.After(30 * time.Second):
			t.Fatalf("%s: the first change did not reach its listeners", setting.name)
		}
		secondDone := make(chan struct{})
		go func() {
			defer close(secondDone)
			setting.write(setting.second)
		}()
		select {
		case <-secondDone:
		case <-time.After(30 * time.Second):
			close(setting.release)
			t.Fatalf("%s: the second change waited for the first one's listeners", setting.name)
		}
		testingDeviceReportsHandled(t, deviceLocal, deviceRemote)
		if last := setting.recorder.last(); last != setting.second {
			t.Errorf("%s: after the second change the remote's listeners last heard %q of %q", setting.name, last, setting.recorder.get())
		}

		close(setting.release)
		<-firstDone
		testingDeviceReportsHandled(t, deviceLocal, deviceRemote)
		if last := setting.recorder.last(); last != setting.second {
			t.Errorf("%s: the device is at %q and the remote's listeners last heard %q of %q", setting.name, setting.second, last, setting.recorder.get())
		}
	}
}

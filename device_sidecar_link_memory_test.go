//go:build !js

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"

	sidecardevice "github.com/urnetwork/sidecar/device"
)

// Every link of a device draws on the pools the device's own VPN draws on, so any number of links holds no more than the
// target the app gave, and keeps its shape under a phone's counts.
func TestALinkTakesTheDevicesOwnMemory(t *testing.T) {
	for _, testCase := range []struct {
		name            string
		targetByteCount ByteCount
		goos            string
		lowMemory       bool
	}{
		{name: "an iPhone's extension", targetByteCount: iosPacketTunnelMemoryTargetByteCount, goos: "ios", lowMemory: true},
		{name: "a desktop", targetByteCount: 0, goos: "linux"},
	} {
		settings := defaultDeviceLocalSettingsWithMemoryTargetForPlatformPolicy(testCase.targetByteCount, testCase.goos, false)
		if settings.LowMemoryProfile != testCase.lowMemory {
			t.Fatalf("%s: a low memory profile: %t", testCase.name, settings.LowMemoryProfile)
		}
		memory := newDeviceLocalTransferMemoryForPlatform(settings, testCase.lowMemory)
		configureDeviceLocalClientMemoryForPlatform(settings, memory, testCase.lowMemory)
		device := &DeviceLocal{settings: settings, transferMemory: memory, log: connect.NewNoopLogger()}
		windowByteCount, budget := deviceBridgeLinkWebRtcBudget(settings)
		if own := settings.WebRtcSettings; testCase.lowMemory && (own == nil || own.MemoryBudget == nil || budget != own.MemoryBudget) {
			t.Errorf("%s: direct links take their receive windows from a pool of their own", testCase.name)
		}
		if budget == nil || budget.TotalByteCount() < windowByteCount {
			t.Errorf("%s: the pool for direct links holds none", testCase.name)
		}
		for range 2 {
			link := device.bridgeLinkClientSettings("https://api.link.test", nil, connect.NewId(), windowByteCount, budget)
			if link.SendBufferSettings.ResendQueueBudget != settings.SendBufferSettings.ResendQueueBudget ||
				link.ReceiveBufferSettings.ReceiveQueueBudget != settings.ReceiveBufferSettings.ReceiveQueueBudget ||
				link.ReceiveBufferSettings.PackQueueBudget != settings.ReceiveBufferSettings.PackQueueBudget {
				t.Errorf("%s: a link's client holds packets outside the device's pools", testCase.name)
			}
			if link.WebRtcSettings.MemoryBudget != budget {
				t.Errorf("%s: a link's direct connection is outside the links' pool", testCase.name)
			}
		}
		for _, allowDirect := range []bool{true, false} {
			bridgeSettings := deviceLocalBridgeSettingsFor(settings, testCase.goos)
			bridgeSettings.LinkAllowDirect = allowDirect
			_, link, err := deviceBridgeLinkSettings(bridgeSettings, nil)
			if err != nil {
				t.Fatal(err)
			}
			tcpIdleTimeout := link.TcpSequenceIdleTimeout
			device.applyBridgeLinkMemory(link)
			if err := sidecardevice.CheckBridgeLinkMultiClientSettings(link, allowDirect); err != nil {
				t.Errorf("%s: a link held to the device's memory loses its shape: %v", testCase.name, err)
			}
			if link.TcpSequenceIdleTimeout != tcpIdleTimeout {
				t.Errorf("%s: a flow over a link idles out after %v, not %v", testCase.name, link.TcpSequenceIdleTimeout, tcpIdleTimeout)
			}
		}
	}
}

//go:build !sidecar_page

// The device role's bridge settings by platform, and §17.9's egress spec on app devices (BRIDGE-M8-02; R-BRIDGE-4,
// R-BRIDGE-5, R-BRIDGE-7, D-BRIDGE-5, D-BRIDGE-13, §17.5's memory row, §18.17; owner decisions 100 and 197). Untagged,
// as device_sidecar.go is.
//
//	pins, links   a phone's (device.MobileBridgeSettings) on iOS, on Android and on any low-memory device: 1,024 pin
//	              slots and 8 links before an idle one closes for room; §17's desktop values elsewhere
//	LinkCountMax  per platform: 2 in the iOS tunnel, a phone's 8, a desktop's 64. It is no cap: a busy link is never
//	              closed for room (R-BRIDGE-11)
//	LinkMemoryMax 4 in the iOS tunnel, no bound elsewhere. The system ends that process past about 50 MB, and the VPN
//	              with it. It runs at 34 to 39 MiB (device_local_memory_profile.go), and a link holds 0.9 to 1.1 MiB
//	              there and its direct connection 0.7 (sidecar_role_memory_t4_test.go, and the measurement of live
//	              connections in connect's transport_p2p_webrtc_test.go), so four end below 47 MiB. A fifth device
//	              takes the place of the one quiet longest, or is refused while all four are in use (owner decision
//	              1625)
//	clock         on iOS and Android the waits are uncapped, the VPN component calling DeviceLocal.CheckClock at each
//	              wake and clock change; elsewhere, a low-memory device included, a desktop's ClockCheckInterval caps them
//	              (owner decision 789, sidecar_clock_check.go)
//	egress spec   §17.9's, on in every app's device (owner decision 1593). A subject's default route goes to an approved
//	              exit or nowhere: under exits over the forwarding role's link to the exit, a fixed window of one
//	              Required window client with PostQuantumEncryption in ProvideMode_Network, F's child under the
//	              forwarding key's WindowDelegation (SDK-M8-08), which is §17.9's NetworkPeer with PostQuantumEncryption
//	              on an app; under none a reject into the tun. A device that a test builds without the spec
//	              (BridgeSettings.EgressSpecOff) sends a packet no entry holds by its own route, whatever the state says
//
// A sidecar's own Public contracts stay §8.10's gate's to refuse under exits or none (D-BRIDGE-13), switch or none.

package sdk

import (
	sidecardevice "github.com/urnetwork/sidecar/device"
)

// The device role's bridge settings for a device of goos built on settings (the file's comment), with the sdk exit
// NAT's table until C16, which the device client's network's forwarding role replaces where the device hosts
// (deviceBridgeHostingSettings).
func deviceLocalBridgeSettingsFor(settings *DeviceLocalSettings, goos string) *sidecardevice.BridgeSettings {
	var bridgeSettings *sidecardevice.BridgeSettings
	phone := goos == "ios" || goos == "android"
	if settings.LowMemoryProfile || phone {
		bridgeSettings = sidecardevice.MobileBridgeSettings()
		if !phone {
			// a low-memory desktop takes a phone's sizes, not its wake: no platform call checks its clock, so its
			// waits keep a desktop's cap (sidecar_clock_check.go; owner decision 789)
			bridgeSettings.ClockCheckInterval = sidecardevice.DefaultBridgeSettings().ClockCheckInterval
		}
	} else {
		bridgeSettings = sidecardevice.DefaultBridgeSettings()
	}
	bridgeSettings.PolicyProfile = sidecardevice.BridgePolicyProfileSdkProvider
	if goos == "ios" {
		bridgeSettings.LinkCountMax = 2
		bridgeSettings.LinkMemoryMax = 4
	}
	bridgeSettings.EgressSpecOff = settings.bridgeWithout.egress
	return bridgeSettings
}

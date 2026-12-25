//go:build !sidecar_page

package sdk

import (
	"github.com/urnetwork/connect"
)

// The local nat of the device's multi client (connect
// MultiClientSettings.LocalUserNatSettings): the local route of a connected
// device, for a route-local rule, for a safety drop the local security bypass
// sends out locally, and for SMTP.
//
// On a device with a transfer root (the mobile memory policy) it is built like
// the fallback and exit nats: providerLocalUserNatSettingsForProfile, with flow
// caps from the provider share and buffers from the device target, and the
// device's nat ledger (deviceLocalTransferMemory.nat), which the three nats
// share under the transfer root. So its fixed claim, its flows and its queued
// packets count toward the device's admission target. connect's default
// profile charges no ledger, and only its flow caps bound it: on the iOS
// policy that is past the extension's jetsam limit
// (TestMemoryBoundIosDeviceLocalNatMultiClientLocalRouteStaysInTheDeviceLedger).
//
// A full ledger refuses a new local flow and drops its packet, as the fallback
// and exit nats do. That is the safe direction for every flow on this route: a
// refused flow is never offered to a provider, so a safety drop stays off the
// provider network and a route-local rule's flow stays local. The app retries
// (a udp resend, a tcp syn retransmit) and gets in once idle flows are reaped
// or the other owners under the root release memory. The flows already open
// are not affected. A ledger that refuses the nat itself when the multi client
// is built admits it at a later local send, once it has room (connect
// multiClientLocalNatAdmission).
//
// nil, connect's default profile with no ledger, for a device without a
// transfer root, and for one with no nat ledger (no provider share: a hosted
// device, or one built without a provider), which has neither of the other two
// nats.
func deviceMultiClientLocalUserNatSettings(
	settings *DeviceLocalSettings,
	transferMemory *deviceLocalTransferMemory,
	log connect.Logger,
) *connect.LocalUserNatSettings {
	if transferMemory == nil || transferMemory.nat.TotalByteCount() <= 0 {
		return nil
	}
	_, _, _, providerShareByteCount := deviceMemoryShares(settings)
	localUserNatSettings := providerLocalUserNatSettingsForProfile(
		providerShareByteCount,
		settings.MemoryTargetByteCount,
		true,
		log,
	)
	localUserNatSettings.MemoryBudget = transferMemory.nat
	return localUserNatSettings
}

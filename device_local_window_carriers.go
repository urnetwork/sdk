//go:build !sidecar_page

package sdk

// The platform carriers of the device's windows (connect
// ip_remote_multi_client_carrier.go; owner 2026-12-08, "Prioritize + wait for
// a slot").
//
// Every window client, member or candidate, holds one carrier of the device's
// carrier budget from its construction to its end, beside the provider's
// control carriers. On every memory tier the windows are configured for more
// than the budget leaves them: a 64 MiB phone's 16 carriers leave 13 beside
// the provider's 3 for quality 10, speed 2 and limited 10, a desktop's 16
// slots leave 13 for quality 6, speed 1 and limited 6 and no candidate, a
// 32 MiB low-profile device's (an iPhone's, 32/32) 12 leave 9 for 5, 1 and 2
// and one candidate, and a 28 MiB device's 10 leave 7 for 4, 1 and 2 and no
// candidate (TestDeviceWindowCarrierCapacityAtEachTier). Past the budget a new
// candidate's transport waited for a carrier while its evaluation clock ran
// out, and the windows that decide Connected could not replace an exit (device
// stall 2026-12-08 07:04-07:08Z).
//
// So the device tells its multi client how many carriers its windows may hold
// together (connect MultiClientSettings.WindowCarrierCapacity), when it builds
// it and whenever the count changes (SetWindowCarrierCapacity), and the multi
// client shares them: speed and quality first, two kept free for candidates,
// the limited window the rest, and a candidate built only with a carrier.
//
// The windows' share is counted beside the provider's whole family group,
// its v4, v6 and standby carriers, whether or not the provider runs the group.
// A device that does not provide runs one provider carrier, and the device
// withholds the other two carriers' claims from its carrier budget
// (deviceLocalProvider.setFamilyCarriersWithheld): the windows keep the
// carriers above on every tier, and what the provider frees is memory no
// carrier takes, not two more window carriers (owner 2026-12-17, "one
// carrier, keep windows"; TestDeviceWindowCarriersKeepTheirShareWithOneProviderCarrier).

import (
	"github.com/urnetwork/connect"
)

// The carriers the device's windows may hold together, members and
// candidates: the claims of the window transport mode that the device's
// carrier budget holds beside the provider's control carriers, and no more
// than its slots beside theirs. A window transport on h1 or Auto holds an h1
// claim and a slot, which nothing preempts (Auto's h3 lease is revocable); on
// h3 its h3 claim. At least 1, as the h3 window limit
// (publicH3WindowSizeLimitWithLock): the budget may still admit one beside a
// held standby. 0 without a budget.
//
// Requires preferenceMutationLock, not stateLock, as
// publicH3WindowSizeLimitWithLock does: only the snapshot takes stateLock, and
// the budget is read after it is released.
func (self *DeviceLocal) windowCarrierCapacityWithLock() int {
	self.stateLock.Lock()
	settings := self.settings
	transportSettings := cloneTransportSettings(self.transportSettings)
	providerTransportSettings := cloneTransportSettings(self.providerTransportSettings)
	owner := self.platformTransportBudget
	networkSpace := self.networkSpace
	clientStrategy := self.clientStrategy
	provider := self.provider
	// the profile the provider's transports were built with
	// (newDeviceLocalProvider)
	providerLowMemoryProfile := mobileRuntime() || self.transferMemory != nil
	self.stateLock.Unlock()
	if owner == nil {
		return 0
	}
	mode, _ := toConnectTransportPolicy(transportSettings, false)
	// the window clients' own transport profile (windowPlatformTransportSettings)
	transport := newDeviceLocalPlatformTransportSettingsForProfile(
		settings.MemoryTargetByteCount, owner, nil,
		networkSpace.GetAltUrl(), settings.DnsPumpHost, settings.LowMemoryProfile, nil)
	var claim connect.ByteCount
	switch mode {
	case connect.TransportModeH3, connect.TransportModeH3Dns, connect.TransportModeH3DnsPump:
		claim = transport.H3MemoryReservationByteCount(mode, clientStrategy)
	default:
		claim = transport.H1MemoryReservationByteCount()
	}
	if claim <= 0 {
		return 0
	}
	controlBytes, controlSlots := deviceProviderControlCarriers(
		settings, providerTransportSettings, owner, networkSpace.GetAltUrl(), provider, providerLowMemoryProfile)
	return windowCarrierCapacityForBudget(owner.Stats(), claim, controlBytes, controlSlots)
}

// The window carriers a carrier budget holds: its bytes beside the control
// carriers, in window transport claims, and no more than its slots beside
// theirs. At least 1 (windowCarrierCapacityWithLock); 0 for no claim.
func windowCarrierCapacityForBudget(
	budget connect.PlatformTransportBudgetStats,
	claim connect.ByteCount,
	controlBytes connect.ByteCount,
	controlSlots int,
) int {
	if claim <= 0 {
		return 0
	}
	capacity := int(max(connect.ByteCount(0), budget.TotalByteCount-controlBytes) / claim)
	if budget.MaxTransportCount > 0 {
		capacity = min(capacity, max(0, budget.MaxTransportCount-controlSlots))
	}
	return max(1, capacity)
}

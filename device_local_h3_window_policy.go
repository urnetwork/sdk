//go:build !sidecar_page

package sdk

import "github.com/urnetwork/connect"

// Requires preferenceMutationLock, not stateLock. The same preference owner
// serializes client/provider setters, Load and destination construction through
// cap and carrier-policy publication. Only the owned snapshot needs stateLock;
// external graph/budget queries run after releasing it. Immutable capacities,
// never current free bytes, still account for retiring generations/Auto leases.
func (self *DeviceLocal) publicH3WindowSizeLimitWithLock() int {
	self.stateLock.Lock()
	settings := self.settings
	transportSettings := cloneTransportSettings(self.transportSettings)
	providerTransportSettings := cloneTransportSettings(self.providerTransportSettings)
	owner := self.platformTransportBudget
	networkSpace := self.networkSpace
	clientStrategy := self.clientStrategy
	provider := self.provider
	beforeComposition := self.testingBeforeH3WindowComposition
	self.stateLock.Unlock()
	if beforeComposition != nil {
		beforeComposition()
	}
	// Settings, strategies and provider family URLs are immutable after their
	// owner is constructed. Concurrent retirement cannot turn Used into free.
	if !mobileMemoryPolicyEnabledForPlatform(settings.MemoryTargetByteCount,
		settings.LowMemoryProfile) {
		return 0
	}
	mode, _ := toConnectTransportPolicy(transportSettings, false)
	switch mode {
	case connect.TransportModeH3, connect.TransportModeH3Dns, connect.TransportModeH3DnsPump:
	default:
		return 0
	}
	transport := newDeviceLocalPlatformTransportSettingsForProfile(
		settings.MemoryTargetByteCount, owner, nil,
		networkSpace.GetAltUrl(), settings.DnsPumpHost, true, nil)
	claim := transport.H3MemoryReservationByteCount(mode, clientStrategy)
	if claim <= 0 {
		return 0
	}
	budget := owner.Stats()
	controlBytes, controlSlots := deviceProviderControlCarriers(
		settings, providerTransportSettings, owner, networkSpace.GetAltUrl(), provider, true)
	limit := int(max(connect.ByteCount(0), budget.TotalByteCount-controlBytes) / claim)
	if budget.MaxTransportCount > 0 {
		limit = min(limit, max(0, budget.MaxTransportCount-controlSlots))
	}
	// No complete graph fitting is never permission to publish a
	// zero-provider minimum. The window keeps one transport, which the budget
	// may still admit on h3 when the provider's held standby or an unused
	// family path leaves room, and which otherwise carries the device on its
	// h1 fallback (connect transport_h3_budget_fallback.go).
	return max(1, limit)
}

// The bytes and slots of the provider's control carriers as the family group:
// its standby and each configured family path. The windows are sized beside
// the whole group whether or not the provider runs it: while it runs one
// carrier, the device withholds the pinned carriers' claims from its carrier
// budget instead (deviceLocalProvider.setFamilyCarriersWithheld), so the
// windows keep what they have and what the provider frees is taken by
// nothing (owner 2026-12-17, "one carrier, keep windows"). Providing none
// folds transfer capacity, not the provider's control carriers. None without
// a provider. lowMemoryProfile is the profile the provider's transports were
// built with.
func deviceProviderControlCarriers(
	settings *DeviceLocalSettings,
	providerTransportSettings *TransportSettings,
	owner *connect.PlatformTransportBudget,
	altUrl string,
	provider *deviceLocalProvider,
	lowMemoryProfile bool,
) (controlBytes connect.ByteCount, controlSlots int) {
	if provider == nil {
		return 0, 0
	}
	// Preserve its standby and every configured family path.
	familyPaths := 0
	if provider.platformUrlV4 != "" {
		familyPaths++
	}
	if provider.platformUrlV6 != "" {
		familyPaths++
	}
	providerMode, preferences := toConnectTransportPolicy(providerTransportSettings, true)
	providerTransport := newDeviceLocalPlatformTransportSettingsForProfile(
		settings.MemoryTargetByteCount, owner,
		settings.ProviderDialContextSettings, altUrl,
		settings.DnsPumpHost, lowMemoryProfile, nil)
	return providerControlCarrierClaims(
		providerTransport, providerMode, preferences, familyPaths, provider.clientStrategy)
}

// The bytes and slots the provider's control carriers claim under its carrier
// policy: familyPaths pinned carriers beside its standby. Under h1, or Auto
// that ranks h1, each claims its h1 claim: Auto h3 is revocable, its required
// h1 control paths are not. Under an h3 policy each pinned carrier claims its
// h3 claim without an extender, and the standby, which may use one, its
// complete configured graph with standbyStrategy.
func providerControlCarrierClaims(
	providerTransport *connect.PlatformTransportSettings,
	providerMode connect.TransportMode,
	preferences map[connect.TransportMode]int,
	familyPaths int,
	standbyStrategy *connect.ClientStrategy,
) (controlBytes connect.ByteCount, controlSlots int) {
	controlSlots = 1 + max(0, familyPaths)
	settings := *providerTransport
	settings.ModePreferences = preferences
	if providerMode == connect.TransportModeH1 ||
		(providerMode == connect.TransportModeAuto && preferences[connect.TransportModeH1] > 0) {
		controlBytes = connect.ByteCount(controlSlots) * settings.H1MemoryReservationByteCount()
	} else {
		controlBytes = connect.ByteCount(controlSlots-1) *
			settings.H3MemoryReservationByteCount(providerMode, nil)
		controlBytes += settings.H3MemoryReservationByteCount(providerMode, standbyStrategy)
	}
	return controlBytes, controlSlots
}

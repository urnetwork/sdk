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

// The bytes and slots of the provider's control carriers: its standby and
// each configured family path. Providing none folds transfer capacity, not
// the provider's control carriers. None without a provider. lowMemoryProfile
// is the profile the provider's transports were built with.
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
	controlSlots = 1
	if provider.platformUrlV4 != "" {
		controlSlots++
	}
	if provider.platformUrlV6 != "" {
		controlSlots++
	}
	providerMode, preferences := toConnectTransportPolicy(providerTransportSettings, true)
	providerTransport := newDeviceLocalPlatformTransportSettingsForProfile(
		settings.MemoryTargetByteCount, owner,
		settings.ProviderDialContextSettings, altUrl,
		settings.DnsPumpHost, lowMemoryProfile, nil)
	providerTransport.ModePreferences = preferences
	if providerMode == connect.TransportModeH1 ||
		(providerMode == connect.TransportModeAuto && preferences[connect.TransportModeH1] > 0) {
		// Auto H3 is revocable; its required H1 control paths are not.
		controlBytes = connect.ByteCount(controlSlots) * providerTransport.H1MemoryReservationByteCount()
	} else {
		// Pinned family paths do not use an extender. The standby may,
		// and therefore retains its own complete configured graph.
		controlBytes = connect.ByteCount(controlSlots-1) *
			providerTransport.H3MemoryReservationByteCount(providerMode, nil)
		controlBytes += providerTransport.H3MemoryReservationByteCount(
			providerMode, provider.clientStrategy)
	}
	return controlBytes, controlSlots
}

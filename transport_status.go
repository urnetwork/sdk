//go:build !sidecar_page

package sdk

import (
	"sync"

	"github.com/urnetwork/connect"
)

const (
	// Keep this untyped so gomobile exports it on every app platform.
	TransportConstraintMemory = "memory"
)

// TransportStatus is the effective runtime capability paired with a persisted
// TransportSettings policy. Settings remain the user's intent; this status
// says which of that policy's Auto modes the platform can structurally admit.
// It does not follow connectivity or temporary candidate contention.
type TransportStatus struct {
	AutoDegraded      bool        `json:"auto_degraded"`
	AutoEligibleModes *StringList `json:"auto_eligible_modes"`
	AutoConstraint    string      `json:"auto_constraint"`
}

func cloneTransportStatus(status *TransportStatus) *TransportStatus {
	if status == nil {
		return nil
	}
	clone := &TransportStatus{
		AutoDegraded:      status.AutoDegraded,
		AutoEligibleModes: NewStringList(),
		AutoConstraint:    status.AutoConstraint,
	}
	if status.AutoEligibleModes != nil {
		clone.AutoEligibleModes.addAll(status.AutoEligibleModes.getAll()...)
	}
	return clone
}

// transportStatusClaims are the claims that one h1 and one h3 carrier of an
// owner make on its carrier budget. A status holds them against that budget,
// so both must come from the same memory target. An h3 claim drawn from a
// process budget well above the device's target can be larger than the device's
// whole carrier budget, and reads as degraded on a device whose own carriers
// fit. A zero claim takes connect's process default, the pair of
// connect.DefaultPlatformTransportBudget.
type transportStatusClaims struct {
	h1ByteCount ByteCount
	h3ByteCount ByteCount
}

// newDeviceTransportStatusClaims reads the claims from the settings the
// device's own carriers are built with
// (newDeviceLocalPlatformTransportSettingsForProfile). The alt url, the pump
// host, the dialer and the budget pointer change no claim.
func newDeviceTransportStatusClaims(memoryTargetByteCount ByteCount, lowMemoryProfile bool) transportStatusClaims {
	carrier := newDeviceLocalPlatformTransportSettingsForProfile(
		memoryTargetByteCount, nil, nil, "", "", lowMemoryProfile, nil)
	return transportStatusClaims{
		h1ByteCount: carrier.H1MemoryReservationByteCount(),
		h3ByteCount: carrier.H3BudgetByteCount,
	}
}

// deviceTransportStatusClaims keeps one carrier profile's claims from the
// first status on. They follow the device's memory target and profile, which
// never change after construction, so a status poll does not build the carrier
// settings again (transportStatusForBudget).
type deviceTransportStatusClaims struct {
	once   sync.Once
	claims transportStatusClaims
}

func (self *deviceTransportStatusClaims) get(memoryTargetByteCount ByteCount, lowMemoryProfile bool) transportStatusClaims {
	self.once.Do(func() {
		self.claims = newDeviceTransportStatusClaims(memoryTargetByteCount, lowMemoryProfile)
	})
	return self.claims
}

// The status of the window carriers' policy, or of the provider's, under the
// device's carrier budget and with the claims its carriers make on it.
func (self *DeviceLocal) carrierTransportStatus(settings *TransportSettings, provider bool) *TransportStatus {
	claims := transportStatusClaims{}
	if self.settings != nil {
		if provider {
			// the profile the provider's transports are built with
			// (newDeviceLocalProvider)
			claims = self.providerTransportStatusClaims.get(
				self.settings.MemoryTargetByteCount, mobileRuntime() || self.transferMemory != nil)
		} else {
			// the window clients' own (windowPlatformTransportSettings)
			claims = self.windowTransportStatusClaims.get(
				self.settings.MemoryTargetByteCount, self.settings.LowMemoryProfile)
		}
	}
	return transportStatusForBudget(settings, provider, self.platformTransportBudget, claims)
}

// The status of an owner without a memory target: connect's process defaults
// for the budget and the claims.
func transportStatus(settings *TransportSettings, provider bool) *TransportStatus {
	return transportStatusForBudget(settings, provider, connect.DefaultPlatformTransportBudget(), transportStatusClaims{})
}

func transportStatusForBudget(
	settings *TransportSettings,
	provider bool,
	budget *connect.PlatformTransportBudget,
	claims transportStatusClaims,
) *TransportStatus {
	settings = normalizeTransportSettings(settings, provider)
	// Eligibility only needs the configured modes, the owner's transport budget
	// and the owner's claims on it. Building all platform defaults here also
	// creates TLS settings on every status poll, even though they are not
	// consulted by PlatformTransportAutoEligibility. Keep this frequent UI and
	// diagnostics path to the small structural input it actually consumes; zero
	// H1/H3 claims select that helper's memory-scaled process defaults.
	platformSettings := &connect.PlatformTransportSettings{
		ModePreferences:         toConnectAutoModePreferences(settings, provider),
		PlatformTransportBudget: budget,
		H1BudgetByteCount:       claims.h1ByteCount,
		H3BudgetByteCount:       claims.h3ByteCount,
	}
	eligibility := connect.PlatformTransportAutoEligibility(platformSettings)

	eligibleModes := NewStringList()
	for _, item := range settings.AutoModePriorities.getAll() {
		if eligibility[toConnectTransportMode(item.Mode)] {
			eligibleModes.Add(item.Mode)
		}
	}
	degraded := eligibleModes.Len() < settings.AutoModePriorities.Len()
	constraint := ""
	if degraded {
		constraint = TransportConstraintMemory
	}
	return &TransportStatus{
		AutoDegraded:      degraded,
		AutoEligibleModes: eligibleModes,
		AutoConstraint:    constraint,
	}
}

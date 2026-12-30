//go:build !ios_extension && !sidecar_page

package sdk

// The summary of the advanced provider settings that differ from their
// defaults: the chips of the connect drawer's Advanced row. Each item is a kind
// and its parameters, which the apps render with their own strings
// (localizations advanced_chip_*), in the editor's order:
//
//   - AdvancedSummaryKindProviders, MinProviders to MaxProviders, once the user
//     chose either: "3–6 providers" (with both equal, "3 providers")
//   - AdvancedSummaryKindResidentialOnly: "Residential only"
//   - AdvancedSummaryKindUniqueIp: "Unique IP"
//   - AdvancedSummaryKindCarrier, CarrierId and CarrierName: "Carrier: ..."
//   - AdvancedSummaryKindExcludedLocations, Count: "2 regions excluded"
//   - AdvancedSummaryKindFixedIpBackup, FixedIpBackup: "Fixed IP backup"
//   - AdvancedSummaryKindNearbyLocationsOff: "Nearby locations off"
//   - AdvancedSummaryKindPostQuantumOff: "Post-quantum off"
//
// No item is the defaults. AdvancedProviderSettingsChangeListener fires when the
// summary may have changed.

const (
	AdvancedSummaryKindProviders          = "providers"
	AdvancedSummaryKindResidentialOnly    = "residential_only"
	AdvancedSummaryKindUniqueIp           = "unique_ip"
	AdvancedSummaryKindCarrier            = "carrier"
	AdvancedSummaryKindExcludedLocations  = "excluded_locations"
	AdvancedSummaryKindFixedIpBackup      = "fixed_ip_backup"
	AdvancedSummaryKindNearbyLocationsOff = "nearby_locations_off"
	AdvancedSummaryKindPostQuantumOff     = "post_quantum_off"
)

type AdvancedSummaryItem struct {
	// one of the AdvancedSummaryKind values; an app shows no chip for a kind
	// it does not know
	Kind string `json:"kind"`
	// providers: the fewest and the most providers Web and Streaming keep
	MinProviders int `json:"min_providers,omitempty"`
	MaxProviders int `json:"max_providers,omitempty"`
	// excluded_locations: how many places are excluded
	Count int `json:"count,omitempty"`
	// carrier: the chosen carrier
	CarrierId   string `json:"carrier_id,omitempty"`
	CarrierName string `json:"carrier_name,omitempty"`
	// fixed_ip_backup: the backup exit or place
	FixedIpBackup *ConnectLocation `json:"fixed_ip_backup,omitempty"`
}

type AdvancedSummaryItemList struct {
	exportedList[*AdvancedSummaryItem]
}

func NewAdvancedSummaryItemList() *AdvancedSummaryItemList {
	return &AdvancedSummaryItemList{
		exportedList: *newExportedList[*AdvancedSummaryItem](),
	}
}

// The advanced provider settings that differ from their defaults, as chips.
// Empty when every one is the default.
func (self *LocalState) GetAdvancedSummary() *AdvancedSummaryItemList {
	var advanced advancedProviderSettings
	var excludedCount int
	var postQuantumEncryption bool
	func() {
		self.authStateLock.Lock()
		defer self.authStateLock.Unlock()
		advanced = self.loadAdvancedProviderSettingsWithLock()
		excludedCount = len(self.loadLocationListWithLock(localExcludedExitLocationsFileName))
		postQuantumEncryption = self.GetPerformanceProfile().PostQuantumEncryption
	}()
	return advancedSummary(advanced, excludedCount, postQuantumEncryption, defaultAdvancedProviderSettingsSettings())
}

func advancedSummary(
	advanced advancedProviderSettings,
	excludedCount int,
	postQuantumEncryption bool,
	settings *advancedProviderSettingsSettings,
) *AdvancedSummaryItemList {
	items := NewAdvancedSummaryItemList()
	if advanced.providersChosen() {
		items.Add(&AdvancedSummaryItem{
			Kind:         AdvancedSummaryKindProviders,
			MinProviders: advanced.minProviders(settings),
			MaxProviders: advanced.maxProviders(settings),
		})
	}
	if advanced.ResidentialOnly {
		items.Add(&AdvancedSummaryItem{Kind: AdvancedSummaryKindResidentialOnly})
	}
	if advanced.UniqueIp {
		items.Add(&AdvancedSummaryItem{Kind: AdvancedSummaryKindUniqueIp})
	}
	if advanced.CarrierId != "" {
		items.Add(&AdvancedSummaryItem{
			Kind:        AdvancedSummaryKindCarrier,
			CarrierId:   advanced.CarrierId,
			CarrierName: advanced.CarrierName,
		})
	}
	if 0 < excludedCount {
		items.Add(&AdvancedSummaryItem{
			Kind:  AdvancedSummaryKindExcludedLocations,
			Count: excludedCount,
		})
	}
	if advanced.FixedIpBackup != nil {
		items.Add(&AdvancedSummaryItem{
			Kind:          AdvancedSummaryKindFixedIpBackup,
			FixedIpBackup: cloneConnectLocation(advanced.FixedIpBackup),
		})
	}
	if advanced.NearbyLocationsOff {
		items.Add(&AdvancedSummaryItem{Kind: AdvancedSummaryKindNearbyLocationsOff})
	}
	if !postQuantumEncryption {
		items.Add(&AdvancedSummaryItem{Kind: AdvancedSummaryKindPostQuantumOff})
	}
	return items
}

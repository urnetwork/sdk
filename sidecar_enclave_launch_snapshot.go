//go:build !ios_extension

package sdk

// sidecar_enclave_launch_snapshot.go -- the start of an enclave as a screen shows it
// (sidecar_enclave_launch.go), on its plan sheet and by itself.

import (
	"strings"
)

// T67 as it stands.
type SidecarComputeLaunch struct {
	Read *SidecarReadState `json:"read"`
	// indexer, or agents
	Role string `json:"role"`
	// SidecarComputeLaunch*
	State string `json:"state"`
	// SidecarComputeError*
	ErrorId string `json:"error_id"`
	// How many devices the plan lets connect at once, with
	// SidecarComputeErrorDeviceLimit, 0 where that isn't known.
	DeviceLimit int64 `json:"device_limit"`

	Name  string `json:"name"`
	Shape string `json:"shape"`
	// The saved enclave that is started again, "" for a new one.
	RestartId string `json:"restart_id"`
	// The seller the person chose, "" until they do.
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	// The month is set aside, and what that takes, 0 while no seller is chosen.
	Reserve        bool  `json:"reserve"`
	ReserveNanoUsd int64 `json:"reserve_nano_usd"`
	// What the shape costs a month above the smallest one, 0 for nothing.
	ShapeMoreNanoUsd int64 `json:"shape_more_nano_usd"`

	// How many offers there are over every shape, and how to lay them out:
	// small, medium by shape, large with a search.
	OfferCount int64  `json:"offer_count"`
	Layout     string `json:"layout"`
	// The sellers of the shape that match the search, of which Sellers has the
	// first.
	Search      string `json:"search"`
	SellerCount int64  `json:"seller_count"`
	// Why the shape has no seller at all, whatever the search: SidecarComputeReasonNoSellers
	// or SidecarComputeReasonNoRoom, "" while it has one or none was read yet.
	SellersReason string `json:"sellers_reason"`
	// The prices of the clouds the person connected were not read, since the
	// sheet opened by itself: say so in the place of their rows, with Refresh.
	CloudsWait bool `json:"clouds_wait"`

	// What the device would start, nil outside of a review.
	Terms *SidecarComputeLaunchTerms `json:"terms"`
	// The page of the privacy tiers (SidecarModelTiersViewController) is to be shown
	// over the sheet. Once it is accepted, here or on another device, the start goes
	// on by itself with the terms shown. CancelStart is Not now.
	NeedsTiers bool `json:"needs_tiers"`
}

// How T67 lays out its offers.
const (
	SidecarComputeLayoutSmall  = "small"
	SidecarComputeLayoutMedium = "medium"
	SidecarComputeLayoutLarge  = "large"
)

// The terms the device answered: what is started, and nothing else is.
type SidecarComputeLaunchTerms struct {
	Name     string `json:"name"`
	Role     string `json:"role"`
	Shape    string `json:"shape"`
	Provider string `json:"provider"`
	// What the screens call it.
	ProviderName string `json:"provider_name"`
	// The unnamed holder's label, "" for a holder that is named.
	Label string `json:"label"`
	// Where the holder says it is, which proves nothing.
	RegionClaim    string `json:"region_claim"`
	Egress         string `json:"egress"`
	HourNanoUsd    int64  `json:"hour_nano_usd"`
	Reserve        bool   `json:"reserve"`
	ReserveNanoUsd int64  `json:"reserve_nano_usd"`
	// It goes on where the saved enclave was.
	Restart bool `json:"restart"`
	// For the network's mail indexer: who can read the mail there, a SidecarMailReaders*
	// value. Shown with the terms, above their button.
	MailReaders string `json:"mail_readers"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
}

type SidecarComputeEnclaveRow struct {
	// ChooseEnclave's
	EnclaveId string `json:"enclave_id"`
	Name      string `json:"name"`
	Running   bool   `json:"running"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// Its tier is off, by the person or the network: it gets no new work.
	TierOff bool `json:"tier_off"`
	// Its month is set aside until then, 0 for not, with what is left of it.
	ReservedUntilMillis int64 `json:"reserved_until_millis"`
	ReserveLeftNanoUsd  int64 `json:"reserve_left_nano_usd"`
	Chosen              bool  `json:"chosen"`
}

type SidecarComputeEnclaveRowList struct {
	exportedList[*SidecarComputeEnclaveRow]
}

func NewSidecarComputeEnclaveRowList() *SidecarComputeEnclaveRowList {
	return &SidecarComputeEnclaveRowList{exportedList: *newExportedList[*SidecarComputeEnclaveRow]()}
}

// A seller to choose, or with Cloud set the price of a cloud the person
// connected, which opens that cloud's setup and is never chosen here.
type SidecarComputeSellerRow struct {
	Key string `json:"key"`
	// ChooseSeller's, "" for a connected cloud
	Provider string `json:"provider"`
	// What the screens call it.
	ProviderName string `json:"provider_name"`
	Label        string `json:"label"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// Its tier is off, by the person or the network, so it can't be chosen: say so.
	TierOff     bool   `json:"tier_off"`
	RegionClaim string `json:"region_claim"`
	HourNanoUsd int64  `json:"hour_nano_usd"`
	// 30 days of it, and how much that is above the cheapest row.
	ReserveNanoUsd int64 `json:"reserve_nano_usd"`
	MoreNanoUsd    int64 `json:"more_nano_usd"`
	Chosen         bool  `json:"chosen"`
	// aws or gcp, "" for a seller; its holder's name, and what the holder could
	// do (SidecarComputeCloud*).
	Cloud       string `json:"cloud"`
	CloudHolder string `json:"cloud_holder"`
	CloudLine   string `json:"cloud_line"`
}

type SidecarComputeSellerRowList struct {
	exportedList[*SidecarComputeSellerRow]
}

func NewSidecarComputeSellerRowList() *SidecarComputeSellerRowList {
	return &SidecarComputeSellerRowList{exportedList: *newExportedList[*SidecarComputeSellerRow]()}
}

// The start as it is shown, with its rows added to the lists.
func (self *sidecarComputeLaunchState) show(
	catalog *sidecarComputeCatalog,
	enclaves *SidecarComputeEnclaveRowList,
	shapeList *StringList,
	sellers *SidecarComputeSellerRowList,
) *SidecarComputeLaunch {
	draft, restart, shape := self.draft(), self.restarting(), self.shape(catalog)
	shown := &SidecarComputeLaunch{
		Read: self.read.snapshot(), Role: self.role, State: self.state, ErrorId: self.errorId, DeviceLimit: self.deviceLimit,
		Name: draft.Name, Shape: shape, Reserve: self.reserve(), Search: self.search, Layout: SidecarComputeLayoutSmall,
		CloudsWait: self.cloudsWait, NeedsTiers: self.needsTiers,
	}
	if restart != nil {
		shown.RestartId = restart.enclaveId
		shown.Name = restart.name
	}
	choice := self.choice(catalog)
	if choice != nil {
		shown.Provider = choice.offer.seller.provider
		shown.ProviderName = sidecarShownText(sidecarModelProviderName(shown.Provider))
		if choice.reserve {
			shown.ReserveNanoUsd = choice.offer.seller.reserveNanoUsd
		}
	}
	if self.role == sidecarComputeRoleIndexer && restart == nil {
		shown.ShapeMoreNanoUsd = catalog.shapeMoreNanoUsd(shape)
	}
	for i := range self.enclaves {
		enclave := &self.enclaves[i]
		row := &SidecarComputeEnclaveRow{
			EnclaveId: enclave.enclaveId, Name: enclave.name, Running: enclave.running(), TierId: enclave.tierId, TierOff: enclave.tierOff,
			Chosen: restart != nil && restart.enclaveId == enclave.enclaveId,
		}
		if month := enclave.reservedMonth(self.reserves); month != nil {
			row.ReservedUntilMillis = month.endMillis
			row.ReserveLeftNanoUsd = month.leftNanoUsd
		}
		enclaves.Add(row)
	}

	market := self.market(catalog)
	shapes := self.shapes(catalog)
	shapeList.addAll(shapes...)
	for _, other := range shapes {
		shown.OfferCount += int64(len(market.offers(other, nil)))
	}
	switch {
	case 100 < shown.OfferCount:
		shown.Layout = SidecarComputeLayoutLarge
	case 12 < shown.OfferCount:
		shown.Layout = SidecarComputeLayoutMedium
	}
	offers := market.offers(shape, restart)
	if len(offers) == 0 && self.read.answered && !self.machinesFailed {
		shown.SellersReason = self.sellersReason()
	}
	search := strings.ToLower(strings.TrimSpace(self.search))
	for i := range offers {
		offer := &offers[i]
		row := &SidecarComputeSellerRow{
			Key: offer.key(), Provider: offer.seller.provider, HourNanoUsd: offer.hourNanoUsd(),
			ProviderName:   sidecarShownText(sidecarModelProviderName(offer.seller.provider)),
			ReserveNanoUsd: offer.hourNanoUsd() * sidecarComputeReserveHours,
			MoreNanoUsd:    (offer.hourNanoUsd() - offers[0].hourNanoUsd()) * sidecarComputeReserveHours,
			Chosen:         choice != nil && offer.cloud == nil && offer.seller.provider == choice.offer.seller.provider,
		}
		if offer.cloud == nil {
			row.TierId = self.tierId(catalog, offer.seller.provider)
			row.TierOff = self.tierOff(catalog, offer.seller.provider)
		}
		if offer.machine != nil {
			row.Label = offer.machine.label
			row.RegionClaim = offer.machine.regionClaim
		}
		if cloud := offer.cloud; cloud != nil {
			row.Label = cloud.label
			row.RegionClaim = cloud.regionClaim
			row.Cloud = cloud.cloud
			row.CloudHolder = cloud.holder
			row.CloudLine = cloud.holderLine(shape)
		}
		if !strings.Contains(strings.ToLower(row.Provider+" "+row.CloudHolder), search) {
			continue
		}
		shown.SellerCount += 1
		if shown.SellerCount <= int64(self.sellerCount) {
			sellers.Add(row)
		}
	}

	if terms := self.terms; terms != nil {
		shown.Terms = &SidecarComputeLaunchTerms{
			Name: terms.name, Role: terms.role, Shape: terms.shape, Provider: terms.provider, Label: terms.label,
			ProviderName: sidecarShownText(sidecarModelProviderName(terms.provider)),
			RegionClaim:  terms.regionClaim, Egress: terms.egress, HourNanoUsd: terms.hourNanoUsd,
			Reserve: terms.reserveMonth, ReserveNanoUsd: terms.reserveNanoUsd, Restart: self.restart, MailReaders: terms.readers,
			TierId: self.tierId(catalog, terms.provider),
		}
	}
	return shown
}

// The shape whose month stands for an enclave's beside the plans (§48.4).
const sidecarComputeSummaryShape = "cpu-1"

// How much more a month the shape costs than the smallest one, 0 when it does
// not or the catalog has no one price for each.
func (self *sidecarComputeCatalog) shapeMoreNanoUsd(shape string) int64 {
	if self == nil {
		return 0
	}
	monthOf := func(shape string) int64 {
		month := int64(0)
		for _, price := range self.shapeMonths {
			if price.shape == shape {
				if month != 0 {
					return 0
				}
				month = price.monthNanoUsd
			}
		}
		return month
	}
	base, month := monthOf(sidecarComputeSummaryShape), monthOf(shape)
	if base <= 0 || month <= base {
		return 0
	}
	return month - base
}

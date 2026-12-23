//go:build !sidecar_page

package sdk

// The mobile carriers the Advanced editor's Carrier row offers
// (advanced_provider_settings.go): POST /network/find-provider-carriers. The
// server lists the mobile carriers with at least a few providers where the
// connection would draw, in aggregate and by provider count, most first; never
// a provider's carrier. A carrier id is opaque: the editor saves it with its
// name (LocalState.SetCarrier), and the profile asks find-providers2 for it.
//
// The request names the connect location's place or collection
// (FindProviderCarriersArgsForLocation); with neither, the server answers for
// best available, the caller's country or else the US.

import (
	"fmt"

	"github.com/urnetwork/connect"
)

type FindProviderCarriersArgs struct {
	// a country, region or city
	LocationId *Id `json:"location_id,omitempty"`
	// a collection
	LocationGroupId *Id `json:"location_group_id,omitempty"`
}

type ProviderCarrier struct {
	// opaque: save it as it is
	CarrierId string `json:"carrier_id"`
	// the carrier's name, as the Carrier row shows it
	Name string `json:"name"`
	// how many providers are on it where the connection would draw
	ProviderCount int `json:"provider_count"`
}

type ProviderCarrierList struct {
	exportedList[*ProviderCarrier]
}

func NewProviderCarrierList() *ProviderCarrierList {
	return &ProviderCarrierList{
		exportedList: *newExportedList[*ProviderCarrier](),
	}
}

type FindProviderCarriersResult struct {
	// most providers first; never nil after a successful answer
	Carriers *ProviderCarrierList `json:"carriers"`
}

type FindProviderCarriersCallback connect.ApiCallback[*FindProviderCarriersResult]

// The request for the carriers where a connection to location would draw: its
// collection, else its place; best available and an exit ask for best
// available.
func FindProviderCarriersArgsForLocation(location *ConnectLocation) *FindProviderCarriersArgs {
	args := &FindProviderCarriersArgs{}
	if location == nil || location.ConnectLocationId == nil {
		return args
	}
	id := location.ConnectLocationId
	switch {
	case id.BestAvailable || id.ClientId != nil:
	case id.LocationGroupId != nil:
		args.LocationGroupId = cloneId(id.LocationGroupId)
	case id.LocationId != nil:
		args.LocationId = cloneId(id.LocationId)
	}
	return args
}

// Lists the mobile carriers for the Carrier row. A nil args asks for best
// available.
func (self *Api) FindProviderCarriers(args *FindProviderCarriersArgs, callback FindProviderCarriersCallback) {
	if args == nil {
		args = &FindProviderCarriersArgs{}
	}
	go connect.HandleError(func() {
		result, err := connect.HttpPostWithRawFunction(
			self.ctx,
			self.getHttpPostRaw(),
			fmt.Sprintf("%s/network/find-provider-carriers", self.apiUrl),
			args,
			self.GetByJwt(),
			&FindProviderCarriersResult{},
			connect.NewNoopApiCallback[*FindProviderCarriersResult](),
		)
		if err == nil && result != nil && result.Carriers == nil {
			result.Carriers = NewProviderCarrierList()
		}
		if callback != nil {
			callback.Result(result, err)
		}
	})
}

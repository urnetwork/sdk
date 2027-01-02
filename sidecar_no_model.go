//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_no_model.go -- what a person without a model reads, in the picker and
// where the composer of a new session names its model: why URnetwork offers them
// none, and what gives them one. It is a state and no error, so no page shows an
// error's words beside it.

import (
	"github.com/urnetwork/sidecar"
)

// Why URnetwork offers this person no model (SidecarNoModel.WhyId). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// it has none for anybody yet
	SidecarNoModelNoneYet = "none_yet"
	// it has, and the network's rules leave none
	SidecarNoModelNetworkRules = "network_rules"
	// it has, and the person's own settings leave none
	SidecarNoModelOwnSettings = "own_settings"
	// this device couldn't read what it has
	SidecarNoModelUnread = "unread"
)

// What gives the person a model (SidecarNoModelWay.WayId).
const (
	// download the model that fits this device
	SidecarNoModelWayDownload = "download"
	// connect a plan or a provider key of their own
	SidecarNoModelWayPlans = "plans"
	// run the work on another of their computers
	SidecarNoModelWayComputer = "computer"
)

// One way to a model.
type SidecarNoModelWay struct {
	// a SidecarNoModelWay* value
	WayId string `json:"way_id"`
	// the model to download, by what Download takes and by its title, "" for
	// another way
	Model     string `json:"model"`
	ModelName string `json:"model_name"`
	// what it takes on this device, as in SidecarModelLocal
	ByteCount int64 `json:"byte_count"`
	// a part of it is on this device already
	Started bool `json:"started"`
}

type SidecarNoModelWayList struct {
	exportedList[*SidecarNoModelWay]
}

func NewSidecarNoModelWayList() *SidecarNoModelWayList {
	return &SidecarNoModelWayList{exportedList: *newExportedList[*SidecarNoModelWay]()}
}

// The state of a person who has no model.
type SidecarNoModel struct {
	// a SidecarNoModel* value
	WhyId string `json:"why_id"`
	// in the order to show them: only what this device can offer now, so there may
	// be none
	Ways *SidecarNoModelWayList `json:"ways"`
}

// The state as the core tells it, nil for a person who has a model.
func sidecarNoModelOf(listing *sidecar.InferModelsListing) *SidecarNoModel {
	if listing == nil || listing.NoModel == nil {
		return nil
	}
	state := &SidecarNoModel{WhyId: SidecarNoModelUnread, Ways: NewSidecarNoModelWayList()}
	switch why := listing.NoModel; {
	case why.Why == sidecar.InferNoModelNoneYet:
		state.WhyId = SidecarNoModelNoneYet
	case why.Why == sidecar.InferNoModelRules && why.Rules == sidecar.InferNoModelRulesPerson:
		state.WhyId = SidecarNoModelOwnSettings
	case why.Why == sidecar.InferNoModelRules:
		state.WhyId = SidecarNoModelNetworkRules
	}
	for _, way := range listing.NoModel.Ways {
		if way == nil {
			continue
		}
		switch way.Way {
		case sidecar.InferNoModelWayDownload:
			if way.Model == "" {
				continue
			}
			shown := &SidecarNoModelWay{WayId: SidecarNoModelWayDownload, Model: way.Model, ByteCount: sidecarModelByteCount(way.ByteCount, way.PackedByteCount), Started: way.Started}
			for _, entry := range listing.Entries {
				if entry != nil && entry.Name == way.Model {
					shown.ModelName = sidecarModelShownName(entry, way.Model)
				}
			}
			if shown.ModelName == "" {
				shown.ModelName = sidecarModelShownName(nil, way.Model)
			}
			state.Ways.Add(shown)
		case sidecar.InferNoModelWayPlans:
			state.Ways.Add(&SidecarNoModelWay{WayId: SidecarNoModelWayPlans})
		case sidecar.InferNoModelWayComputer:
			state.Ways.Add(&SidecarNoModelWay{WayId: SidecarNoModelWayComputer})
		}
		// a way that this version does not know has no words here
	}
	return state
}

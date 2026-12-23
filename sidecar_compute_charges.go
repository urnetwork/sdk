//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_compute_charges.go -- the balance's activity (DESIGN-UI T7): the
// charges, newest first (sidecar_compute_pages.go).

// A charge of the activity. Names are as this device knows them, "" when it
// can't: say what it is, never an id.
type SidecarComputeChargeRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the UTC day it started in, YYYY-MM-DD, to group by
	Day         string `json:"day"`
	StartMillis int64  `json:"start_millis"`
	// SidecarComputeService*
	Service string `json:"service"`
	// Below 0 for a refund.
	AmountNanoUsd int64  `json:"amount_nano_usd"`
	ModelName     string `json:"model_name"`
	AgentName     string `json:"agent_name"`
	MemberName    string `json:"member_name"`
	EnclaveName   string `json:"enclave_name"`
	ProviderName  string `json:"provider_name"`
	SearchCount   int64  `json:"search_count"`
	// What of the amount ran past a budget, 0 for none, which budget it was, and
	// the model that was asked for when another one served.
	OverrunNanoUsd int64  `json:"overrun_nano_usd"`
	Budget         string `json:"budget"`
	AskedModel     string `json:"asked_model"`
}

func (self *SidecarComputeChargeRow) rowKey() string {
	return self.Key
}

func (self *SidecarComputeChargeRow) rowVersion() *int64 {
	return &self.Version
}

func (self *SidecarComputeChargeRow) rowMillis() int64 {
	return self.StartMillis
}

type SidecarComputeChargeRowList struct {
	exportedList[*SidecarComputeChargeRow]
}

func NewSidecarComputeChargeRowList() *SidecarComputeChargeRowList {
	return &SidecarComputeChargeRowList{exportedList: *newExportedList[*SidecarComputeChargeRow]()}
}

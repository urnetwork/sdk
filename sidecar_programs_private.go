//go:build !ios_extension && (!js || sidecar_page)

// QD-2179 and QD-2203. A paired program reader cannot supply these
// device-only projections, even using null or repeated JSON keys.
package sdk

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
)

// Check before returning the original bytes. Keep unknown nonprivate
// daemon fields intact, including the signed reviewer on each agent.
func sidecarProgramsPairedResult(raw json.RawMessage) (string, error) {
	var fields map[string]json.RawMessage
	if jsonv2.Unmarshal(raw, &fields) != nil || fields == nil {
		return "", errSidecarProgramsRequest
	}
	for _, key := range []string{"delivery_reviewer", "timing_offer"} {
		if _, present := fields[key]; present {
			return "", errSidecarProgramsRequest
		}
	}
	var view struct {
		Schedule *struct {
			Saving json.RawMessage `json:"saved_by_waiting_nano_usd"`
		} `json:"schedule"`
		Approval *struct {
			Schedule *struct {
				Discount json.RawMessage `json:"cheapest_by"`
			} `json:"schedule"`
		} `json:"approval"`
	}
	if json.Unmarshal(raw, &view) != nil || view.Schedule != nil && view.Schedule.Saving != nil ||
		view.Approval != nil && view.Approval.Schedule != nil && view.Approval.Schedule.Discount != nil {
		return "", errSidecarProgramsRequest
	}
	return string(raw), nil
}

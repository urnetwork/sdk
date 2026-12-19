//go:build !ios_extension && !js

// The device warning for a suspended hosted store (§48.11). The server
// selects the billing contacts. A balance read can offer choices only,
// never initiate a checkout or a migration.

package sdk

import (
	"encoding/json"
	"time"

	"github.com/urnetwork/sidecar"
)

// The choices and countdown the app draws. Missing on all other accounts.
type sidecarComputeStorageWarning struct {
	DeleteTimeMs  int64 `json:"delete_time_ms"`
	DaysLeft      int64 `json:"days_left"`
	AddCredit     bool  `json:"add_credit"`
	MoveToIslands bool  `json:"move_to_islands"`
}

// Preserve the daemon's other fields and refusals. Only the authenticated
// deadline forwarded by the core may produce a warning, never a cached view.
func sidecarComputeStorageWarningJson(answer string, now time.Time, current bool) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(answer), &fields); err != nil {
		return "", err
	}
	_, deadlinePresent := fields["storage_delete_time"]
	_, warningPresent := fields["storage_warning"]
	if !deadlinePresent && !warningPresent {
		return answer, nil
	}
	delete(fields, "storage_warning")
	var balance sidecar.ComputeBalance
	if err := json.Unmarshal([]byte(answer), &balance); err != nil {
		return "", err
	}
	deadline := balance.StorageDeleteTime
	if current && fields["refusal"] == nil && balance.State == sidecar.ComputeAccountStateSuspended &&
		balance.MayBuy && deadline != nil && now.Before(*deadline) {
		left := deadline.Sub(now)
		warning := &sidecarComputeStorageWarning{
			DeleteTimeMs:  deadline.UnixMilli(),
			DaysLeft:      int64((left-1)/(24*time.Hour)) + 1,
			AddCredit:     balance.SalesOpen,
			MoveToIslands: true,
		}
		encoded, err := json.Marshal(warning)
		if err != nil {
			return "", err
		}
		fields["storage_warning"] = encoded
	} else {
		delete(fields, "storage_delete_time")
	}
	return sidecarComputeJson(fields, nil)
}

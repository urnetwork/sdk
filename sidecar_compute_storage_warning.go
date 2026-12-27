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

// Whose account a balance read is of: the network with the revisions that move the device's identity in it, and the
// daemon's connection, or on the local core the enrollment's generation.
type sidecarComputeStorageScope struct {
	sidecarComputeSelection
	generation int64
}

// What one answer says of a suspended network's hosted files, and which answer it is.
type sidecarComputeStorageNotice struct {
	scope   sidecarComputeStorageScope
	version uint64
	// Which read it answers; 0 before any.
	read uint64
	// Whether it gives this person the day the files are deleted.
	due bool
}

// Keeps what answer, to a read of scope, says of the hosted files, unless a newer answer is kept: one at a higher
// version, or at the same version to a read sent later, since billing permissions change without a version. A refusal
// says nothing of them.
func (self *SidecarCompute) observeStorage(scope sidecarComputeStorageScope, read uint64, answer string) {
	reply := &struct {
		sidecar.ComputeBalance
		Refusal *sidecarComputeRefusal `json:"refusal"`
	}{}
	if json.Unmarshal([]byte(answer), reply) != nil || reply.Refusal != nil {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	kept := self.storageNotice
	if read < kept.read && (scope != kept.scope || reply.Version <= kept.version) || scope == kept.scope && reply.Version < kept.version {
		return
	}
	self.storageNotice = sidecarComputeStorageNotice{scope: scope, version: reply.Version, read: read, due: reply.StorageDeleteTime != nil}
}

// Whether the newest answer gives this person the day the hosted files are deleted: an answer from before a payment or
// a change of role must not offer it again. A read that still waits for its answer, or that got none, takes nothing
// back, so of two screens that read at the same moment both say the day.
func (self *SidecarCompute) storageDueWithLock(scope sidecarComputeStorageScope) bool {
	return self.storageNotice.scope == scope && self.storageNotice.due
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

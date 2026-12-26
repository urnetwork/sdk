//go:build !ios_extension && !js

// T18 uses the same standing review and the same person-only filing
// through a local Sidecar and through the selected network's daemon.
package sdk

import (
	"encoding/json"

	"github.com/urnetwork/sidecar"
)

// The local scheduling component or the network-scoped control backend.
func (self *SidecarPrograms) scheduleBackend() (*sidecar.ProgramSchedules, sidecarBackend, error) {
	switch {
	case self.args.local != nil:
		schedules, err := self.args.local.ProgramSchedules()
		return schedules, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarProgramsNoCore
}

// Preview the person's ProgramPageScheduleRequest JSON. The returned
// ProgramPageScheduleReview contains the exact approval, including model
// disclosures, capped budgets, the review id and its expiry. No filing.
func (self *SidecarPrograms) ReviewSchedule(programId string, scheduleJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return "", err
		}
		draft, err := sidecar.ParseProgramScheduleDraft([]byte(scheduleJson))
		if err != nil {
			return "", errSidecarProgramsRequest
		}
		schedules, remote, err := self.scheduleBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			if draft.CheapestBy {
				return "", errSidecarProgramsRequest
			}
			var result json.RawMessage
			params := &sidecar.DaemonProgramScheduleReviewParams{Network: sidecarSupportNetwork(remote), Program: id.String(), Schedule: draft}
			if err := remote.call(self.ctx(), sidecar.DaemonMethodProgramScheduleReview, params, true, &result); err != nil {
				return "", err
			}
			return sidecarProgramsPairedResult(result)
		}
		return schedules.ReviewForDeviceJSON(self.ctx(), id, draft)
	})
}

// Submit the reviewed terms to the person's approval gate. Returns
// ProgramPageScheduleFiled JSON. Retry the same handle while pending.
func (self *SidecarPrograms) Schedule(reviewId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if reviewId == "" {
			return "", errSidecarProgramsRequest
		}
		schedules, remote, err := self.scheduleBackend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			var result json.RawMessage
			params := &sidecar.DaemonProgramScheduleParams{Network: sidecarSupportNetwork(remote), Review: reviewId}
			// it may wait for a key to reach the daemon's log, and goes on without the app: a person told that it failed
			// would review the schedule anew, whose request is another one to approve
			if err := sidecarConfigSaveApart(self.ctx(), remote, sidecar.DaemonMethodProgramSchedule, params, &result); err != nil {
				return "", err
			}
			return string(result), nil
		}
		return sidecarProgramsJson(schedules.Schedule(self.ctx(), reviewId))
	})
}

// Turn off the selected program's schedule without deleting its history.
func (self *SidecarPrograms) Unschedule(programId string) error {
	return traceWithError(func() error {
		id, err := sidecarProgramsId(programId)
		if err != nil {
			return err
		}
		schedules, remote, err := self.scheduleBackend()
		if err != nil {
			return err
		}
		if remote != nil {
			params := &sidecar.DaemonProgramUnscheduleParams{Network: sidecarSupportNetwork(remote), Program: id.String()}
			return remote.call(self.ctx(), sidecar.DaemonMethodProgramUnschedule, params, true, &sidecar.ProgramUnscheduleResult{})
		}
		_, err = schedules.Unschedule(self.ctx(), id)
		return err
	})
}

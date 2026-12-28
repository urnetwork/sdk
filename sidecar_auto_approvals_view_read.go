//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_auto_approvals_view_read.go -- what was approved automatically, as Automatic approvals lists it on an app's
// device and on ur.io's page, and where the check stands.

import (
	"github.com/urnetwork/sidecar"
)

// What each request was, by the core's name of its action.
var sidecarAutoApprovalKinds = map[string]string{
	"fetch_unlisted_url": SidecarAutoApprovalKindAddress,
	"tainted_send":       SidecarAutoApprovalKindEnclave,
	"calendar_write":     SidecarAutoApprovalKindCalendar,
	"service_write":      SidecarAutoApprovalKindService,
	"support_send":       SidecarAutoApprovalKindSupport,
}

// The check as the core says it.
func sidecarSafetyCheckOf(check *sidecar.SafetyCheck) sidecarSafetyCheck {
	return sidecarSafetyCheck{state: SidecarSafetyCheckState{
		StateId:       string(check.State),
		ReasonId:      string(check.Reason),
		ByteCount:     check.ByteCount,
		DoneByteCount: check.DoneByteCount,
		ModelName:     sidecarShownText(check.Model),
		PublisherName: sidecarShownText(check.Publisher),
		LicenseName:   sidecarShownText(check.License),
	}}
}

// What the check approved and what it left to the person, as the history lists it, with the names of the devices it ran on.
func sidecarAutoApprovalRows(history *sidecar.SafetyHistory, names map[sidecar.Id]string) []*SidecarAutoApprovalRow {
	rows := make([]*SidecarAutoApprovalRow, 0, len(history.Items))
	for _, item := range history.Items {
		if item == nil || item.Note == nil {
			continue
		}
		row := &SidecarAutoApprovalRow{
			Key:                  item.ApprovalId.String(),
			OutcomeId:            SidecarAutoApprovalApproved,
			KindId:               sidecarAutoApprovalKinds[item.Kind],
			PlaceText:            sidecarShownText(item.Place),
			Reasons:              sidecarApprovalNotesShown(sidecarApprovalNotesOf(item.Notes, nil), names),
			MarkedAtMillis:       item.MarkedMillis,
			ActionId:             item.Kind,
			AtMillis:             item.TimeMillis,
			DeviceId:             item.Note.DeviceId.String(),
			DeviceName:           names[item.Note.DeviceId],
			ModelText:            sidecarShownText(item.Note.Model),
			ScoreBasisPoints:     int64(item.Note.ScoreBasisPoints),
			ThresholdBasisPoints: int64(item.Note.ThresholdBasisPoints),
			InputCount:           int64(len(item.Inputs)),
			ReviewText:           item.Review,
			VerdictHeld:          item.Verdict == "held",
		}
		if item.Asked {
			row.OutcomeId = SidecarAutoApprovalAsked
		}
		// a mark needs the request, which says the run and the place
		row.CanMark = !item.Asked && item.Kind != "" && item.MarkedMillis == 0
		if item.RunId != nil {
			row.RunId = item.RunId.String()
		}
		for _, input := range item.Inputs {
			if input != nil && input.Opens {
				row.OpensCount += 1
			}
		}
		rows = append(rows, row)
	}
	return rows
}

//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_auto_approvals_view_read.go -- what was approved automatically, as Automatic approvals lists it on an app's
// device and on ur.io's page.

import (
	"github.com/urnetwork/sidecar"
)

// What the check approved, as the history lists it, with the names of the devices it ran on.
func sidecarAutoApprovalRows(history *sidecar.SafetyHistory, names map[sidecar.Id]string) []*SidecarAutoApprovalRow {
	rows := make([]*SidecarAutoApprovalRow, 0, len(history.Items))
	for _, item := range history.Items {
		if item == nil || item.Note == nil {
			continue
		}
		row := &SidecarAutoApprovalRow{
			Key:                  item.ApprovalId.String(),
			OutcomeId:            SidecarAutoApprovalApproved,
			Reasons:              NewSidecarApprovalNoteList(),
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

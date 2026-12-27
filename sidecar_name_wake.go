//go:build !ios_extension && !sidecar_page

package sdk

// What a woken phone tells its person about their network's name (DESIGN-NAMES.md S8): the wake host asks once a wake
// (sidecar_app_host_wake_phone.go, sidecarAppWaiting.nameIds) and shows a notice of kind network_name for each id it
// never told. A notice says that there is news, and not which name or whose claim: a push and a lock screen are read by
// others too. Its tap opens the page Name.

import (
	"context"
)

// The kind of the notices about the network's name, SidecarWakeNotice.KindId.
const SidecarWakeNoticeNetworkName = "network_name"

// What there is to know about the network's name now, each under an id that changes as it does: a claim against it, by
// its state; a name that went; the network's own claim once it ended; and a case that waits for this side's answer or
// was decided. Empty for nothing, and for a member who doesn't decide about the name. An error is no answer, which ends
// no notice.
func (self *Api) sidecarNameNoticeIds(ctx context.Context) ([]string, error) {
	status, err := nameApiGet(ctx, self, nameRouteStatus, &nameApiStatus{})
	if err != nil {
		return nil, err
	}
	if status.Error != nil {
		if status.Error.Code == SidecarNameErrorUnavailable || status.Error.Code == SidecarNameErrorNotAllowed {
			return []string{}, nil
		}
		return nil, status.Error
	}
	return sidecarNameNoticeIdsOf(status), nil
}

func sidecarNameNoticeIdsOf(status *nameApiStatus) []string {
	ids := []string{}
	if !status.CanAct {
		return ids
	}
	if notice := status.Notice; notice != nil {
		ids = append(ids, "notice:"+notice.ClaimId+":"+notice.State)
	}
	if claim := status.Claim; claim != nil && claim.EndMs != 0 {
		ids = append(ids, "claim:"+claim.ClaimId+":"+claim.State)
	}
	for _, nameCase := range status.Cases {
		if nameCase.State == SidecarNameCaseDecided || nameCase.AnswerByMs != 0 {
			ids = append(ids, "case:"+nameCase.CaseId+":"+nameCase.State)
		}
	}
	return ids
}

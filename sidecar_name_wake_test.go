//go:build !ios_extension && !sidecar_page && !js && !ios && !android

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// A woken phone tells of a claim against the name, of the own claim's end, and of a case that waits for the person or is
// decided, each once a state. It tells a member who decides nothing about the name nothing, and no id holds a name.
func TestSidecarNameNoticeIds(t *testing.T) {
	status := &nameApiStatus{
		CanAct: true,
		Notice: &nameApiClaim{ClaimId: "claim-1", Name: "ravenwood", State: SidecarNameClaimWaiting},
		Claim:  &nameApiClaim{ClaimId: "claim-2", Name: "quiet-heron", State: SidecarNameClaimWaiting},
		Cases: []*nameApiCaseRow{
			{CaseId: "case-1", Name: "ravenwood", State: "answering", AnswerByMs: 5},
			{CaseId: "case-2", Name: "ravenwood", State: SidecarNameCaseDecided},
			{CaseId: "case-3", Name: "ravenwood", State: "deciding"},
		},
	}
	connect.AssertEqual(t, sidecarNameNoticeIdsOf(status), []string{"notice:claim-1:waiting", "case:case-1:answering", "case:case-2:decided"})
	status.Claim.State, status.Claim.EndMs = SidecarNameClaimLapsed, 9
	status.Notice.State = SidecarNameClaimMoved
	connect.AssertEqual(t, sidecarNameNoticeIdsOf(status), []string{"notice:claim-1:moved", "claim:claim-2:lapsed", "case:case-1:answering", "case:case-2:decided"})
	status.CanAct = false
	connect.AssertEqual(t, sidecarNameNoticeIdsOf(status), []string{})
}

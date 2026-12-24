//go:build !ios_extension && !sidecar_http && !js

// The local Pending Approvals review. The native handle keeps the opening app sign-in, the member's verified
// enrollment, the exact presentation and its source provenance together for the lifetime of the review.

package sdk

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

var (
	// An actor, enrollment, or completed source changed before its pending cards could be shown.
	errSidecarPendingApprovalsChanged = errors.New("the pending approvals review changed")
	// The expected actor has no approval-capable native enrollment.
	errSidecarPendingApprovalsUnavailable = errors.New("the pending approvals review is unavailable")
)

// One native pending-approvals review, safe for concurrent readers.
type sidecarPendingApprovalsReview struct {
	signIn  *sidecarDisclosureSignIn
	pending *sidecar.MemberPendingApprovals
	// where the daemon holds the review
	remote  *sidecarRemoteReview
	encoded string
}

// Opens the pending-approvals review for the signed-in member and network. It reads the verified authority
// inventory and reports coverage for record and directory. The caller supplies its opening Api explicitly.
// A stale app sign-in or native enrollment returns an error and no handle.
func (self *Sidecar) getPendingForMemberWithApi(api *Api, expectedNetworkId string, expectedMemberId string) (*sidecarPendingApprovalsReview, error) {
	return traceWithReturnError(func() (*sidecarPendingApprovalsReview, error) {
		networkId, networkErr := sidecar.ParseId(expectedNetworkId)
		memberId, memberErr := sidecar.ParseId(expectedMemberId)
		if self == nil || networkErr != nil || memberErr != nil || networkId == (sidecar.Id{}) || memberId == (sidecar.Id{}) {
			return nil, errSidecarPendingApprovalsUnavailable
		}
		if !self.stateLock.TryLock() {
			return nil, errSidecarPendingApprovalsChanged
		}
		local, remote, settings, closed := self.local, self.remote, self.approvalsSettings, self.closed
		self.stateLock.Unlock()
		if closed || local == nil && remote == nil {
			return nil, errSidecarPendingApprovalsUnavailable
		}
		signIn := captureSidecarDisclosureSignIn(self, local, api, networkId, memberId)
		if signIn == nil {
			return nil, errSidecarPendingApprovalsChanged
		}
		if settings == nil {
			settings = defaultSidecarApprovalsSettings()
		}
		callCtx, stop := signIn.callContext()
		defer stop()
		ctx, cancel := context.WithTimeout(callCtx, settings.ReadTimeout)
		defer cancel()
		if signIn.store != nil {
			stopStore := context.AfterFunc(signIn.store.ctx, cancel)
			defer stopStore()
		}
		if signIn.daemon != nil {
			return openSidecarRemotePendingApprovals(ctx, signIn)
		}
		scope, err := local.CaptureMemberTeamScope(ctx, memberId)
		if !signIn.current() {
			return nil, errSidecarPendingApprovalsChanged
		}
		if err != nil || scope.NetworkId() != networkId {
			return nil, sidecarFixedError(errSidecarPendingApprovalsUnavailable, err)
		}
		pending, err := scope.ReadPendingApprovals(ctx, signIn.current)
		if errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
			return nil, errSidecarPendingApprovalsChanged
		}
		if err != nil {
			return nil, sidecarFixedError(errSidecarPendingApprovalsUnavailable, err)
		}
		review := &sidecarPendingApprovalsReview{signIn: signIn, pending: pending}
		review.encoded, err = encodeSidecarPendingApprovals(ctx, review.current, sidecarPendingApprovalsPresentationOf(pending))
		if err != nil {
			return nil, err
		}
		return review, nil
	})
}

// The original authority, record, and directory presentations as JSON. Each group has a status of complete,
// unavailable, or not_applicable, and an items array. A complete source describes its verified local inventory.
// Rows may report details_status unavailable. For cleanup, the affected workers need their own review.
// Decisions describe the displayed row's eligibility. The review signs nothing.
func (self *sidecarPendingApprovalsReview) json() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if self != nil && self.remote != nil {
			ctx, cancel := self.signIn.callContext()
			defer cancel()
			if err := self.remote.current(ctx, errSidecarPendingApprovalsChanged); err != nil {
				return "", err
			}
			return self.encoded, nil
		}
		if !self.current() {
			return "", errSidecarPendingApprovalsChanged
		}
		return self.encoded, nil
	})
}

// Opens the review in the daemon, whose cards take the same presentation as the app's own core's.
func openSidecarRemotePendingApprovals(ctx context.Context, signIn *sidecarDisclosureSignIn) (*sidecarPendingApprovalsReview, error) {
	reply := &sidecar.MemberReviewPendingReply{}
	opened, err := openSidecarRemoteReview(ctx, signIn, sidecar.DaemonMethodMemberReviewPending, &sidecar.MemberReviewOpenParams{}, reply)
	if errors.Is(err, errSidecarDisclosureSignInChanged) || errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		return nil, errSidecarPendingApprovalsChanged
	}
	if errors.Is(err, errSidecarRemoteNoMethod) || err != nil && !sidecarRemoteRefused(err) {
		return nil, err
	}
	if err != nil {
		return nil, sidecarFixedError(errSidecarPendingApprovalsUnavailable, err)
	}
	opened.reviewId = reply.Review
	encoded, err := encodeSidecarPendingApprovals(ctx, signIn.current, sidecarPendingApprovalsPresentationOf(&sidecar.MemberPendingApprovals{
		Authority: reply.Authority, AuthorityStatus: reply.AuthorityStatus, RecordStatus: reply.RecordStatus, DirectoryStatus: reply.DirectoryStatus,
	}))
	if err != nil {
		return nil, err
	}
	return &sidecarPendingApprovalsReview{signIn: signIn, remote: opened, encoded: encoded}, nil
}

// Checks the source under the original API, backing store and SDK owner binding at publication.
func (self *sidecarPendingApprovalsReview) current() bool {
	return self != nil && self.signIn != nil && self.signIn.withCurrent(func() error {
		if !self.pending.Current() {
			return errSidecarPendingApprovalsChanged
		}
		return nil
	}) == nil
}

// Checks the captured review after encoding has produced bytes.
func encodeSidecarPendingApprovals(ctx context.Context, current func() bool, presentation any) (string, error) {
	encoded, err := json.Marshal(presentation)
	if err != nil {
		return "", errSidecarPendingApprovalsUnavailable
	}
	if ctx.Err() != nil || !current() {
		return "", errSidecarPendingApprovalsChanged
	}
	return string(encoded), nil
}

// The displayed rows and coverage of one source. Indexes only name rows within their source and native review.
type sidecarPendingApprovalSource struct {
	Status sidecar.MemberPendingApprovalStatus `json:"status"`
	Items  []*sidecarPendingApprovalCard       `json:"items"`
}

// An authority card and the availability of its reviewed details.
type sidecarPendingApprovalCard struct {
	*SidecarApprovalItem
	Position      uint64                              `json:"position,omitempty"`
	DetailsStatus sidecar.MemberPendingApprovalStatus `json:"details_status,omitempty"`
}

// A pending inventory reports coverage independently for each source.
type sidecarPendingApprovalsPresentation struct {
	Authority sidecarPendingApprovalSource `json:"authority"`
	Record    sidecarPendingApprovalSource `json:"record"`
	Directory sidecarPendingApprovalSource `json:"directory"`
}

// Builds the three source groups without exposing the authority record or any sign-in data.
func sidecarPendingApprovalsPresentationOf(pending *sidecar.MemberPendingApprovals) *sidecarPendingApprovalsPresentation {
	answer := &sidecarPendingApprovalsPresentation{
		Authority: sidecarPendingApprovalSource{Status: pending.AuthorityStatus, Items: make([]*sidecarPendingApprovalCard, 0, len(pending.Authority))},
		Record:    sidecarPendingApprovalSource{Status: pending.RecordStatus, Items: []*sidecarPendingApprovalCard{}},
		Directory: sidecarPendingApprovalSource{Status: pending.DirectoryStatus, Items: []*sidecarPendingApprovalCard{}},
	}
	for _, row := range pending.Authority {
		item := &SidecarApprovalItem{
			ApprovalId:   newId([16]byte(row.ApprovalId)),
			Kind:         sidecarApprovalKindOfCore(row.Kind),
			SidecarId:    sidecarIdOf(row.SidecarId),
			MemberId:     sidecarIdOf(row.MemberId),
			ProposalId:   sidecarBytesOf(row.ProposalId),
			RaisedMillis: sidecarMillisOf(row.RaisedAt),
			SafetyNumber: row.SafetyNumber,
			Decisions:    newSidecarDecisionList(row.Decisions),
		}
		card := &sidecarPendingApprovalCard{SidecarApprovalItem: item, Position: row.Position}
		if row.Kind == sidecar.SidecarApprovalCleanup ||
			((row.Kind == sidecar.SidecarApprovalAdmission || row.Kind == sidecar.SidecarApprovalAdmissionAlarm) && row.SafetyNumber == "") {
			card.DetailsStatus = sidecar.MemberPendingApprovalUnavailable
		}
		answer.Authority.Items = append(answer.Authority.Items, card)
	}
	return answer
}

// SidecarPendingApprovalsReview holds the pending authority inventory on the app sign-in that opened it.
type SidecarPendingApprovalsReview struct {
	review *sidecarPendingApprovalsReview
}

// GetPendingForMemberWithApi opens the authority inventory for the expected network and member's local enrollment.
// It uses the app's opening signed-in API.
func (self *Sidecar) GetPendingForMemberWithApi(api *Api, expectedNetworkId string, expectedMemberId string) (*SidecarPendingApprovalsReview, error) {
	review, err := self.getPendingForMemberWithApi(api, expectedNetworkId, expectedMemberId)
	if err != nil {
		return nil, err
	}
	return &SidecarPendingApprovalsReview{review: review}, nil
}

// Json returns the authority cards and independent coverage for authority, record and directory.
// Each group's status is complete, unavailable, or not_applicable. Decisions describe eligibility on the shown card.
func (self *SidecarPendingApprovalsReview) Json() (string, error) {
	if self == nil {
		return "", errSidecarPendingApprovalsChanged
	}
	return self.review.json()
}

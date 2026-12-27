//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_team_view_source_core.go -- what the Team screens' source takes from this device: the roles that its config
// signs, whether it has a connection, and the devices that wait for its approval. A browser's build has none of it
// (sidecar_team_page_js.go).

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func newSidecarTeamViewSource(owner *Sidecar, api *Api) *sidecarTeamCoreSource {
	return &sidecarTeamCoreSource{
		owner:    owner,
		api:      api,
		team:     owner.Team(),
		settings: defaultSidecarTeamSourceSettings(),
	}
}

// Whether this device reads the network's config.
func (self *sidecarTeamCoreSource) readsConfig() bool {
	_, local := self.team.core.(*sidecarTeamLocalCore)
	return local
}

// Whether what needs this device's signature is done elsewhere: never on a member device, whose core or daemon signs.
func (self *sidecarTeamCoreSource) signsNothing() bool {
	return false
}

// A page of the people, bound to the member's signed scope where this device reads the config, else to the sign-in.
func (self *sidecarTeamCoreSource) membersFor(ctx context.Context, memberId string, requestJson string) (string, error) {
	if self.readsConfig() {
		return self.team.membersForMemberWithApi(ctx, self.api, memberId, requestJson)
	}
	return self.team.members(ctx, requestJson, &memberId)
}

// An invitation from the member, bound as membersFor is.
func (self *sidecarTeamCoreSource) inviteFor(memberId string, requestJson string) (string, error) {
	if self.readsConfig() {
		return self.team.InviteForMemberWithApi(self.api, memberId, requestJson)
	}
	return self.team.InviteForMember(memberId, requestJson)
}

// Erases what this device kept of an invite that the server ended.
func (self *sidecarTeamCoreSource) forgetInvite(ctx context.Context, inviteId *Id) {
	_ = self.team.core.forgetInvite(ctx, sidecar.Id(inviteId.id))
}

// Whether this device's sidecar knows it has no connection.
func (self *sidecarTeamCoreSource) offline() bool {
	local, remote := self.owner.backends()
	switch {
	case local != nil:
		return local.Status().State == sidecar.SidecarStateOffline
	case remote != nil:
		state, _ := remote.state()
		return state == sidecarRemoteStateOffline
	}
	return false
}

// See sidecarTeamOverviewSource. The check itself waits for a lock another call
// holds, so a no is a no.
func (self *sidecarTeamCoreSource) owns(ctx context.Context, target sidecarTeamTarget) error {
	credential := sidecarTeamCredentialOf(self.api.networkCredential())
	if credential.networkName != target.networkName ||
		!self.team.IsOwnerForMemberWithApi(self.api, target.networkId, target.memberId) {
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	return ctx.Err()
}

// See sidecarTeamOverviewSource: the admissions among what waits for this device.
func (self *sidecarTeamCoreSource) listenWaiting(waiting func(count int64)) Sub {
	return sidecarAdmissionsWaiting(self.owner, waiting)
}

type sidecarTeamAdmissionsListener func(pending *SidecarApprovalList)

func (self sidecarTeamAdmissionsListener) ApprovalsChanged(pending *SidecarApprovalList) {
	self(pending)
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) listenAdmissions(changed func(admissions []sidecarTeamAdmission)) Sub {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return newSub(func() {})
	}
	return approvals.AddPendingListener(sidecarTeamAdmissionsListener(func(pending *SidecarApprovalList) {
		changed(self.admissionsOf(pending))
	}))
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) admissions(ctx context.Context) ([]sidecarTeamAdmission, error) {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return nil, &sidecarTeamError{code: sidecarTeamCodeClosed}
	}
	pending := approvals.GetPending()
	if pending == nil {
		return nil, &sidecarTeamError{code: SidecarTeamErrorFailed}
	}
	return self.admissionsOf(pending), nil
}

// The admissions of pending, each with its member's address where the Team lists
// it.
func (self *sidecarTeamCoreSource) admissionsOf(pending *SidecarApprovalList) []sidecarTeamAdmission {
	state := self.team.viewStateOf(self.api)
	networkCredential := self.api.networkCredential()
	if networkCredential == "" {
		// a computer keeps the account's sign-in for the session alone, and this device's own token names the same person
		networkCredential = self.api.GetByJwt()
	}
	// in a network of the person's own their user_id is their member_id
	memberId, signedIn := sidecar.SidecarTokenMemberId(networkCredential)
	personal := sidecarTeamCredentialOf(networkCredential).memberId == nil
	admissions := []sidecarTeamAdmission{}
	for _, item := range pending.getAll() {
		if item.Kind != SidecarApprovalKindAdmission || item.ApprovalId == nil || item.SidecarId == nil || item.MemberId == nil {
			continue
		}
		decisions := []string{}
		if item.Decisions != nil {
			decisions = item.Decisions.getAll()
		}
		admission := sidecarTeamAdmission{
			id:               item.ApprovalId.String(),
			sidecarId:        item.SidecarId.String(),
			memberId:         item.MemberId.String(),
			mine:             signedIn && sidecar.Id(item.MemberId.id) == memberId,
			personal:         signedIn && personal,
			raisedMillis:     item.RaisedMillis,
			safetyNumber:     item.SafetyNumber,
			signatureCount:   int64(item.SignatureCount),
			signaturesNeeded: int64(item.SignaturesNeeded),
			approvable:       slices.Contains(decisions, SidecarDecisionApprove),
			// an item that can't be let in yet, or by this device, offers no decision either
			signed:  len(decisions) == 0 && item.RefusalId == "",
			refusal: item.RefusalId,
		}
		if item.Browser {
			note := sidecar.ApprovalBrowserMeaning()
			admission.browserNoteId, admission.browserNoteText = note.Id, note.Text
		}
		admission.signsOut = sidecarTeamSignsOutText(item.signsOut)
		if invite := item.Invite; invite != nil && invite.InviteId != nil {
			admission.inviteId, admission.inviteEmail = invite.InviteId.String(), invite.Email
			admission.inviteExpireMillis, admission.inviteStands = invite.ExpireMillis, invite.MemberStands
			admission.inviteRole, admission.inviteGives = invite.Role, invite.AdmitRole
		}
		if state != nil {
			for _, member := range state.Members {
				if member.MemberId.id == item.MemberId.id {
					admission.memberEmail = member.Email
				}
			}
		}
		admissions = append(admissions, admission)
	}
	return admissions
}

// See sidecarTeamWaitingSource. It waits for the answer whatever ends meanwhile,
// since what is signed is signed.
func (self *sidecarTeamCoreSource) approve(ctx context.Context, admission *sidecarTeamAdmission) error {
	approvals := self.owner.GetApprovals()
	approvalId, err := ParseId(admission.id)
	if approvals == nil || err != nil {
		return &sidecarTeamError{code: sidecarTeamCodeClosed}
	}
	answered := make(chan error, 1)
	approvals.approveSigningOut(approvalId, admission.signedOut(), connect.NewApiCallback(func(result *SidecarResult, err error) {
		switch {
		case err != nil || result == nil:
			answered <- &sidecarTeamError{code: SidecarTeamErrorUnknown}
		case result.Ok:
			answered <- nil
		case result.Code == SidecarAdmissionChanged, result.Code == SidecarCodeApprovalChanged:
			answered <- &sidecarTeamError{code: SidecarTeamErrorChanged}
		case SidecarUnlockKindOf(result.Code) == SidecarUnlockKindQuiet:
			answered <- &sidecarTeamError{code: sidecarTeamViewNotUnlocked}
		case SidecarUnlockKindOf(result.Code) != SidecarUnlockKindNone:
			// the id says it all
			answered <- &sidecarTeamError{code: result.Code}
		case result.Code != "":
			answered <- &sidecarTeamError{code: result.Code, message: result.Message}
		default:
			answered <- &sidecarTeamError{code: sidecarTeamCodeRefused, message: result.Message}
		}
	}))
	return <-answered
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) refuse(ctx context.Context, sidecarId string) error {
	id, err := ParseId(sidecarId)
	if err != nil {
		return &sidecarTeamError{code: SidecarTeamErrorWaitingGone}
	}
	return sidecarTeamRefuseError(self.team.core.refuseWaiting(ctx, sidecar.Id(id.id)))
}

// Why a waiting device was not refused. An answer that was lost may have refused it, and the list says so.
func sidecarTeamRefuseError(err error) error {
	var refusal *sidecar.SidecarRefuseError
	var status *sidecar.SidecarApiError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &refusal) && slices.Contains([]string{SidecarTeamErrorWaitingSettled, SidecarTeamErrorWaitingGone, SidecarTeamErrorWaitingForbidden}, refusal.Code):
		return &sidecarTeamError{code: refusal.Code}
	case errors.Is(err, errSidecarTeamNoInvites), errors.Is(err, errSidecarTeamNoCore), errors.As(err, &status) && status.Status < http.StatusInternalServerError:
		return &sidecarTeamError{code: SidecarTeamErrorFailed}
	case errors.Is(err, sidecar.ErrSidecarApprovalAuthority):
		return &sidecarTeamError{code: SidecarTeamErrorWaitingForbidden}
	}
	return &sidecarTeamError{code: SidecarTeamErrorUnknown}
}

// See sidecarTeamWaitingSource.
func (self *sidecarTeamCoreSource) admitted(ctx context.Context, sidecarId string) bool {
	approvals := self.owner.GetApprovals()
	if approvals == nil {
		return false
	}
	devices := approvals.GetDevices()
	return devices != nil && slices.ContainsFunc(devices.getAll(), func(device *SidecarDevice) bool {
		return device.SidecarId != nil && device.SidecarId.String() == sidecarId && device.State == SidecarDeviceLive
	})
}

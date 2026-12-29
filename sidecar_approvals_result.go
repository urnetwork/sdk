//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_approvals_result.go -- what the core answers about a device's approvals
// and about a member's devices, as an app's calls and screens name it. The
// app's SidecarApprovals and ur.io's page Worker answer the same.

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"github.com/urnetwork/sidecar"
)

// The prefix of a result's Value while other AdminSet devices' cosigns are due (§18.5), before the proposal's id in
// hex, as `ur approve <proposal_id>` takes it. A format value: apps read it.
const sidecarAuthorityPendingPrefix = "authority_pending:"

// The event kinds after which the pending list may have changed (§5.4's kinds).
var sidecarApprovalEventKinds = []string{
	string(sidecar.SidecarEventState),
	string(sidecar.SidecarEventApprovalPending),
	string(sidecar.SidecarEventAdmissionAlarm),
	string(sidecar.SidecarEventRecoveryRebind),
	string(sidecar.SidecarEventRecoveryWindow),
	string(sidecar.SidecarEventRecoveryUnseen),
	string(sidecar.SidecarEventAdmissionsNearCap),
	string(sidecar.SidecarEventAccessRequest),
	string(sidecar.SidecarEventAccessDecided),
	string(sidecar.SidecarEventPresenceKeys),
	// the line that opens a request can be here now
	string(sidecar.SidecarEventComputePolicyChanged),
}

var (
	// The Sidecar closed, or the call's context ended, before an answer.
	errSidecarApprovalsUnavailable = errors.New("approvals are unavailable: the sidecar closed or the call was cancelled")
	// The requests could not be read in the call's time, so whether the item still waits is not known.
	errSidecarApprovalsUnread = errors.New("the requests could not be read yet: nothing was signed, try again")
	// The call named no item, device, plan or reason it takes.
	errSidecarApprovalsArgument = errors.New("the call names nothing it can act on")
	// This Sidecar decided the item, or is deciding it.
	errSidecarApprovalDecided = errors.New("this item was decided here already")
	// No item of that id waits for this device.
	errSidecarApprovalUnknown = errors.New("no such item waits for this device's decision")
	// The item does not offer that decision to this device now.
	errSidecarApprovalDecision = errors.New("the item does not take that decision from this device")
	// A selection of events outside a calendar write, one naming none, or one past its events (§23.9).
	errSidecarApprovalEvents = errors.New("a selection names at least one event of a calendar write, by its index")
	// An approval of a message whose files the app did not all show.
	errSidecarApprovalFiles = errors.New("show each of the message's files whole before approving it")
	// A daemon from before approvals.decide.begin hosts several networks, and its approvals.decide names none.
	errSidecarApprovalDaemonOld = errors.New("the ur daemon hosts several networks and is too old to be told which one this decision is for: nothing was signed, update ur and try again")
)

var (
	// The app has no presence signer, so another device approves: an act the log covers is not signed here.
	errSidecarPresenceNoSigner = errors.New("this app holds no presence key, so another device approves")
	// The person refused the presence check, or the key failed: SignWithPresence answered "".
	errSidecarPresenceRefused = errors.New("the presence check was refused")
	// SignWithPresence answered something that is no base64 of an encoded WebAuthnEvidence naming a key.
	errSidecarPresenceEvidence = errors.New("the presence key's answer is no WebAuthnEvidence")
)

// An error that says why the person's check did not pass.
type sidecarPresenceFailure interface {
	error
	// a SidecarPresenceKey* value
	presenceId() string
}

// Why the check that ended in err did not pass, a SidecarPresenceKey* value; "" for an error of another kind, and where
// the app's signer does not say.
func sidecarPresenceIdOf(err error) string {
	var failure sidecarPresenceFailure
	if errors.As(err, &failure) {
		return failure.presenceId()
	}
	return ""
}

// The computer was not unlocked for an approval, so nothing was signed.
type sidecarApprovalUnlockError struct {
	// a SidecarUnlock* value
	id string
}

func (self *sidecarApprovalUnlockError) Error() string {
	return "nothing was approved: the computer was not unlocked for it: " + self.id
}

// What a revocation did, as a result names it.
type sidecarRevokeOutcome struct {
	// The SidecarRevoke's position; 0 while a proposal pends or a post's answer is lost.
	position uint64
	// §7.9's proposal_id while k > 1 pends.
	proposalId []byte
	// The statements are signed and kept, and a post's answer was lost: they go again with the same bytes.
	pending bool
	// our servers refused to sign the device's app out: see SidecarOtherDevicesSnapshot.OutcomeStillSignedIn
	stillSignedIn bool
	// what was kept of the device's notes and settings, nil where nothing was to be
	kept *sidecarRevokeKept
}

// The code a refusal carries (the SidecarCode values), "" for none.
func sidecarApprovalsCodeOf(err error) string {
	var revokeErr *sidecar.DeviceRevokeError
	var refusal *sidecarControlError
	var deviceRefusal *sidecarDeviceRefusalError
	var unlock *sidecarApprovalUnlockError
	switch {
	case err == nil:
		return ""
	case errors.As(err, &unlock):
		return unlock.id
	case errors.As(err, &deviceRefusal):
		return deviceRefusal.code
	case errors.As(err, &revokeErr):
		return revokeErr.Code
	case errors.Is(err, errSidecarApprovalsUnavailable), errors.Is(err, errSidecarApprovalsUnread), errors.Is(err, sidecar.ErrSidecarClosed),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, errSidecarRemoteOffline), errors.Is(err, errSidecarRemoteClosed),
		errors.Is(err, sidecar.ErrSidecarActNoAuthority), errors.Is(err, sidecar.ErrSidecarNoIdentity),
		errors.Is(err, sidecar.ErrApprovalNeedsServer):
		return SidecarCodeUnavailable
	case errors.Is(err, sidecar.ErrSidecarDevicesPrecondition):
		return SidecarCodeFailedPrecondition
	case errors.Is(err, errSidecarApprovalsArgument), errors.Is(err, sidecar.ErrSidecarRevokeReason),
		errors.Is(err, sidecar.ErrSidecarRevokeKey), errors.Is(err, errSidecarApprovalEvents),
		errors.Is(err, sidecar.ErrApprovalSelected), errors.Is(err, errSidecarApprovalFiles),
		errors.Is(err, sidecar.ErrConfigClientNameInvalid), errors.Is(err, sidecar.ErrConfigClientNameReserved),
		errors.Is(err, sidecar.ErrConfigDeviceNameUnknown):
		return SidecarCodeInvalidArgument
	case errors.Is(err, sidecar.ErrSidecarActPresence), errors.Is(err, errSidecarPresenceNoSigner),
		errors.Is(err, errSidecarPresenceRefused), errors.Is(err, errSidecarPresenceEvidence):
		return SidecarCodeRevokeCancelled
	case errors.Is(err, sidecar.ErrSidecarActRefused):
		return SidecarCodeRevokeRefused
	case errors.Is(err, errSidecarApprovalDecided), errors.Is(err, sidecar.ErrSidecarApprovalAnswered):
		return SidecarCodeApprovalDecided
	case errors.Is(err, errSidecarApprovalUnknown), errors.Is(err, sidecar.ErrSidecarApprovalUnknown),
		errors.Is(err, sidecar.ErrDirectoryRequestDecided), errors.Is(err, sidecar.ErrSidecarRevokeProposalUnknown):
		return SidecarCodeApprovalUnknown
	case errors.Is(err, sidecar.ErrApprovalNotShown), errors.Is(err, sidecar.ErrSidecarSignsOutChanged), errors.Is(err, sidecar.ErrApprovalUnshown),
		errors.Is(err, sidecar.ErrApprovalDetailSealed), errors.Is(err, sidecar.ErrApprovalListenName):
		return SidecarCodeApprovalChanged
	case errors.Is(err, sidecar.ErrApprovalRetired):
		return SidecarCodeApprovalRetired
	case sidecar.SidecarAdmissionRefusalId(err) != "":
		return sidecarAdmissionReasonOf(sidecar.SidecarAdmissionRefusalId(err))
	case errors.Is(err, errSidecarApprovalDecision), errors.Is(err, sidecar.ErrSidecarApprovalDecision),
		errors.Is(err, sidecar.ErrSidecarApprovalNotEligible), errors.Is(err, sidecar.ErrApprovalOwnRequest),
		errors.Is(err, sidecar.ErrDirectoryDecideNotEligible), errors.Is(err, sidecar.ErrDirectoryReadOnly),
		errors.Is(err, sidecar.ErrServiceSettingsSigner):
		return SidecarCodeApprovalNotEligible
	case errors.Is(err, sidecar.ErrSidecarApprovalAuthority):
		return SidecarCodeApprovalAuthority
	case errors.As(err, &refusal):
		return sidecarApprovalsRemoteCodeOf(refusal)
	}
	return SidecarCodeApprovalRefused
}

// The code of a daemon's refusal, which carries its handler's text and the daemon's own codes: FAILED_PRECONDITION by
// code or by the core's text, a REVOKE_ code or the core's approval errors by their text, else refused.
func sidecarApprovalsRemoteCodeOf(refusal *sidecarControlError) string {
	message := refusal.Message
	// why a device isn't let in says more than that the act's precondition fails
	if reason := sidecarAdmissionReasonOf(sidecar.SidecarAdmissionRefusalIdOfText(message)); reason != "" {
		return reason
	}
	if refusal.Code == sidecarControlCodeFailedPrecondition || strings.HasPrefix(message, SidecarCodeFailedPrecondition) {
		return SidecarCodeFailedPrecondition
	}
	for _, code := range sidecarRevokeCodes {
		if strings.Contains(message, code) {
			return code
		}
	}
	texts := []struct {
		err  error
		code string
	}{
		{sidecar.ErrSidecarApprovalAnswered, SidecarCodeApprovalDecided},
		{sidecar.ErrSidecarApprovalUnknown, SidecarCodeApprovalUnknown},
		{sidecar.ErrApprovalRetired, SidecarCodeApprovalRetired},
		{sidecar.ErrApprovalNotShown, SidecarCodeApprovalChanged},
		{sidecar.ErrSidecarSignsOutChanged, SidecarCodeApprovalChanged},
		{sidecar.ErrApprovalUnshown, SidecarCodeApprovalChanged},
		{sidecar.ErrApprovalDetailSealed, SidecarCodeApprovalChanged},
		{sidecar.ErrApprovalListenName, SidecarCodeApprovalChanged},
		{sidecar.ErrSidecarApprovalDecision, SidecarCodeApprovalNotEligible},
		{sidecar.ErrSidecarApprovalNotEligible, SidecarCodeApprovalNotEligible},
		{sidecar.ErrSidecarApprovalAuthority, SidecarCodeApprovalAuthority},
		{sidecar.ErrSidecarAdmissionAdmin, SidecarCodeApprovalAuthority},
		{sidecar.ErrSidecarActPresence, SidecarCodeRevokeCancelled},
		{sidecar.ErrSidecarActRefused, SidecarCodeRevokeRefused},
		{sidecar.ErrSidecarActNoAuthority, SidecarCodeUnavailable},
		{sidecar.ErrApprovalNeedsServer, SidecarCodeUnavailable},
		{sidecar.ErrConfigClientNameInvalid, SidecarCodeInvalidArgument},
		{sidecar.ErrConfigClientNameReserved, SidecarCodeInvalidArgument},
		{sidecar.ErrConfigDeviceNameUnknown, SidecarCodeInvalidArgument},
		{sidecar.ErrServiceSettingsSigner, SidecarCodeApprovalNotEligible},
	}
	for _, text := range texts {
		if strings.Contains(message, text.err.Error()) {
			return text.code
		}
	}
	return SidecarCodeApprovalRefused
}

// §5.6's REVOKE_ codes, as a daemon's text may name one.
var sidecarRevokeCodes = []string{
	SidecarCodeRevokeSelf,
	SidecarCodeRevokeNotOwn,
	SidecarCodeRevokeNotCapable,
	SidecarCodeRevokeCancelled,
	SidecarCodeRevokeSince,
	SidecarCodeRevokeParksSelf,
	SidecarCodeRevokeStale,
	SidecarCodeRevokeMoving,
	SidecarCodeRevokeLosesFiles,
	SidecarCodeRevokeRefused,
}

// A result for a call that answered value or err: Ok on success, and on statements signed and kept whose post goes
// again (ErrSidecarActPending), which is a decision made; else a refusal with its code. approval_pending:<id> is
// sidecarResultOf's.
func sidecarApprovalsResultOf(value string, err error) *SidecarResult {
	if errors.Is(err, sidecar.ErrSidecarActPending) {
		return &SidecarResult{Ok: true, Value: value, Message: "signed; its post goes again until it lands"}
	}
	result := sidecarResultOf(value, err)
	if err != nil && !strings.HasPrefix(result.Value, sidecarApprovalPendingPrefix) {
		result.Value = ""
		result.Code = sidecarApprovalsCodeOf(err)
		result.presenceId = sidecarPresenceIdOf(err)
	}
	return result
}

// The same for a call whose ctx tells what a failure of the vault or the storage waits for: a SidecarVault* or
// SidecarStorage* value as the code, where err's own code says no more than that it is unavailable or was refused. An
// answer that was lost has none, since the decision may stand (sidecarVaultWaitingIn).
func sidecarApprovalsResultIn(ctx context.Context, value string, err error) *SidecarResult {
	result := sidecarApprovalsResultOf(value, err)
	if result.Code == SidecarCodeUnavailable || result.Code == SidecarCodeApprovalRefused {
		if reason := sidecarVaultWaitingIn(ctx, err); reason != "" {
			result.Code = reason
		}
	}
	return result
}

// A plan carrying a refusal.
func sidecarRevokeRefusalOf(err error) *SidecarRevokePlan {
	plan := &SidecarRevokePlan{Code: sidecarApprovalsCodeOf(err), Message: err.Error()}
	var revokeErr *sidecar.DeviceRevokeError
	var deviceRefusal *sidecarDeviceRefusalError
	switch {
	case errors.As(err, &deviceRefusal):
		plan.ParksSelfPosition = int64(deviceRefusal.position)
	case errors.As(err, &revokeErr):
		plan.ParksSelfPosition = int64(revokeErr.Position)
	}
	if plan.Code != SidecarCodeRevokeParksSelf {
		plan.ParksSelfPosition = 0
	}
	return plan
}

// §5.6's refusal as a daemon's reply carried it.
type sidecarDeviceRefusalError struct {
	code     string
	position uint64
}

func (self *sidecarDeviceRefusalError) Error() string {
	return self.code
}

// The core's plan of a revocation, as a person reads it.
func sidecarRevokePlanOf(plan *sidecar.DeviceRevokePlan) *SidecarRevokePlan {
	bound := &SidecarRevokePlan{
		PlanId:        newId([16]byte(plan.PlanId)),
		SidecarId:     newId([16]byte(plan.SidecarId)),
		Name:          plan.Name,
		Reason:        plan.Reason,
		SinceN:        int64(plan.SinceN),
		SinceMillis:   sidecarMillisOf(plan.SinceTime),
		Items:         NewSidecarRevokeItemList(),
		Signatures:    int32(plan.Signatures),
		Presence:      plan.Presence,
		SignOutHintId: plan.SignOut,
	}
	if plan.Loses != nil {
		bound.setLoses(plan.Loses)
	}
	for _, item := range plan.Items {
		bound.Items.Add(&SidecarRevokeItem{
			Effect:   item.Effect,
			Kind:     item.Kind,
			Name:     item.Name,
			Id:       sidecarBytesOf(item.Id),
			Position: int64(item.Position),
		})
	}
	return bound
}

// Names in the plan what no device opens any more after it.
func (self *SidecarRevokePlan) setLoses(loses *sidecar.DeviceRevokeLoses) {
	self.LostProjectCount = int64(loses.Projects)
	self.LostVaultCount = int64(loses.Vaults)
	self.LostOtherCount = int64(loses.Others)
	self.LossId = hex.EncodeToString(loses.Digest[:])
	self.KeepsFromN = int64(loses.KeepsFromN)
	self.KeepsFromMillis = sidecarMillisOf(loses.KeepsFrom)
}

// What the core's revocation did, nil for none.
func sidecarRevokeOutcomeOf(revocation *sidecar.DeviceRevocation) *sidecarRevokeOutcome {
	if revocation == nil {
		return nil
	}
	outcome := &sidecarRevokeOutcome{proposalId: sidecarBytesOf(revocation.ProposalId), pending: revocation.Pending, stillSignedIn: revocation.StillSignedIn}
	if revocation.Entry != nil {
		outcome.position = revocation.Entry.GetVersion()
	}
	return outcome
}

// RevokeDevice's result of outcome, nil for a revocation that did nothing, and err, for a call with ctx.
func sidecarRevokeResultOf(ctx context.Context, outcome *sidecarRevokeOutcome, err error) *SidecarResult {
	value := ""
	if outcome != nil {
		switch {
		case 0 < len(outcome.proposalId):
			value = sidecarAuthorityPendingPrefix + hex.EncodeToString(outcome.proposalId)
		case outcome.position != 0:
			value = strconv.FormatUint(outcome.position, 10)
		}
		if err == nil && outcome.pending {
			err = sidecar.ErrSidecarActPending
		}
	}
	return sidecarApprovalsResultIn(ctx, value, err)
}

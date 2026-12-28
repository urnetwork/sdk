//go:build !ios_extension

// SidecarApprovals' device types (§18.5, D-SDK-30; SDK-M8-05): this member's devices, a revocation's plan and its rows,
// and the codes, kinds and decisions a result names. Each crosses gobind, and as json the C ABI and js, so each field
// is a string, a bool, an int32 or int64 count or milliseconds, an *Id, []byte or an exportedList, never a
// sidecar-package value (R-SDK-5). The calls and the items a person decides are sidecar_approvals.go's; this file links
// no sidecar package, so every leg but the iOS extension's, js among them, declares these once, and the js leg answers
// its alarms-only refusals in them (§18.4).
//
// The copy an app shows is §18.5's; these carry what it needs: a device's state and last change, a plan's rows,
// signatures and Presence, and a refusal's code. Beside them, the network's acknowledgments of disclosures that each
// tagged or cloud sidecar's card names (DESIGN-COMPUTE §2.8; CTRUST-M12-02), which sidecar_disclosures.go fills. A device's forwarding Delegation is no device of its own: the list
// shows one device per app, and a compromise plan's rows name the Delegation among what the revocation ends, as the
// core's cascade lists it (DESIGN-DETAILS 4.7).

package sdk

import (
	"github.com/urnetwork/connect"
)

// The codes a SidecarResult's or a plan's Code carries. Format values: apps read them.
const (
	// §5.6's REVOKE_ codes.
	SidecarCodeRevokeSelf       = "REVOKE_SELF"
	SidecarCodeRevokeNotOwn     = "REVOKE_NOT_OWN"
	SidecarCodeRevokeNotCapable = "REVOKE_NOT_CAPABLE"
	SidecarCodeRevokeCancelled  = "REVOKE_CANCELLED"
	SidecarCodeRevokeSince      = "REVOKE_SINCE"
	SidecarCodeRevokeParksSelf  = "REVOKE_PARKS_SELF"
	SidecarCodeRevokeStale      = "REVOKE_STALE"
	// the network's storage still moves from the device: go on without it (the storage page), or remove it as lost or
	// stolen (SidecarRevokeCompromise)
	SidecarCodeRevokeMoving = "REVOKE_MOVING"
	// files that the device brought in would no longer open, and the call didn't say that the person was shown that
	// (SidecarRevokePlan.LossId)
	SidecarCodeRevokeLosesFiles = "REVOKE_LOSES_FILES"
	SidecarCodeRevokeRefused    = "REVOKE_REFUSED"
	// §5.4's, as elsewhere: the sidecar is locked or unenrolled.
	SidecarCodeFailedPrecondition = "FAILED_PRECONDITION"
	// Nothing was signed: URnetwork or the daemon could not be reached, the Sidecar closed, or the device holds no
	// verified state yet.
	SidecarCodeUnavailable = "UNAVAILABLE"
	// The call names nothing it can act on: no device, plan or reason it takes, or a key no row of the plan offers.
	SidecarCodeInvalidArgument = "INVALID_ARGUMENT"
	// No item of that id waits for this device: it was decided elsewhere, closed, or never listed here.
	SidecarCodeApprovalUnknown = "APPROVAL_UNKNOWN"
	// The request that waits under that id is not the one the call names as shown, or the call names none, or this device
	// can no longer show all of it: nothing was signed, and GetPending has the request as it is now, with the reason.
	SidecarCodeApprovalChanged = "APPROVAL_CHANGED"
	// The device that asked no longer waits for the request, as after its run ended, so approving it would do nothing:
	// nothing was signed. The item says Retired, and stays listed until it runs out; it can still be denied.
	SidecarCodeApprovalRetired = "APPROVAL_RETIRED"
	// This Sidecar decided the item already, or is deciding it: each item takes one decision (§16.8).
	SidecarCodeApprovalDecided = "APPROVAL_DECIDED"
	// The item does not take that decision, or this device may not make it: a read_only, ephemeral or tagged device,
	// one not consented for the member, or one not of an AdminSet member where the kind asks for one.
	SidecarCodeApprovalNotEligible = "APPROVAL_NOT_ELIGIBLE"
	// The decision needs more counted signers than this device can gather yet (§7.9's counted rule).
	SidecarCodeApprovalAuthority = "APPROVAL_AUTHORITY"
	// The core or the daemon refused the decision for another reason, which Message names.
	SidecarCodeApprovalRefused = "APPROVAL_REFUSED"
)

// SidecarApprovalItem.Kind's values (§18.5's GetPending). Format values: apps read them.
const (
	// §16.8's requests whose approvers name this device's member.
	SidecarApprovalKindRequest = "request"
	// A new device of this device's member, after its safety number.
	SidecarApprovalKindAdmission = "admission"
	// §5.6's admission alarm, a parked device's included.
	SidecarApprovalKindAdmissionAlarm = "admission_alarm"
	// An AdminSet device's veto of a recovery window (§7.9).
	SidecarApprovalKindRecoveryWindow = "recovery_window"
	// A recovery binding rebound: not me, or I did this.
	SidecarApprovalKindRecoveryRebind = "recovery_rebind"
	// A device a recovery admitted that this device may revoke.
	SidecarApprovalKindRecoveryUnseen = "recovery_unseen"
	// §16.11's access requests this member approves.
	SidecarApprovalKindAccessRequest = "access_request"
	// A teammate's request for one of the person's sessions, on Pending approvals alone: an item of it is a
	// SidecarApprovalKindRequest with its Agent.
	SidecarApprovalKindAgentRequest = "agent_request"
	// Another AdminSet member's device revocation proposal this device may cosign (§5.6).
	SidecarApprovalKindRevocationProposal = "revocation_proposal"
	// An act this device's person signed that waits for other Owners or Admins, or how it ended: a device's revocation, a
	// member's removal or role, a recovery code (§5.6). Its Text says which, for whom it waits and until when; it takes no
	// decision while it waits, and deny takes the notice away once it ended. Also a revocation, a removal or a change of
	// the Owners and Admins that waited for nobody and was refused or lapsed after its act said that it goes again.
	SidecarApprovalKindProposal = "proposal"
	// An admin device's cleanup list near config_admissions' cap (§7.10's cleanup row).
	SidecarApprovalKindAdmissionsNearCap = "admissions_near_cap"
)

// The decisions an item takes.
const (
	SidecarDecisionApprove = "approve"
	SidecarDecisionDeny    = "deny"
	SidecarDecisionRevoke  = "revoke"
)

// SidecarDevice.State's values (§5.4's MemberDevice).
const (
	SidecarDeviceLive    = "live"
	SidecarDevicePending = "pending"
	SidecarDeviceParked  = "parked"
	SidecarDeviceStale   = "stale"
	SidecarDeviceRevoked = "revoked"
)

// PreviewRevokeDevice's reasons, SidecarRevoke's own (§7.9). Their names are the log's, not the person's words: a
// device that is lost or stolen goes as SidecarRevokeCompromise.
const (
	// The ordinary removal, of a device the person still has. What it signed before still counts.
	SidecarRevokeLost = "lost"
	// What it did since the person last had it no longer counts.
	SidecarRevokeCompromise = "compromise"
)

// SidecarDevice.RevokeReason of a device that signed out, or that an admin or a cleanup removed the ordinary way.
const sidecarRevokedRemoved = "removed"

// One of this member's admitted devices (§5.4's MemberDevice). json in the C ABI and js.
type SidecarDevice struct {
	SidecarId *Id `json:"sidecar_id"`
	// Its config device name.
	Name string `json:"name,omitempty"`
	// This device: Sign out, never Revoke.
	This bool `json:"this,omitempty"`
	// A page Worker.
	ReadOnly bool `json:"read_only,omitempty"`
	// A quick burner.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// It can answer this member's approvals (§16.6): the devices to name where this one can't. False from a daemon
	// that doesn't say.
	CanApprove bool `json:"can_approve,omitempty"`
	// live, pending (suspended while its revocation awaits cosigns), parked, stale or revoked.
	State string `json:"state"`
	// Why a revoked one was: SidecarRevokeLost, removed, SidecarRevokeCompromise, unpaired or reaped. Empty for one
	// that stands, and where the log or an older daemon doesn't say.
	RevokeReason string `json:"revoke_reason,omitempty"`
	// In unix milliseconds; 0 for none known.
	AdmittedMillis int64 `json:"admitted_millis,omitempty"`
	// Its newest leaf change this device shows, in unix milliseconds; 0: none seen.
	LastChangeMillis int64 `json:"last_change_millis,omitempty"`
	// A removal as SidecarRevokeCompromise for a loss before this time, in unix milliseconds, makes files unreadable that
	// the device brought in; 0 where it brought in none.
	KeepsFilesFromMillis int64 `json:"keeps_files_from_millis,omitempty"`
	// Of a removed one whose notes and settings the person kept: they are still being saved, or they weren't kept,
	// because another removal of it came first. The second is told for 30 days.
	KeepSaving bool `json:"keep_saving,omitempty"`
	NotKept    bool `json:"not_kept,omitempty"`
	// What let it in, nil where this device can't tell.
	LetIn *SidecarDeviceLetIn `json:"let_in,omitempty"`
}

// This member's devices, this one first.
type SidecarDeviceList struct {
	exportedList[*SidecarDevice]
}

// An empty list.
func NewSidecarDeviceList() *SidecarDeviceList {
	return &SidecarDeviceList{
		exportedList: *newExportedList[*SidecarDevice](),
	}
}

// One row of a plan (§5.4's DeviceRevokeItem). json in the C ABI and js.
type SidecarRevokeItem struct {
	// park, void, stands, reseal, key or lose: what goes with the device for good, which holds no revocation.
	Effect string `json:"effect"`
	// What the row names: device, delegation, recovery_binding, key, evs_share, grant, confirmation and so on; of a lose
	// row inbox, or moved, a repo the device moved something into, which another device now has to sign for.
	Kind string `json:"kind"`
	// A device's or key's name, or an EvsShare's repo; of a moved row waiting, nobody, others or unread, then the repo's
	// name. Of an inbox row group or admin, or record for the Team's record, then whose keys its mail, or what the record
	// holds, is left with: nobody, none; waiting, unknown, since its keys have not reached this device or the key server did
	// not answer; others, unknown, since this device doesn't read it.
	Name string `json:"name,omitempty"`
	// An id's 16 bytes, a recovery_binding's 32-byte key hash or a key's key_id.
	Id []byte `json:"id,omitempty"`
	// The entry that carries it.
	Position int64 `json:"position,omitempty"`
}

// A plan's rows, in the plan's order.
type SidecarRevokeItemList struct {
	exportedList[*SidecarRevokeItem]
}

// An empty list.
func NewSidecarRevokeItemList() *SidecarRevokeItemList {
	return &SidecarRevokeItemList{
		exportedList: *newExportedList[*SidecarRevokeItem](),
	}
}

// §5.6's plan of revoking another of this member's devices (§5.4's DeviceRevokePlan), which a person reads before
// RevokeDevice signs it. A refusal is a plan with Code set and no PlanId. json in the C ABI and js.
type SidecarRevokePlan struct {
	PlanId    *Id `json:"plan_id,omitempty"`
	SidecarId *Id `json:"sidecar_id,omitempty"`
	// The device's config device name.
	Name string `json:"name,omitempty"`
	// lost or compromise.
	Reason string `json:"reason,omitempty"`
	// compromise: where P starts, and its entry's time in unix milliseconds.
	SinceN      int64 `json:"since_n,omitempty"`
	SinceMillis int64 `json:"since_millis,omitempty"`
	// §5.4's rows: park, void, stands, reseal, key, and lose, a shared inbox the revoke may leave without its keys.
	Items *SidecarRevokeItemList `json:"items,omitempty"`
	// 1, or k for an AdminSet member's device.
	Signatures int32 `json:"signatures,omitempty"`
	// RevokeDevice runs SignWithPresence.
	Presence bool `json:"presence,omitempty"`
	// compromise: what the device brought in when its storage moved, and no device opens any more once this is signed, for
	// good. LossId names exactly that, for the call that signs it; empty for a plan that loses nothing.
	LostProjectCount int64  `json:"lost_project_count,omitempty"`
	LostVaultCount   int64  `json:"lost_vault_count,omitempty"`
	LostOtherCount   int64  `json:"lost_other_count,omitempty"`
	LossId           string `json:"loss_id,omitempty"`
	// Where a plan that loses nothing may start: its first position, and the first time of a loss, in unix milliseconds, 0
	// for none known.
	KeepsFromN      int64 `json:"keeps_from_n,omitempty"`
	KeepsFromMillis int64 `json:"keeps_from_millis,omitempty"`
	// What it does to the device's app: a SidecarSignOutHint* value.
	SignOutHintId string `json:"sign_out_hint_id,omitempty"`
	// A refusal: one of the REVOKE_ codes, FAILED_PRECONDITION, UNAVAILABLE or INVALID_ARGUMENT; empty on a plan.
	Code string `json:"code,omitempty"`
	// REVOKE_PARKS_SELF: the entry that puts this device in P.
	ParksSelfPosition int64 `json:"parks_self_position,omitempty"`
	// A refusal's text, for a person. Never a key or a secret (I-7).
	Message string `json:"message,omitempty"`
}

// Answers once, with a plan or a refusal in it, or an error when the call could not run.
type SidecarRevokePlanCallback connect.ApiCallback[*SidecarRevokePlan]

// One acknowledgment of a disclosure an Owner or Admin gave for the network (DESIGN-COMPUTE §2.8's network row, CO-41;
// CTRUST-M12-02): what each tagged or cloud sidecar's card names of the disclosures it relies on, and what an Owner's or
// Admin's network settings list beside each disclosure, from Sidecar.NetworkDisclosures. json in the C ABI and js.
type SidecarNetworkDisclosure struct {
	// The disclosure, family:slug.
	Id string `json:"id"`
	// The version it acknowledged, and the disclosure's current one; 0 where the statement does not read.
	Version        int32 `json:"version,omitempty"`
	CurrentVersion int32 `json:"current_version,omitempty"`
	// The locale of the text the Owner or Admin was shown, which need not be English.
	Locale string `json:"locale,omitempty"`
	// Who gave it: the Owner's or Admin's member, and their device whose identity key signed it.
	MemberId  *Id `json:"member_id,omitempty"`
	SidecarId *Id `json:"sidecar_id,omitempty"`
	// When it signed, in unix milliseconds: the time of the network's position it names; 0 where this device no longer
	// holds that position.
	SignedAtMillis int64 `json:"signed_at_millis,omitempty"`
	// Whether this device takes it; else why not: statement, signature, network, id, pin or signer.
	Taken   bool   `json:"taken,omitempty"`
	Refusal string `json:"refusal,omitempty"`
	// Whether it covers a tagged or cloud sidecar's use now; through a new version's grace until GraceEndMillis, unix
	// milliseconds, while InGrace.
	Stands         bool  `json:"stands,omitempty"`
	InGrace        bool  `json:"in_grace,omitempty"`
	GraceEndMillis int64 `json:"grace_end_millis,omitempty"`
}

// The network's acknowledgments, in the policy's order.
type SidecarNetworkDisclosureList struct {
	exportedList[*SidecarNetworkDisclosure]
}

// An empty list.
func NewSidecarNetworkDisclosureList() *SidecarNetworkDisclosureList {
	return &SidecarNetworkDisclosureList{
		exportedList: *newExportedList[*SidecarNetworkDisclosure](),
	}
}

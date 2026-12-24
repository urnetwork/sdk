//go:build !ios_extension

package sdk

// Why this device may not let a device in, where the reason is the device's or its person's own (sidecar's
// identity_refusal_id.go): SidecarApprovalItem.RefusalId, SidecarTeamWaitingRow.ReasonId and the code of an approval
// that was refused. An app has words for each, and shows an unknown one as SidecarTeamWaitingOther.
const (
	// Nothing proves that the person was invited with this device. Only the device that made the invite can let them in.
	SidecarAdmissionProof = "admission_proof"
	// The person has no device or recovery key left that could confirm this one. They are removed and invited again, and
	// their old vault and mailbox can't be opened any more.
	SidecarAdmissionNoDevice = "admission_no_device"
	// It isn't known yet whether one of the person's devices can confirm this one.
	SidecarAdmissionNotKnown = "admission_not_known"
	// The device came by an invite, and the person has a device already.
	SidecarAdmissionLater = "admission_later"
	// This device holds no such invite: it was used, refused or ended, or another device made it.
	SidecarAdmissionInviteUnknown = "admission_invite_unknown"
	SidecarAdmissionInviteEnded   = "admission_invite_ended"
	SidecarAdmissionInviteUsed    = "admission_invite_used"
	// The person was removed since.
	SidecarAdmissionRemoved = "admission_removed"
	// The person holds an admin role, and has to be a member until their first device is let in.
	SidecarAdmissionAdminRole = "admission_admin_role"
	// The network changed since this was shown.
	SidecarAdmissionChanged = "admission_changed"
)

// The reason of the core's refusal id, "" for none.
func sidecarAdmissionReasonOf(refusalId string) string {
	if refusalId == "" {
		return ""
	}
	return "admission_" + refusalId
}

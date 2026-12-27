//go:build !ios_extension

package sdk

// sidecar_team_pre_approval.go -- an auth key that lets its devices in without a question
// to anybody (DESIGN-UI.md's TM4; DESIGN.md §7.8 and §7.9).
//
//   - A person makes it here, with a role, a count and an end. What lets a device in is a
//     statement that this device signs, so the server can neither make such a key nor
//     widen one.
//   - It needs a role: its devices belong to the Team and to no person.
//   - Whoever has a copy of the key can use it until it ends, as often as its count
//     allows. Ending it here signs that too, which is what stops a copy.

// Why a key can't let devices in by itself (SidecarTeamAddForm.PreApprovedReasonId),
// beside the SidecarTeamNot* values.
const (
	// it has no role
	SidecarTeamKeyNeedsRole = "needs_role"
	// the network's storage is on this device alone, which no other device joins
	SidecarTeamKeyNoStorage = "no_storage"
)

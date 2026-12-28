//go:build !ios_extension && !js

package sdk

// sidecar_team_key_unlock.go -- an auth key that lets devices in without a question
// takes the computer's or the phone's own unlock before it is made (owner decision
// 1611). The network's log holds the rule for a device with an approval key, whose
// countersignature it asks for by the app's presence signer, and the core asks a computer
// without one, by ur daemon or the Mac app's own desk. No app does anything for it. Here is
// what a key that wasn't made for that comes to:
//
//	the person closed the prompt      the form is back as they filled it in, and nothing is said
//	a computer said why not           the SidecarUnlock* value
//	the approval key said why not     SidecarTeamErrorPresence, with the SidecarPresenceKey* value

import "errors"

// err, and for a key that nobody unlocked this device for, a *sidecarTeamError.
func sidecarTeamKeyUnlockErr(err error) error {
	if err == nil {
		return nil
	}
	err = sidecarLettingInErrOf(err)
	var unlock *sidecarApprovalUnlockError
	presenceId := sidecarPresenceIdOf(err)
	switch {
	case errors.As(err, &unlock) && SidecarUnlockKindOf(unlock.id) == SidecarUnlockKindQuiet, presenceId == SidecarPresenceKeyRefused:
		return &sidecarTeamError{code: sidecarTeamViewNotUnlocked}
	case unlock != nil:
		return &sidecarTeamError{code: unlock.id}
	case errors.Is(err, errSidecarPresenceNoSigner):
		return &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNone}
	case presenceId != "", sidecarApprovalsCodeOf(err) == SidecarCodeRevokeCancelled:
		return &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: presenceId}
	}
	return err
}

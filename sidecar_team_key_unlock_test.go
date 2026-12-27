//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/sidecar"
)

// What a key that lets devices in comes to where the person's unlock didn't: nothing is said to a person who closed the
// prompt, a computer's reason and an approval key's are said by their ids, and any other error stays as it is.
func TestSidecarTeamKeyWithoutTheUnlock(t *testing.T) {
	inAct := func(err error) error { return fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, err) }
	unlock := func(reason sidecar.PersonUnlockReason) error {
		return inAct(&sidecar.PersonUnlockRefusal{Reason: reason})
	}
	remote := func(reason sidecar.PersonUnlockReason) error {
		return sidecarLettingInRefusalOf(&sidecarControlDeviceRefusal{Code: sidecar.DaemonRecoveryUnlockPrefix + string(reason)})
	}
	for name, c := range map[string]struct {
		err        error
		code       string
		presenceId string
	}{
		"closed":                       {err: unlock(sidecar.PersonUnlockDeclined), code: sidecarTeamViewNotUnlocked},
		"closed, at the daemon":        {err: remote(sidecar.PersonUnlockDeclined), code: sidecarTeamViewNotUnlocked},
		"no screen":                    {err: unlock(sidecar.PersonUnlockNoDisplay), code: SidecarUnlockNoDisplay},
		"no screen, at the daemon":     {err: remote(sidecar.PersonUnlockNoDisplay), code: SidecarUnlockNoDisplay},
		"a person who refused the key": {err: inAct(&sidecarPresenceKeyError{statusId: SidecarPresenceKeyRefused}), code: sidecarTeamViewNotUnlocked},
		"a phone without a passcode":   {err: inAct(&sidecarPresenceKeyError{statusId: SidecarPresenceKeyNoPasscode}), code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNoPasscode},
		"an app that has no key":       {err: errSidecarPresenceNoSigner, code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNone},
		"a signer that says nothing":   {err: inAct(errSidecarPresenceRefused), code: SidecarTeamErrorPresence},
	} {
		var made *sidecarTeamError
		if err := sidecarTeamKeyUnlockErr(c.err); !errors.As(err, &made) || made.code != c.code || made.presenceId != c.presenceId {
			t.Errorf("%s: %#v", name, err)
		}
	}
	for _, err := range []error{nil, sidecar.ErrPreApprovalUnavailable, sidecar.ErrPreApprovalStorage, context.Canceled} {
		if got := sidecarTeamKeyUnlockErr(err); got != err {
			t.Errorf("%v became %v", err, got)
		}
	}
}

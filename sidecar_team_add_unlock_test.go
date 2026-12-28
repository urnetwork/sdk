//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"testing"
)

// A person who closed the prompt of a key that lets devices in is back in the form as
// they filled it in. Any other reason is said by its id, and an edit ends it.
func TestSidecarTeamAddKeyWithoutTheUnlock(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAddSource()
		view := openTestTeamAddView(t, ownerCtx, source)
		id := view.open(SidecarTeamWayAuthKey)
		view.SetUses(id, 7)
		for _, refused := range []struct {
			err     *sidecarTeamError
			stateId string
			errorId string
		}{
			{err: &sidecarTeamError{code: sidecarTeamViewNotUnlocked}, stateId: SidecarTeamStepEdit},
			{err: &sidecarTeamError{code: SidecarUnlockNoDisplay}, stateId: SidecarTeamStepFailed, errorId: SidecarUnlockNoDisplay},
			{err: &sidecarTeamError{code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNoPasscode}, stateId: SidecarTeamStepFailed, errorId: SidecarTeamErrorPresence},
		} {
			source.stateLock.Lock()
			source.addErr = refused.err
			source.stateLock.Unlock()
			view.Send(id)
			if form := view.form(); form.Id != id || form.StateId != refused.stateId || form.ErrorId != refused.errorId || form.PresenceId != refused.err.presenceId || form.Uses != 7 {
				t.Fatalf("%s: %+v", refused.err.code, form)
			}
		}
		view.SetUses(id, 8)
		if form := view.form(); form.StateId != SidecarTeamStepEdit || form.ErrorId != "" || form.PresenceId != "" || !form.CanSend {
			t.Fatalf("after an edit: %+v", form)
		}
	})
}

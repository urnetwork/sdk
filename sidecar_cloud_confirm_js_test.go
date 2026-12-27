//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A press for an act in the person's own cloud needs no key of the browser's, and a screen that closed asks nobody.
func TestPageSavePressEndsWithItsScreen(t *testing.T) {
	presence := &testPagePresence{isAbsent: true}
	owner := NewSidecarOfPage(t.Context(), nil)
	defer owner.Close()
	step := &sidecar.HarnessSaveStep{Save: sidecar.HarnessSaveOwnCloud}
	connect.AssertEqual(t, errors.Is(owner.pageSavePress(t.Context(), step), errSidecarPresenceNoSigner), true)
	owner.SetPagePresence(presence)
	connect.AssertEqual(t, owner.pageSavePress(t.Context(), step), nil)
	connect.AssertEqual(t, presence.asked, []string{"own_cloud press"})

	screen, closeScreen := context.WithCancel(t.Context())
	sent := context.WithValue(t.Context(), sidecarViewOpenKey{}, screen)
	setup := &SidecarCloudSetup{args: &sidecarComputeArgs{ctx: t.Context()}}
	for _, receiver := range []any{&sidecarCloudViewAnswers{sent: sent}, &sidecarCloudMaking{sent: sent}} {
		connect.AssertEqual(t, setup.actCtx(receiver).Value(sidecarViewOpenKey{}) == any(screen), true)
	}
	connect.AssertEqual(t, setup.actCtx(nil).Value(sidecarViewOpenKey{}) == nil, true)
	closeScreen()
	ctx := setup.actCtx(&sidecarCloudViewAnswers{sent: sent})
	connect.AssertEqual(t, errors.Is(owner.pageSavePress(ctx, step), context.Canceled), true)
	connect.AssertEqual(t, len(presence.asked), 1)
	// the act itself is not the screen's to end
	connect.AssertEqual(t, ctx.Err(), nil)
}

// Why the person's yes is missing has a name of its own on the cloud's screens, and no other refusal takes it.
func TestCloudActWithoutTheYesSaysWhy(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{err: fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner), code: SidecarSaveNoKey},
		{err: fmt.Errorf("%w: closed", sidecar.ErrSidecarActPresence), code: SidecarSaveNotConfirmed},
		{err: errors.New("anything else")},
	} {
		connect.AssertEqual(t, sidecarCloudCodeOf(c.err), c.code)
	}
}

// A new machine that the person said no to is none: it has no id to go on with, and the page goes back to the choices,
// which it still holds, with the reason.
func TestCloudMakingWithoutTheYesGoesBackToTheChoices(t *testing.T) {
	state := &sidecarCloudSetupViewState{stepId: SidecarCloudSetupPlace, choice: SidecarCloudChoice{RegionId: "us-central1"}}
	state.told(&SidecarCloudMachine{Key: sidecar.NewId().String(), StateId: SidecarCloudMachineCreating, StepId: SidecarCloudMakeInvite})
	connect.AssertEqual(t, state.stepId, SidecarCloudSetupMaking)
	state.told(&SidecarCloudMachine{StateId: SidecarCloudMachineFailed, ErrorId: SidecarSaveNotConfirmed})
	connect.AssertEqual(t, state.stepId, SidecarCloudSetupPlace)
	connect.AssertEqual(t, state.machine == nil, true)
	connect.AssertEqual(t, state.noticeErrorId, SidecarSaveNotConfirmed)
	connect.AssertEqual(t, state.choice.RegionId, "us-central1")
}

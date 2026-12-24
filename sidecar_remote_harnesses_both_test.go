//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The person's other devices on both backends: an app that runs the sidecar itself, and one attached to a ur daemon
// that hosts the same core.

import (
	"context"
	"errors"
	"testing"

	"github.com/urnetwork/sidecar"
)

func TestSidecarRemoteHarnessesAlikeOnBothBackends(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	core := owner.local.Core()
	remote, backend := newTestDaemonPair(t, core, sidecar.HarnessDaemonMethods(func() []sidecar.DaemonNetwork {
		return []sidecar.DaemonNetwork{{NetworkId: *core.NetworkId(), Sidecar: core}}
	}))
	if err := backend.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	// ur is the person's own here: the app did not pair it
	if backend.networkId != nil {
		t.Fatal("the app paired ur")
	}

	local, err := readTestRemoteHarnesses(t, ctx, owner.local.RemoteHarnesses(), owner.memberId.String())
	if err != nil {
		t.Fatal(err)
	}
	attached := ""
	testUntilSettled(t, ctx, []error{sidecar.ErrMemberTeamScopeRefused}, func() (err error) {
		attached, err = remote.RemoteHarnesses().ListForMember(owner.memberId.String())
		return err
	})
	if attached != local {
		t.Errorf("over ur the devices are %s, want %s", attached, local)
	}

	// somebody else's app on this computer
	if list, err := remote.RemoteHarnesses().ListForMember(sidecar.NewId().String()); list != "" || !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		t.Errorf("another member's list = %q, %v", list, err)
	}
	// with no account named, ur's own word is not enough
	if list, err := remote.RemoteHarnesses().List(); list != "" || !errors.Is(err, sidecar.ErrMemberTeamScopeRefused) {
		t.Errorf("the list of nobody named = %q, %v", list, err)
	}
}

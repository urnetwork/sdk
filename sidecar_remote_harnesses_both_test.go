//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

// The person's other devices on both backends: an app that runs the sidecar itself, and one attached to a ur daemon
// that hosts the same core.

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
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
	// this ur has no unlock to ask for, which it says where no setting of the network comes first
	ofLocal, ofAttached := &sidecar.RemoteHarnessList{}, &sidecar.RemoteHarnessList{}
	if err := errors.Join(json.Unmarshal([]byte(local), ofLocal), json.Unmarshal([]byte(attached), ofAttached)); err != nil {
		t.Fatal(err)
	}
	if ofLocal.DevicesDeniedBy == "" {
		ofLocal.DevicesDeniedBy = sidecar.HarnessLinkUnlockUnsupported
	}
	if !reflect.DeepEqual(ofAttached, ofLocal) {
		t.Errorf("over ur the devices are %s, want %s", attached, local)
	}

	// the sessions page asks only where another device runs a session, and says the same
	elsewhere := &sidecarSessionsRead{deviceId: sidecar.NewId().String(), runs: []sidecarSessionRun{{claimKnown: true, holder: sidecarSessionHolderDevice + sidecar.NewId().String()}}}
	member := &sidecarViewSignedIn{person: sidecarViewPerson{memberId: sidecar.Id(owner.memberId)}}
	for name, view := range map[string]*Sidecar{"in process": owner.local, "over ur": remote} {
		source := newSidecarSessionsSource(view, member).(*sidecarSessionsHarnessSource)
		want := sidecarHarnessesDeniedByOf(ofLocal.DevicesDeniedBy)
		if name == "in process" && ofLocal.DevicesDeniedBy == sidecar.HarnessLinkUnlockUnsupported {
			want = ""
		}
		deniedBy := source.joinDeniedBy(elsewhere)
		// a list that can't be read at that instant says nothing, and the page asks again
		for deniedBy != want && deniedBy == "" && sidecarViewWait(ctx, testTeamEnrolledReadPause) == nil {
			deniedBy = source.joinDeniedBy(elsewhere)
		}
		if deniedBy != want {
			t.Errorf("%s joining is denied by %q, want %q", name, deniedBy, want)
		}
		if deniedBy := source.joinDeniedBy(&sidecarSessionsRead{}); deniedBy != "" {
			t.Errorf("%s with no session elsewhere: %q", name, deniedBy)
		}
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

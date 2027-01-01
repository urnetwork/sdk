//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

func openTestOtherDeviceReader(t *testing.T, ctx context.Context, owner *testTeamEnrolledOwner, api *Api) *SidecarOtherDeviceReader {
	t.Helper()
	identity := owner.local.Core().Identity()
	for attempt := 1; ; attempt++ {
		reader, err := owner.local.OpenOtherDeviceReader(api, identity.NetworkId.String(), owner.memberId.String(), identity.SidecarId.String())
		if err == nil {
			t.Cleanup(reader.Close)
			return reader
		}
		if attempt == testTeamEnrolledReadAttempts || ctx.Err() != nil {
			t.Fatalf("the enrolled device review could not open: %v", err)
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
}

func testOtherDeviceInventory(t *testing.T, ctx context.Context, reader *SidecarOtherDeviceReader) (*SidecarOtherDeviceInventory, *SidecarDeviceList) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		inventory, err := reader.GetDevices()
		if err == nil {
			rows, readErr := inventory.GetDevices()
			if readErr == nil {
				return inventory, rows
			}
			err = readErr
		}
		if attempt == testTeamEnrolledReadAttempts || ctx.Err() != nil {
			t.Fatalf("the signed member's inventory could not be projected: %v", err)
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
}

// Previews the revocation of one offered device, asking again while the device's own work is busy: a review waits for no
// lock that another call holds.
func testOtherDevicePlan(t *testing.T, ctx context.Context, reader *SidecarOtherDeviceReader, inventory *SidecarOtherDeviceInventory, targetId *Id) (*SidecarOtherDeviceReview, *SidecarRevokePlan) {
	t.Helper()
	for attempt := 1; ; attempt++ {
		review, err := reader.PreviewRevokeDevice(inventory, targetId, SidecarRevokeLost, 0, 0)
		if err == nil {
			plan, planErr := review.GetPlan()
			if planErr == nil {
				return review, plan
			}
			err = planErr
		}
		if attempt == testTeamEnrolledReadAttempts || ctx.Err() != nil {
			t.Fatalf("the offered device's revocation could not be previewed: %v", err)
		}
		time.Sleep(testTeamEnrolledReadPause)
	}
}

func TestSidecarOtherDeviceReaderOwnsTheOpeningInventory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, gets := owner.api(t, ctx, nil)
	reader := openTestOtherDeviceReader(t, ctx, owner, api)
	inventory, devices := testOtherDeviceInventory(t, ctx, reader)
	self := reader.GetActingSidecarId()
	if devices.Len() != 1 || !devices.Get(0).This || devices.Get(0).SidecarId.Cmp(self) != 0 {
		t.Fatal("the verified inventory without other devices lost its current-device marker")
	}
	anotherReader := openTestOtherDeviceReader(t, ctx, owner, api)
	if review, err := anotherReader.PreviewRevokeDevice(inventory, self, SidecarRevokeLost, 0, 0); review != nil || err == nil {
		t.Fatal("a different opening accepted the original inventory")
	}
	review, plan := testOtherDevicePlan(t, ctx, reader, inventory, self)
	if plan.Code != SidecarCodeRevokeSelf || plan.PlanId != nil {
		t.Fatalf("the current-device offer returned %v", plan)
	}
	// Even matching API claims from another member cannot borrow this admission.
	otherMember := sidecar.NewId()
	api.SetByJwt(teamTestNetworkJwt(t, owner.wire.networkId.String(), otherMember.String()))
	if other, err := owner.local.OpenOtherDeviceReader(api, owner.wire.networkId.String(), otherMember.String(), self.String()); other != nil || err == nil {
		t.Fatal("a different app member acquired the enrolled device inventory")
	}
	api.SetByJwt(jwt)
	if stale, err := inventory.GetDevices(); stale != nil || err == nil {
		t.Fatal("an A-to-B-to-A sign-in revived the inventory")
	}
	if stale, err := review.GetPlan(); stale != nil || err == nil {
		t.Fatal("an A-to-B-to-A sign-in exposed a stale preview")
	}
	if got := gets.Load(); got != 0 {
		t.Fatalf("the local device reader made %d app API GET calls", got)
	}
}

type testOtherDeviceInvalidation func()

func (self testOtherDeviceInvalidation) OtherDeviceReaderInvalidated() { self() }

func TestSidecarOtherDeviceReaderZeroValueIsInactive(t *testing.T) {
	var reader SidecarOtherDeviceReader
	if reader.IsActive() || reader.GetActingSidecarId() != nil {
		t.Fatal("an unopened handle looked like an active reader")
	}
	done := make(chan struct{})
	sub := reader.AddInvalidationListener(testOtherDeviceInvalidation(func() { close(done) }))
	defer sub.Close()
	select {
	case <-done:
	case <-time.After(testTeamEnrolledReadPause * 10):
		t.Fatal("the unopened handle did not publish its inactive state")
	}
}

func TestSidecarOtherDeviceReaderInvalidatesWhileIdle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, jwt, _ := owner.api(t, ctx, nil)
	store := backTestTeamEnrolledApi(t, api, jwt)
	for _, change := range []struct {
		name string
		run  func()
	}{
		{"GET reinstallation", func() { api.setHttpGetRaw(api.transportHttpGetRaw()) }},
		{"POST reinstallation", func() { api.setHttpPostRaw(api.transportHttpPostRaw()) }},
		{"backing store closed", store.Close},
	} {
		reader := openTestOtherDeviceReader(t, ctx, owner, api)
		invalidated := make(chan struct{})
		count := &atomic.Int32{}
		sub := reader.AddInvalidationListener(testOtherDeviceInvalidation(func() {
			if count.Add(1) == 1 {
				close(invalidated)
			}
		}))
		change.run()
		select {
		case <-invalidated:
		case <-ctx.Done():
			t.Fatalf("%s: the idle review did not publish its invalidation", change.name)
		}
		if reader.IsActive() {
			t.Fatalf("%s: the ended reader became active again", change.name)
		}
		reader.Close()
		sub.Close()
		if count.Load() != 1 {
			t.Fatalf("%s: the reader published more than one invalidation", change.name)
		}
	}
}

func TestSidecarOtherDeviceReaderWithholdsAContendedPublication(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, _, _ := owner.api(t, ctx, nil)
	reader := openTestOtherDeviceReader(t, ctx, owner, api)
	inventory, _ := testOtherDeviceInventory(t, ctx, reader)
	api.authMutationLock.Lock()
	rows, err := inventory.GetDevices()
	active := reader.IsActive()
	api.authMutationLock.Unlock()
	if rows != nil || !errors.Is(err, errSidecarOtherDeviceUnavailable) || !active {
		t.Fatalf("a busy proof published rows or ended its reader: %v, %v, active %v", rows, err, active)
	}
	testOtherDeviceInventory(t, ctx, reader)
}

// A reader whose settings give it no watch interval could not publish its end while the review is idle, so none opens.
func TestSidecarOtherDeviceReaderRefusesAnUnwatchedReader(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), testTeamEnrolledTimeout)
	defer cancel()
	owner := newTestTeamEnrolledOwner(t, ctx, nil)
	api, _, _ := owner.api(t, ctx, nil)
	settings := defaultSidecarApprovalsSettings()
	settings.OtherDeviceWatchInterval = 0
	owner.local.stateLock.Lock()
	owner.local.approvalsSettings = settings
	owner.local.stateLock.Unlock()
	identity := owner.local.Core().Identity()
	reader, err := owner.local.OpenOtherDeviceReader(api, identity.NetworkId.String(), owner.memberId.String(), identity.SidecarId.String())
	if reader != nil || !errors.Is(err, errSidecarOtherDeviceUnavailable) {
		t.Fatalf("an unwatched reader opened: %v", err)
	}
}

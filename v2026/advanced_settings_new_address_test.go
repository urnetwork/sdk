//go:build !ios_extension

package sdk

import (
	"testing"
)

// New address under Unique IP's switch (advanced_settings_view_controller.go):
// when it can be pressed, the note under it, and one rotation a press.

// The button and its note in each state, and neither while Unique IP is off.
func TestAdvancedNewAddressButtonAndNote(t *testing.T) {
	states := []struct {
		state   string
		enabled bool
		note    string
	}{
		{UniqueIpRotationStateUnavailable, false, AdvancedNewAddressNoteNotConnected},
		{UniqueIpRotationStateWaiting, false, AdvancedNewAddressNoteNone},
		{UniqueIpRotationStateReady, true, AdvancedNewAddressNoteNone},
		{UniqueIpRotationStateChanging, false, AdvancedNewAddressNoteChanging},
		{UniqueIpRotationStateChanged, true, AdvancedNewAddressNoteChanged},
		{UniqueIpRotationStateRateLimited, true, AdvancedNewAddressNoteRateLimited},
		{UniqueIpRotationStateNoSupply, true, AdvancedNewAddressNoteNoSupply},
		{UniqueIpRotationStateUnconfirmed, true, AdvancedNewAddressNoteUnconfirmed},
		{UniqueIpRotationStateFailed, true, AdvancedNewAddressNoteFailed},
	}
	for _, state := range states {
		if enabled, note := advancedNewAddress(true, ExitFilterStatusNone, state.state); enabled != state.enabled || note != state.note {
			t.Fatalf("%q: enabled %t, note %q", state.state, enabled, note)
		}
		if enabled, note := advancedNewAddress(false, ExitFilterStatusNone, state.state); enabled || note != AdvancedNewAddressNoteNone {
			t.Fatalf("%q with Unique IP off: enabled %t, note %q", state.state, enabled, note)
		}
	}
	// the exit filter status says that UR Pro is missing
	if enabled, note := advancedNewAddress(true, ExitFilterStatusUpgradeRequired, UniqueIpRotationStateUnavailable); enabled || note != AdvancedNewAddressNoteNone {
		t.Fatalf("not on UR Pro: enabled %t, note %q", enabled, note)
	}
}

// A press asks the device for one rotation, and the snapshot follows the
// device's state; a press the device cannot take says so.
func TestAdvancedNewAddressAsksTheDevice(t *testing.T) {
	device := newTestingAdvancedSettingsDevice()
	device.rotationState = UniqueIpRotationStateReady
	localState := testingAdvancedLocalState(t)
	localState.SetUniqueIp(true)
	panel := newTestingAdvancedSettingsOver(t, device, localState)
	if snapshot := panel.load(t); !snapshot.UniqueIp || !snapshot.NewAddressEnabled || snapshot.NewAddressNote != AdvancedNewAddressNoteNone {
		t.Fatalf("ready: %+v", snapshot)
	}

	panel.vc.RequestNewAddress()
	device.setRotationState(UniqueIpRotationStateChanging)
	panel.listener.until(t, "the change running", func(snapshot *AdvancedSettingsSnapshot) bool {
		return !snapshot.NewAddressEnabled && snapshot.NewAddressNote == AdvancedNewAddressNoteChanging
	})
	device.setRotationState(UniqueIpRotationStateChanged)
	panel.listener.until(t, "the new address", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.NewAddressEnabled && snapshot.NewAddressNote == AdvancedNewAddressNoteChanged
	})
	device.advancedLock.Lock()
	rotations := device.rotations
	device.rotationRefused = true
	device.advancedLock.Unlock()
	if rotations != 1 {
		t.Fatalf("one press asked for %d rotations", rotations)
	}

	panel.vc.RequestNewAddress()
	panel.listener.until(t, "the press the device did not take", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.NewAddressNote == AdvancedNewAddressNoteFailed
	})
	device.setRotationState(UniqueIpRotationStateReady)
	panel.listener.until(t, "ready again", func(snapshot *AdvancedSettingsSnapshot) bool {
		return snapshot.NewAddressEnabled && snapshot.NewAddressNote == AdvancedNewAddressNoteNone
	})
}

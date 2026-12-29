//go:build !ios_extension

// The tests of device_remote_late_read_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of device_remote_late_read_test.go
// builds there.
package sdk

import (
	"testing"
)

// The user picks a dns preset while a read of the old settings is in flight.
func TestDeviceRemoteLateReadDoesNotReplaceANewerDnsSettingsWrite(t *testing.T) {
	testingLateReadOrders(t, func(t *testing.T, queued bool) {
		testingWithDnsPresetCatalog(t)
		networkSpace, _ := newSavedSettingsTestSpace(t)
		localState := networkSpace.GetAsyncLocalState().GetLocalState()
		remote, backend, release := newLateReadRemote(t, networkSpace)
		backend.dns = newDnsResolverSettingsRpc(&DnsResolverSettings{})

		// the settings carry a personal id: compared, never printed
		written := newSavedSettingsTestPresetDnsSettings(t)
		check := func() {
			t.Helper()
			waitForSavedSettingsTestSaves(t, networkSpace)
			if saved := localState.GetDnsResolverSettings(); saved == nil || saved.PresetId != written.PresetId {
				t.Error("the read's answer from before the write was saved over it")
			}
			if got := remote.GetDnsResolverSettings(); got == nil || got.PresetId != written.PresetId {
				t.Error("the getter doesn't answer the write's settings")
			}
		}
		testingLateRead(t, remote, backend, release, queued, func() {
			remote.GetDnsResolverSettings()
		}, func() {
			remote.SetDnsResolverSettings(written)
		}, check)

		remote.stateLock.Lock()
		known := remote.lastKnownState.DnsResolverSettings.Get(nil)
		remote.stateLock.Unlock()
		if known == nil || known.toDnsResolverSettings().PresetId != written.PresetId {
			t.Error("the read's answer from before the write replaced it in what the remote knows")
		}
		check()
	})
}

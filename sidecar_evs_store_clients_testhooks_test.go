//go:build sidecar_testhooks && !ios_extension && !sidecar_http && !js

package sdk

import (
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A file the person opens while this device goes over to another store waits for that store's clients: past the wait's
// bound it is refused in words for a person, never told at once that there is no store. At any other time it is answered
// straight away.
func TestSidecarEvsCallWaitsForTheStoreItsDeviceGoesOverTo(t *testing.T) {
	const changingOver = "this device is still changing over to the storage it uses now, try again in a moment"
	local := newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Storage.Device.StoreClientsTimeout = time.Nanosecond
		},
	})
	evs := newTestSidecarEvs(t, newTestSidecarEvsBackend(), nil)
	evs.core = local.Core()
	for _, step := range []struct {
		changing bool
		message  string
	}{
		{false, sidecar.ErrEvsNoConfig.Error()},
		{true, changingOver},
		{false, sidecar.ErrEvsNoConfig.Error()},
	} {
		local.Core().SetStorageJoinRebindingForTest(step.changing)
		if read := testEvsRead(t, evs, testEvsRepoId(1), "notes/a.txt"); read.Ok || read.Message != step.message {
			t.Errorf("a read while the device changes over %t is answered %+v, want %q", step.changing, read, step.message)
		}
	}
}

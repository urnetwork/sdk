//go:build !ios_extension && js && sidecar_page

package sdk

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The page says a wrong clock while it is wrong, and by itself no more once the person set it.
func TestDeviceClockOnThePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		var aheadMillis atomic.Int64
		view := newSidecarDeviceClockViewController(ctx, func() sidecar.DeviceClockSkew {
			millis := aheadMillis.Load()
			return sidecar.DeviceClockSkew{Known: true, Wrong: millis != 0, DeviceAheadMillis: millis}
		})
		defer view.Close()
		view.Start()
		for _, current := range []struct {
			aheadMillis int64
			textKey     string
			offMinutes  int64
		}{
			{0, "", 0},
			{2*3600*1000 + 29_000, sidecar.DeviceClockAheadTextKey, 120},
			{-(12*60*1000 + 31_000), sidecar.DeviceClockBehindTextKey, 13},
			{0, "", 0},
		} {
			aheadMillis.Store(current.aheadMillis)
			sidecarViewSettle()
			snapshot := *view.GetSnapshot()
			snapshot.Version = 0
			connect.AssertEqual(t, snapshot, SidecarDeviceClockSnapshot{TextKey: current.textKey, OffMinutes: current.offMinutes})
		}
	})
}

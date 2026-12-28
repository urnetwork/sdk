//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_device_clock_page_js.go -- the device's clock on ur.io, where nothing calls DeviceClock: a computer whose clock is
// far off has its requests refused, and the page would only say that something failed (sidecar's DESIGN-MCP.md §51.27). The
// core measures it from api's answers, which name their Date to ur.io (decision 488), so nothing more is asked of anybody.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// How often the measure is read, which asks nobody anything.
const sidecarDeviceClockReadInterval = 10 * time.Second

type SidecarDeviceClockListener interface {
	DeviceClockChanged()
}

// Immutable.
type SidecarDeviceClockSnapshot struct {
	Version int64 `json:"version"`
	// the sentence's key, sidecar.DeviceClockAheadTextKey or sidecar.DeviceClockBehindTextKey; "" while the clock is right or
	// not measured
	TextKey string `json:"text_key"`
	// how far it is off, never below 0, to the minute
	OffMinutes int64 `json:"off_minutes"`
}

// The snapshot's state. Immutable.
type sidecarDeviceClockState struct {
	textKey    string
	offMinutes int64
}

// The device's clock. Its methods return at once and are safe for concurrent use.
type SidecarDeviceClockViewController struct {
	*sidecarView[sidecarDeviceClockState]
	measure func() sidecar.DeviceClockSkew
	reads   sidecarViewAsks
}

// The clock of the browser that the Worker's core runs in, also before it is let in: a wrong clock can be why it isn't.
func (self *Sidecar) OpenDeviceClockViewController(api *Api) *SidecarDeviceClockViewController {
	return newSidecarDeviceClockViewController(self.ctx, func() sidecar.DeviceClockSkew {
		core, _ := self.viewBackends()
		if core == nil {
			return sidecar.DeviceClockSkew{}
		}
		return core.DeviceClockSkew()
	})
}

func newSidecarDeviceClockViewController(ownerCtx context.Context, measure func() sidecar.DeviceClockSkew) *SidecarDeviceClockViewController {
	controller := &SidecarDeviceClockViewController{measure: measure}
	// the measure is in memory: reading it opens no keychain, and is no use of one
	ownerCtx = context.WithValue(ownerCtx, sidecarViewUserKey{}, nil)
	controller.sidecarView = newSidecarView(ownerCtx, defaultSidecarViewSettings(), sidecarDeviceClockState{}, sidecarViewHooks[sidecarDeviceClockState]{
		start: func() { controller.read(0) },
	})
	return controller
}

func (self *SidecarDeviceClockViewController) AddListener(listener SidecarDeviceClockListener) Sub {
	return self.listen(listener.DeviceClockChanged)
}

// Reads the measure after wait, and again as long as the view is shown.
func (self *SidecarDeviceClockViewController) read(wait time.Duration) {
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (sidecar.DeviceClockSkew, error) {
		if err := sidecarViewWait(ctx, wait); err != nil {
			return sidecar.DeviceClockSkew{}, err
		}
		return self.measure(), nil
	}, func(skew sidecar.DeviceClockSkew, err error) {
		if err == nil {
			self.change(func(state *sidecarDeviceClockState) { *state = sidecarDeviceClockStateOf(skew) })
		}
		self.read(sidecarDeviceClockReadInterval)
	})
}

func sidecarDeviceClockStateOf(skew sidecar.DeviceClockSkew) sidecarDeviceClockState {
	textKey := sidecar.DeviceClockTextKey(skew)
	if textKey == "" {
		return sidecarDeviceClockState{}
	}
	off := time.Duration(max(skew.DeviceAheadMillis, -skew.DeviceAheadMillis)) * time.Millisecond
	return sidecarDeviceClockState{textKey: textKey, offMinutes: int64((off + 30*time.Second) / time.Minute)}
}

func (self *SidecarDeviceClockViewController) GetSnapshot() *SidecarDeviceClockSnapshot {
	state, version, _ := self.since(0)
	return &SidecarDeviceClockSnapshot{Version: version, TextKey: state.textKey, OffMinutes: state.offMinutes}
}

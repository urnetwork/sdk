//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_update.go -- the network needs a newer version of URnetwork (sidecar
// DESIGN-COMPUTE.md §16.6's hold; owner decision 1264). Somebody turned on a
// feature that this version doesn't know, so the core follows the network's log
// no further: nothing of the Sidecar is up to date from there. The apps show one
// line over its pages, with the way to update, and what is on the device stays
// readable. The state ends by itself with the version that knows the feature.
//
// An app reads it from its shell (SidecarShellSnapshot.UpdateRequired). ur.io's
// shell has no core, so its page opens this controller in the page's Worker.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

type SidecarUpdateChangeListener interface {
	UpdateChanged()
}

// Whether the network needs a newer version. Immutable.
type SidecarUpdateSnapshot struct {
	Version int64 `json:"version"`
	// show the line; false where it can't be told
	UpdateRequired bool `json:"update_required"`
}

// The core's word, or that of the daemon that holds it. Safe for concurrent use.
type sidecarUpdateSource interface {
	required(ctx context.Context) (bool, error)
	// Calls changed at each event that may have moved the answer, or what holds this
	// device off (sidecarUpdateOwnerSource.standing).
	follow(changed func()) Sub
}

// status's reply, as far as this reads it.
type sidecarUpdateStatus struct {
	UpdateRequired bool                          `json:"update_required"`
	Networks       []*sidecarUpdateNetworkStatus `json:"networks"`
}

type sidecarUpdateNetworkStatus struct {
	NetworkId      *Id  `json:"network_id"`
	UpdateRequired bool `json:"update_required"`
	// nil from an older daemon
	DeviceLimit *sidecar.QuotaRefusal `json:"device_limit"`
}

// The answer for network, one of those the daemon hosts; the daemon's own where it
// names none.
func (self *sidecarUpdateStatus) standingFor(network string) *sidecarUpdateStanding {
	for _, row := range self.Networks {
		if row != nil && row.NetworkId != nil && row.NetworkId.String() == network {
			return &sidecarUpdateStanding{updateRequired: row.UpdateRequired, deviceLimit: row.DeviceLimit}
		}
	}
	return &sidecarUpdateStanding{updateRequired: self.UpdateRequired}
}

// What keeps the whole Sidecar of this device from what is new.
type sidecarUpdateStanding struct {
	updateRequired bool
	// the network has as many devices connected as its plan allows, so this one isn't;
	// nil where it isn't held off so
	deviceLimit *sidecar.QuotaRefusal
}

type sidecarUpdateOwnerSource struct {
	owner *Sidecar
}

// See sidecarUpdateSource.
func (self *sidecarUpdateOwnerSource) required(ctx context.Context) (bool, error) {
	standing, err := self.standing(ctx)
	if err != nil {
		return false, err
	}
	return standing.updateRequired, nil
}

// Nobody asked for it, so it opens no keychain.
func (self *sidecarUpdateOwnerSource) standing(ctx context.Context) (*sidecarUpdateStanding, error) {
	core, remote := self.owner.viewBackends()
	if core != nil {
		return &sidecarUpdateStanding{updateRequired: core.UpdateRequired(), deviceLimit: core.Status().DeviceLimit}, nil
	}
	if remote == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	network := ""
	status, err := sidecarDaemonCall[sidecarUpdateStatus](sidecarQuiet(ctx), remote, sidecarControlMethodStatus, false, func(paired string) any {
		network = paired
		return nil
	})
	if err != nil {
		return nil, err
	}
	return status.standingFor(network), nil
}

// See sidecarUpdateSource.
func (self *sidecarUpdateOwnerSource) follow(changed func()) Sub {
	return self.owner.AddEventListener(&sidecarUpdateHears{changed: changed})
}

type sidecarUpdateHears struct {
	changed func()
}

// See SidecarEventListener. The state starts with an event of its own, and ends
// with one of the core's state.
func (self *sidecarUpdateHears) SidecarEventReceived(event *SidecarEvent) {
	if event == nil {
		return
	}
	switch event.Kind {
	case string(sidecar.SidecarEventUpgradeRequired), string(sidecar.SidecarEventState), string(sidecar.SidecarEventDeviceLimit):
		self.changed()
	}
}

type sidecarUpdateState struct {
	required bool
}

type SidecarUpdateViewController struct {
	*sidecarView[sidecarUpdateState]
	source sidecarUpdateSource

	// the goroutine's own
	asks sidecarViewAsks
}

// Opens whether the network needs a newer version.
func (self *Sidecar) OpenUpdateViewController() *SidecarUpdateViewController {
	return newSidecarUpdateViewController(self.ctx, &sidecarUpdateOwnerSource{owner: self}, defaultSidecarViewSettings())
}

func newSidecarUpdateViewController(ownerCtx context.Context, source sidecarUpdateSource, settings *sidecarViewSettings) *SidecarUpdateViewController {
	self := &SidecarUpdateViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarUpdateState{}, sidecarViewHooks[sidecarUpdateState]{
		start: func() {
			self.keep(source.follow(func() { self.do(self.read) }))
			self.read()
		},
	})
	return self
}

func (self *SidecarUpdateViewController) read() {
	self.asking(true, func() {
		sidecarViewAsk(self.sidecarView, &self.asks, self.source.required, func(required bool, err error) {
			// one that failed says nothing new
			if err == nil {
				self.change(func(state *sidecarUpdateState) { state.required = required })
			}
		})
	})
}

func (self *SidecarUpdateViewController) AddListener(listener SidecarUpdateChangeListener) Sub {
	return self.listen(listener.UpdateChanged)
}

func (self *SidecarUpdateViewController) GetSnapshot() *SidecarUpdateSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot, whatever version the app holds: it is one flag.
func (self *SidecarUpdateViewController) GetSnapshotSince(version int64) *SidecarUpdateSnapshot {
	state, nowVersion, _ := self.since(version)
	return &SidecarUpdateSnapshot{Version: nowVersion, UpdateRequired: state.required}
}

// Asks again.
func (self *SidecarUpdateViewController) Refresh() {
	self.do(self.read)
}

//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_support_automatic_view_controller.go -- the switch for automatic failure
// reports in Support, under what the person's agents may do there (DESIGN-COMPUTE §28.6).
// It is off until the person turns it on, and ends by itself. The screen says what a
// report holds beside the switch, before it is turned on.

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/urnetwork/sidecar"
)

type SidecarSupportAutomaticListener interface {
	SupportAutomaticChanged()
}

// What the switch shows. Immutable.
type SidecarSupportAutomaticSnapshot struct {
	Version int64 `json:"version"`
	// draw the switch: false until the grant is read, and on a device that keeps none
	Shown bool `json:"shown"`
	On    bool `json:"on"`
	// when it ends by itself, 0 while it is off
	UntilMillis int64 `json:"until_millis"`
	// the days it lasts once it is turned on
	DayCount int `json:"day_count"`
	// the network's policy lets no such report go: say so while it is off
	NetworkOff bool `json:"network_off"`
	// the switch can be pressed: it is never kept on by the policy
	CanSet bool `json:"can_set"`
	// what the person set last wasn't kept
	Failed bool `json:"failed"`
	// why the browser's key didn't confirm it: SidecarSaveNoKey or SidecarSaveNotConfirmed, "" for any other reason and in an app
	FailedReason string `json:"failed_reason"`
}

// The grant of the person's network. Safe for concurrent use.
type sidecarSupportAutomaticSource interface {
	sidecarViewMember
	automatic() (*sidecar.SupportAutoView, error)
	setAutomatic(on bool) (*sidecar.SupportAutoView, error)
}

// The snapshot's state. Immutable.
type sidecarSupportAutomaticState struct {
	// nil until it was read
	view *sidecar.SupportAutoView
	busy bool
	// what the last press brought, nil where it was kept
	err error
}

// The switch for automatic failure reports. Its methods return at once and are safe for concurrent use.
type SidecarSupportAutomaticViewController struct {
	*sidecarView[sidecarSupportAutomaticState]
	source sidecarSupportAutomaticSource
	reads  sidecarViewAsks
	sends  sidecarViewSends
}

// The grant of the person signed in to api on this device.
func (self *Sidecar) OpenSupportAutomaticViewController(api *Api) *SidecarSupportAutomaticViewController {
	return newSidecarSupportAutomaticViewController(self.ctx, &sidecarSupportAutomaticCoreSource{
		sidecarNetworkMember: newSidecarNetworkMember(self, api), support: self.Support()}, defaultSidecarViewSettings())
}

func newSidecarSupportAutomaticViewController(ownerCtx context.Context, source sidecarSupportAutomaticSource, settings *sidecarViewSettings) *SidecarSupportAutomaticViewController {
	self := &SidecarSupportAutomaticViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarSupportAutomaticState{}, sidecarViewHooks[sidecarSupportAutomaticState]{
		member: source,
		left: func(state *sidecarSupportAutomaticState) {
			*state = sidecarSupportAutomaticState{}
		},
		start: self.read,
	})
	return self
}

func (self *SidecarSupportAutomaticViewController) AddListener(listener SidecarSupportAutomaticListener) Sub {
	return self.listen(listener.SupportAutomaticChanged)
}

func (self *SidecarSupportAutomaticViewController) read() {
	if self.current().busy {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.reads, func(ctx context.Context) (*sidecar.SupportAutoView, error) {
		return self.source.automatic()
	}, func(view *sidecar.SupportAutoView, err error) {
		if err != nil {
			// what was shown stays, and a grant that can't be read is never shown as off
			return
		}
		self.change(func(state *sidecarSupportAutomaticState) { state.view = view })
	})
}

// Turns the reports on or off, the person's own act. What the switch shows after it is what the core holds, not what was
// pressed.
func (self *SidecarSupportAutomaticViewController) Set(on bool) {
	self.do(func() {
		state := self.current()
		if !state.canSet() || state.view.On == on {
			return
		}
		self.reads.drop()
		self.change(func(state *sidecarSupportAutomaticState) { state.busy, state.err = true, nil })
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*sidecar.SupportAutoView, error) {
			return self.source.setAutomatic(on)
		}, func(view *sidecar.SupportAutoView, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.change(func(state *sidecarSupportAutomaticState) {
				state.busy, state.err = false, err
				if err == nil {
					state.view = view
				}
			})
		})
	})
}

func (self *sidecarSupportAutomaticState) canSet() bool {
	return self.view != nil && !self.busy && (self.view.On || self.view.Network)
}

func (self *SidecarSupportAutomaticViewController) GetSnapshot() *SidecarSupportAutomaticSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSupportAutomaticSnapshot{Version: version, CanSet: state.canSet(), Failed: state.err != nil,
		FailedReason: sidecarSaveKeyReason(state.err)}
	if view := state.view; view != nil {
		snapshot.Shown, snapshot.On, snapshot.DayCount, snapshot.NetworkOff = true, view.On, view.DefaultDays, !view.Network
		if view.On {
			snapshot.UntilMillis = view.ExpiresMillis
		}
	}
	return snapshot
}

type sidecarSupportAutomaticCoreSource struct {
	*sidecarNetworkMember
	support *SidecarSupport
}

func (self *sidecarSupportAutomaticCoreSource) automatic() (*sidecar.SupportAutoView, error) {
	return sidecarSupportAutomaticOf(self.support.AutomaticReports())
}

func (self *sidecarSupportAutomaticCoreSource) setAutomatic(on bool) (*sidecar.SupportAutoView, error) {
	request, err := json.Marshal(&sidecar.SupportAutoSetArgs{On: on})
	if err != nil {
		return nil, err
	}
	return sidecarSupportAutomaticOf(self.support.SetAutomaticReports(string(request)))
}

func sidecarSupportAutomaticOf(viewJson string, err error) (*sidecar.SupportAutoView, error) {
	if err != nil {
		return nil, err
	}
	view := &sidecar.SupportAutoView{}
	if err := json.Unmarshal([]byte(viewJson), view); err != nil {
		return nil, err
	}
	return view, nil
}

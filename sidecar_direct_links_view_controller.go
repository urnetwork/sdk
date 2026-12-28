//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_direct_links_view_controller.go -- "Direct connections", one switch at
// the foot of Account > Bridge (DESIGN-UI BR1; DESIGN.md D-BRIDGE-5, D-PROTO-10):
// whether the network's devices reach each other straight where they can, or
// always through relays. One switch for the whole network, on until an Owner or
// Admin turns it off. A guest's device is never reached directly, either way.

import (
	"context"
	"errors"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

type SidecarDirectLinksViewListener interface {
	// The snapshot changed. Called on a Go thread.
	DirectLinksViewChanged()
}

// Why the last tap did not turn the switch (SidecarDirectLinksSnapshot.ErrorId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarDirectLinksErrorOffline = "offline"
	// the person is no Owner or Admin any more
	SidecarDirectLinksErrorRole   = "role"
	SidecarDirectLinksErrorFailed = "failed"
)

// The row as it is now. Immutable.
type SidecarDirectLinksSnapshot struct {
	Version int64 `json:"version"`
	// the row is there in the state content alone; every other leaves it out
	Read *SidecarReadState `json:"read"`
	// where the switch stands, on its way included, and so which line is under it
	On bool `json:"on"`
	// the switch answers a tap. False with IsFixed, and while one is on its way
	CanChange bool `json:"can_change"`
	Saving    bool `json:"saving"`
	// this person or this device can't change it: say who can
	IsFixed bool `json:"is_fixed"`
	// a SidecarDirectLinksError* value, "" for none
	ErrorId string `json:"error_id"`
}

type sidecarDirectLinksState struct {
	read      sidecarRead
	on        bool
	mayChange bool
	saving    bool
	next      bool
	errorId   string
}

// Where the row reads and writes.
type sidecarDirectLinksSource interface {
	sidecarViewMember
	status(ctx context.Context) (*sidecar.DirectLinksStatus, error)
	set(ctx context.Context, on bool) error
	listen(changed func()) Sub
}

// The row's controller. It is safe for concurrent use.
type SidecarDirectLinksViewController struct {
	*sidecarView[sidecarDirectLinksState]
	source sidecarDirectLinksSource

	reader *sidecarReader[sidecarDirectLinksState, *sidecar.DirectLinksStatus]
	pace   sidecarViewPace
	writes sidecarViewSends
}

// Opens the row for the member signed in to api.
func (self *Sidecar) OpenDirectLinksViewController(api *Api) *SidecarDirectLinksViewController {
	return newSidecarDirectLinksViewController(self.ctx, &sidecarDirectLinksCoreSource{sidecarNetworkMember: newSidecarNetworkMember(self, api), settings: defaultSidecarDirectLinksSettings()}, defaultSidecarViewSettings())
}

func newSidecarDirectLinksViewController(ownerCtx context.Context, source sidecarDirectLinksSource, settings *sidecarViewSettings) *SidecarDirectLinksViewController {
	self := &SidecarDirectLinksViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarDirectLinksState{}, sidecarViewHooks[sidecarDirectLinksState]{
		member: source,
		left: func(state *sidecarDirectLinksState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.pace, source.listen, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		forget: func(state *sidecarDirectLinksState) {
			if state.read.hidden != "" {
				*state = sidecarDirectLinksState{read: state.read}
			}
		},
	})
	self.reader = &sidecarReader[sidecarDirectLinksState, *sidecar.DirectLinksStatus]{
		view:   self.sidecarView,
		readOf: func(state *sidecarDirectLinksState) *sidecarRead { return &state.read },
		read:   source.status,
		set: func(state *sidecarDirectLinksState, status *sidecar.DirectLinksStatus) bool {
			state.on, state.mayChange = status.On, status.MayChange
			return false
		},
	}
	return self
}

func (self *SidecarDirectLinksViewController) AddListener(listener SidecarDirectLinksViewListener) Sub {
	return self.listen(listener.DirectLinksViewChanged)
}

func (self *SidecarDirectLinksViewController) GetSnapshot() *SidecarDirectLinksSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarDirectLinksViewController) GetSnapshotSince(version int64) *SidecarDirectLinksSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarDirectLinksSnapshot{
		Version: nowVersion, Read: state.read.snapshot(), On: state.on, CanChange: state.canChange(), Saving: state.saving, ErrorId: state.errorId,
	}
	snapshot.IsFixed = snapshot.Read.State == SidecarReadContent && !state.mayChange
	if state.saving {
		snapshot.On = state.next
	}
	return snapshot
}

func (self *sidecarDirectLinksState) canChange() bool {
	return self.read.hidden == "" && self.read.answered && self.mayChange && !self.saving
}

// Turns the switch as the person did. What it stands at already changes nothing.
func (self *SidecarDirectLinksViewController) SetOn(on bool) {
	self.do(func() {
		if state := self.current(); !state.canChange() || state.on == on {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarDirectLinksState) {
			state.saving, state.next, state.errorId = true, on, ""
		})
		sidecarViewSend(self.sidecarView, &self.writes, func(ctx context.Context) (bool, error) {
			return on, self.source.set(ctx, on)
		}, func(on bool, err error) {
			sidecarViewSet(self.sidecarView, func(state *sidecarDirectLinksState) {
				state.saving = false
				if err != nil {
					state.errorId = sidecarDirectLinksErrorOf(err)
				} else {
					state.on = on
				}
			})
			if !self.stopped {
				self.reader.ask(false)
			}
		})
	})
}

func sidecarDirectLinksErrorOf(err error) string {
	switch {
	case sidecarIsOffline(err):
		return SidecarDirectLinksErrorOffline
	case sidecarTeamAccessIs(err, sidecar.ErrServiceSettingsSigner):
		return SidecarDirectLinksErrorRole
	}
	return SidecarDirectLinksErrorFailed
}

type sidecarDirectLinksSettings struct {
	// how long a tap may take: the save returns once this device took the network's new settings
	SaveTimeout time.Duration
	// between the reads while the row is shown and a daemon has the network, which tells of no change
	FollowInterval time.Duration
}

func defaultSidecarDirectLinksSettings() *sidecarDirectLinksSettings {
	return &sidecarDirectLinksSettings{
		SaveTimeout:    60 * time.Second,
		FollowInterval: 30 * time.Second,
	}
}

// The core in this process, or the daemon that has the network.
type sidecarDirectLinksCoreSource struct {
	*sidecarNetworkMember
	settings *sidecarDirectLinksSettings
}

// The daemon's two methods, as `ur admin settings` names them (sidecar/cli/admin_settings_cmd.go), which the sdk cannot
// import.
const (
	sidecarControlMethodDirectLinksShow = "admin.settings.show"
	sidecarControlMethodDirectLinksSet  = "admin.settings"
)

type sidecarControlDirectLinksParams struct {
	Network     string `json:"network,omitempty"`
	DirectLinks string `json:"direct_links,omitempty"`
}

type sidecarControlDirectLinksReply struct {
	DirectLinks string `json:"direct_links"`
	MayChange   bool   `json:"may_change"`
}

func (self *sidecarDirectLinksCoreSource) status(ctx context.Context) (*sidecar.DirectLinksStatus, error) {
	if self.core != nil {
		status, err := self.core.DirectLinks()
		return status, sidecarDirectLinksReadError(err)
	}
	if self.remote == nil {
		return nil, &sidecarReadError{state: SidecarReadUnavailable}
	}
	reply, err := sidecarDaemonCall[sidecarControlDirectLinksReply](ctx, self.remote, sidecarControlMethodDirectLinksShow, false, func(network string) any {
		return &sidecarControlDirectLinksParams{Network: network}
	})
	if err != nil {
		return nil, sidecarDirectLinksReadError(err)
	}
	return &sidecar.DirectLinksStatus{On: reply.DirectLinks != "off", MayChange: reply.MayChange}, nil
}

// A device that holds no settings of its network, as one that is still joining, has no row.
func sidecarDirectLinksReadError(err error) error {
	if err != nil && sidecarTeamAccessIs(err, sidecar.ErrSidecarActNoAuthority) {
		return &sidecarReadError{state: SidecarReadUnavailable, cause: err}
	}
	return err
}

func (self *sidecarDirectLinksCoreSource) set(ctx context.Context, on bool) error {
	ctx, cancel := sidecar.WithRequestTimeout(ctx, nil, self.settings.SaveTimeout)
	defer cancel()
	if self.core != nil {
		return self.core.SetDirectLinks(ctx, on, sidecar.SidecarActConfirmed)
	}
	if self.remote == nil {
		return errors.New("no sidecar has the network")
	}
	word := "off"
	if on {
		word = "on"
	}
	_, err := sidecarDaemonCall[sidecarControlDirectLinksReply](ctx, self.remote, sidecarControlMethodDirectLinksSet, true, func(network string) any {
		return &sidecarControlDirectLinksParams{Network: network, DirectLinks: word}
	})
	return err
}

// The core's state, its network's settings where they are here, and a look now and then where a daemon has them.
func (self *sidecarDirectLinksCoreSource) listen(changed func()) Sub {
	ctx, cancel := context.WithCancel(self.owner.ctx)
	events := self.owner.AddEventListener(sidecarDirectLinksListening(changed))
	go connect.HandleError(func() {
		for sidecarViewWait(ctx, self.settings.FollowInterval) == nil {
			changed()
		}
	})
	return newSub(func() {
		cancel()
		events.Close()
	})
}

type sidecarDirectLinksListening func()

func (self sidecarDirectLinksListening) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventState) {
		self()
	}
}

//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_own_keys_view_controller_page.go -- the switch "Members' own keys" of a Team on ur.io (DESIGN-UI.md's TM7;
// sidecar_team_own_keys.go has it for the apps). The page's own Team is the server's, which knows nothing of the Team's
// rules, so this reads them from the log that the Worker's core verified, and changes them with this browser's key.
//
// Either way is asked for in the key origin's own sheet, which names the Team and says what changes for whom, with the
// person's passkey: the core asks for it right before the save (sidecar's SetMemberProviderKeys), and refuses whoever may
// not change the rules before anybody is asked. So a press here is no confirmation, and the page needs no question of its
// own.

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamOwnKeysViewListener interface {
	TeamOwnKeysChanged()
}

// The switch as it is now.
type SidecarTeamOwnKeysSnapshot struct {
	Version int64 `json:"version"`
	// as SidecarTeamSnapshot has it, whose Change is never one to confirm: nil for a Team that takes no such rules, and
	// until the first read answered or failed
	OwnKeys *SidecarTeamOwnKeys `json:"own_keys"`
	// of a change that failed with SidecarTeamErrorPresence: a SidecarPresenceKey* value
	PresenceId string `json:"presence_id"`
}

type sidecarTeamOwnKeysPageState struct {
	keys    sidecarTeamOwnKeysState
	offline bool
}

// What the controller reads and changes.
type sidecarTeamOwnKeysPageSource interface {
	listen(changed func()) Sub
	ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error)
	// Asks the person, and saves what they confirmed.
	setOwnKeys(ctx context.Context, allowed bool) error
	coreOffline() bool
}

// The controller. Safe for concurrent use.
type SidecarTeamOwnKeysViewController struct {
	*sidecarView[sidecarTeamOwnKeysPageState]
	source sidecarTeamOwnKeysPageSource

	// the goroutine's own
	reader *sidecarReader[sidecarTeamOwnKeysPageState, sidecarTeamOwnKeysNow]
	sends  sidecarViewSends
	nextId int64
}

// Close it with the screen: a question that is open then ends, and nothing is saved.
func (self *Sidecar) OpenTeamOwnKeysViewController(api *Api) *SidecarTeamOwnKeysViewController {
	return newSidecarTeamOwnKeysViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamOwnKeysViewController(ctx context.Context, source sidecarTeamOwnKeysPageSource, member sidecarViewMember) *SidecarTeamOwnKeysViewController {
	self := &SidecarTeamOwnKeysViewController{source: source}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamOwnKeysPageState{}, sidecarViewHooks[sidecarTeamOwnKeysPageState]{
		member: member,
		left:   func(state *sidecarTeamOwnKeysPageState) { *state = sidecarTeamOwnKeysPageState{} },
		start: func() {
			self.keep(source.listen(func() { self.do(self.look) }))
			self.look()
		},
	})
	self.reader = &sidecarReader[sidecarTeamOwnKeysPageState, sidecarTeamOwnKeysNow]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamOwnKeysPageState) *sidecarRead { return &state.keys.read },
		read: func(ctx context.Context) (sidecarTeamOwnKeysNow, error) {
			now, err := source.ownKeys(ctx)
			if err != nil {
				return sidecarTeamOwnKeysNow{}, &sidecarReadError{offline: source.coreOffline(), id: sidecarTeamErrorOf(err).code}
			}
			return *now, nil
		},
		set: func(state *sidecarTeamOwnKeysPageState, now sidecarTeamOwnKeysNow) bool { return state.keys.set(now) },
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamOwnKeysViewController) AddListener(listener SidecarTeamOwnKeysViewListener) Sub {
	return self.listen(listener.TeamOwnKeysChanged)
}

func (self *SidecarTeamOwnKeysViewController) look() {
	if offline := self.source.coreOffline(); offline != self.current().offline {
		self.change(func(state *sidecarTeamOwnKeysPageState) { state.offline = offline })
	}
	// what is on its way is read once it is made
	if !self.current().keys.sending() {
		self.reader.ask(false)
	}
}

func (self *SidecarTeamOwnKeysViewController) setChange(change *sidecarTeamOwnKeysChange) {
	self.change(func(state *sidecarTeamOwnKeysPageState) { state.keys.change = change })
}

// Asks the person whether the members may use keys of their own from now on, or no longer.
func (self *SidecarTeamOwnKeysViewController) OpenOwnKeys(allowed bool) {
	self.do(func() {
		state := self.current()
		if state.keys.now.absent || state.keys.reason(state.offline) != "" || state.keys.now.allowed == allowed {
			return
		}
		// a read that is out would answer with what was before
		self.reader.drop()
		self.nextId += 1
		sending := sidecarTeamOwnKeysChange{id: self.nextId, allowed: allowed, step: SidecarTeamStepSending}
		self.setChange(&sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.setOwnKeys(ctx, allowed)
		}, func(_ struct{}, err error) {
			if current := self.current().keys.change; current == nil || current.id != sending.id {
				// the person's enrollment ended meanwhile
				return
			}
			if err != nil {
				failed := sending
				failed.step, failed.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
				self.setChange(&failed)
				self.look()
				return
			}
			// the rules that this browser follows may still be those from before: their next entry is read
			self.change(func(state *sidecarTeamOwnKeysPageState) { state.keys.made(allowed) })
		})
	})
}

// Closes the change id that failed.
func (self *SidecarTeamOwnKeysViewController) CloseOwnKeys(id int64) {
	self.do(func() {
		if keys := &self.current().keys; keys.change != nil && keys.change.id == id && !keys.sending() {
			self.setChange(nil)
		}
	})
}

// The snapshot now.
func (self *SidecarTeamOwnKeysViewController) GetSnapshot() *SidecarTeamOwnKeysSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamOwnKeysSnapshot{Version: version, OwnKeys: state.keys.snapshot(state.offline)}
	if change := state.keys.change; change != nil {
		snapshot.PresenceId = change.err.presence()
	}
	return snapshot
}

func (self *sidecarTeamAccessPageSource) coreOffline() bool {
	core, err := self.core()
	return err == nil && core.Status().State == sidecar.SidecarStateOffline
}

// See sidecarTeamOwnKeysPageSource.
func (self *sidecarTeamAccessPageSource) ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error) {
	core, err := self.core()
	if err != nil {
		return nil, err
	}
	members, err := core.MemberProviderKeys()
	switch {
	case errors.Is(err, sidecar.ErrAuthFeatureOff):
		return &sidecarTeamOwnKeysNow{absent: true}, nil
	case err != nil:
		return nil, err
	}
	return sidecarTeamOwnKeysRead(members), nil
}

// See sidecarTeamOwnKeysPageSource.
func (self *sidecarTeamAccessPageSource) setOwnKeys(ctx context.Context, allowed bool) error {
	core, err := self.core()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	err = core.SetMemberProviderKeys(ctx, allowed, sidecar.SidecarActConfirmed)
	if errors.Is(err, sidecar.ErrMemberProviderKeysRefused) {
		return &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	return sidecarTeamPageError(err, sidecarTeamRulesSaveError)
}

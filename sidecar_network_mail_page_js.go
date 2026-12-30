//go:build !ios_extension && js && !sidecar_page

package sdk

// sidecar_network_mail_page_js.go -- mail turned off for the whole network, and on
// again, on ur.io's Burner settings (DESIGN-UI.md B21; owner decisions 1166 and
// 1257). The page asks with the person's own sign-in, which its Worker does not
// have. What stands, and which of the two is offered, are the mail records' in the
// Worker (SidecarMailRecordsSnapshot.TurnedOff, CanTurnOff, CanTurnOn): the page
// refreshes them once this is done.

import (
	"context"
)

// What the last press asked for (SidecarNetworkMailSnapshot.Act).
const (
	SidecarNetworkMailActNone    = ""
	SidecarNetworkMailActTurnOff = "turn_off"
	SidecarNetworkMailActTurnOn  = "turn_on"
)

// Hears the snapshot change.
type SidecarNetworkMailListener interface {
	NetworkMailChanged()
}

type SidecarNetworkMailSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarNetworkMailAct* value
	Act string `json:"act"`
	// SidecarTeamStepSending, Done or Failed, "" before the first
	StateId string `json:"state_id"`
	// why it failed, "" for none; the message is the server's, shown under the page's own
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

type sidecarNetworkMailSwitchState struct {
	act  string
	step string
	err  *sidecarTeamError
}

// The controller. Safe for concurrent use.
type SidecarNetworkMailViewController struct {
	*sidecarView[sidecarNetworkMailSwitchState]
	turn func(ctx context.Context, on bool) error

	// the goroutine's own
	sends sidecarViewSends
}

// Opens the switch of the network's mail, for the person signed in to this Api.
func (self *Api) OpenSidecarNetworkMailViewController() *SidecarNetworkMailViewController {
	team := sidecarTeamOfPage(self)
	return newSidecarNetworkMailViewController(self.ctx, newSidecarViewPersonMember(nil, self), func(ctx context.Context, on bool) error {
		// the page's Team asks with no Api until one is set, and this may be the first screen that needs it
		if team.currentApi() != self {
			team.SetApi(self)
		}
		refusal := team.switchNetworkMail(ctx, sidecarTeamCredentialOf(self.networkCredential()), on)
		if refusal == nil {
			return nil
		}
		return sidecarTeamWriteError(sidecarTeamAnswerError(refusal))
	})
}

func newSidecarNetworkMailViewController(
	ctx context.Context,
	member sidecarViewMember,
	turn func(ctx context.Context, on bool) error,
) *SidecarNetworkMailViewController {
	self := &SidecarNetworkMailViewController{turn: turn}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarNetworkMailSwitchState{}, sidecarViewHooks[sidecarNetworkMailSwitchState]{
		member: member,
		left: func(state *sidecarNetworkMailSwitchState) {
			*state = sidecarNetworkMailSwitchState{}
		},
	})
	return self
}

func (self *SidecarNetworkMailViewController) AddListener(listener SidecarNetworkMailListener) Sub {
	return self.listen(listener.NetworkMailChanged)
}

// Turns mail off for the whole network: an Owner's or Admin's press, once they
// confirmed what it does.
func (self *SidecarNetworkMailViewController) TurnOff() {
	self.send(SidecarNetworkMailActTurnOff, false)
}

// Turns it on again after that.
func (self *SidecarNetworkMailViewController) TurnOn() {
	self.send(SidecarNetworkMailActTurnOn, true)
}

func (self *SidecarNetworkMailViewController) send(act string, on bool) {
	self.do(func() {
		if self.current().step == SidecarTeamStepSending {
			return
		}
		self.change(func(state *sidecarNetworkMailSwitchState) {
			state.act, state.step, state.err = act, SidecarTeamStepSending, nil
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
			return on, self.turn(ctx, on)
		}, func(_ bool, err error) {
			self.change(func(state *sidecarNetworkMailSwitchState) {
				state.step, state.err = SidecarTeamStepDone, sidecarTeamErrorOf(err)
				if err != nil {
					state.step = SidecarTeamStepFailed
				}
			})
		})
	})
}

func (self *SidecarNetworkMailViewController) GetSnapshot() *SidecarNetworkMailSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarNetworkMailViewController) GetSnapshotSince(version int64) *SidecarNetworkMailSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarNetworkMailSnapshot{Version: nowVersion, Act: state.act, StateId: state.step}
	snapshot.ErrorId, snapshot.ErrorMessage = state.err.snapshot()
	return snapshot
}

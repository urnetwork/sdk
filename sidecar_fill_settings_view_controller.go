//go:build !ios_extension && !js

package sdk

// sidecar_fill_settings_view_controller.go -- Settings > Fill in other apps, on
// Apple's systems (DESIGN-UI.md B8; Q-UI-10): whether the system asks Burner to
// fill passwords, passkeys, codes and addresses, and what fills now.
//
// The person turns it on and off in the system's own settings, and only there,
// so the page has one button that leads to them. The rest goes by itself
// (sidecar_app_host_fill.go).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarFillSettingsViewListener interface {
	FillSettingsViewChanged()
}

// What the page shows (SidecarFillSettingsSnapshot.StateId), "" until it is
// known.
const (
	// this device or this build can't, and no row leads here
	SidecarFillUnavailable = "unavailable"
	// the device has no passcode, so nothing could ask the person before a fill
	SidecarFillNoPasscode = "no_passcode"
	// the system doesn't ask Burner: TurnOn
	SidecarFillOff = "off"
	// it does, and the logins are on their way
	SidecarFillPreparing = "preparing"
	// it does, and there are none here to fill: ProblemId says why
	SidecarFillNotReady = "not_ready"
	// it fills. A ProblemId says why what it fills may be older than the vault
	SidecarFillOn = "on"
)

// Why the logins can't be brought up to date (SidecarFillSettingsSnapshot
// .ProblemId), "" for nothing.
const (
	// the person's own device that has the mail doesn't answer now
	SidecarFillProblemReceiverAway = "receiver_away"
	// another device has the mail, and this one isn't paired with it
	SidecarFillProblemNotPaired = "not_paired"
	// Burner isn't set up, or mail is turned off
	SidecarFillProblemNoBurner = "no_burner"
	// this device may not read the person's logins yet
	SidecarFillProblemNotAllowed = "not_allowed"
	// anything else: it is tried again by itself
	SidecarFillProblemFailed = "failed"
)

// The page now. Immutable. Version rises with every change.
type SidecarFillSettingsSnapshot struct {
	Version int64 `json:"version"`
	// a SidecarFill* state
	StateId string `json:"state_id"`
	// a SidecarFillProblem* value
	ProblemId string `json:"problem_id"`
	// how many logins and passkeys it fills, and when they were last found right,
	// in ms since the epoch; both 0 where this run of the app hasn't looked
	LoginCount      int   `json:"login_count"`
	CheckedAtMillis int64 `json:"checked_at_millis"`
	// the vault has more logins, and only those changed last are filled
	MoreLogins bool `json:"more_logins"`
	// how many logins that the person saved while filling aren't in Burner. They
	// can be filled all the same
	WaitingCount int `json:"waiting_count"`
	// TurnOn leads the person to the system's switch
	CanTurnOn bool `json:"can_turn_on"`
}

type SidecarFillSettingsViewController struct {
	*sidecarView[sidecarAppFillState]
	// nil where nothing can fill
	fill *sidecarAppFill
}

// Opens Settings > Fill in other apps. It ends with its Close.
func (self *SidecarAppHost) OpenFillSettingsViewController() *SidecarFillSettingsViewController {
	return newSidecarFillSettingsViewController(self.ctx, self.fillNow(), defaultSidecarViewSettings())
}

func newSidecarFillSettingsViewController(ownerCtx context.Context, fill *sidecarAppFill, settings *sidecarViewSettings) *SidecarFillSettingsViewController {
	self := &SidecarFillSettingsViewController{fill: fill}
	first := sidecarAppFillState{systemId: SidecarFillSystemUnavailable}
	if fill != nil {
		first = fill.getState()
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, first, sidecarViewHooks[sidecarAppFillState]{
		start: func() {
			if fill == nil {
				return
			}
			id := fill.listeners.Add(func() { self.do(self.read) })
			self.keep(newSub(func() { fill.listeners.Remove(id) }))
			self.read()
			fill.look()
		},
	})
	return self
}

func (self *SidecarFillSettingsViewController) read() {
	now := self.fill.getState()
	self.change(func(state *sidecarAppFillState) { *state = now })
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarFillSettingsViewController) AddListener(listener SidecarFillSettingsViewListener) Sub {
	return self.listen(listener.FillSettingsViewChanged)
}

// Looks again: the person's Retry, and their return from the system's settings.
func (self *SidecarFillSettingsViewController) Refresh() {
	self.do(func() {
		if self.fill != nil {
			self.fill.look()
		}
	})
}

// Shows the system's own question or page, where the person turns Burner on.
func (self *SidecarFillSettingsViewController) TurnOn() {
	self.do(func() {
		if self.fill == nil || !self.current().canTurnOn() {
			return
		}
		// it may wait for the person's answer
		go trace(func() {
			self.fill.host.TurnOn()
			self.fill.look()
		})
	})
}

func (self *sidecarAppFillState) canTurnOn() bool {
	return self.systemId == SidecarFillSystemOff
}

func (self *sidecarAppFillState) stateId() string {
	switch self.systemId {
	case SidecarFillSystemOff:
		return SidecarFillOff
	case SidecarFillSystemNoPasscode:
		return SidecarFillNoPasscode
	case SidecarFillSystemUnavailable:
		return SidecarFillUnavailable
	case "":
		return ""
	}
	switch {
	case self.ready:
		return SidecarFillOn
	case self.problemId != "":
		return SidecarFillNotReady
	}
	return SidecarFillPreparing
}

func (self *SidecarFillSettingsViewController) GetSnapshot() *SidecarFillSettingsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarFillSettingsSnapshot{
		Version: version, StateId: state.stateId(), LoginCount: state.loginCount, MoreLogins: state.more, WaitingCount: state.waitingCount,
		CanTurnOn: state.canTurnOn(),
	}
	if !state.checkedAt.IsZero() {
		snapshot.CheckedAtMillis = state.checkedAt.UnixMilli()
	}
	if snapshot.StateId == SidecarFillOn || snapshot.StateId == SidecarFillNotReady {
		snapshot.ProblemId = state.problemId
	}
	return snapshot
}

func sidecarFillProblemOf(err error) string {
	if errors.Is(err, sidecar.ErrMailUnbound) {
		return SidecarFillProblemNoBurner
	}
	switch sidecarMailCodeOf(err) {
	case sidecarMailCodeHolderOffline:
		return SidecarFillProblemReceiverAway
	case sidecarMailCodeOnReceiver:
		return SidecarFillProblemNotPaired
	case sidecarMailCodeTurnedOff, sidecarMailCodeNoMailbox, sidecarMailCodeUnavailable:
		return SidecarFillProblemNoBurner
	case sidecarMailCodeNotConsented:
		return SidecarFillProblemNotAllowed
	}
	return SidecarFillProblemFailed
}

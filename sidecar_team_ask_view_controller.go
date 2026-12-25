//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_team_ask_view_controller.go -- an invited person's first device, once
// they joined the Team and opened it (DESIGN-UI.md's TM2; D-UI-83): it asks to be
// let in with the invitation they were sent, and shows its safety number, which
// the person who invited them compares.
//
//   - Joining gave the server the bearer alone. The rest of the invitation is this
//     device's proof, and goes to the inviting person's device through the server,
//     which can't check it, as a code made with it, never as it is.
//   - The invitation stays the app's: SetInvite says whether it is a whole one, and
//     Ask is given it again. No snapshot has it, and the app forgets it once
//     Asked. A person who opened the app without it pastes the link again.
//   - The device waits until the Team's config lets it in. It asks again by itself
//     while the page is open, since a request can be lost.

import (
	"context"
	"strings"
	"time"
)

// Where this device stands (SidecarTeamAskSnapshot.DeviceId).
const (
	// it asked nobody yet
	SidecarTeamAskNone = "none"
	// it asked, and the person who sent the invitation has to approve it
	SidecarTeamAskWaits = "waits"
	// the Team let it in
	SidecarTeamAskIn = "in"
)

// Why the invitation is not one this device can ask with
// (SidecarTeamAskSnapshot.InviteErrorId), beside SidecarTeamFieldInvalid.
const (
	// an invitation whose last part was cut off: the person needs the whole link
	SidecarTeamAskPartInvite = "part"
	// it is for another Team than the one this device opened
	SidecarTeamAskOtherTeam = "other_team"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamAskViewListener interface {
	TeamAskChanged()
}

// The page as it is now.
type SidecarTeamAskSnapshot struct {
	Version int64 `json:"version"`
	// of where this device stands
	Read *SidecarReadState `json:"read"`
	// SidecarTeamAskNone, SidecarTeamAskWaits or SidecarTeamAskIn, "" until read
	DeviceId string `json:"device_id"`
	// this device's own: 12 groups of 5 digits, for three lines of four; none
	// until it is known
	SafetyNumber *StringList `json:"safety_number"`

	// what the person gave is a whole invitation
	HasInvite bool `json:"has_invite"`
	// SidecarTeamFieldInvalid, SidecarTeamAskPartInvite or SidecarTeamAskOtherTeam,
	// else ""
	InviteErrorId string `json:"invite_error_id"`
	CanAsk        bool   `json:"can_ask"`

	// of asking: SidecarTeamStepEdit, SidecarTeamStepSending, SidecarTeamStepDone
	// or SidecarTeamStepFailed
	StateId      string `json:"state_id"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// Where this device stands with the Team's config, as it last verified it.
type sidecarTeamAskDevice struct {
	letIn        bool
	waits        bool
	safetyNumber string
}

// Where the calls go. Safe for concurrent use.
type sidecarTeamAskSource interface {
	// Tells when the Team or its config moved, until the answer closes.
	listen(changed func()) Sub
	// Whether the last part of an invitation is all there.
	wholeInvite(invite string) bool
	// A device that waits asks again with it, when that is due.
	askDevice(ctx context.Context) (*sidecarTeamAskDevice, error)
	// Asks with the whole invitation.
	ask(ctx context.Context, invite string) error
}

type sidecarTeamAskState struct {
	read   sidecarRead
	device *sidecarTeamAskDevice

	hasInvite   bool
	inviteError string
	step        string
	err         *sidecarTeamError
}

type sidecarTeamAskSettings struct {
	// While the device waits and the page is open, how often it looks again, which
	// also sends its request again.
	WaitInterval time.Duration
}

func defaultSidecarTeamAskSettings() *sidecarTeamAskSettings {
	return &sidecarTeamAskSettings{
		WaitInterval: 15 * time.Second,
	}
}

// The controller. Safe for concurrent use.
type SidecarTeamAskViewController struct {
	*sidecarView[sidecarTeamAskState]
	source   sidecarTeamAskSource
	settings *sidecarTeamAskSettings

	// the goroutine's own
	reader *sidecarReader[sidecarTeamAskState, *sidecarTeamAskDevice]
	sends  sidecarViewSends
	pace   sidecarViewPace
	// ends the look that is due next
	stopNext context.CancelFunc
}

// Asking to be let into the Team of the person signed in to api, as this device.
// Close it with the page.
func (self *Sidecar) OpenTeamAskViewController(api *Api) *SidecarTeamAskViewController {
	return newSidecarTeamAskViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api), defaultSidecarTeamAskSettings())
}

func newSidecarTeamAskViewController(ctx context.Context, source sidecarTeamAskSource, member sidecarViewMember, settings *sidecarTeamAskSettings) *SidecarTeamAskViewController {
	self := &SidecarTeamAskViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamAskState{step: SidecarTeamStepEdit}, sidecarViewHooks[sidecarTeamAskState]{
		member: member,
		left: func(state *sidecarTeamAskState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.pace, self.source.listen, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		stop: self.stopWaiting,
	})
	self.reader = &sidecarReader[sidecarTeamAskState, *sidecarTeamAskDevice]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamAskState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarTeamAskDevice, error) {
			device, err := source.askDevice(ctx)
			if err != nil {
				return nil, sidecarTeamReadError(err, false)
			}
			return device, nil
		},
		set: func(state *sidecarTeamAskState, device *sidecarTeamAskDevice) bool {
			state.device = device
			return false
		},
		done: func(err error) {
			self.lookAgain()
		},
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamAskViewController) AddListener(listener SidecarTeamAskViewListener) Sub {
	return self.listen(listener.TeamAskChanged)
}

func (self *SidecarTeamAskViewController) stopWaiting() {
	if self.stopNext != nil {
		self.stopNext()
		self.stopNext = nil
	}
}

// Looks again after WaitInterval, until the device is in.
func (self *SidecarTeamAskViewController) lookAgain() {
	self.stopWaiting()
	if device := self.current().device; device != nil && device.letIn {
		return
	}
	ctx, cancel := context.WithCancel(self.ctx)
	self.stopNext = cancel
	go func() {
		defer cancel()
		if sidecarViewWait(ctx, self.settings.WaitInterval) != nil {
			return
		}
		self.do(func() {
			// one stopped, or replaced, meanwhile looks no more
			if ctx.Err() == nil {
				self.reader.ask(false)
			}
		})
	}()
}

// Looks again, as the person asked.
func (self *SidecarTeamAskViewController) Refresh() {
	self.do(func() {
		self.reader.ask(true)
	})
}

// What the person typed, pasted or opened: an invitation, its link, or a message
// that has either.
func (self *SidecarTeamAskViewController) SetInvite(text string) {
	hasInvite, inviteError := false, ""
	switch {
	case strings.TrimSpace(text) == "":
	case sidecarTeamInviteOf(text) == "":
		inviteError = SidecarTeamFieldInvalid
	case !self.source.wholeInvite(sidecarTeamWholeInviteOf(text)):
		inviteError = SidecarTeamAskPartInvite
	default:
		hasInvite = true
	}
	self.do(func() {
		if self.current().step == SidecarTeamStepSending {
			return
		}
		self.change(func(state *sidecarTeamAskState) {
			state.hasInvite, state.inviteError = hasInvite, inviteError
			state.step, state.err = SidecarTeamStepEdit, nil
		})
	})
}

func (self *sidecarTeamAskState) canAsk() bool {
	return self.hasInvite && self.inviteError == "" && self.device != nil && !self.device.letIn &&
		(self.step == SidecarTeamStepEdit || self.step == SidecarTeamStepFailed)
}

// Asks with the invitation in text, which SetInvite was given. Asking again with
// another replaces the first.
func (self *SidecarTeamAskViewController) Ask(text string) {
	invite := newSidecarTeamSecret([]byte(sidecarTeamWholeInviteOf(text)))
	self.do(func() {
		if invite == nil || !self.current().canAsk() {
			invite.clear()
			return
		}
		self.change(func(state *sidecarTeamAskState) {
			state.step, state.err = SidecarTeamStepSending, nil
		})
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.ask(ctx, invite.text())
		}, func(_ struct{}, err error) {
			invite.clear()
			self.change(func(state *sidecarTeamAskState) {
				refusal := sidecarTeamErrorOf(err)
				switch {
				case refusal == nil:
					state.step, state.hasInvite = SidecarTeamStepDone, false
				case refusal.code == SidecarTeamAskOtherTeam:
					state.step, state.hasInvite, state.inviteError = SidecarTeamStepEdit, false, refusal.code
				default:
					state.step, state.err = SidecarTeamStepFailed, refusal
				}
			})
			self.reader.ask(false)
		})
	})
}

// The snapshot now. The page has no list, so it is always whole.
func (self *SidecarTeamAskViewController) GetSnapshot() *SidecarTeamAskSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamAskSnapshot{
		Version:       version,
		Read:          state.read.snapshot(),
		SafetyNumber:  NewStringList(),
		HasInvite:     state.hasInvite,
		InviteErrorId: state.inviteError,
		CanAsk:        state.canAsk(),
		StateId:       state.step,
	}
	snapshot.ErrorId, snapshot.ErrorMessage = state.err.snapshot()
	if state.device != nil {
		snapshot.SafetyNumber.addAll(sidecarSafetyNumberGroups(state.device.safetyNumber)...)
		switch {
		case state.device.letIn:
			snapshot.DeviceId = SidecarTeamAskIn
		case state.device.waits:
			snapshot.DeviceId = SidecarTeamAskWaits
		default:
			snapshot.DeviceId = SidecarTeamAskNone
		}
	}
	return snapshot
}

// The invitation in text with its last part, which is not checked: what this
// device takes a "#" to separate, a link may write as "%23". "" for text without.
func sidecarTeamWholeInviteOf(text string) string {
	bearer := sidecarTeamInviteOf(text)
	if bearer == "" {
		return ""
	}
	_, rest, _ := strings.Cut(text, bearer)
	fragment, ok := strings.CutPrefix(rest, "#")
	if !ok {
		if fragment, ok = strings.CutPrefix(rest, "%23"); !ok {
			return ""
		}
	}
	if end := strings.IndexFunc(fragment, func(r rune) bool {
		return !('a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '-' || r == '_')
	}); 0 <= end {
		fragment = fragment[:end]
	}
	return bearer + "#" + fragment
}

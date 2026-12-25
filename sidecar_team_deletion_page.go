//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

// sidecar_team_deletion_page.go -- the person's yes to deleting their Team on ur.io, by the browser's own key (owner
// decision 1316).
//
// It deletes nothing. The server takes the deletion from the Owner's own sign-in, which the page has and its Worker
// hasn't. What the Worker has is the role as the network's log signs it, and the key. So the page opens the question
// here, has it confirmed, and sends the request itself once StateId is SidecarTeamStepDone, for the network that the
// person was asked about (NetworkId, NetworkName and MemberId), in place of what its page says by then.

import (
	"context"
	"errors"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamDeletionViewListener interface {
	TeamDeletionChanged()
}

// The deletion as it is now.
type SidecarTeamDeletionSnapshot struct {
	Version int64 `json:"version"`
	// this opening's own, which the acts on it name, 0 while it isn't open
	Id int64 `json:"id"`
	// SidecarTeamStepConfirm, SidecarTeamStepSending while the key is asked, SidecarTeamStepDone once the person said
	// yes, or SidecarTeamStepFailed; "" while it isn't open
	StateId     string `json:"state_id"`
	NetworkId   string `json:"network_id"`
	NetworkName string `json:"network_name"`
	MemberId    string `json:"member_id"`
	// the name typed is the Team's
	CanConfirm bool `json:"can_confirm"`
	// SidecarTeamErrorRole for anybody but the Team's Owner, SidecarTeamErrorPresence without the key's yes
	ErrorId string `json:"error_id"`
	// for the log, never for the page
	ErrorMessage string `json:"error_message"`
	// of SidecarTeamErrorPresence: a SidecarPresenceKey* value
	PresenceId string `json:"presence_id"`
}

type sidecarTeamDeletionState struct {
	id     int64
	step   string
	target sidecarTeamTarget
	typed  string
	err    *sidecarTeamError
}

// The controller. Safe for concurrent use.
type SidecarTeamDeletionViewController struct {
	*sidecarView[sidecarTeamDeletionState]
	source *sidecarTeamAccessPageSource

	// the goroutine's own
	sends  sidecarViewSends
	nextId int64
}

// The deletion of the Team that this browser is a device of. Close it with the screen.
func (self *Sidecar) OpenTeamDeletionViewController(api *Api) *SidecarTeamDeletionViewController {
	view := &SidecarTeamDeletionViewController{source: newSidecarTeamViewSource(self, api)}
	view.sidecarView = newSidecarView(self.ctx, defaultSidecarViewSettings(), sidecarTeamDeletionState{}, sidecarViewHooks[sidecarTeamDeletionState]{
		member: newSidecarViewPersonMember(self, api),
		left:   func(state *sidecarTeamDeletionState) { *state = sidecarTeamDeletionState{} },
		start:  func() {},
		stop:   func() {},
	})
	return view
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamDeletionViewController) AddListener(listener SidecarTeamDeletionViewListener) Sub {
	return self.listen(listener.TeamDeletionChanged)
}

// The core, and the Team and the person as it holds them, for an Owner. The name is not the log's: the page says it.
func (self *sidecarTeamAccessPageSource) ownTeam() (core *sidecar.Sidecar, networkId sidecar.Id, memberId sidecar.Id, err error) {
	core, err = self.core()
	if err != nil {
		return nil, networkId, memberId, err
	}
	identity := core.Identity()
	memberId, held := core.OwnMemberId()
	if identity == nil || !held || !core.OwnsTeam(identity.NetworkId, memberId) {
		return nil, networkId, memberId, &sidecarTeamError{code: SidecarTeamErrorRole}
	}
	return core, identity.NetworkId, memberId, nil
}

// Asks for the deletion of the Team, whose name the page's own sign-in says. A question that is open already is asked
// anew.
func (self *SidecarTeamDeletionViewController) Open(networkName string) {
	self.do(func() {
		if self.current().step == SidecarTeamStepSending || networkName == "" {
			return
		}
		self.nextId += 1
		opened := sidecarTeamDeletionState{id: self.nextId, step: SidecarTeamStepConfirm}
		opened.target.networkName = networkName
		if _, networkId, memberId, err := self.source.ownTeam(); err != nil {
			opened.step, opened.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
		} else {
			opened.target.networkId, opened.target.memberId = connect.Id(networkId).String(), connect.Id(memberId).String()
		}
		self.set(opened)
	})
}

func (self *SidecarTeamDeletionViewController) set(next sidecarTeamDeletionState) {
	self.change(func(state *sidecarTeamDeletionState) { *state = next })
}

// The name as it is typed in the question id.
func (self *SidecarTeamDeletionViewController) SetName(id int64, name string) {
	self.do(func() {
		if state := self.current(); state.id == id && state.step == SidecarTeamStepConfirm {
			next := *state
			next.typed = name
			self.set(next)
		}
	})
}

// Closes the question id. It does nothing while the key is asked.
func (self *SidecarTeamDeletionViewController) Cancel(id int64) {
	self.do(func() {
		if state := self.current(); state.id == id && state.step != SidecarTeamStepSending {
			self.set(sidecarTeamDeletionState{})
		}
	})
}

func (self *sidecarTeamDeletionState) canConfirm() bool {
	return self.step == SidecarTeamStepConfirm && self.typed == self.target.networkName
}

// Has the browser's key confirm the question id, once the name typed is exactly the Team's.
func (self *SidecarTeamDeletionViewController) Confirm(id int64) {
	self.do(func() {
		sending := *self.current()
		if sending.id != id || !sending.canConfirm() {
			return
		}
		sending.step = SidecarTeamStepSending
		self.set(sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.confirmDeletion(ctx, sending.target)
		}, func(_ struct{}, err error) {
			if self.current().id != id {
				// the person signed out meanwhile
				return
			}
			next := sending
			next.step = SidecarTeamStepDone
			if err != nil {
				next.step, next.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			}
			self.set(next)
		})
	})
}

func (self *sidecarTeamAccessPageSource) confirmDeletion(ctx context.Context, target sidecarTeamTarget) error {
	core, networkId, memberId, err := self.ownTeam()
	if err != nil {
		return err
	}
	if connect.Id(networkId).String() != target.networkId || connect.Id(memberId).String() != target.memberId {
		return &sidecarTeamError{code: SidecarTeamErrorChanged}
	}
	ctx, cancel := context.WithTimeout(ctx, sidecarTeamPageSignTimeout)
	defer cancel()
	return sidecarTeamPageError(core.ConfirmTeamDeletion(ctx, networkId, target.networkName, memberId), func(err error) error {
		if errors.Is(err, sidecar.ErrSidecarApprovalAuthority) {
			return &sidecarTeamError{code: SidecarTeamErrorRole}
		}
		return err
	})
}

// The snapshot now.
func (self *SidecarTeamDeletionViewController) GetSnapshot() *SidecarTeamDeletionSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarTeamDeletionSnapshot{
		Version: version, Id: state.id, StateId: state.step, NetworkId: state.target.networkId, NetworkName: state.target.networkName,
		MemberId: state.target.memberId, CanConfirm: state.canConfirm(), PresenceId: state.err.presence(),
	}
	snapshot.ErrorId, snapshot.ErrorMessage = state.err.snapshot()
	return snapshot
}

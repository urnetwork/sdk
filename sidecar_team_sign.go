//go:build !ios_extension

package sdk

// sidecar_team_sign.go -- the person's signature on another admin's change, on the
// access rules' page (DESIGN-UI.md's TM7; DESIGN §7.9), and how many wait for it on
// the Team page.
//
//   - A person signs what they read. The signature names the row as it was when they
//     opened the question: a change that does something else by then is not signed
//     (SidecarTeamErrorChanged).
//   - The people of a change are named by the server's addresses, which the core holds
//     to the config's, as for a change of a role (sidecar_team_role_change.go).
//   - A device's admission or removal is signed on the approvals page, which shows its
//     code and what follows from it. An enclave's admission is signed here: it is a
//     machine, with no person beside it to read a code from.

import (
	"context"
	"slices"
)

// The signature on a waiting change while it is open.
type SidecarTeamChangeSign struct {
	// this opening's own, which ConfirmSign and CancelSign name
	Id int64 `json:"id"`
	// the change's, one of Waiting
	Key string `json:"key"`
	// SidecarTeamStepChecking while the provider's groups are read, for a role that is to
	// follow one, then SidecarTeamStepConfirm, SidecarTeamStepSending, SidecarTeamStepDone or
	// SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// a role that is to follow a group: who loses it as soon as it does, and whether the
	// group is known from sign-ins alone, as SidecarTeamGroupRolesChange has both. The page
	// names them before the yes
	Losing   *SidecarTeamGroupPersonList `json:"losing"`
	BySignIn bool                        `json:"by_sign_in"`
	// the change is in force once the person signs
	Completes bool `json:"completes"`
	// how many signatures it still takes once the person signed, 0 for none and where it completes
	MissingAfter int64 `json:"missing_after"`
	// a SidecarTeamSignature* value
	SignatureId string `json:"signature_id"`
	ErrorId     string `json:"error_id"`
	// for the log, never for the page
	ErrorMessage string `json:"error_message"`
	// as SidecarTeamRoleChange has it
	PresenceId string `json:"presence_id"`
}

// The signature on a waiting change. Safe for concurrent use.
type sidecarTeamSigner interface {
	// signs proposal as it was read, with the addresses its people were shown by, by
	// their member ids
	signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error)
}

// A signature in the state. Immutable.
type sidecarTeamSignState struct {
	id        int64
	proposal  *sidecarTeamAccessProposal
	addresses map[string]string
	step      string
	// the groups as they were read for a role that is to follow one, nil for any other change
	groups *sidecarTeamGroupsRead
	signed *sidecarTeamSigned
	err    *sidecarTeamError
}

// The page's key of the role that the change lets follow a group.
func (self *sidecarTeamAccessProposal) followedRoleKey() string {
	if self.ownRoleId != "" {
		return sidecarTeamOwnRoleKey(self.ownRoleId)
	}
	return SidecarTeamAccessBuiltIn + ":" + self.role
}

// Why the person can't sign the change on its page, "" where they can. signs is
// whether their role signs such changes.
func (self *sidecarTeamAccessProposal) notSignable(signs bool) string {
	switch {
	case !self.shown, self.change == SidecarTeamChangeRoleRights && len(self.rightsMoved) == 0 && len(self.rightsBefore) == len(self.rightsAfter):
		// rights that no row says are signed by nobody
		return SidecarTeamChangeNotShown
	case self.signed:
		return SidecarTeamChangeSigned
	case signs && self.superseded:
		return SidecarTeamChangeSuperseded
	case signs && self.locking:
		return SidecarTeamChangeAllAdmins
	case signs && self.noDevice:
		return SidecarTeamChangeNoDevice
	case signs && self.ownerFirst:
		return SidecarTeamChangeOwnerFirst
	case !self.maySign:
		return SidecarTeamChangeNotCounted
	case self.needsSeat:
		return SidecarTeamErrorUpgrade
	}
	switch self.change {
	case SidecarTeamChangeDeviceAdmit, SidecarTeamChangeDeviceRevoke:
		return SidecarTeamChangeOnApprovals
	case SidecarTeamChangeRoles, SidecarTeamChangeRoleRights, SidecarTeamChangeRoleFollow, SidecarTeamChangeMemberAdmit, SidecarTeamChangeMemberRemove,
		SidecarTeamChangeRecoveryCode, SidecarTeamChangeEnclaveAdmit:
		if self.digest == "" {
			// an older daemon says what it does and not what a signature names
			return SidecarViewUpdateRequired
		}
		return ""
	}
	return SidecarViewNotBuilt
}

// The same for the page: somebody the change gives more, whose address the server's list
// and the Team's rules don't agree on, is signed by nobody, as the core has it
// (Sidecar.CosignTeamProposal). A change that takes a role or a right away is.
func (self *sidecarTeamAccessBook) whyNotSignable(proposal *sidecarTeamAccessProposal, signs bool) string {
	reasonId := proposal.notSignable(signs)
	if reasonId == "" && slices.ContainsFunc(proposal.gaining, func(memberId string) bool {
		return self.addressId(memberId, self.emails[memberId]) != ""
	}) {
		return SidecarTeamErrorAddressUnconfirmed
	}
	return reasonId
}

// The same on this page, where a signature of the person's may have got no answer: it can
// be there all the same, so it isn't asked for again before the page is opened anew.
func (self *sidecarTeamRulesState) notSignable(proposal *sidecarTeamAccessProposal) string {
	reasonId := self.book.whyNotSignable(proposal, self.signsChanges())
	if reasonId == "" && slices.Contains(self.unanswered, proposal.id) {
		return SidecarTeamChangeNoAnswer
	}
	return reasonId
}

// The member ids of the people the change is about.
func (self *sidecarTeamAccessProposal) memberIds() []string {
	memberIds := []string{}
	if self.memberId != "" {
		memberIds = append(memberIds, self.memberId)
	}
	for _, role := range self.roles {
		memberIds = append(memberIds, role.memberId)
	}
	for _, moved := range self.rightsMoved {
		memberIds = append(memberIds, moved.memberId)
	}
	return memberIds
}

func (self *sidecarTeamRulesState) signsChanges() bool {
	return self.facts != nil && self.facts.standing.sees(sidecarTeamActRemovePeople)
}

// The person or device a waiting change is about, by the server's address where it
// has one: whoever edits the rules writes the config's.
func (self *sidecarTeamAccessBook) signedFor(memberId string, deviceId string) *SidecarTeamAccessSubject {
	subject := self.subject(memberId, deviceId)
	if email := self.sidecarTeamAccess.emails[subject.MemberId]; email != "" {
		subject.Email = sidecarViewLine(email)
	}
	return subject
}

func (self *sidecarTeamAccessBook) devicesOf(memberId string) *SidecarTeamAccessSubjectList {
	list := &SidecarTeamAccessSubjectList{}
	for _, device := range self.sidecarTeamAccess.devices {
		if device.memberId == memberId {
			list.Add(self.signedFor(memberId, device.id))
		}
	}
	return list
}

func (self *SidecarTeamRulesViewController) setSign(sign *sidecarTeamSignState) {
	self.change(func(state *sidecarTeamRulesState) {
		state.sign = sign
	})
}

// Asks the person to sign the waiting change of key, as its row says it now. A
// question that is open already is asked anew.
func (self *SidecarTeamRulesViewController) OpenSign(key string) {
	self.do(func() {
		state := self.current()
		if state.book == nil || state.sign != nil && state.sign.step == SidecarTeamStepSending {
			return
		}
		i := slices.IndexFunc(state.book.proposals, func(proposal *sidecarTeamAccessProposal) bool { return proposal.id == key })
		if i < 0 || state.notSignable(state.book.proposals[i]) != "" {
			return
		}
		self.nextSignId += 1
		sign := &sidecarTeamSignState{id: self.nextSignId, proposal: state.book.proposals[i], addresses: map[string]string{}, step: SidecarTeamStepConfirm}
		for _, memberId := range sign.proposal.memberIds() {
			sign.addresses[memberId] = state.book.sidecarTeamAccess.emails[memberId]
		}
		if sign.proposal.change != SidecarTeamChangeRoleFollow || !sign.proposal.follows {
			self.setSign(sign)
			return
		}
		sign.step = SidecarTeamStepChecking
		self.setSign(sign)
		sidecarViewAskOnce(self.sidecarView, &self.signAsks, self.groups.directoryGroups, func(read *sidecarTeamGroupsRead, err error) {
			if held := self.current().sign; held == nil || held.id != sign.id || held.step != SidecarTeamStepChecking {
				return
			}
			next := *sign
			if next.step, next.groups = SidecarTeamStepConfirm, read; err != nil {
				// nobody signs what takes a role from people whom the page can't name
				next.step, next.groups, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			}
			self.setSign(&next)
		})
	})
}

// Signs the change of the question id, once. It asks for the person's unlock where the
// Team's log needs it.
func (self *SidecarTeamRulesViewController) ConfirmSign(id int64) {
	self.do(func() {
		sign := self.current().sign
		if sign == nil || sign.id != id || sign.step != SidecarTeamStepConfirm {
			return
		}
		sending := *sign
		sending.step = SidecarTeamStepSending
		self.setSign(&sending)
		sidecarViewSend(self.sidecarView, &self.signSends, func(ctx context.Context) (*sidecarTeamSigned, error) {
			return self.writer.signChange(ctx, sending.proposal, sending.addresses)
		}, func(signed *sidecarTeamSigned, err error) {
			if held := self.current().sign; held == nil || held.id != id {
				// the person signed out meanwhile
				return
			}
			next := sending
			next.step, next.signed = SidecarTeamStepDone, signed
			if err != nil {
				next.step, next.signed, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			}
			if next.err != nil && next.err.code == SidecarTeamErrorUnknown {
				self.change(func(state *sidecarTeamRulesState) {
					state.unanswered = append(slices.Clone(state.unanswered), next.proposal.id)
				})
			}
			self.setSign(&next)
			// the list says what waits now, whatever became of the signature
			self.reading.refresh(self.current().facts)
		})
	})
}

// Closes the question of id, and its outcome. It does nothing while the signature is
// being sent.
func (self *SidecarTeamRulesViewController) CancelSign(id int64) {
	self.do(func() {
		if sign := self.current().sign; sign != nil && sign.id == id {
			self.dropSign()
		}
	})
}

func (self *SidecarTeamRulesViewController) dropSign() {
	self.signAsks.drop()
	if sign := self.current().sign; sign != nil && sign.step != SidecarTeamStepSending {
		self.setSign(nil)
	}
}

func (self *sidecarTeamSignState) snapshot() *SidecarTeamChangeSign {
	if self == nil {
		return nil
	}
	snapshot := &SidecarTeamChangeSign{
		Id: self.id, Key: self.proposal.id, StateId: self.step, Completes: self.proposal.completes, SignatureId: SidecarTeamSignatureNone,
		PresenceId: self.err.presence(), Losing: &SidecarTeamGroupPersonList{},
	}
	if read := self.groups; read != nil {
		key := self.proposal.followedRoleKey()
		for _, person := range read.losing[key] {
			snapshot.Losing.Add(read.personRow(person))
		}
		snapshot.BySignIn = slices.ContainsFunc(read.groups, func(group *sidecarTeamGroup) bool {
			return group.roleKey == key && group.source == SidecarTeamGroupBySignIn
		})
	}
	if !self.proposal.completes {
		snapshot.MissingAfter = max(self.proposal.needed-self.proposal.counted-1, 0)
	}
	if self.signed != nil {
		snapshot.SignatureId = self.signed.signature
	}
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	return snapshot
}

func (self *SidecarTeamViewController) newChangesReader() *sidecarReader[sidecarTeamViewState, int64] {
	return &sidecarReader[sidecarTeamViewState, int64]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamViewState) *sidecarRead { return &state.changesRead },
		read: func(ctx context.Context) (int64, error) {
			count, err := self.source.waitingChanges(ctx)
			if err != nil {
				// the count stays: the access rules' page says why they can't be read
				return 0, &sidecarReadError{offline: self.offline(), id: sidecarTeamErrorOf(err).code}
			}
			return count, nil
		},
		set: func(state *sidecarTeamViewState, count int64) bool {
			state.changesCount = count
			return count == 0
		},
	}
}

// Counts the changes that wait for the person's signature, for one who signs any: a
// Team that moved may have moved its config.
func (self *SidecarTeamViewController) readChanges() {
	sidecarViewPaced(self.sidecarView, &self.changesPace, func() {
		if facts := self.current().facts; facts != nil && facts.refused == nil && facts.standing.sees(sidecarTeamActRemovePeople) {
			self.changesReader.ask(false)
		}
	})
}

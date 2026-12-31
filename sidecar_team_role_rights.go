//go:build !ios_extension

package sdk

// sidecar_team_role_rights.go -- what the people of a Team's own role may manage in the
// Team, on the role's page (DESIGN-UI.md's TM6; DESIGN §7.9; owner decision 1290), and
// turning such roles on.
//
//   - Rights are signed by Owners and Admins, on their own and never with the policy:
//     who edits the policy could otherwise give themselves the Team. Being in the role
//     gives somebody its access alone, and their row says so (HasAccessOnly).
//   - The person sets what the role may do and who has it, and signs nothing yet. The
//     core then works out what each person gains and loses. The question says it, and
//     the signature names that plan (SidecarTeamErrorChanged where it no longer holds).
//   - A right that can't be given is shown with its reason, never left out.
//   - Nothing is given to somebody whose address the server's list doesn't confirm.
//   - Own roles can't be turned off again, and a device with an older version pauses
//     until it is updated. So the Team's first one asks before anything else.

import (
	"context"
	"maps"
	"slices"
)

// Why a right can't be changed by this person (SidecarTeamRoleRight.ReasonId), or not
// be given to somebody (SidecarTeamRightHolder.ReasonId), "" where it can.
const (
	// the person's own role in the Team doesn't have it
	SidecarTeamRightNotYours = "not_yours"
	// only Owners and Admins give rights
	SidecarTeamRightNoAdmin = "no_admin"
	// too few people could sign it
	SidecarTeamRightTooFew = "too_few"
	// another right of the role stands on it
	SidecarTeamRightNeedsRead = "needs_read"
	// the role is for devices alone
	SidecarTeamRightNoPeople = "no_people"
	// the Team hasn't turned own roles on
	SidecarTeamRightOff = "off"
	// no device of the person's was let in yet
	SidecarTeamRightNoDevice = "no_device"
	// the role is only in the draft: it is saved first
	SidecarTeamRightNotSaved = "not_saved"
)

// A role isn't removed while the log signs rights for it
// (SidecarTeamRoleEditSnapshot.ErrorId).
const SidecarTeamRoleHasRights = "has_rights"

// Own roles can't be turned on now (SidecarTeamRolesTurnOn.ErrorId), beside
// SidecarTeamErrorRole, SidecarTeamErrorChanged, SidecarTeamErrorPresence and
// SidecarTeamAccessUpgrade: this device is offline, or the server doesn't take them yet.
const SidecarTeamRolesOnNotYet = "not_yet"

// A waiting change of an own role's rights (SidecarTeamAccessChange.ChangeId).
const SidecarTeamChangeRoleRights = "role_rights"

// The most people that a role's rights are given to, as the log takes them.
const sidecarTeamRightHolderCount = 1024

// One right of a role.
type SidecarTeamRoleRight struct {
	// a SidecarTeamRight* value
	RightId string `json:"right_id"`
	// as the log signs it, and as the person set it
	On     bool `json:"on"`
	Chosen bool `json:"chosen"`
	// why this person can't change it, "" where they can
	ReasonId string `json:"reason_id"`
}

type SidecarTeamRoleRightList struct {
	exportedList[*SidecarTeamRoleRight]
}

// Somebody who is in the role, or has its rights.
type SidecarTeamRightHolder struct {
	MemberId string `json:"member_id"`
	Email    string `json:"email"`
	Me       bool   `json:"me"`
	// false for somebody who left the role and still has its rights
	InRole bool `json:"in_role"`
	On     bool `json:"on"`
	Chosen bool `json:"chosen"`
	// in the role, without the rights that it has
	HasAccessOnly bool `json:"has_access_only"`
	// why the rights can't be given to them, "" where they can. Taking them stays
	// possible for who may give them
	ReasonId string `json:"reason_id"`
	// "" or SidecarTeamAddressUnconfirmed
	AddressId string `json:"address_id"`
}

type SidecarTeamRightHolderList struct {
	exportedList[*SidecarTeamRightHolder]
}

// What a change of a role's rights does to one person.
type SidecarTeamRightsPerson struct {
	MemberId string `json:"member_id"`
	Email    string `json:"email"`
	Me       bool   `json:"me"`
	// SidecarTeamRight* values
	Gains *StringList `json:"gains"`
	Loses *StringList `json:"loses"`
	// "" or SidecarTeamAddressUnconfirmed, and who they are beside an address: their
	// devices and their built-in role, a SidecarTeamRole* value
	AddressId string                        `json:"address_id"`
	Devices   *SidecarTeamAccessSubjectList `json:"devices"`
	RoleId    string                        `json:"role_id"`
}

type SidecarTeamRightsPersonList struct {
	exportedList[*SidecarTeamRightsPerson]
}

// A change of a role's rights while it is open.
type SidecarTeamRightsChange struct {
	// this opening's own, which the acts on it name
	Id int64 `json:"id"`
	// SidecarTeamStepChecking, SidecarTeamStepConfirm, SidecarTeamStepSending,
	// SidecarTeamStepDone or SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// what the role may do before and after
	RightsBefore *StringList                  `json:"rights_before"`
	RightsAfter  *StringList                  `json:"rights_after"`
	People       *SidecarTeamRightsPersonList `json:"people"`
	// how many admins must sign, this person's signature among them
	SignaturesNeeded int64 `json:"signatures_needed"`
	// an Owner has to sign too, and none has with this person's signature counted
	NeedsOwner bool `json:"needs_owner"`
	// as SidecarTeamRoleChange has it, where the change gives somebody something
	FollowsGroup string `json:"follows_group"`
	// another change of this role's rights waits: whichever is complete first ends the
	// other
	ReplacesWaiting bool `json:"replaces_waiting"`
	// the outcome, a SidecarTeamSignature* value, and when a proposed change ends by
	// itself
	SignatureId string `json:"signature_id"`
	EndsMillis  int64  `json:"ends_millis"`
	ErrorId     string `json:"error_id"`
	// for the log, never for the page
	ErrorMessage string `json:"error_message"`
	// of SidecarTeamErrorPresence: a SidecarPresenceKey* value, "" where it is not
	// known
	PresenceId string `json:"presence_id"`
}

// Turning own roles on while it is open.
type SidecarTeamRolesTurnOn struct {
	Id int64 `json:"id"`
	// as SidecarTeamRightsChange.StateId
	StateId string `json:"state_id"`
	ErrorId string `json:"error_id"`
	// for the log, never for the page
	ErrorMessage string `json:"error_message"`
	PresenceId   string `json:"presence_id"`
	// the first devices that pause until they're updated, which hear of no removal
	// until then, and how many there are
	Devices     *SidecarTeamAccessSubjectList `json:"devices"`
	DeviceCount int64                         `json:"device_count"`
	// there are more than DeviceCount, and the server lists no further
	MoreDevices bool `json:"more_devices"`
}

// The rights that a role is to have, whole, and the server's addresses of the people it
// is about, by which the person knows them.
type sidecarTeamRightsAsked struct {
	roleId    string
	rights    []string
	memberIds []string
	addresses map[string]string
}

// What one person gains and loses.
type sidecarTeamRightsMoved struct {
	memberId string
	gains    []string
	loses    []string
}

// What a change of rights does, as the core worked it out. Immutable.
type sidecarTeamRightsPlan struct {
	// names the plan at its signature
	digest           string
	before           []string
	after            []string
	people           []*sidecarTeamRightsMoved
	signaturesNeeded int64
	needsOwner       bool
	replaces         bool
	followsGroup     string
}

// What turning own roles on does.
type sidecarTeamRolesOnPlan struct {
	digest      string
	deviceIds   []string
	deviceCount int64
	// there are more than deviceCount
	more bool
}

// The writes that the log signs for own roles. Safe for concurrent use.
type sidecarTeamRightsWriter interface {
	planRights(ctx context.Context, asked *sidecarTeamRightsAsked) (*sidecarTeamRightsPlan, error)
	// signs the plan that digest names, and nothing else
	signRights(ctx context.Context, asked *sidecarTeamRightsAsked, digest string) (*sidecarTeamSigned, error)
	planRolesOn(ctx context.Context) (*sidecarTeamRolesOnPlan, error)
	turnRolesOn(ctx context.Context, digest string) error
}

// A change of rights in the state. Immutable.
type sidecarTeamRightsChangeState struct {
	id     int64
	asked  *sidecarTeamRightsAsked
	step   string
	plan   *sidecarTeamRightsPlan
	signed *sidecarTeamSigned
	err    *sidecarTeamError
}

// Turning own roles on, in the state. Immutable.
type sidecarTeamRolesOnState struct {
	id   int64
	step string
	// a role begins once it is done
	thenNew bool
	plan    *sidecarTeamRolesOnPlan
	err     *sidecarTeamError
}

// The people of the role in force and those who have its rights, by member id, at most
// as many as the log takes.
func (self *sidecarTeamAccessBook) rightHolders(entry *sidecarTeamOwnRoleEntry) []*SidecarTeamRightHolder {
	rights := self.rightsOf(entry.fields.id)
	holders, held := []*SidecarTeamRightHolder{}, map[string]bool{}
	add := func(memberId string, email string, inRole bool) {
		if memberId == "" || held[memberId] || sidecarTeamRightHolderCount <= len(holders) {
			return
		}
		held[memberId] = true
		on := slices.Contains(rights.memberIds, memberId)
		holder := &SidecarTeamRightHolder{
			MemberId: memberId, Email: sidecarViewLine(email), Me: memberId == self.memberId, InRole: inRole, On: on, Chosen: on,
			HasAccessOnly: inRole && !on && len(rights.rights) != 0, AddressId: self.addressId(memberId, email),
		}
		switch {
		case holder.AddressId != "":
			holder.ReasonId = SidecarTeamErrorAddressUnconfirmed
		case self.deviceCounts[memberId] == 0:
			holder.ReasonId = SidecarTeamRightNoDevice
		}
		holders = append(holders, holder)
	}
	// those who have the rights first, so that none of them is cut
	inRole := map[string]string{}
	if entry.role != nil {
		if group := self.roles[entry.role.group]; group != nil {
			for _, person := range group.people {
				if person.memberId != "" && person.inTeam {
					inRole[person.memberId] = self.personEmail(person)
				}
			}
		}
	}
	for _, memberId := range rights.memberIds {
		email, in := inRole[memberId]
		if !in {
			email = self.emails[memberId]
		}
		add(memberId, email, in)
	}
	for _, memberId := range slices.Sorted(maps.Keys(inRole)) {
		add(memberId, inRole[memberId], true)
	}
	return holders
}

// Why nobody's rights can be changed for the role here, "" where some can.
func (self *sidecarTeamRoleEditState) rightsReason(entry *sidecarTeamOwnRoleEntry) string {
	switch {
	case !self.book.ownRolesOn:
		return SidecarTeamRightOff
	case !self.facts.standing.sees(sidecarTeamActRemovePeople):
		return SidecarTeamRightNoAdmin
	case entry.role == nil:
		return SidecarTeamRightNotSaved
	case entry.role.group == "":
		return SidecarTeamRightNoPeople
	}
	return ""
}

// The rights and people as the person set them.
func (self *sidecarTeamRoleEditState) rightsShown(entry *sidecarTeamOwnRoleEntry) (*SidecarTeamRoleRightList, *SidecarTeamRightHolderList) {
	rows, holders := &SidecarTeamRoleRightList{}, &SidecarTeamRightHolderList{}
	signed, reason := self.book.rightsOf(entry.fields.id), self.rightsReason(entry)
	others := false
	chosen := func(rightId string) (on bool, set bool) {
		on = slices.Contains(signed.rights, rightId)
		if chosen, ok := self.chosenRights[rightId]; ok {
			return on, chosen
		}
		return on, on
	}
	for _, rightId := range sidecarTeamRightIds[1:] {
		_, set := chosen(rightId)
		others = others || set
	}
	for _, rightId := range sidecarTeamRightIds {
		row := &SidecarTeamRoleRight{RightId: rightId, ReasonId: reason}
		row.On, row.Chosen = chosen(rightId)
		switch {
		case reason != "":
		case !slices.Contains(self.book.mayGive, rightId):
			row.ReasonId = SidecarTeamRightNotYours
		case slices.Contains(self.book.notSignable, rightId):
			row.ReasonId = SidecarTeamRightTooFew
		case rightId == SidecarTeamRightRead && others:
			row.ReasonId = SidecarTeamRightNeedsRead
		}
		rows.Add(row)
	}
	for _, holder := range self.book.rightHolders(entry) {
		if chosen, ok := self.chosenHolders[holder.MemberId]; ok {
			holder.Chosen = chosen
		}
		if reason != "" {
			holder.ReasonId = reason
		}
		holders.Add(holder)
	}
	return rows, holders
}

// The change as the pages draw it. people are the plan's, by the server's addresses.
func (self *sidecarTeamAccessBook) rightsPeople(moved []*sidecarTeamRightsMoved) *SidecarTeamRightsPersonList {
	people := &SidecarTeamRightsPersonList{}
	builtIn := map[string]string{}
	for _, role := range self.sidecarTeamAccess.roles {
		if role.kind == SidecarTeamAccessBuiltIn {
			for _, person := range role.people {
				builtIn[person.memberId] = role.name
			}
		}
	}
	for _, each := range moved {
		email := self.emails[each.memberId]
		person := &SidecarTeamRightsPerson{
			MemberId: each.memberId, Email: sidecarViewLine(email), Me: each.memberId == self.memberId, RoleId: builtIn[each.memberId],
			Gains: sidecarTeamAccessTexts(each.gains), Loses: sidecarTeamAccessTexts(each.loses),
			AddressId: self.addressId(each.memberId, email), Devices: self.devicesOf(each.memberId),
		}
		if listed := self.sidecarTeamAccess.emails[each.memberId]; listed != "" {
			// the server's address is the one that the signature holds the config to
			person.Email = sidecarViewLine(listed)
		}
		people.Add(person)
	}
	return people
}

func (self *sidecarTeamRightsChangeState) snapshot(book *sidecarTeamAccessBook) *SidecarTeamRightsChange {
	if self == nil {
		return nil
	}
	snapshot := &SidecarTeamRightsChange{
		Id: self.id, StateId: self.step, RightsBefore: NewStringList(), RightsAfter: NewStringList(), People: &SidecarTeamRightsPersonList{},
		SignatureId: SidecarTeamSignatureNone, PresenceId: self.err.presence(),
	}
	if plan := self.plan; plan != nil {
		snapshot.RightsBefore, snapshot.RightsAfter = sidecarTeamAccessTexts(plan.before), sidecarTeamAccessTexts(plan.after)
		snapshot.SignaturesNeeded, snapshot.NeedsOwner, snapshot.ReplacesWaiting = plan.signaturesNeeded, plan.needsOwner, plan.replaces
		snapshot.FollowsGroup = sidecarViewLine(plan.followsGroup)
		if book != nil {
			snapshot.People = book.rightsPeople(plan.people)
		}
	}
	if signed := self.signed; signed != nil {
		snapshot.SignatureId, snapshot.EndsMillis = signed.signature, signed.endsMillis
	}
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	return snapshot
}

func (self *sidecarTeamRolesOnState) snapshot(book *sidecarTeamAccessBook) *SidecarTeamRolesTurnOn {
	if self == nil {
		return nil
	}
	snapshot := &SidecarTeamRolesTurnOn{Id: self.id, StateId: self.step, Devices: &SidecarTeamAccessSubjectList{}, PresenceId: self.err.presence()}
	if self.plan != nil {
		snapshot.DeviceCount, snapshot.MoreDevices = self.plan.deviceCount, self.plan.more
		if book != nil {
			snapshot.Devices, _ = book.subjects(nil, self.plan.deviceIds)
		}
	}
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	return snapshot
}

// Changes what the person set, for a role whose rights they may change and while
// nothing is being signed. A change that was open says something else by then, so it
// closes.
func (self *SidecarTeamRoleEditViewController) choose(change func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry)) {
	self.whenRead(func() {
		state := self.current()
		entry := state.entry()
		if entry == nil || state.rightsReason(entry) != "" || state.rights != nil && state.rights.step == SidecarTeamStepSending {
			return
		}
		self.rightsAsks.drop()
		sidecarViewSet(self.sidecarView, func(state *sidecarTeamRoleEditState) {
			state.errorId, state.rights = "", nil
			state.chosenRights, state.chosenHolders = maps.Clone(state.chosenRights), maps.Clone(state.chosenHolders)
			change(state, entry)
			self.show(state)
		})
	})
}

// Sets whether the role's people may do rightId. Nothing is signed. A right brings
// SidecarTeamRightRead with it.
func (self *SidecarTeamRoleEditViewController) SetRight(rightId string, on bool) {
	self.choose(func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry) {
		rows, _ := state.rightsShown(entry)
		for i := range rows.Len() {
			if row := rows.Get(i); row.RightId != rightId || row.ReasonId != "" {
				continue
			}
			if state.chosenRights == nil {
				state.chosenRights = map[string]bool{}
			}
			if state.chosenRights[rightId] = on; on {
				state.chosenRights[SidecarTeamRightRead] = true
			}
		}
	})
}

// Sets whether somebody of RightHolders has the role's rights. Nothing is signed. Who
// has none yet needs a device in the Team and a confirmed address.
func (self *SidecarTeamRoleEditViewController) SetRightHolder(memberId string, on bool) {
	memberId = idTextOf(memberId)
	self.choose(func(state *sidecarTeamRoleEditState, entry *sidecarTeamOwnRoleEntry) {
		_, holders := state.rightsShown(entry)
		for i := range holders.Len() {
			holder := holders.Get(i)
			if holder.MemberId != memberId {
				continue
			}
			if on && !holder.On {
				switch {
				case holder.AddressId != "":
					state.errorId = SidecarTeamErrorAddressUnconfirmed
					return
				case holder.ReasonId != "" || !holder.InRole:
					return
				}
			}
			if state.chosenHolders == nil {
				state.chosenHolders = map[string]bool{}
			}
			state.chosenHolders[memberId] = on
		}
	})
}

// What the person set, whole, nil where it is what the log signs already. The log has
// rights and people of a role, or neither: without the one the other is nothing, so
// taking the last person out takes the rights, and rights for nobody are no change yet.
func (self *sidecarTeamRoleEditState) rightsAsked(entry *sidecarTeamOwnRoleEntry) *sidecarTeamRightsAsked {
	asked := &sidecarTeamRightsAsked{roleId: entry.fields.id, rights: []string{}, memberIds: []string{}, addresses: map[string]string{}}
	rows, holders := self.rightsShown(entry)
	for i := range rows.Len() {
		if row := rows.Get(i); row.Chosen {
			asked.rights = append(asked.rights, row.RightId)
		}
	}
	for i := range holders.Len() {
		holder := holders.Get(i)
		if holder.Chosen {
			asked.memberIds = append(asked.memberIds, holder.MemberId)
		}
		if holder.Chosen || holder.On {
			asked.addresses[holder.MemberId] = self.book.sidecarTeamAccess.emails[holder.MemberId]
		}
	}
	if len(asked.rights) == 0 || len(asked.memberIds) == 0 {
		asked.rights, asked.memberIds = []string{}, []string{}
	}
	signed := self.book.rightsOf(entry.fields.id)
	if slices.Equal(asked.rights, signed.rights) && slices.Equal(slices.Sorted(slices.Values(asked.memberIds)), slices.Sorted(slices.Values(signed.memberIds))) {
		return nil
	}
	return asked
}

func (self *SidecarTeamRoleEditViewController) setRights(change *sidecarTeamRightsChangeState) {
	self.change(func(state *sidecarTeamRoleEditState) {
		state.rights = change
	})
}

// Works out what the rights as they are set do to each person, and shows it to be
// signed. It signs nothing.
func (self *SidecarTeamRoleEditViewController) OpenRightsChange() {
	self.whenRead(func() {
		state := self.current()
		entry := state.entry()
		if entry == nil || state.rightsReason(entry) != "" || state.rights != nil && state.rights.step == SidecarTeamStepSending {
			return
		}
		asked := state.rightsAsked(entry)
		if asked == nil {
			return
		}
		self.nextId += 1
		checking := &sidecarTeamRightsChangeState{id: self.nextId, asked: asked, step: SidecarTeamStepChecking}
		self.setRights(checking)
		sidecarViewAsk(self.sidecarView, &self.rightsAsks, func(ctx context.Context) (*sidecarTeamRightsPlan, error) {
			return self.rightsWriter.planRights(ctx, asked)
		}, func(plan *sidecarTeamRightsPlan, err error) {
			next := *checking
			next.step, next.plan = SidecarTeamStepConfirm, plan
			if err != nil {
				next.step, next.plan, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			}
			self.setRights(&next)
		})
	})
}

// Signs the change of rights that the person read, once. It asks for the person's
// unlock.
func (self *SidecarTeamRoleEditViewController) ConfirmRightsChange(id int64) {
	self.do(func() {
		change := self.current().rights
		if change == nil || change.id != id || change.step != SidecarTeamStepConfirm {
			return
		}
		sending := *change
		sending.step = SidecarTeamStepSending
		self.setRights(&sending)
		sidecarViewSend(self.sidecarView, &self.rightsSends, func(ctx context.Context) (*sidecarTeamSigned, error) {
			return self.rightsWriter.signRights(ctx, sending.asked, sending.plan.digest)
		}, func(signed *sidecarTeamSigned, err error) {
			if held := self.current().rights; held == nil || held.id != id {
				// the person signed out meanwhile
				return
			}
			next := sending
			next.step, next.signed = SidecarTeamStepDone, signed
			if err != nil {
				next.step, next.signed, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			}
			sidecarViewSet(self.sidecarView, func(state *sidecarTeamRoleEditState) {
				if state.rights = &next; err == nil && state.roleId == next.asked.roleId {
					state.chosenRights, state.chosenHolders = nil, nil
				}
				self.show(state)
			})
			// the log says what holds now, whatever became of the signature
			self.reading.refresh(self.current().facts)
		})
	})
}

// Closes the change of rights of id, and its outcome. It does nothing while the change
// is being signed.
func (self *SidecarTeamRoleEditViewController) CancelRightsChange(id int64) {
	self.do(func() {
		if change := self.current().rights; change != nil && change.id == id {
			self.dropRights()
		}
	})
}

func (self *SidecarTeamRoleEditViewController) dropRights() {
	self.rightsAsks.drop()
	if change := self.current().rights; change != nil && change.step != SidecarTeamStepSending {
		self.setRights(nil)
	}
}

func (self *SidecarTeamRoleEditViewController) setTurnOn(turnOn *sidecarTeamRolesOnState) {
	self.change(func(state *sidecarTeamRoleEditState) {
		state.turnOn = turnOn
	})
}

// Works out which devices pause when the Team turns own roles on, and shows it to be
// confirmed. It turns nothing on.
func (self *SidecarTeamRoleEditViewController) OpenTurnOn() {
	self.whenRead(func() { self.openTurnOn(false) })
}

func (self *SidecarTeamRoleEditViewController) openTurnOn(thenNew bool) {
	state := self.current()
	if state.book.ownRolesOn || state.turnOn != nil && state.turnOn.step == SidecarTeamStepSending {
		return
	}
	self.nextId += 1
	checking := &sidecarTeamRolesOnState{id: self.nextId, step: SidecarTeamStepChecking, thenNew: thenNew}
	self.setTurnOn(checking)
	sidecarViewAsk(self.sidecarView, &self.turnOnAsks, func(ctx context.Context) (*sidecarTeamRolesOnPlan, error) {
		return self.rightsWriter.planRolesOn(ctx)
	}, func(plan *sidecarTeamRolesOnPlan, err error) {
		next := *checking
		next.step, next.plan = SidecarTeamStepConfirm, plan
		if err != nil {
			next.step, next.plan, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
		}
		self.setTurnOn(&next)
	})
}

// Turns own roles on as the person read it, once. No Team turns them off again.
func (self *SidecarTeamRoleEditViewController) ConfirmTurnOn(id int64) {
	self.do(func() {
		turnOn := self.current().turnOn
		if turnOn == nil || turnOn.id != id || turnOn.step != SidecarTeamStepConfirm {
			return
		}
		sending := *turnOn
		sending.step = SidecarTeamStepSending
		self.setTurnOn(&sending)
		sidecarViewSend(self.sidecarView, &self.turnOnSends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.rightsWriter.turnRolesOn(ctx, sending.plan.digest)
		}, func(_ struct{}, err error) {
			if held := self.current().turnOn; held == nil || held.id != id {
				// the person signed out meanwhile
				return
			}
			next := sending
			if next.step = SidecarTeamStepDone; err != nil {
				next.step, next.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			}
			self.setTurnOn(&next)
			if err == nil && next.thenNew {
				self.begin()
			}
			self.reading.refresh(self.current().facts)
		})
	})
}

// Closes the question of id, and its outcome. It does nothing while the answer is being
// sent.
func (self *SidecarTeamRoleEditViewController) CancelTurnOn(id int64) {
	self.do(func() {
		if turnOn := self.current().turnOn; turnOn != nil && turnOn.id == id {
			self.dropTurnOn()
		}
	})
}

func (self *SidecarTeamRoleEditViewController) dropTurnOn() {
	self.turnOnAsks.drop()
	if turnOn := self.current().turnOn; turnOn != nil && turnOn.step != SidecarTeamStepSending {
		self.setTurnOn(nil)
	}
}

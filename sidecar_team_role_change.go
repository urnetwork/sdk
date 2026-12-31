//go:build !ios_extension

package sdk

// sidecar_team_role_change.go -- a change of a person's built-in role, on their page
// (DESIGN-UI.md's TM1 and TM6; DESIGN §7.5, §7.9).
//
//   - The person chooses a role. The core then works out what giving it does, and
//     signs nothing. The question says it, and the signature names that plan: one
//     that does something else by then signs nothing (SidecarTeamErrorChanged).
//   - Between Member, Auditor and Billing admin one signature does it. A change to,
//     from or among the four admin roles takes as many Owners and Admins as the
//     Team's changes take, and waits for the others up to 3 days.
//   - Whose address it is: the row's is the server's. Whoever may edit the access
//     rules writes the config's, so they could put a colleague's address on their own
//     membership. The core compares the two, and where they differ it gives no role
//     (SidecarTeamErrorAddressUnconfirmed). Taking one away stays possible.

import (
	"context"
	"slices"
)

// Why the person's own row offers no change of their role
// (SidecarTeamPerson.RoleReasonId), beside the reasons of a removal: nobody has let
// them in yet, so there is no role to change. A change's ErrorId too.
const SidecarTeamRoleNotAdmitted = "not_admitted"

// Why a change was not made (SidecarTeamRoleChange.ErrorId and
// SidecarTeamChangeSign.ErrorId), beside the refusals every Team call has.
// SidecarTeamErrorUpgrade is a role that takes a paid seat while the Team has none
// free.
const (
	// the Team's last Owner: another person becomes Owner first
	SidecarTeamErrorLastOwner = "last_owner"
	// an admin becomes a Member before they become Billing admin or Auditor
	SidecarTeamErrorMemberFirst = "member_first"
	// the person has no device in the Team yet, so they can't be an admin
	SidecarTeamErrorNoDevice = "no_device"
	// fewer other admins could sign than it takes
	SidecarTeamErrorTooFewAdmins = "too_few_admins"
	// the person's unlock was not given or failed, and PresenceId says why. Nothing
	// was signed
	SidecarTeamErrorPresence = "presence"
	// the address beside the person is not the one that the Team's rules have
	SidecarTeamErrorAddressUnconfirmed = "address_unconfirmed"
)

// SidecarTeamRoleChange.AddressId where the server and the Team's rules name
// different people by the address, "" where they don't.
const SidecarTeamAddressUnconfirmed = "unconfirmed"

// How long a change waits for the other admins (the core's RoleChangeTimeout).
const sidecarTeamRoleChangeLifetimeMillis = 3 * 24 * 60 * 60 * 1000

var sidecarTeamRoles = []string{
	SidecarTeamRoleOwner, SidecarTeamRoleAdmin, SidecarTeamRoleNetworkAdmin, SidecarTeamRoleItAdmin,
	SidecarTeamRoleBillingAdmin, SidecarTeamRoleAuditor, SidecarTeamRoleMember,
}

// A change of a person's role while it is open.
type SidecarTeamRoleChange struct {
	// this opening's own, which the acts on it name
	Id       int64  `json:"id"`
	MemberId string `json:"member_id"`
	Email    string `json:"email"`
	// SidecarTeamStepEdit, SidecarTeamStepChecking, SidecarTeamStepConfirm,
	// SidecarTeamStepSending, SidecarTeamStepDone or SidecarTeamStepFailed
	StateId string `json:"state_id"`
	// the person's role now, and the one chosen, "" until one is
	FromRoleId string `json:"from_role_id"`
	ToRoleId   string `json:"to_role_id"`
	// the roles to choose from, SidecarTeamRole* values without the present one
	Choices *StringList `json:"choices"`

	// what it does, from SidecarTeamStepConfirm on. The person's devices tell who
	// they are beside an address
	Devices *SidecarTeamAccessSubjectList `json:"devices"`
	// how many admins must sign, this device's signature among them
	SignaturesNeeded int64 `json:"signatures_needed"`
	// it makes or removes an Owner and no Owner has signed it, this device's
	// signature counted: it waits until one does
	NeedsOwner bool `json:"needs_owner"`
	// how many every later change of the admins takes, before and after, 0 where
	// that stays
	NeededBefore int64 `json:"needed_before"`
	NeededAfter  int64 `json:"needed_after"`
	// another change of the admins waits, and this one takes its place
	ReplacesWaiting bool `json:"replaces_waiting"`
	// the group at the sign-in provider that the role chosen follows, "" for none, by the
	// provider's name: whoever has left it loses the role again within minutes. The page says
	// so before the yes
	FollowsGroup string `json:"follows_group"`
	// the person can no longer invite, so the invites they sent end
	EndsInvites bool `json:"ends_invites"`
	// what may be lost for good with the role, as SidecarTeamRemoval has it: the
	// person's devices read the admin inbox and the Team's record by it.
	// SetRoleChangeLosesKeys gives the yes that AsksLoseKeys waits for
	InboxKeys    *SidecarInboxKeysLossList `json:"inbox_keys"`
	AsksLoseKeys bool                      `json:"asks_lose_keys"`
	LosesKeys    bool                      `json:"loses_keys"`
	// the button that signs works: only once the page says what the change does and the
	// person said yes to what is lost, and never for a role that gives more to somebody
	// whose address isn't confirmed
	CanConfirm bool `json:"can_confirm"`

	// the outcome, a SidecarTeamSignature* value, and when a proposed change ends by
	// itself
	SignatureId string `json:"signature_id"`
	EndsMillis  int64  `json:"ends_millis"`
	// SidecarTeamAddressUnconfirmed where the role is not given for that
	AddressId string `json:"address_id"`
	ErrorId   string `json:"error_id"`
	// for the log, never for the page
	ErrorMessage string `json:"error_message"`
	// of SidecarTeamErrorPresence: a SidecarPresenceKey* value, "" where it is not
	// known
	PresenceId string `json:"presence_id"`
}

// What a change does, as the core worked it out. Immutable.
type sidecarTeamRolePlan struct {
	// names the plan at its signature
	digest           string
	from             string
	signaturesNeeded int64
	needsOwner       bool
	neededBefore     int64
	neededAfter      int64
	replaces         bool
	devices          []sidecarTeamRoleDevice
	losses           sidecarInboxKeysLosses
	followsGroup     string
}

type sidecarTeamRoleDevice struct {
	id   string
	name string
}

// What a signature did.
type sidecarTeamSigned struct {
	// a SidecarTeamSignature* value
	signature  string
	endsMillis int64
}

// The role a person is to have, with the address the page shows of them, which the
// core holds to the config's.
type sidecarTeamRoleAsked struct {
	memberId string
	address  string
	role     string
}

// The writes of a person's role. Safe for concurrent use.
type sidecarTeamRoleSource interface {
	planRole(ctx context.Context, asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error)
	// signs the plan that digest names, and nothing else; losesKeys is the person's yes
	// to the keys that it loses
	changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string, losesKeys bool) (*sidecarTeamSigned, error)
	// whether the Team has a single Owner
	oneOwner(ctx context.Context) (bool, error)
}

// A change in the state. Immutable.
type sidecarTeamRoleChange struct {
	id    int64
	asked sidecarTeamRoleAsked
	from  string
	step  string
	plan  *sidecarTeamRolePlan
	// the person's yes to the keys that the plan loses
	losesKeys bool
	signed    *sidecarTeamSigned
	err       *sidecarTeamError
}

// See sidecarTeamRemoval.
func (self *sidecarTeamRoleChange) confirmable() bool {
	return self.step == SidecarTeamStepConfirm && (self.losesKeys || !self.plan.losses.holds())
}

// Why the role of the person of row can't be changed here, "" where it can.
func (self *sidecarTeamPeopleState) notRoleChangeable(row *SidecarTeamPersonRow) string {
	not := self.notRemovable(row.Key)
	if not == "" && (row.Pending || row.WaitingForSeat || row.Suspended || self.facts.standing.readsConfig && !row.RoleSigned) {
		return SidecarTeamRoleNotAdmitted
	}
	return not
}

func (self *SidecarTeamPeopleViewController) setRoleChange(change *sidecarTeamRoleChange) {
	self.change(func(state *sidecarTeamPeopleState) {
		state.roleChange = change
	})
}

// Opens the choice of another role for the person whose page is open. One that is
// open already begins again.
func (self *SidecarTeamPeopleViewController) OpenRoleChange(memberId string) {
	memberId = idTextOf(memberId)
	self.do(func() {
		state := self.current()
		if state.person == nil || state.person.Key != memberId {
			return
		}
		row := state.personRow()
		if state.notRoleChangeable(row) != "" {
			return
		}
		self.roleAsks.drop()
		self.nextRoleChangeId += 1
		self.setRoleChange(&sidecarTeamRoleChange{
			id: self.nextRoleChangeId, asked: sidecarTeamRoleAsked{memberId: memberId, address: row.Email}, from: row.RoleId, step: SidecarTeamStepEdit,
		})
	})
}

// Chooses one of the change's Choices, and works out what giving it does. It signs
// nothing.
func (self *SidecarTeamPeopleViewController) ChooseRole(id int64, roleId string) {
	self.do(func() {
		state := self.current()
		change := state.roleChange
		if change == nil || change.id != id || change.step == SidecarTeamStepSending || change.step == SidecarTeamStepDone ||
			!sidecarTeamRoleKnown(roleId) || roleId == change.from {
			return
		}
		checking := &sidecarTeamRoleChange{id: id, asked: change.asked, from: change.from, step: SidecarTeamStepChecking}
		checking.asked.role = roleId
		self.setRoleChange(checking)
		sidecarViewAsk(self.sidecarView, &self.roleAsks, func(ctx context.Context) (*sidecarTeamRolePlan, error) {
			return self.source.planRole(ctx, checking.asked)
		}, func(plan *sidecarTeamRolePlan, err error) {
			next := *checking
			if err != nil {
				next.step, next.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
			} else {
				next.step, next.plan, next.from = SidecarTeamStepConfirm, plan, plan.from
			}
			self.setRoleChange(&next)
		})
	})
}

// The person's yes, or its end, to the keys that the change of id loses for good.
func (self *SidecarTeamPeopleViewController) SetRoleChangeLosesKeys(id int64, loses bool) {
	self.do(func() {
		change := self.current().roleChange
		if change == nil || change.id != id || change.step != SidecarTeamStepConfirm || !change.plan.losses.holds() || change.losesKeys == loses {
			return
		}
		next := *change
		next.losesKeys = loses
		self.setRoleChange(&next)
	})
}

// Signs the change that the person read, once. It asks for the person's unlock where
// the Team's log needs it.
func (self *SidecarTeamPeopleViewController) ConfirmRoleChange(id int64) {
	self.do(func() {
		state := self.current()
		change := state.roleChange
		if change == nil || change.id != id || !change.confirmable() || state.notRemovable(change.asked.memberId) != "" {
			return
		}
		sending := *change
		sending.step = SidecarTeamStepSending
		self.setRoleChange(&sending)
		sidecarViewSend(self.sidecarView, &self.roleSends, func(ctx context.Context) (*sidecarTeamSigned, error) {
			if sending.losesKeys {
				// the digest says nothing of keys, and the yes was to those that were named
				plan, err := self.source.planRole(ctx, sending.asked)
				if err != nil {
					return nil, err
				}
				if !plan.losses.within(sending.plan.losses) {
					return nil, &sidecarTeamError{code: SidecarTeamErrorChanged}
				}
			}
			return self.source.changeRole(ctx, sending.asked, sending.plan.digest, sending.losesKeys)
		}, func(signed *sidecarTeamSigned, err error) {
			if held := self.current().roleChange; held == nil || held.id != id {
				// the person signed out meanwhile
				return
			}
			next := sending
			next.step, next.signed = SidecarTeamStepDone, signed
			if err != nil {
				next.step, next.signed, next.err = SidecarTeamStepFailed, nil, sidecarTeamErrorOf(err)
			}
			self.setRoleChange(&next)
			self.source.refresh()
		})
	})
}

// Closes the change of id, and its outcome. It does nothing while the change is being
// sent.
func (self *SidecarTeamPeopleViewController) CancelRoleChange(id int64) {
	self.do(func() {
		if change := self.current().roleChange; change != nil && change.id == id {
			self.dropRoleChange()
		}
	})
}

// Closes a change that is not being sent.
func (self *SidecarTeamPeopleViewController) dropRoleChange() {
	self.roleAsks.drop()
	if change := self.current().roleChange; change != nil && change.step != SidecarTeamStepSending {
		self.setRoleChange(nil)
	}
}

func (self *SidecarTeamPeopleViewController) newOwnerReader() *sidecarReader[sidecarTeamPeopleState, bool] {
	return &sidecarReader[sidecarTeamPeopleState, bool]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamPeopleState) *sidecarRead { return &state.ownerRead },
		read: func(ctx context.Context) (bool, error) {
			one, err := self.source.oneOwner(ctx)
			if err != nil {
				return false, &sidecarReadError{id: sidecarTeamErrorOf(err).code}
			}
			return one, nil
		},
		set: func(state *sidecarTeamPeopleState, one bool) bool {
			state.oneOwner = one
			return false
		},
	}
}

// Reads whether the Team has a single Owner, for the people who can name another: a
// Team that moved may have moved its config.
func (self *SidecarTeamPeopleViewController) readOwners() {
	sidecarViewPaced(self.sidecarView, &self.ownerPace, func() {
		if facts := self.current().facts; facts != nil && facts.refused == nil && facts.standing.sees(sidecarTeamActRemovePeople) {
			self.ownerReader.ask(false)
		}
	})
}

func (self *sidecarTeamRoleChange) snapshot() *SidecarTeamRoleChange {
	snapshot := &SidecarTeamRoleChange{
		Id: self.id, MemberId: self.asked.memberId, Email: self.asked.address, StateId: self.step, FromRoleId: self.from, ToRoleId: self.asked.role,
		Choices: NewStringList(), Devices: &SidecarTeamAccessSubjectList{}, SignatureId: SidecarTeamSignatureNone,
		InboxKeys: NewSidecarInboxKeysLossList(),
	}
	snapshot.Choices.addAll(slices.DeleteFunc(slices.Clone(sidecarTeamRoles), func(role string) bool { return role == self.from })...)
	if plan := self.plan; plan != nil {
		for _, device := range plan.devices {
			snapshot.Devices.Add(&SidecarTeamAccessSubject{
				MemberId: self.asked.memberId, Email: self.asked.address, DeviceId: device.id, DeviceName: sidecarViewLine(device.name),
			})
		}
		snapshot.SignaturesNeeded, snapshot.NeededBefore, snapshot.NeededAfter = plan.signaturesNeeded, plan.neededBefore, plan.neededAfter
		snapshot.NeedsOwner, snapshot.ReplacesWaiting = plan.needsOwner, plan.replaces
		snapshot.FollowsGroup = sidecarViewLine(plan.followsGroup)
		snapshot.InboxKeys = plan.losses.list()
		snapshot.AsksLoseKeys, snapshot.LosesKeys, snapshot.CanConfirm = plan.losses.holds(), self.losesKeys, self.confirmable()
		snapshot.EndsInvites = sidecarTeamRoleHas(self.from, sidecarTeamActInvite) && !sidecarTeamRoleHas(self.asked.role, sidecarTeamActInvite)
	}
	if signed := self.signed; signed != nil {
		snapshot.SignatureId, snapshot.EndsMillis = signed.signature, signed.endsMillis
	}
	snapshot.ErrorId, snapshot.ErrorMessage = self.err.snapshot()
	snapshot.PresenceId = self.err.presence()
	if snapshot.ErrorId == SidecarTeamErrorAddressUnconfirmed {
		snapshot.AddressId = SidecarTeamAddressUnconfirmed
	}
	return snapshot
}

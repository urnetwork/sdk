//go:build !ios_extension

package sdk

// sidecar_team_role_change_test.go -- a change of a person's role on their page: what
// it says before the person agrees, that it signs that and nothing else, and each way
// it can end.

import (
	"context"
	"slices"
	"testing"
)

func (self *testTeamPeopleSource) planRole(ctx context.Context, asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.rolePlanOf(asked)
}

func (self *testTeamPeopleSource) changeRole(ctx context.Context, asked sidecarTeamRoleAsked, digest string, losesKeys bool) (*sidecarTeamSigned, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.roleSigned = append(self.roleSigned, digest)
	if losesKeys {
		self.roleSignedLosing = append(self.roleSignedLosing, digest)
	}
	if self.roleErr != nil {
		return nil, self.roleErr
	}
	return self.roleDid, nil
}

func (self *testTeamPeopleSource) oneOwner(ctx context.Context) (bool, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.singleOwner, nil
}

// The person's page opened, and the choice of their role.
func (self *testTeamPeopleView) openRoleChange(i int) *SidecarTeamRoleChange {
	self.t.Helper()
	self.OpenPerson(testTeamPersonId(i))
	self.OpenRoleChange(testTeamPersonId(i))
	sidecarViewSettle()
	change := self.GetSnapshot().RoleChange
	if change == nil || change.StateId != SidecarTeamStepEdit || change.MemberId != testTeamPersonId(i) {
		self.t.Fatalf("the choice opened as %+v", change)
	}
	return change
}

func (self *testTeamPeopleView) chooseRole(id int64, role string) *SidecarTeamRoleChange {
	self.t.Helper()
	self.ChooseRole(id, role)
	sidecarViewSettle()
	return self.GetSnapshot().RoleChange
}

// A choice works out what it does and signs nothing. The person's yes signs that plan,
// once, and nothing closes it meanwhile.
func TestSidecarTeamRoleChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		source.personAt = func(i int) sidecarTeamPerson {
			role := SidecarTeamRoleMember
			if i == 3 {
				role = SidecarTeamRoleAdmin
			}
			return sidecarTeamPerson{memberId: testTeamPersonId(i), email: "kim@example.invalid", role: role, roleSigned: true, me: i == 2}
		}
		source.rolePlanOf = func(asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
			return &sidecarTeamRolePlan{
				digest: asked.address + " " + asked.role, from: SidecarTeamRoleAdmin, signaturesNeeded: 2, needsOwner: true, neededBefore: 3, neededAfter: 2, replaces: true,
				devices: []sidecarTeamRoleDevice{{id: "device-kim", name: "Kim's\nlaptop"}, {id: "device-other"}},
			}, nil
		}
		source.roleDid = &sidecarTeamSigned{signature: SidecarTeamSignatureProposed, endsMillis: 1_700_000_000_000}
		view := openTestTeamPeopleView(t, ownerCtx, source)
		change := view.openRoleChange(3)
		if change.Email != "kim@example.invalid" || change.FromRoleId != SidecarTeamRoleAdmin || change.ToRoleId != "" || change.EndsInvites ||
			!slices.Equal(change.Choices.getAll(), []string{SidecarTeamRoleOwner, SidecarTeamRoleNetworkAdmin, SidecarTeamRoleItAdmin, SidecarTeamRoleBillingAdmin,
				SidecarTeamRoleAuditor, SidecarTeamRoleMember}) {
			t.Fatalf("the choice: %+v, %q", change, change.Choices.getAll())
		}
		// neither the present role nor one that this app doesn't know, nor for another opening
		for _, role := range []string{SidecarTeamRoleAdmin, "", "future_role"} {
			if change := view.chooseRole(change.Id, role); change.StateId != SidecarTeamStepEdit {
				t.Errorf("chose %q: %+v", role, change)
			}
		}
		if change := view.chooseRole(change.Id+1, SidecarTeamRoleMember); change.StateId != SidecarTeamStepEdit {
			t.Errorf("chose for another opening: %+v", change)
		}

		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		if change := view.chooseRole(change.Id, SidecarTeamRoleAuditor); change.StateId != SidecarTeamStepChecking || change.ToRoleId != SidecarTeamRoleAuditor {
			t.Fatalf("while it is worked out: %+v", change)
		}
		// another choice meanwhile is the one that is worked out
		view.ChooseRole(change.Id, SidecarTeamRoleMember)
		close(hold)
		sidecarViewSettle()
		asks := view.GetSnapshot().RoleChange
		if asks.StateId != SidecarTeamStepConfirm || asks.ToRoleId != SidecarTeamRoleMember || asks.SignaturesNeeded != 2 || asks.NeededBefore != 3 || asks.NeededAfter != 2 ||
			!asks.ReplacesWaiting || !asks.NeedsOwner || !asks.EndsInvites || asks.Devices.Len() != 2 || asks.Devices.Get(0).DeviceName != "Kim's laptop" ||
			asks.Devices.Get(1).DeviceId != "device-other" || asks.SignatureId != SidecarTeamSignatureNone || asks.EndsMillis != 0 {
			t.Fatalf("the question: %+v", asks)
		}
		if len(source.roleSigned) != 0 {
			t.Fatalf("a choice signed %q", source.roleSigned)
		}

		hold = make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.ConfirmRoleChange(change.Id + 1)
		view.ConfirmRoleChange(change.Id)
		view.ConfirmRoleChange(change.Id)
		view.CancelRoleChange(change.Id)
		view.ChooseRole(change.Id, SidecarTeamRoleOwner)
		view.OpenRoleChange(testTeamPersonId(3))
		view.OpenRemoval(testTeamPersonId(3))
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.RoleChange == nil || snapshot.RoleChange.StateId != SidecarTeamStepSending || snapshot.RoleChange.Id != change.Id ||
			snapshot.Person.RoleReasonId != SidecarTeamNotBusy || snapshot.Person.RemoveReasonId != SidecarTeamNotBusy || snapshot.Removal != nil {
			t.Fatalf("while it is sent: %+v", snapshot.RoleChange)
		}
		close(hold)
		sidecarViewSettle()
		done := view.GetSnapshot().RoleChange
		if !slices.Equal(source.roleSigned, []string{"kim@example.invalid " + SidecarTeamRoleMember}) || done.StateId != SidecarTeamStepDone ||
			done.SignatureId != SidecarTeamSignatureProposed || done.EndsMillis != 1_700_000_000_000 || source.refreshCount == 0 {
			t.Fatalf("signed %q: %+v", source.roleSigned, done)
		}
		if after := view.chooseRole(change.Id, SidecarTeamRoleOwner); after.StateId != SidecarTeamStepDone {
			t.Errorf("chose again once done: %+v", after)
		}
		if again := view.openRoleChange(3); again.Id == change.Id {
			t.Error("it opened again under the same id")
		}
		view.CancelRoleChange(change.Id)
		sidecarViewSettle()
		if view.GetSnapshot().RoleChange == nil {
			t.Error("an earlier opening's id closed it")
		}
		view.ClosePerson()
		sidecarViewSettle()
		if view.GetSnapshot().RoleChange != nil {
			t.Error("it stays without the person's page")
		}
	})
}

// Keys that would go with the role wait for a yes of their own, and another choice
// takes it back.
func TestSidecarTeamRoleChangeNamesTheKeysThatGo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		goes := SidecarInboxKeysLoss{KindId: SidecarInboxKindAdmin, RepoId: "repo-a", KeysId: SidecarInboxKeysNobody, Holds: true}
		source.rolePlanOf = func(asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
			return &sidecarTeamRolePlan{digest: asked.role, from: SidecarTeamRoleMember, signaturesNeeded: 1, losses: sidecarInboxKeysLosses{goes}}, nil
		}
		view := openTestTeamPeopleView(t, ownerCtx, source)
		change := view.openRoleChange(3)
		asks := view.chooseRole(change.Id, SidecarTeamRoleAuditor)
		if asks.StateId != SidecarTeamStepConfirm || asks.InboxKeys.Len() != 1 || *asks.InboxKeys.Get(0) != goes || !asks.AsksLoseKeys || asks.LosesKeys || asks.CanConfirm {
			t.Fatalf("the question: %+v", asks)
		}
		view.ConfirmRoleChange(change.Id)
		sidecarViewSettle()
		if len(source.roleSigned) != 0 {
			t.Fatalf("signed without the yes: %q", source.roleSigned)
		}
		view.SetRoleChangeLosesKeys(change.Id, true)
		sidecarViewSettle()
		if asks := view.GetSnapshot().RoleChange; !asks.LosesKeys || !asks.CanConfirm {
			t.Fatalf("with the yes: %+v", asks)
		}
		if asks := view.chooseRole(change.Id, SidecarTeamRoleBillingAdmin); asks.LosesKeys || asks.CanConfirm {
			t.Fatalf("another choice kept the yes: %+v", asks)
		}
		view.SetRoleChangeLosesKeys(change.Id, true)
		view.ConfirmRoleChange(change.Id)
		sidecarViewSettle()
		if done := view.GetSnapshot().RoleChange; !slices.Equal(source.roleSignedLosing, []string{SidecarTeamRoleBillingAdmin}) || done.StateId != SidecarTeamStepDone {
			t.Fatalf("signed with the yes %q: %+v", source.roleSignedLosing, done)
		}

		// the yes was to the keys that were named: more of them ask again
		change = view.openRoleChange(3)
		view.chooseRole(change.Id, SidecarTeamRoleAuditor)
		view.SetRoleChangeLosesKeys(change.Id, true)
		source.setPeople(func(source *testTeamPeopleSource) {
			before := source.rolePlanOf
			source.rolePlanOf = func(asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
				plan, err := before(asked)
				plan.losses = append(plan.losses, SidecarInboxKeysLoss{KindId: SidecarInboxKindRecord, RepoId: "repo-b", KeysId: SidecarInboxKeysNobody, Holds: true})
				return plan, err
			}
		})
		view.ConfirmRoleChange(change.Id)
		sidecarViewSettle()
		if changed := view.GetSnapshot().RoleChange; len(source.roleSigned) != 1 || changed.StateId != SidecarTeamStepFailed || changed.ErrorId != SidecarTeamErrorChanged {
			t.Fatalf("signed %q: %+v", source.roleSigned, changed)
		}
	})
}

// Each refusal says which, signs nothing by itself again, and another role can be
// chosen after it.
func TestSidecarTeamRoleChangeRefusals(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(4)
		view := openTestTeamPeopleView(t, ownerCtx, source)
		planOf := source.rolePlanOf
		change := view.openRoleChange(3)
		for _, id := range []string{
			SidecarTeamErrorLastOwner, SidecarTeamErrorMemberFirst, SidecarTeamErrorNoDevice, SidecarTeamErrorTooFewAdmins, SidecarTeamErrorAddressUnconfirmed,
			SidecarTeamErrorChanged, SidecarTeamErrorRole, SidecarTeamRoleNotAdmitted,
		} {
			source.setPeople(func(source *testTeamPeopleSource) {
				source.rolePlanOf = func(asked sidecarTeamRoleAsked) (*sidecarTeamRolePlan, error) {
					return nil, &sidecarTeamError{code: id}
				}
			})
			failed := view.chooseRole(change.Id, SidecarTeamRoleItAdmin)
			address := ""
			if id == SidecarTeamErrorAddressUnconfirmed {
				address = SidecarTeamAddressUnconfirmed
			}
			if failed.StateId != SidecarTeamStepFailed || failed.ErrorId != id || failed.AddressId != address {
				t.Errorf("%s: %+v", id, failed)
			}
			view.ConfirmRoleChange(change.Id)
			sidecarViewSettle()
		}
		if len(source.roleSigned) != 0 {
			t.Fatalf("a refused plan signed %q", source.roleSigned)
		}
		source.setPeople(func(source *testTeamPeopleSource) { source.rolePlanOf = planOf })
		for i, refusal := range []*sidecarTeamError{
			{code: SidecarTeamErrorPresence, presenceId: "refused"}, {code: SidecarTeamErrorChanged}, {code: SidecarTeamErrorUnknown},
		} {
			source.setPeople(func(source *testTeamPeopleSource) { source.roleErr = refusal })
			if asks := view.chooseRole(change.Id, SidecarTeamRoleItAdmin); asks.StateId != SidecarTeamStepConfirm || asks.ErrorId != "" || asks.PresenceId != "" {
				t.Fatalf("chosen after a refusal: %+v", asks)
			}
			view.ConfirmRoleChange(change.Id)
			view.ConfirmRoleChange(change.Id)
			sidecarViewSettle()
			failed := view.GetSnapshot().RoleChange
			if failed.StateId != SidecarTeamStepFailed || failed.ErrorId != refusal.code || failed.PresenceId != refusal.presenceId ||
				failed.SignatureId != SidecarTeamSignatureNone || len(source.roleSigned) != i+1 {
				t.Errorf("%s: %+v, signed %q", refusal.code, failed, source.roleSigned)
			}
		}
	})
}

// Whose role can be changed, and by whom: nobody's own, nobody's whom no admin let in,
// and by no role but Owner and Admin. A single Owner is told to the same people.
func TestSidecarTeamRoleChangeIsOffered(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamPeopleSource(6)
		source.singleOwner = true
		personAt := source.personAt
		source.personAt = func(i int) sidecarTeamPerson {
			person := personAt(i)
			person.pending, person.waitingForSeat, person.roleSigned = i == 3, i == 4, i != 5
			return person
		}
		view := openTestTeamPeopleView(t, ownerCtx, source)
		reasonOf := func(i int) string {
			t.Helper()
			view.OpenPerson(testTeamPersonId(i))
			view.OpenRoleChange(testTeamPersonId(i))
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			if opened := snapshot.RoleChange != nil && snapshot.RoleChange.MemberId == testTeamPersonId(i); opened != (snapshot.Person.RoleReasonId == "") {
				t.Errorf("person %d with %q: opened %t", i, snapshot.Person.RoleReasonId, opened)
			}
			return snapshot.Person.RoleReasonId
		}
		for i, want := range map[int]string{
			1: "", 2: SidecarTeamNotMe, 3: SidecarTeamRoleNotAdmitted, 4: SidecarTeamRoleNotAdmitted, 5: SidecarTeamRoleNotAdmitted, 6: "",
		} {
			if reason := reasonOf(i); reason != want {
				t.Errorf("person %d: %q, want %q", i, reason, want)
			}
		}
		if !view.GetSnapshot().OneOwner {
			t.Error("an Owner isn't told that nobody else is one")
		}
		// through a daemon no role is a signed one here, and the daemon decides
		source.read(func(facts *sidecarTeamFacts) { facts.standing.readsConfig = false })
		sidecarViewSettle()
		if reason := reasonOf(5); reason != "" {
			t.Errorf("through a daemon: %q", reason)
		}

		if view.chooseRole(view.openRoleChange(1).Id, SidecarTeamRoleAdmin).StateId != SidecarTeamStepConfirm {
			t.Fatal("no question")
		}
		source.read(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAuditor })
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.RoleChange != nil || snapshot.OneOwner {
			t.Errorf("for an Auditor: %+v, one Owner %t", snapshot.RoleChange, snapshot.OneOwner)
		}
		// a second Owner ends the advice
		source.setPeople(func(source *testTeamPeopleSource) { source.singleOwner = false })
		source.read(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleOwner })
		sidecarViewSettle()
		if view.GetSnapshot().OneOwner {
			t.Error("the advice stays with two Owners")
		}
	})
}

//go:build !ios_extension

package sdk

// sidecar_team_sign_test.go -- the signature on another admin's change: it is on the
// row that the person read, with the addresses they read, and each way it can end.

import (
	"context"
	"maps"
	"slices"
	"testing"
)

func (self *testTeamAccessSource) signChange(ctx context.Context, proposal *sidecarTeamAccessProposal, addresses map[string]string) (*sidecarTeamSigned, error) {
	if err := self.held(ctx); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	signed := proposal.digest
	for _, memberId := range slices.Sorted(maps.Keys(addresses)) {
		signed += " " + memberId + "=" + addresses[memberId]
	}
	self.signed = append(self.signed, signed)
	if self.signErr != nil {
		return nil, self.signErr
	}
	return self.signDid, nil
}

func TestSidecarTeamSign(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		roles := &sidecarTeamAccessProposal{
			id: "proposal-2", change: SidecarTeamChangeRoles, shown: true, maySign: true, completes: true, digest: "makes ben admin", needed: 2, counted: 1,
			roles: []*sidecarTeamAccessRoleChange{
				{memberId: "member-ben", before: SidecarTeamRoleMember, after: SidecarTeamRoleAdmin},
				{memberId: testTeamMemberId, before: SidecarTeamRoleOwner, after: SidecarTeamRoleAdmin},
			},
		}
		source.policy.proposals = append(source.policy.proposals, roles)
		// the rules give ben another address than the server does
		source.policy.roles[0].people = append(source.policy.roles[0].people, &sidecarTeamAccessPerson{memberId: "member-ben", email: "ana@fleet.example"})
		source.signDid = &sidecarTeamSigned{signature: SidecarTeamSignatureDone}
		view := openTestTeamRulesView(t, ownerCtx, source)
		row := view.GetSnapshot().Waiting.Get(1)
		if row.ReasonId != "" || !row.Completes || row.Roles.Get(0).Person.Email != "ben@fleet.example" || row.Roles.Get(0).Devices.Get(0).Email != "ben@fleet.example" {
			t.Fatalf("the row: %+v", row)
		}
		view.OpenSign("proposal-9")
		sidecarViewSettle()
		if view.GetSnapshot().Sign != nil {
			t.Fatal("a change that doesn't wait is asked for")
		}
		view.OpenSign("proposal-2")
		sidecarViewSettle()
		first := view.GetSnapshot().Sign
		if first == nil || first.Key != "proposal-2" || first.StateId != SidecarTeamStepConfirm || !first.Completes || first.SignatureId != SidecarTeamSignatureNone {
			t.Fatalf("the question: %+v", first)
		}
		// it says something else now: the open question stays the one that was read, and
		// asking again reads the row anew
		source.save(func(policy *sidecarTeamAccess) {
			moved := *roles
			moved.digest, moved.completes = "makes ben admin and more", false
			policy.proposals = []*sidecarTeamAccessProposal{policy.proposals[0], &moved}
		})
		sidecarViewSettle()
		if held := view.GetSnapshot().Sign; held == nil || held.Id != first.Id || !held.Completes {
			t.Fatalf("after the row moved: %+v", held)
		}
		view.OpenSign("proposal-2")
		sidecarViewSettle()
		sign := view.GetSnapshot().Sign
		if sign.Id == first.Id || sign.Completes {
			t.Fatalf("asked again: %+v", sign)
		}

		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.ConfirmSign(first.Id)
		view.ConfirmSign(sign.Id)
		view.ConfirmSign(sign.Id)
		view.CancelSign(sign.Id)
		view.OpenSign("proposal-1")
		sidecarViewSettle()
		if sending := view.GetSnapshot().Sign; sending == nil || sending.Id != sign.Id || sending.StateId != SidecarTeamStepSending {
			t.Fatalf("while it is sent: %+v", sending)
		}
		close(hold)
		sidecarViewSettle()
		// the server has no address for the second person, and the signature says so
		want := []string{"makes ben admin and more " + testTeamMemberId + "= member-ben=ben@fleet.example"}
		if done := view.GetSnapshot().Sign; !slices.Equal(source.signed, want) || done.StateId != SidecarTeamStepDone || done.SignatureId != SidecarTeamSignatureDone {
			t.Fatalf("signed %q: %+v", source.signed, done)
		}
		view.CancelSign(sign.Id)
		sidecarViewSettle()
		if view.GetSnapshot().Sign != nil {
			t.Error("the outcome did not close")
		}
	})
}

// A second admin reads who loses the role before they can sign that it follows a group, and signs nothing where the groups can't be read.
func TestSidecarTeamSignNamesWhoLosesTheRole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source, groups := newTestTeamAccessSource(), newTestTeamGroupsSource()
		itAdmin := SidecarTeamAccessBuiltIn + ":" + SidecarTeamRoleItAdmin
		groups.groups.groups[1].roleKey, groups.groups.groups[1].source = itAdmin, SidecarTeamGroupBySignIn
		groups.groups.losing = map[string][]*sidecarTeamGroupPerson{itAdmin: groups.groups.leaving[:1]}
		source.policy.proposals = append(source.policy.proposals, &sidecarTeamAccessProposal{
			id: "proposal-2", change: SidecarTeamChangeRoleFollow, shown: true, maySign: true, completes: true, digest: "it follows", needed: 2, counted: 1,
			role: SidecarTeamRoleItAdmin, follows: true, followGroup: "IT",
		})
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.groups = groups
		view.OpenSign("proposal-2")
		sidecarViewSettle()
		sign := view.GetSnapshot().Sign
		if sign == nil || sign.StateId != SidecarTeamStepConfirm || testTeamGroupPersonNames(sign.Losing) != "dee" || !sign.BySignIn {
			t.Fatalf("the question: %+v", sign)
		}
		view.CancelSign(sign.Id)
		groups.set(func(*testTeamSource) { groups.groupsErr = &sidecarTeamError{code: SidecarTeamErrorFailed} })
		view.OpenSign("proposal-2")
		sidecarViewSettle()
		sign = view.GetSnapshot().Sign
		if sign == nil || sign.StateId != SidecarTeamStepFailed || sign.ErrorId != SidecarTeamErrorFailed {
			t.Fatalf("without the groups: %+v", sign)
		}
		view.ConfirmSign(sign.Id)
		sidecarViewSettle()
		if len(source.signed) != 0 {
			t.Fatalf("signed %q unread", source.signed)
		}
	})
}

// Each refusal says which, and nothing is signed again by itself.
func TestSidecarTeamSignRefusals(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		for i, refusal := range []*sidecarTeamError{
			{code: SidecarTeamErrorChanged}, {code: SidecarTeamChangeSuperseded}, {code: SidecarTeamChangeAllAdmins}, {code: SidecarTeamErrorAddressUnconfirmed},
			{code: SidecarTeamErrorRole}, {code: SidecarTeamErrorPresence, presenceId: "none"}, {code: SidecarTeamErrorUnknown},
		} {
			source.set(func(*testTeamSource) { source.signErr = refusal })
			view.OpenSign("proposal-1")
			sidecarViewSettle()
			sign := view.GetSnapshot().Sign
			if sign.ErrorId != "" || sign.StateId != SidecarTeamStepConfirm {
				t.Fatalf("asked after a refusal: %+v", sign)
			}
			view.ConfirmSign(sign.Id)
			sidecarViewSettle()
			view.ConfirmSign(sign.Id)
			sidecarViewSettle()
			if failed := view.GetSnapshot().Sign; failed.StateId != SidecarTeamStepFailed || failed.ErrorId != refusal.code || failed.PresenceId != refusal.presenceId || len(source.signed) != i+1 {
				t.Errorf("%s: %+v, signed %q", refusal.code, failed, source.signed)
			}
		}
	})
}

// Why a change can't be signed on its page, by what it is and by whose word counts.
func TestSidecarTeamChangeIsSignable(t *testing.T) {
	waits := sidecarTeamAccessProposal{change: SidecarTeamChangeRoles, shown: true, maySign: true, digest: "a digest"}
	with := func(change func(proposal *sidecarTeamAccessProposal)) *sidecarTeamAccessProposal {
		proposal := waits
		change(&proposal)
		return &proposal
	}
	for _, each := range []struct {
		proposal *sidecarTeamAccessProposal
		// for an admin, and for a person whose role signs no change
		admin string
		other string
	}{
		{proposal: &waits},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeMemberRemove })},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeMemberAdmit })},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeRecoveryCode })},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeEnclaveAdmit })},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.shown = false }), admin: SidecarTeamChangeNotShown, other: SidecarTeamChangeNotShown},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.signed, proposal.maySign = true, false }),
			admin: SidecarTeamChangeSigned, other: SidecarTeamChangeSigned},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.maySign = false }), admin: SidecarTeamChangeNotCounted, other: SidecarTeamChangeNotCounted},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.superseded, proposal.maySign = true, false }),
			admin: SidecarTeamChangeSuperseded, other: SidecarTeamChangeNotCounted},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.locking, proposal.maySign = true, false }),
			admin: SidecarTeamChangeAllAdmins, other: SidecarTeamChangeNotCounted},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.noDevice, proposal.maySign = true, false }),
			admin: SidecarTeamChangeNoDevice, other: SidecarTeamChangeNotCounted},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.ownerFirst, proposal.maySign = true, false }),
			admin: SidecarTeamChangeOwnerFirst, other: SidecarTeamChangeNotCounted},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.needsSeat = true }), admin: SidecarTeamErrorUpgrade, other: SidecarTeamErrorUpgrade},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.needsSeat, proposal.maySign = true, false }),
			admin: SidecarTeamChangeNotCounted, other: SidecarTeamChangeNotCounted},
		// an own role's rights: signed with what they do, and never without
		{proposal: with(func(proposal *sidecarTeamAccessProposal) {
			proposal.change, proposal.rightsMoved = SidecarTeamChangeRoleRights, []*sidecarTeamRightsMoved{{memberId: "member-ben", gains: []string{SidecarTeamRightRead}}}
		})},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeRoleRights }),
			admin: SidecarTeamChangeNotShown, other: SidecarTeamChangeNotShown},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeDeviceAdmit }),
			admin: SidecarTeamChangeOnApprovals, other: SidecarTeamChangeOnApprovals},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeDeviceRevoke }),
			admin: SidecarTeamChangeOnApprovals, other: SidecarTeamChangeOnApprovals},
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.change = SidecarTeamChangeSuspend }), admin: SidecarViewNotBuilt, other: SidecarViewNotBuilt},
		// an older daemon says what it does and not what a signature names
		{proposal: with(func(proposal *sidecarTeamAccessProposal) { proposal.digest = "" }), admin: SidecarViewUpdateRequired, other: SidecarViewUpdateRequired},
	} {
		if admin, other := each.proposal.notSignable(true), each.proposal.notSignable(false); admin != each.admin || other != each.other {
			t.Errorf("%+v: %q and %q, want %q and %q", each.proposal, admin, other, each.admin, each.other)
		}
	}
}

// The Team page counts the changes for a person whose role signs them, keeps the count
// while it can't be read, and asks nothing for anybody else.
func TestSidecarTeamViewCountsChanges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamSource()
		source.changesNow = 2
		view := openTestTeamView(t, ownerCtx, source)
		count := func() int64 {
			sidecarViewSettle()
			for _, each := range view.GetSnapshot().Attention.getAll() {
				if each.Id == SidecarTeamAttentionChanges {
					return each.Count
				}
			}
			return 0
		}
		reads := func() (count int) {
			source.set(func(source *testTeamSource) { count = source.changesReads })
			return count
		}
		if waiting := count(); waiting != 2 {
			t.Fatalf("%d changes wait", waiting)
		}
		source.set(func(source *testTeamSource) { source.changesErr = &sidecarTeamError{code: SidecarTeamAccessNotHeld} })
		source.move(nil, false)
		if waiting := count(); waiting != 2 {
			t.Errorf("%d wait while they can't be read", waiting)
		}
		source.set(func(source *testTeamSource) { source.changesErr, source.changesNow = nil, 0 })
		source.move(nil, false)
		if waiting := count(); waiting != 0 {
			t.Errorf("%d wait once they are signed", waiting)
		}
		source.set(func(source *testTeamSource) { source.changesNow = 3 })
		before := reads()
		source.read(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAuditor })
		if waiting := count(); waiting != 0 || reads() != before {
			t.Errorf("an auditor has %d, read %d times", waiting, reads()-before)
		}
	})
}

//go:build !ios_extension

package sdk

// sidecar_team_rules_view_controller_test.go -- the access rules' page over a
// policy a test sets (sidecar_team_roles_view_controller_test.go): the check's life,
// the rules of one role, and what a waiting change says.

import (
	"context"
	"errors"
	"slices"
	"testing"
)

type testTeamRulesListener func()

func (self testTeamRulesListener) TeamRulesChanged() {
	self()
}

type testTeamRulesView struct {
	*SidecarTeamRulesViewController
	app   *sidecarTestApp[SidecarTeamRulesSnapshot]
	rules *sidecarTestHolder[SidecarTeamAccessRuleRow]
}

func openTestTeamRulesView(t *testing.T, ownerCtx context.Context, source *testTeamAccessSource) *testTeamRulesView {
	t.Helper()
	self := &testTeamRulesView{rules: &sidecarTestHolder[SidecarTeamAccessRuleRow]{}}
	self.SidecarTeamRulesViewController = newSidecarTeamRulesViewController(ownerCtx, source, source, &testTeamMember{}, &source.drafts)
	self.app = &sidecarTestApp[SidecarTeamRulesSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamRulesSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarTeamRulesSnapshot) {
			self.rules.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(testTeamRulesListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

func (self *testTeamRulesView) shown() []string {
	keys := []string{}
	for _, row := range self.rules.rows {
		keys = append(keys, row.Key)
	}
	return keys
}

// The rules, those of one role, those a word finds, and why none can be changed.
func TestSidecarTeamRulesList(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		view := openTestTeamRulesView(t, ownerCtx, source)
		if shown := view.shown(); !slices.Equal(shown, []string{"rule-own", "rule-admin", "rule-db", "rule-ask"}) {
			t.Errorf("shows %q", shown)
		}
		view.SetRole("group:design")
		sidecarViewSettle()
		if snapshot := view.GetSnapshot(); snapshot.Role == nil || snapshot.Role.Name != "design" || !slices.Equal(view.shown(), []string{"rule-own", "rule-db"}) {
			t.Errorf("of the group it shows %q", view.shown())
		}
		view.SetQuery("CATALOG")
		sidecarViewSettle()
		if shown := view.shown(); !slices.Equal(shown, []string{"rule-db"}) {
			t.Errorf("finds %q", shown)
		}
		view.SetRole("")
		view.SetQuery("")
		sidecarViewSettle()
		ask := view.rules.rows[3]
		if ask.KindId != SidecarTeamAccessRuleRequest || ask.ApproverCount != 1 || ask.MaxDurationMillis != 3_600_000 || ask.Approvers.Get(0) != "autogroup:admin" {
			t.Errorf("the request rule is %+v", ask)
		}

		for role, reason := range map[string]string{
			SidecarTeamRoleOwner: SidecarViewUpdateRequired, SidecarTeamRoleNetworkAdmin: SidecarViewUpdateRequired, SidecarTeamRoleItAdmin: SidecarTeamNotRole,
		} {
			source.move(func(facts *sidecarTeamFacts) { facts.standing.role = role }, false)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.EditReasonId != reason || len(view.rules.rows) != 4 {
				t.Errorf("%s: the reason is %q, want %q", role, snapshot.EditReasonId, reason)
			}
		}
	})
}

// A question goes out once it is whole, and an answer stands until the question or
// the policy moves.
func TestSidecarTeamRulesCheck(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		source.answerOf = func(question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
			return &sidecarTeamAccessAnswer{answer: SidecarTeamAccessAllowed, reason: SidecarTeamAccessReasonRule, ruleId: "rule-db", timeMillis: 7}, nil
		}
		view := openTestTeamRulesView(t, ownerCtx, source)
		view.SetAsker("group:design")
		view.SetHost("no such device")
		view.SetPort(5432)
		view.Check()
		sidecarViewSettle()
		if check := view.GetSnapshot().Check; check.CanCheck || check.Host != nil || check.Asker.Name != "design" || len(source.questions) != 0 {
			t.Errorf("half a question is %+v, asked %d times", check, len(source.questions))
		}
		view.SetHost("device-db")
		sidecarViewSettle()
		if !view.GetSnapshot().Check.CanCheck {
			t.Error("a whole question can't be asked")
		}
		view.Check()
		sidecarViewSettle()
		check := view.GetSnapshot().Check
		if check.StateId != SidecarTeamAccessCheckDone || check.AnswerId != SidecarTeamAccessAllowed || check.Rule == nil || check.Rule.Key != "rule-db" || check.AsOfMillis != 7 {
			t.Errorf("answered %+v", check)
		}
		if want := (sidecarTeamAccessQuestion{role: "group:design", hostId: "device-db", protocol: SidecarTeamAccessTcp, port: 5432}); source.questions[0] != want {
			t.Errorf("asked %+v", source.questions[0])
		}

		// another policy asks the same question again
		source.set(func(*testTeamSource) {
			source.answerOf = func(question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
				return &sidecarTeamAccessAnswer{answer: SidecarTeamAccessDenied, reason: SidecarTeamAccessReasonNoRule, timeMillis: 8}, nil
			}
		})
		source.save(func(policy *sidecarTeamAccess) {})
		sidecarViewSettle()
		if check := view.GetSnapshot().Check; len(source.questions) != 2 || check.AnswerId != SidecarTeamAccessDenied || check.Rule != nil {
			t.Errorf("after another policy %+v, asked %d times", check, len(source.questions))
		}

		// another question has no answer until it is asked
		view.SetProtocol("icmp")
		view.SetAsker("device-ben")
		sidecarViewSettle()
		if check := view.GetSnapshot().Check; check.StateId != SidecarTeamAccessCheckEdit || check.AnswerId != "" || check.ProtocolId != SidecarTeamAccessTcp || check.Asker.KindId != SidecarTeamAccessDevice {
			t.Errorf("the next question is %+v", check)
		}
		source.set(func(*testTeamSource) {
			source.answerOf = func(question *sidecarTeamAccessQuestion) (*sidecarTeamAccessAnswer, error) {
				return nil, errors.New("closed")
			}
		})
		view.Check()
		sidecarViewSettle()
		// a check that failed says nothing about the port
		if check := view.GetSnapshot().Check; check.StateId != SidecarTeamAccessCheckFailed || check.AnswerId != "" || !check.CanCheck || source.questions[2].deviceId != "device-ben" || source.questions[2].role != "" {
			t.Errorf("a failed check is %+v", check)
		}

		// a device that the policy lost ends its question
		source.save(func(policy *sidecarTeamAccess) {
			policy.devices = slices.DeleteFunc(slices.Clone(policy.devices), func(device *sidecarTeamAccessDevice) bool { return device.id == "device-ben" })
		})
		sidecarViewSettle()
		if check := view.GetSnapshot().Check; check.Asker != nil || check.CanCheck || check.StateId != SidecarTeamAccessCheckEdit || len(source.questions) != 3 {
			t.Errorf("after its device went %+v", check)
		}
		view.SetHostQuery("ANA")
		sidecarViewSettle()
		if check := view.GetSnapshot().Check; check.Hosts.Len() != 1 || check.Hosts.Get(0).Key != "device-ana" || check.Askers.Len() != 6 || check.MoreHosts {
			t.Errorf("finds %d hosts and %d askers", check.Hosts.Len(), check.Askers.Len())
		}
	})
}

// What a waiting change does, who signed it, and why it can't be signed here.
func TestSidecarTeamRulesWaitingChanges(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		waits := *source.policy.proposals[0]
		signed, notCounted, unshown, roles, older := waits, waits, waits, waits, waits
		older.id, older.digest = "proposal-6", ""
		signed.id, signed.signed = "proposal-2", true
		notCounted.id, notCounted.maySign = "proposal-3", false
		unshown.id, unshown.shown = "proposal-4", false
		roles.id, roles.change, roles.memberId = "proposal-5", SidecarTeamChangeRoles, ""
		roles.roles = []*sidecarTeamAccessRoleChange{{memberId: "member-ben", before: SidecarTeamRoleMember, after: SidecarTeamRoleAdmin}}
		roles.neededBefore, roles.neededAfter, roles.window, roles.needsOwner = 2, 3, true, true
		roles.stopBy, older.window, older.stopBy, older.alone = "admin", true, "owner", true
		source.policy.oneOwner = true
		source.policy.proposals = append(source.policy.proposals, &signed, &notCounted, &unshown, &roles, &older)
		view := openTestTeamRulesView(t, ownerCtx, source)
		snapshot := view.GetSnapshot()
		if snapshot.NeededCount != 2 || snapshot.AdminCount != 3 || snapshot.Waiting.Len() != 6 || !snapshot.OneOwner {
			t.Fatalf("%d of %d, %d wait", snapshot.NeededCount, snapshot.AdminCount, snapshot.Waiting.Len())
		}
		for i, reason := range []string{"", SidecarTeamChangeSigned, SidecarTeamChangeNotCounted, SidecarTeamChangeNotShown, "", SidecarViewUpdateRequired} {
			if change := snapshot.Waiting.Get(i); change.ReasonId != reason {
				t.Errorf("%s: %q, want %q", change.Key, change.ReasonId, reason)
			}
		}
		// an Owner's recovery is stopped by an Owner or that person, and takes no other signature
		for i, owners := range []bool{false, false, false, false, false, true} {
			change := snapshot.Waiting.Get(i)
			if change.RecoveryOwner != owners {
				t.Errorf("%s: an Owner's recovery %t, want %t", change.Key, change.RecoveryOwner, owners)
			}
			if owners && change.NeededCount != change.SignedCount {
				t.Errorf("%s: %d of %d have signed", change.Key, change.SignedCount, change.NeededCount)
			}
		}
		// one of theirs that a later one overtook: neither an admin's to stop nor in effect
		// by itself, so the page says neither
		overtaken := *source.policy.proposals[0]
		overtaken.window, overtaken.stopBy, overtaken.completes = true, "owner", true
		if change := newSidecarTeamAccessBook(source.policy, nil).change(&overtaken, true); change.RecoveryWait || change.RecoveryOwner || change.Completes || change.NeededCount != 2 {
			t.Errorf("an overtaken recovery is %+v", change)
		}
		removal := snapshot.Waiting.Get(0)
		if signer := removal.Signers.Get(0); removal.Subject.Email != "ben@fleet.example" || !signer.Me || signer.DeviceName != "Ana's laptop" || removal.SignedCount != 1 || removal.NeededCount != 2 {
			t.Errorf("the removal is %+v, signed by %+v", removal, signer)
		}
		if snapshot.Waiting.Get(3).ChangeId != SidecarTeamChangeOther {
			t.Errorf("a change that can't be shown is %q", snapshot.Waiting.Get(3).ChangeId)
		}
		change := snapshot.Waiting.Get(4)
		if role := change.Roles.Get(0); role.Devices.Len() != 1 || role.Devices.Get(0).DeviceName != "Ben's phone" || !change.NeedsOwner || change.Completes || change.Subject != nil || role.Person.Email != "ben@fleet.example" || role.AfterRoleId != SidecarTeamRoleAdmin || change.NeededBefore != 2 || change.NeededAfter != 3 || !change.RecoveryWait {
			t.Errorf("the change of roles is %+v", change)
		}
	})
}

// The rules that a start took as it found them stand on the page of who may change the rules, the oldest first, with
// who signed the state and what they allow more, until the person says that they have seen them.
func TestSidecarTeamRulesTakenStandUntilSeen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		source.policy.rulesTaken = []*sidecarTeamRulesTaken{
			{version: 7, beforeMillis: 1_690_000_000_000, timeMillis: 1_699_000_000_000, signerDeviceId: "device-ben", signerMemberId: "member-ben",
				compared: true, gainCount: 3, gains: []*sidecarTeamRulesPlanEffect{{gains: true, kind: "reach", memberIds: []string{"member-ben"}, toDeviceIds: []string{"device-db"}}}},
			{version: 9, timeMillis: 1_699_500_000_000},
		}
		view := openTestTeamRulesView(t, ownerCtx, source)
		taken := view.GetSnapshot().Taken
		if taken == nil || taken.Key != "7" || taken.MoreCount != 1 || taken.BeforeMillis != 1_690_000_000_000 || taken.TakenMillis != 1_699_000_000_000 ||
			!taken.Compared || taken.Gains.Len() != 1 || taken.MoreGainCount != 2 || taken.StepId != "" {
			t.Fatalf("the first: %+v", taken)
		}
		if taken.SignedBy == nil || taken.SignedBy.Email != "ben@fleet.example" || taken.SignedBy.DeviceName != "Ben's phone" {
			t.Errorf("signed by %+v", taken.SignedBy)
		}
		view.SeeRulesTaken("9")
		sidecarViewSettle()
		source.stateLock.Lock()
		seen := slices.Clone(source.seen)
		source.seeErr = errors.New("no answer")
		source.stateLock.Unlock()
		if len(seen) != 0 {
			t.Fatalf("one that isn't shown was seen: %v", seen)
		}
		view.SeeRulesTaken("7")
		sidecarViewSettle()
		if taken := view.GetSnapshot().Taken; taken == nil || taken.Key != "7" || taken.StepId != SidecarTeamRulesTakenFailed {
			t.Fatalf("a look that failed: %+v", taken)
		}
		func() {
			source.stateLock.Lock()
			defer source.stateLock.Unlock()
			source.seeErr = nil
		}()
		view.SeeRulesTaken("7")
		sidecarViewSettle()
		if taken := view.GetSnapshot().Taken; taken == nil || taken.Key != "9" || taken.MoreCount != 0 || taken.Compared || taken.SignedBy != nil || taken.BeforeMillis != 0 {
			t.Fatalf("the next: %+v", taken)
		}
		view.SeeRulesTaken("9")
		sidecarViewSettle()
		if taken := view.GetSnapshot().Taken; taken != nil {
			t.Errorf("after both: %+v", taken)
		}
	})
}

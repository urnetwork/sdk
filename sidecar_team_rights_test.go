//go:build !ios_extension

package sdk

// sidecar_team_rights_test.go -- which Team actions an app offers.

import (
	"slices"
	"testing"
)

var testSidecarTeamRoles = []string{
	SidecarTeamRoleOwner, SidecarTeamRoleAdmin, SidecarTeamRoleNetworkAdmin, SidecarTeamRoleItAdmin,
	SidecarTeamRoleBillingAdmin, SidecarTeamRoleAuditor, SidecarTeamRoleMember,
}

// §7.5's table, role by role.
func TestSidecarTeamRightsByRole(t *testing.T) {
	admin := []sidecarTeamAct{
		sidecarTeamActReadPeople, sidecarTeamActInvite, sidecarTeamActRemovePeople, sidecarTeamActApproveDevices,
		sidecarTeamActOwnKeys, sidecarTeamActManageKeys, sidecarTeamActTagKeys, sidecarTeamActLettingKeys, sidecarTeamActNameKeys, sidecarTeamActReadSettings, sidecarTeamActReadmit, sidecarTeamActReadAudit,
		sidecarTeamActReadRules, sidecarTeamActEditRules,
	}
	offered := map[string][]sidecarTeamAct{
		SidecarTeamRoleOwner: append(slices.Clone(admin), sidecarTeamActManageSignIn, sidecarTeamActManageDomains,
			sidecarTeamActManageWebhooks, sidecarTeamActReadDecided, sidecarTeamActBuySeats, sidecarTeamActDelete),
		SidecarTeamRoleAdmin:        admin,
		SidecarTeamRoleNetworkAdmin: {sidecarTeamActOwnKeys, sidecarTeamActTagKeys, sidecarTeamActLettingKeys, sidecarTeamActReadAudit, sidecarTeamActReadRules, sidecarTeamActEditRules},
		SidecarTeamRoleItAdmin:      {sidecarTeamActApproveDevices, sidecarTeamActOwnKeys, sidecarTeamActReadAudit, sidecarTeamActReadRules},
		SidecarTeamRoleBillingAdmin: {sidecarTeamActOwnKeys, sidecarTeamActReadAudit, sidecarTeamActReadRules, sidecarTeamActBuySeats},
		SidecarTeamRoleAuditor:      {sidecarTeamActOwnKeys, sidecarTeamActReadAudit, sidecarTeamActReadRules},
		SidecarTeamRoleMember:       {sidecarTeamActOwnKeys},
	}
	for _, role := range testSidecarTeamRoles {
		standing := &sidecarTeamStanding{member: true, role: role, roleSigned: true, readsConfig: true}
		for act := range sidecarTeamAct(sidecarTeamActCount) {
			want := SidecarTeamNotRole
			if slices.Contains(offered[role], act) {
				want = ""
			}
			if not := standing.not(act); not != want {
				t.Errorf("%s, act %d: %q, want %q", role, act, not, want)
			}
		}
	}
}

// The person of a network that is no team changes its own domains, which every
// plan has, and does nothing else of a team's.
func TestSidecarTeamRightsOfAPersonalNetwork(t *testing.T) {
	for _, test := range []struct {
		name     string
		standing sidecarTeamStanding
		not      string
	}{
		{"read", sidecarTeamStanding{personal: true, planRead: true}, ""},
		{"on a device that reads a config", sidecarTeamStanding{personal: true, planRead: true, readsConfig: true}, ""},
		{"in a browser", sidecarTeamStanding{personal: true, planRead: true, signsNothing: true}, ""},
		{"offline", sidecarTeamStanding{personal: true, planRead: true, offline: true}, SidecarTeamNotOffline},
		{"before its plan was read", sidecarTeamStanding{personal: true, offline: true}, SidecarTeamNotUnread},
		{"a team whose sign-in names no membership", sidecarTeamStanding{planRead: true}, SidecarTeamNotTeam},
	} {
		for act := range sidecarTeamAct(sidecarTeamActCount) {
			want := SidecarTeamNotTeam
			if act == sidecarTeamActManageDomains {
				want = test.not
			}
			if not := test.standing.not(act); not != want {
				t.Errorf("%s, act %d: %q, want %q", test.name, act, not, want)
			}
		}
	}
	// a member's role decides, whatever else is known
	member := &sidecarTeamStanding{member: true, role: SidecarTeamRoleAdmin, roleSigned: true, personal: true, planRead: true}
	if not := member.not(sidecarTeamActManageDomains); not != SidecarTeamNotRole {
		t.Errorf("an Admin's own domains: %q", not)
	}
}

// What is not known, not signed or not reachable is never offered, and says why.
func TestSidecarTeamRightsSayWhyNot(t *testing.T) {
	owner := sidecarTeamStanding{member: true, role: SidecarTeamRoleOwner, roleSigned: true, readsConfig: true}
	with := func(change func(standing *sidecarTeamStanding)) *sidecarTeamStanding {
		standing := owner
		change(&standing)
		return &standing
	}
	browser := func(role string) *sidecarTeamStanding {
		return &sidecarTeamStanding{member: true, role: role, signsNothing: true}
	}
	for _, test := range []struct {
		name     string
		standing *sidecarTeamStanding
		act      sidecarTeamAct
		not      string
		sees     bool
	}{
		{"no membership", with(func(s *sidecarTeamStanding) { s.member = false }), sidecarTeamActInvite, SidecarTeamNotTeam, false},
		{"no role yet", with(func(s *sidecarTeamStanding) { s.role = "" }), sidecarTeamActInvite, SidecarTeamNotUnread, false},
		{"a role of a later server", with(func(s *sidecarTeamStanding) { s.role = "future" }), sidecarTeamActOwnKeys, SidecarTeamNotRole, false},
		{"the server's word alone", with(func(s *sidecarTeamStanding) { s.roleSigned = false }), sidecarTeamActInvite, SidecarTeamNotUnsigned, false},
		{"own keys on the server's word", with(func(s *sidecarTeamStanding) { s.roleSigned = false }), sidecarTeamActOwnKeys, "", true},
		{"offline", with(func(s *sidecarTeamStanding) { s.offline = true }), sidecarTeamActInvite, SidecarTeamNotOffline, true},
		{"a daemon's app", with(func(s *sidecarTeamStanding) { s.roleSigned, s.readsConfig = false, false }), sidecarTeamActInvite, "", true},
		{"a daemon's app deletes no team", with(func(s *sidecarTeamStanding) { s.roleSigned, s.readsConfig = false, false }),
			sidecarTeamActDelete, SidecarTeamNotUnsigned, false},
		{"a browser signs no removal", browser(SidecarTeamRoleOwner), sidecarTeamActRemovePeople, SidecarTeamNotHere, false},
		{"a browser admits no device", browser(SidecarTeamRoleItAdmin), sidecarTeamActApproveDevices, SidecarTeamNotHere, false},
		{"a browser says the role first", browser(SidecarTeamRoleMember), sidecarTeamActRemovePeople, SidecarTeamNotRole, false},
		{"a browser invites nobody, whom it could not let in, and says so", browser(SidecarTeamRoleAdmin), sidecarTeamActInvite, SidecarTeamNotHere, true},
		{"a browser reads no rules", browser(SidecarTeamRoleOwner), sidecarTeamActReadRules, SidecarTeamNotHere, false},
		{"a browser makes keys", browser(SidecarTeamRoleMember), sidecarTeamActOwnKeys, "", true},
		{"a browser gives a key a role", browser(SidecarTeamRoleNetworkAdmin), sidecarTeamActTagKeys, "", true},
		{"a browser gives a Member's key none", browser(SidecarTeamRoleMember), sidecarTeamActTagKeys, SidecarTeamNotRole, false},
		{"a browser makes no key that lets devices in", browser(SidecarTeamRoleOwner), sidecarTeamActLettingKeys, SidecarTeamNotHere, false},
		{"a browser reads who bills", browser(SidecarTeamRoleBillingAdmin), sidecarTeamActBuySeats, "", true},
		{"a browser deletes no team", browser(SidecarTeamRoleOwner), sidecarTeamActDelete, SidecarTeamNotUnsigned, false},
	} {
		if not, sees := test.standing.not(test.act), test.standing.sees(test.act); not != test.not || sees != test.sees {
			t.Errorf("%s: %q, sees %t; want %q, %t", test.name, not, sees, test.not, test.sees)
		}
	}
}

// A role is told only where it may be trusted.
func TestSidecarTeamRoleShown(t *testing.T) {
	for _, test := range []struct {
		standing sidecarTeamStanding
		role     string
	}{
		{sidecarTeamStanding{member: true, role: "admin", roleSigned: true, readsConfig: true}, "admin"},
		{sidecarTeamStanding{member: true, role: "admin", readsConfig: true}, ""},
		{sidecarTeamStanding{member: true, role: "admin"}, "admin"},
		{sidecarTeamStanding{member: true, role: "future", roleSigned: true, readsConfig: true}, ""},
		{sidecarTeamStanding{role: "admin", roleSigned: true, readsConfig: true}, ""},
	} {
		if role := test.standing.shownRole(); role != test.role {
			t.Errorf("%+v is shown as %q", test.standing, role)
		}
	}
}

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
		sidecarTeamActOwnKeys, sidecarTeamActManageKeys, sidecarTeamActTagKeys, sidecarTeamActReadSettings, sidecarTeamActReadAudit,
		sidecarTeamActReadRules, sidecarTeamActEditRules,
	}
	offered := map[string][]sidecarTeamAct{
		SidecarTeamRoleOwner: append(slices.Clone(admin), sidecarTeamActManageSignIn, sidecarTeamActManageDomains,
			sidecarTeamActManageWebhooks, sidecarTeamActReadDecided, sidecarTeamActBuySeats, sidecarTeamActDelete),
		SidecarTeamRoleAdmin:        admin,
		SidecarTeamRoleNetworkAdmin: {sidecarTeamActOwnKeys, sidecarTeamActTagKeys, sidecarTeamActReadAudit, sidecarTeamActReadRules, sidecarTeamActEditRules},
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
	readsAlone := func(standing *sidecarTeamStanding) { standing.readsAlone = true }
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
		{"a browser reads who bills", browser(SidecarTeamRoleBillingAdmin), sidecarTeamActBuySeats, "", true},
		{"a browser that is a device reads the rules", with(readsAlone), sidecarTeamActReadRules, "", true},
		{"a browser that is a device changes no rule", with(readsAlone), sidecarTeamActEditRules, SidecarTeamNotHere, false},
		{"a browser that is a device manages no key", with(readsAlone), sidecarTeamActManageKeys, SidecarTeamNotHere, false},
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

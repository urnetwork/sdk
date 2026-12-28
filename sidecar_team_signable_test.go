//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Who gets more by a change needs a confirmed address, and who loses something doesn't. One whose signature got no answer
// isn't asked for again on the same page, since it may be there, and is on a page that is opened anew.
func TestSidecarTeamChangeSaysWhyItCantBeSigned(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAccessSource()
		roles := func(id string, memberId string, before string, after string, gaining ...string) *sidecarTeamAccessProposal {
			return &sidecarTeamAccessProposal{
				id: id, change: SidecarTeamChangeRoles, shown: true, maySign: true, digest: id, needed: 4, counted: 1, gaining: gaining,
				roles: []*sidecarTeamAccessRoleChange{{memberId: memberId, before: before, after: after}},
			}
		}
		source.policy.proposals = []*sidecarTeamAccessProposal{
			roles("ben gains", "member-ben", SidecarTeamRoleMember, SidecarTeamRoleAdmin, "member-ben"),
			// nobody can say this one's address
			roles("cam gains", "member-cam", SidecarTeamRoleMember, SidecarTeamRoleAdmin, "member-cam"),
			roles("cam loses", "member-cam", SidecarTeamRoleAdmin, SidecarTeamRoleMember),
		}
		view := openTestTeamRulesView(t, ownerCtx, source)
		reasons := func(view *testTeamRulesView) (reasonIds []string) {
			for _, change := range view.GetSnapshot().Waiting.getAll() {
				reasonIds = append(reasonIds, change.ReasonId)
			}
			return reasonIds
		}
		connect.AssertEqual(t, reasons(view), []string{"", SidecarTeamErrorAddressUnconfirmed, ""})
		view.OpenSign("cam gains")
		sidecarViewSettle()
		if view.GetSnapshot().Sign != nil {
			t.Fatal("a role for nobody known is asked for")
		}
		view.OpenSign("cam loses")
		sidecarViewSettle()
		sign := view.GetSnapshot().Sign
		if sign == nil || sign.MissingAfter != 2 {
			t.Fatalf("two more have to sign after this one: %+v", sign)
		}
		source.set(func(*testTeamSource) { source.signErr = &sidecarTeamError{code: SidecarTeamErrorUnknown} })
		view.ConfirmSign(sign.Id)
		sidecarViewSettle()
		view.CancelSign(sign.Id)
		sidecarViewSettle()
		connect.AssertEqual(t, reasons(view), []string{"", SidecarTeamErrorAddressUnconfirmed, SidecarTeamChangeNoAnswer})
		view.OpenSign("cam loses")
		sidecarViewSettle()
		if view.GetSnapshot().Sign != nil {
			t.Fatal("it is asked for again")
		}
		connect.AssertEqual(t, reasons(openTestTeamRulesView(t, ownerCtx, source)), []string{"", SidecarTeamErrorAddressUnconfirmed, ""})
	})
}

// What nobody could say of a change is signed by nobody.
func TestSidecarTeamChangeSaysOfWhom(t *testing.T) {
	machine := sidecarTeamAccessProposal{change: SidecarTeamChangeEnclaveAdmit, memberId: "member-ben", enclaveEndsMillis: 5, enclaveKeySha256: "aa"}
	without := func(change func(proposal *sidecarTeamAccessProposal)) *sidecarTeamAccessProposal {
		proposal := machine
		change(&proposal)
		return &proposal
	}
	for _, c := range []struct {
		name     string
		proposal *sidecarTeamAccessProposal
		says     bool
	}{
		{"a cloud computer", &machine, true},
		{"one of nobody", without(func(proposal *sidecarTeamAccessProposal) { proposal.memberId = "" }), false},
		{"one without an end", without(func(proposal *sidecarTeamAccessProposal) { proposal.enclaveEndsMillis = 0 }), false},
		{"one without a key", without(func(proposal *sidecarTeamAccessProposal) { proposal.enclaveKeySha256 = "" }), false},
		{"a recovery code", &sidecarTeamAccessProposal{change: SidecarTeamChangeRecoveryCode, memberId: "member-ben"}, true},
		{"a recovery code of nobody", &sidecarTeamAccessProposal{change: SidecarTeamChangeRecoveryCode}, false},
		{"another change", &sidecarTeamAccessProposal{change: SidecarTeamChangeRoles}, true},
	} {
		if says := c.proposal.saysWhom(); says != c.says {
			t.Errorf("%s: %t", c.name, says)
		}
	}
}

// The same numbers in every app, in order, and always with the one that holds.
func TestSidecarTeamChoices(t *testing.T) {
	hour := time.Hour.Milliseconds()
	connect.AssertEqual(t, sidecarTeamDurationChoices(4*hour), []int64{hour, 4 * hour, 8 * hour, 24 * hour, 7 * 24 * hour, 30 * 24 * hour, SidecarTeamRuleNoEnd})
	connect.AssertEqual(t, sidecarTeamDurationChoices(2 * hour)[:3], []int64{hour, 2 * hour, 4 * hour})
	connect.AssertEqual(t, sidecarTeamInviteDayChoices(7, 30), []int64{1, 7, 30})
	connect.AssertEqual(t, sidecarTeamInviteDayChoices(3, 7), []int64{1, 3, 7})
}

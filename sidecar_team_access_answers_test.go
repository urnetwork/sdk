//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"testing"
)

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

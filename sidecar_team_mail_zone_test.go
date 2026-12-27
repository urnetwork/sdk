//go:build !ios_extension

package sdk

import (
	"context"
	"testing"
)

// A domain whose zone our name servers answer is shown by its NS records first, by its names where the person says
// so, and without a choice where the server offers none.
func TestSidecarTeamDomainMailWays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		names := []sidecarTeamDkimCname{{Name: "s1.ur._domainkey.a.example", Target: "s1._domainkey.team.ur.example"}}
		state := &sidecarTeamState{DomainsWhole: true, Domains: []*sidecarTeamDomain{
			{Domain: "a.example", Verified: true, TxtName: "_urnetwork-challenge.a.example", TxtValue: "proof", DkimCnames: names,
				MailZone: &sidecarTeamDnsMailZone{Name: "ur._domainkey.a.example", NameServers: []string{"ns1.ur.example", "ns2.ur.example"}, Set: true}},
			{Domain: "b.example", Verified: true, DkimCnames: names},
		}}
		source := newTestTeamDomainsSource()
		source.now.domainFacts = sidecarTeamDomainFactsOf(state, true)
		view := openTestTeamDomainsView(t, ownerCtx, source)
		shown := func(index int) (row *SidecarTeamDomainRow, uses string) {
			row = view.settled().Domains.getAll()[index]
			for _, record := range row.Records.getAll() {
				uses += record.UseId + " " + record.Type + " " + record.Name + " " + record.Value + "\n"
			}
			return row, uses
		}
		proof := SidecarTeamRecordOwnership + " TXT _urnetwork-challenge.a.example proof\n"
		zone := proof + SidecarTeamRecordMailZone + " NS ur._domainkey.a.example ns1.ur.example\n" + SidecarTeamRecordMailZone + " NS ur._domainkey.a.example ns2.ur.example\n"
		name := SidecarTeamRecordMailSigning + " CNAME s1.ur._domainkey.a.example s1._domainkey.team.ur.example\n"

		if row, uses := shown(0); row.MailWayId != SidecarTeamMailZone || row.MailWayIds.Len() != 2 || !row.ZoneSet || uses != zone {
			t.Errorf("the zone's way: %+v\n%s", row, uses)
		}
		if row, uses := shown(1); row.MailWayId != "" || row.MailWayIds.Len() != 0 || row.ZoneSet || uses != name {
			t.Errorf("a domain with no choice: %+v\n%s", row, uses)
		}
		view.SetMailWay("a.example", SidecarTeamMailNames)
		view.SetMailWay("a.example", "another")
		view.SetMailWay("b.example", SidecarTeamMailZone)
		if row, uses := shown(0); row.MailWayId != SidecarTeamMailNames || !row.ZoneSet || uses != proof+name {
			t.Errorf("the names' way: %+v\n%s", row, uses)
		}
		if row, uses := shown(1); row.MailWayId != "" || uses != name {
			t.Errorf("a way that isn't offered: %+v\n%s", row, uses)
		}
		view.SetMailWay("a.example", SidecarTeamMailZone)
		if _, uses := shown(0); uses != zone {
			t.Errorf("the zone's way again\n%s", uses)
		}
		if len(source.written) != 0 {
			t.Errorf("a choice of what is shown was sent: %v", source.written)
		}
	})
}

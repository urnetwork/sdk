//go:build !ios_extension

package sdk

// sidecar_team_mail_zone.go -- a Team's mail domain by one delegated zone (DESIGN.md
// §14.6; TM9): instead of a record for every name that signs the Team's mail, the
// domain's owner hands one zone under _domainkey.<domain> to our name servers once, by NS
// records, and every later key is there by itself.
//
//	offered  where the server names the zone (DnsCustomDomain.MailZone): our name servers
//	         answer it, and the domain's own DNS provider takes NS records
//	first    the zone, which is what the network's daily look at the records asks for
//	chosen   on this screen alone. Nothing is sent: the person sets the records at their
//	         provider, or the mail records' page does it for them
//	safety   ZoneSet is the server's last look, never a guess from here

import "maps"

// How the names that sign mail are set (SidecarTeamDomainRow.MailWayId).
const (
	// a CNAME for each name, set anew for each new key
	SidecarTeamMailNames = "names"
	// NS records, set once
	SidecarTeamMailZone = "zone"
)

// The record that hands the zone over (SidecarTeamDomainRecord.UseId).
const SidecarTeamRecordMailZone = "mail_zone"

// Shows a domain's records for that way, a SidecarTeamMail* value.
func (self *SidecarTeamDomainsViewController) SetMailWay(domain string, wayId string) {
	if wayId != SidecarTeamMailNames && wayId != SidecarTeamMailZone {
		return
	}
	self.do(func() {
		state := self.current()
		if state.facts == nil || state.facts.domainFacts.of(domain) == nil || state.mailWays[domain] == wayId {
			return
		}
		ways := maps.Clone(state.mailWays)
		if ways == nil {
			ways = map[string]string{}
		}
		ways[domain] = wayId
		self.change(func(state *sidecarTeamDomainsState) {
			state.mailWays = ways
		})
	})
}

// The choice, and the records of the way that is shown.
func (self *sidecarTeamDomainFact) showMailWay(row *SidecarTeamDomainRow, chosen string) {
	row.MailWayIds = NewStringList()
	records := self.mailNames
	if len(self.mailZone) != 0 {
		row.MailWayId, row.ZoneSet = SidecarTeamMailZone, self.mailZoneSet
		row.MailWayIds.addAll(SidecarTeamMailZone, SidecarTeamMailNames)
		if chosen != "" {
			row.MailWayId = chosen
		}
		if row.MailWayId == SidecarTeamMailZone {
			records = self.mailZone
		}
	}
	for i := range records {
		record := records[i]
		row.Records.Add(&record)
	}
}

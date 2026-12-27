//go:build !ios_extension

package sdk

// sidecar_team_mail_zone.go -- a Team's mail domain by one delegated zone (DESIGN.md
// §14.6; TM9): instead of a record for every name that signs the Team's mail, the
// domain's owner hands _domainkey.<domain> to our name servers once, by NS records, and
// every later key is there by itself.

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
func (self *SidecarTeamDomainsViewController) SetMailWay(domain string, wayId string) {}

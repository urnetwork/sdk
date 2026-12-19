//go:build !ios_extension && !js && !sidecar_http

// Project only the public names needed by TM10. The credentialed network DNS
// view proves the domain, zone, mail service and current mapping separately.
package sdk

import (
	"encoding/base32"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Use explicit tags for the consumed fields so case aliases cannot overwrite
// the embedded zone's network, owner or revision during typed JSON decoding.
type sidecarTeamMailZone struct {
	NetworkId     sidecar.Id                 `json:"network_id"`
	Label         string                     `json:"label"`
	Root          string                     `json:"root"`
	Version       *uint64                    `json:"version"`
	RecordSets    []sidecar.DnsZoneRecordSet `json:"record_sets"`
	CustomDomains []sidecar.DnsCustomDomain  `json:"custom_domains"`
	CustomHosts   []sidecar.DnsCustomHost    `json:"custom_hosts"`
}

// The exact facts to compare on the second read. Never copy targets, policy
// ids or other zone rows into the review shown by the application.
type sidecarTeamMailBinding struct {
	host, owner      string
	version          uint64
	target, policyId string
	state            string
}

// Only canonical lowercase host names without a final dot can enter a disclosure.
func (self *sidecarTeamSettings) mailPolicyName(name string) bool {
	if len(name) > self.MailPolicyNameMaxBytes || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > self.MailPolicyLabelMaxBytes || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, ch := range label {
			if !(ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-') {
				return false
			}
		}
	}
	return true
}

// Verification tokens are the 128-bit random values of QD-175.
const sidecarTeamMailVerificationBytes = 16

// Exactly one verification for this domain, in canonical lowercase base32.
func (self *sidecarTeamMailZone) verification(domain string) string {
	target := ""
	encoding := base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)
	for _, row := range self.CustomDomains {
		if !strings.EqualFold(strings.TrimSuffix(row.Domain, "."), domain) {
			continue
		}
		name, ok := strings.CutSuffix(row.AcmeChallengeTarget, ".acme."+strings.TrimSuffix(self.Root, "."))
		token, err := encoding.DecodeString(name)
		if target != "" || row.Domain != domain || !ok || err != nil || len(token) != sidecarTeamMailVerificationBytes || encoding.EncodeToString(token) != name {
			return ""
		}
		target = row.AcmeChallengeTarget
	}
	return target
}

// A verified domain alone says nothing about mail service. Require the
// system-owned TXT record and its current UTC revision on the network label.
func (self *sidecarTeamMailZone) mailRevision(apex string) string {
	revision := ""
	for _, row := range self.RecordSets {
		if row.Name != "_mta-sts."+apex || row.Type != "TXT" {
			continue
		}
		if revision != "" || row.Kind != "system" || len(row.Values) != 1 {
			return ""
		}
		value, ok := strings.CutPrefix(row.Values[0], `"v=STSv1; id=`)
		if !ok {
			return ""
		}
		value, ok = strings.CutSuffix(value, `"`)
		stamp, err := time.Parse("20060102150405", value)
		if !ok || err != nil || stamp.IsZero() || stamp.Format("20060102150405") != value {
			return ""
		}
		revision = value
	}
	return revision
}

// Readiness and CAA checks belong to the certificate service. This proves
// only a current approval for the disclosed names.
func (self *sidecarTeamMailBinding) approved(row *sidecar.DnsCustomHost) bool {
	return row != nil && row.Host == self.host && row.Owner == self.owner &&
		row.State == sidecar.DnsCustomHostStateActive && row.CaaMode == sidecar.DnsCustomHostModeWeak
}

// A strict MX serves this verified domain only at its apex or below it.
// Another verified domain can legitimately share the reserved policy owner.
func (self *sidecarTeamMailZone) binding(settings *sidecarTeamSettings, network sidecar.Id, domain string) *sidecarTeamMailBinding {
	if self.NetworkId != network || self.Version == nil || self.Label == "" || strings.Contains(self.Label, ".") ||
		!strings.HasSuffix(self.Root, ".") || !settings.mailPolicyName(strings.TrimSuffix(self.Root, ".")) || !settings.mailPolicyName(domain) {
		return nil
	}
	apex := self.Label + "." + self.Root
	binding := &sidecarTeamMailBinding{
		host: "mta-sts." + domain, owner: "mta-sts." + apex, version: *self.Version,
		target: self.verification(domain), policyId: self.mailRevision(apex), state: "review",
	}
	if binding.target == "" || binding.policyId == "" || !settings.mailPolicyName(binding.host) ||
		!settings.mailPolicyName(strings.TrimSuffix(binding.owner, ".")) {
		return nil
	}
	for _, row := range self.CustomHosts {
		if strings.EqualFold(strings.TrimSuffix(row.Host, "."), binding.host) {
			if binding.state != "review" || !binding.approved(&row) {
				return nil
			}
			binding.state = "approved"
			continue
		}
		if row.Owner != "mx."+apex || row.State != sidecar.DnsCustomHostStateActive ||
			row.Host != domain && !strings.HasSuffix(row.Host, "."+domain) {
			continue
		}
		if binding.state == "approved" || row.CaaMode != sidecar.DnsCustomHostModeStrong || !settings.mailPolicyName(row.Host) {
			return nil
		}
		binding.state = "strict"
	}
	return binding
}

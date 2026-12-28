//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_domain_answers.go -- what an answer about a custom domain's mail
// may be, before a person sees it: the same for a Team's own request
// (sidecar_team_mail_records.go) and for one that ur.io's page made
// (sidecar_mail_records_page_js.go). None of it is proof of what a DNS serves:
// that is checked on its own.

import (
	"net/url"
	"slices"
	"strings"
)

// The bounds of the names in such an answer.
type sidecarMailDomainLimits struct {
	// a DNS host's name to show
	ProviderNameMaxBytes int
	// of a name and of one label of it, without the final dot. Nonpositive rejects
	// every name
	NameMaxBytes  int
	LabelMaxBytes int
}

func defaultSidecarMailDomainLimits() *sidecarMailDomainLimits {
	return &sidecarMailDomainLimits{ProviderNameMaxBytes: 80, NameMaxBytes: 253, LabelMaxBytes: 63}
}

// Only canonical lowercase host names without a final dot can enter a disclosure.
func (self *sidecarMailDomainLimits) holdsName(name string) bool {
	if len(name) > self.NameMaxBytes || !strings.Contains(name, ".") {
		return false
	}
	for label := range strings.SplitSeq(name, ".") {
		if label == "" || len(label) > self.LabelMaxBytes || label[0] == '-' || label[len(label)-1] == '-' {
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

// A link to the DNS host's own page of consent, or the records to copy.
type sidecarMailDomainAnswer struct {
	Domain   string               `json:"domain"`
	ApplyUrl string               `json:"apply_url,omitempty"`
	Provider string               `json:"provider,omitempty"`
	Records  []*SidecarMailRecord `json:"records"`
}

// Whether it answers for domain, and for groups alone, sorted, or with none for a
// change of who manages the policy, which has no page of consent.
func (self *sidecarMailDomainAnswer) answers(domain string, groups []string, limits *sidecarMailDomainLimits) bool {
	if self.Domain != domain || (len(self.Records) == 0) == (self.ApplyUrl == "") ||
		len(self.Provider) > limits.ProviderNameMaxBytes || strings.ContainsAny(self.Provider, "\r\n\t") {
		return false
	}
	if self.ApplyUrl != "" {
		link, err := url.Parse(self.ApplyUrl)
		if err != nil || len(groups) == 0 || link.Scheme != "https" || link.Hostname() == "" || link.User != nil || link.Fragment != "" ||
			!strings.HasSuffix(link.Path, "/v2/domainTemplates/providers/bringyour.com/services/mail/apply") {
			return false
		}
		query := link.Query()
		if len(query["domain"]) != 1 || len(query["groupId"]) != 1 || len(query["sig"]) != 1 ||
			query.Get("domain") != domain || query.Get("groupId") != strings.Join(groups, ",") || query.Get("sig") == "" {
			return false
		}
	}
	return !slices.ContainsFunc(self.Records, func(row *SidecarMailRecord) bool {
		return row == nil || row.Replacement != "" || row.Want == "" || row.Type == "" || !strings.HasSuffix("."+row.Owner, "."+domain+".")
	})
}

func (self *sidecarMailDomainAnswer) change() *sidecarDeskDomainChange {
	change := &sidecarDeskDomainChange{provider: self.Provider, applyUrl: self.ApplyUrl}
	for _, record := range self.Records {
		change.records = append(change.records, &sidecarDeskRecord{
			owner: record.Owner, kind: record.Type, state: record.State, want: record.Want, have: record.Have,
		})
	}
	return change
}

// Validate a single copyable ASCII record and its one policy tag, without reconstructing the
// customer's other tags. Only the device's original bytes may reach the clipboard.
func guidedMailRecord(record, next string, limit int) bool {
	if record == "" || len(record) > limit {
		return false
	}
	for _, ch := range record {
		if ch < ' ' || ch > '~' {
			return false
		}
	}
	tags := map[string]string{}
	for index, field := range strings.Split(strings.TrimSuffix(strings.TrimSpace(record), ";"), ";") {
		name, value, found := strings.Cut(field, "=")
		name, value = strings.ToLower(strings.TrimSpace(name)), strings.TrimSpace(value)
		if !found || name == "" || value == "" || tags[name] != "" {
			return false
		}
		if index == 0 && (name != "v" || value != "DMARC1") {
			return false
		}
		tags[name] = value
	}
	return strings.EqualFold(tags["p"], next) && strings.EqualFold(tags["adkim"], "s")
}

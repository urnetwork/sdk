//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The page's answers to a custom domain's requests, by the request's name.
type testPageDns struct {
	answers map[string]testPageDnsAnswer
	asked   []string
	bodies  map[string]string
	// until when each was waited for
	deadlines map[string]time.Time
}

type testPageDnsAnswer struct {
	status int
	body   string
	err    error
}

func (self *testPageDns) Ask(ctx context.Context, name string, body []byte) (int, []byte, error) {
	self.asked = append(self.asked, name)
	self.bodies[name] = string(body)
	self.deadlines[name], _ = ctx.Deadline()
	answer := self.answers[name]
	return answer.status, []byte(answer.body), answer.err
}

const testPageDnsAdded = `{"custom_host":{"host":"mta-sts.example.org","owner":"mta-sts.example01.root.example.","state":"active","caa_mode":"weak"},"disclosure":"@"}`

func newTestPageDns(t *testing.T, networkId sidecar.Id, change func(zone *sidecarTeamMailZone)) (*sidecarPageDns, *testPageDns) {
	t.Helper()
	version := uint64(7)
	zone := &sidecarTeamMailZone{
		NetworkId: networkId, Label: "example01", Root: "root.example.", Version: &version,
		CustomDomains: []sidecar.DnsCustomDomain{{Domain: "example.org", AcmeChallengeTarget: strings.Repeat("a", 26) + ".acme.root.example"}},
		RecordSets: []sidecar.DnsZoneRecordSet{{
			Name: "_mta-sts.example01.root.example.", Type: "TXT", Kind: "system", Values: []string{`"v=STSv1; id=20261219010203"`},
		}},
	}
	change(zone)
	encoded, err := json.Marshal(zone)
	if err != nil {
		t.Fatal(err)
	}
	page := &testPageDns{bodies: map[string]string{}, deadlines: map[string]time.Time{}, answers: map[string]testPageDnsAnswer{
		sidecarPageNetworkDns:              {status: 200, body: string(encoded)},
		sidecarPageNetworkDnsCustomHostAdd: {status: 200, body: strings.ReplaceAll(testPageDnsAdded, "@", sidecar.DnsCustomHostWeakDisclosure)},
	}}
	return &sidecarPageDns{network: page, networkId: networkId}, page
}

// The host is asked for once, as the person read it, and only while the zone still says
// the same of this device's own network.
func TestSidecarPageAllowsTheMailHostThatWasRead(t *testing.T) {
	networkId := sidecar.NewId()
	same := func(zone *sidecarTeamMailZone) {}
	dns, page := newTestPageDns(t, networkId, same)
	binding, err := dns.binding(t.Context(), "example.org")
	if err != nil {
		t.Fatal(err)
	}
	host := binding.deskHost()
	if host.state != SidecarMailHostReview || host.challenge == "" || host.host != "mta-sts.example.org" || host.owner != "mta-sts.example01.root.example." {
		t.Fatalf("the host reads %+v", host)
	}
	allowed, err := dns.allow(t.Context(), "example.org", host)
	if err != nil || allowed.state != SidecarMailHostApproved || allowed.challenge != "" || allowed.disclosure != "" {
		t.Fatalf("allowed %+v, %v", allowed, err)
	}
	if body := page.bodies[sidecarPageNetworkDnsCustomHostAdd]; body != `{"host":"mta-sts.example.org","owner":"mta-sts.example01.root.example.","mode":"weak","weak_disclosure_accepted":true}` {
		t.Errorf("it asked %s", body)
	}

	for name, change := range map[string]func(zone *sidecarTeamMailZone){
		"another network": func(zone *sidecarTeamMailZone) { zone.NetworkId = sidecar.NewId() },
		"a newer zone":    func(zone *sidecarTeamMailZone) { *zone.Version += 1 },
		"another policy":  func(zone *sidecarTeamMailZone) { zone.RecordSets[0].Values[0] = `"v=STSv1; id=20261220010203"` },
	} {
		dns, page := newTestPageDns(t, networkId, change)
		var refusal *sidecarMailRefusal
		if _, err := dns.allow(t.Context(), "example.org", host); !errors.As(err, &refusal) || refusal.unknown ||
			slices.Contains(page.asked, sidecarPageNetworkDnsCustomHostAdd) {
			t.Errorf("%s: %v after %v", name, err, page.asked)
		}
	}
	for name, answer := range map[string]testPageDnsAnswer{
		"no answer":         {err: errors.New("no answer")},
		"a server's fault":  {status: 500},
		"another host":      {status: 200, body: strings.ReplaceAll(testPageDnsAdded, "example.org", "example.net")},
		"no disclosure":     {status: 200, body: strings.ReplaceAll(testPageDnsAdded, "@", "")},
		"something else":    {status: 200, body: "[]"},
		"no word of a host": {status: 200, body: "{}"},
	} {
		dns, page := newTestPageDns(t, networkId, same)
		page.answers[sidecarPageNetworkDnsCustomHostAdd] = answer
		var refusal *sidecarMailRefusal
		if _, err := dns.allow(t.Context(), "example.org", host); !errors.As(err, &refusal) || !refusal.unknown {
			t.Errorf("%s: %v, and it may have been made", name, err)
		}
	}
	for body, code := range map[string]string{
		"":                                     SidecarMailErrorRecordsRole,
		"null":                                 SidecarMailErrorRecordsRole,
		`{"error":"another","code":"another"}`: SidecarMailErrorRecordsRole,
		`{"error":"Sign in again to do this.","code":"sign_in_again"}`: SidecarTeamErrorSignInAgain,
	} {
		dns, page := newTestPageDns(t, networkId, same)
		page.answers[sidecarPageNetworkDnsCustomHostAdd] = testPageDnsAnswer{status: 403, body: body}
		var refusal *sidecarMailRefusal
		if _, err := dns.allow(t.Context(), "example.org", host); !errors.As(err, &refusal) || refusal.unknown || refusal.code != code {
			t.Errorf("refused with %q: %v", body, err)
		}
	}
}

// A change waits until the person signed in again, which the page may ask of them, and a
// read does not. A sign-in that ended asks the same of them.
func TestSidecarPageWaitsForASignInBeforeAChange(t *testing.T) {
	dns, page := newTestPageDns(t, sidecar.NewId(), func(zone *sidecarTeamMailZone) {})
	page.answers[sidecarPageNetworkDnsConnect] = testPageDnsAnswer{status: 401}
	start := time.Now()
	if _, err := dns.binding(t.Context(), "example.org"); err != nil {
		t.Fatal(err)
	}
	var refusal *sidecarMailRefusal
	if _, err := dns.change(t.Context(), sidecarPageNetworkDnsConnect, "example.org", []string{"mx"}, map[string]any{"domain": "example.org"}); !errors.As(err, &refusal) ||
		refusal.unknown || refusal.code != SidecarTeamErrorSignInAgain {
		t.Errorf("without a sign-in: %v", err)
	}
	if wait := page.deadlines[sidecarPageNetworkDns].Sub(start); wait <= 0 || time.Minute < wait {
		t.Errorf("a read is waited for %s", wait)
	}
	if wait := page.deadlines[sidecarPageNetworkDnsConnect].Sub(start); wait < 5*time.Minute || time.Hour < wait {
		t.Errorf("a change is waited for %s", wait)
	}
}

// What the page answers for another domain, for other groups or with a link to another
// place is not shown.
func TestSidecarPageShowsOnlyTheRecordsAskedFor(t *testing.T) {
	const link = "https://consent.example/v2/domainTemplates/providers/bringyour.com/services/mail/apply?domain=example.org&groupId=delegate%2Cmx&sig=signed"
	records := func(owner string) string {
		return `{"domain":"example.org","records":[{"owner":"` + owner + `","type":"CNAME","want":"token._dmarc.net.root.example."}]}`
	}
	linked := func(link string) string { return `{"domain":"example.org","apply_url":"` + link + `","records":[]}` }
	groups := []string{"delegate", "mx"}
	for name, vector := range map[string]struct {
		groups []string
		body   string
		shown  bool
	}{
		"a link":                  {groups: groups, body: linked(link), shown: true},
		"records":                 {groups: groups, body: records("_dmarc.example.org."), shown: true},
		"managed":                 {body: records("_dmarc.example.org."), shown: true},
		"managed by a link":       {body: linked(link)},
		"another domain's":        {groups: groups, body: strings.ReplaceAll(records("_dmarc.example.org."), `"domain":"example.org"`, `"domain":"example.net"`)},
		"another's record":        {groups: groups, body: records("_dmarc.example.net.")},
		"other groups":            {groups: []string{"mx"}, body: linked(link)},
		"a link elsewhere":        {groups: groups, body: linked(strings.Replace(link, "/v2/", "/v3/", 1))},
		"a link without https":    {groups: groups, body: linked(strings.Replace(link, "https", "http", 1))},
		"neither link nor record": {groups: groups, body: `{"domain":"example.org","records":[]}`},
	} {
		dns, page := newTestPageDns(t, sidecar.NewId(), func(zone *sidecarTeamMailZone) {})
		page.answers[sidecarPageNetworkDnsConnect] = testPageDnsAnswer{status: 200, body: vector.body}
		change, err := dns.change(t.Context(), sidecarPageNetworkDnsConnect, "example.org", vector.groups, map[string]any{"domain": "example.org"})
		if (err == nil) != vector.shown || vector.shown && change.applyUrl == "" && len(change.records) != 1 {
			t.Errorf("%s: %+v, %v", name, change, err)
		}
	}
}

//go:build sidecar_alone

package alone

// own_page_test.go -- steps of the journeys in journey_own_page_test.go that need more than a journey may import.

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var (
	urAlsoAtPattern    = regexp.MustCompile(`(?m)^also at    (\S+)$`)
	urOwnRecordPattern = regexp.MustCompile(`(?m)^  (\S+)  (CNAME|CAA|A|AAAA)  (.+)$`)
)

func urOwnPage(port int, host string, domain string) []string {
	return []string{"bridge", "public-tls", host + ":" + strconv.Itoa(port), "--domain=" + domain, "--audience=public", "--expires=1h"}
}

// Publishes port of computer at host for an hour, for everybody, and does all that this asks of the person. records are those that
// the domain has already. Answers the page's address and the one of ours that opens it too.
func (self *App) PublishAtOwnDomain(computer *App, port int, host string, domain string, records []dnsRecord) (address string, also string) {
	self.t.Helper()
	if self.ur != nil {
		return self.publishAtOwnDomainByUr(port, host, domain, records)
	}
	names := self.openNames(computer)
	defer names.Close()
	names.Act("OpenForm", port)
	names.Await("the domain among theirs", func(page Snapshot) bool {
		return page.Text("form.port_text") == strconv.Itoa(port) && !page.Bool("form.reading") && slices.Contains(page.Texts("form.domains"), domain)
	})
	names.Act("SetDomain", domain)
	names.Act("SetName", strings.TrimSuffix(host, "."+domain))
	names.Act("SetChoice", "public", nameHour)
	form := names.Await("that it can be published", func(page Snapshot) bool {
		return page.Bool("form.can_publish") && page.Text("form.host") == host && page.Text("form.audience_id") == "public"
	})
	if !strings.HasPrefix(form.Text("form.terms_url"), "https://") || form.Text("form.terms_version") == "" {
		self.t.Errorf("%s has the person agree to the authority's terms and doesn't say to which: %s", self.Name, form)
	}
	names.Act("Publish", form.Text("form.digest"))
	asked := names.Await("that the page waits for the yes", func(page Snapshot) bool {
		row := page.Row("names", "host", host)
		return page.at("form") == nil && row != nil && row.Text("state_id") == "asking"
	}).Row("names", "host", host)
	self.Approve("publish", host, asked.Text("also_host"))

	known, added := []dnsRecord{}, false
	for end := time.Now().Add(2 * waitTimeout); ; time.Sleep(3 * time.Second) {
		row := names.Await("the page", func(page Snapshot) bool { return page.Row("names", "host", host) != nil }).Row("names", "host", host)
		switch {
		case row.Text("state_id") == "open":
			return strings.TrimSuffix(row.Text("url"), "/"), "https://" + row.Text("also_host")
		case !time.Now().Before(end), row.Text("state_id") == "ended", row.Text("own_state_id") == "refused", row.Text("own_problem_id") != "", row.Text("error_id") != "":
			self.t.Fatalf("%s's page at their own domain doesn't open: %s", self.Name, row)
		case row.Bool("can_allow"):
			if !added {
				names.Act("AllowHost", row.Text("key"))
				added = true
			}
		case row.Bool("can_check"):
			set := []dnsRecord{}
			for _, record := range row.List("records") {
				set = append(set, dnsRecord{Name: record.Text("name"), Type: record.Text("type"), Value: record.Text("value")})
			}
			if len(set) != 0 && !slices.Equal(set, known) {
				known = set
				self.world.serveDomain(self.t, domain, slices.Concat(records, known))
			}
			names.Act("CheckRecords", row.Text("key"))
		}
	}
}

// ur's one command: it says which records to set, waits for them, and asks before it adds the host. The person ends it there, since the
// computer goes on by itself, and enters it again once the page is open.
func (self *App) publishAtOwnDomainByUr(port int, host string, domain string, records []dnsRecord) (address string, also string) {
	self.t.Helper()
	known := []dnsRecord{}
	answers := append(self.personSigningIn(), typed{prompt: "Publish it? [y/N] ", answer: "y"}, self.unlocking(true),
		typed{prompt: "Add " + host + "?", answer: "y", does: func(shown string) bool {
			// it names again what isn't seen yet
			set := slices.Clone(known)
			for _, record := range urOwnRecordPattern.FindAllStringSubmatch(shown, -1) {
				if one := (dnsRecord{Name: record[1], Type: record[2], Value: record[3]}); !slices.Contains(set, one) {
					set = append(set, one)
				}
			}
			if len(set) != len(known) && strings.Contains(shown, "waiting until they are seen") {
				known = set
				self.world.serveDomain(self.t, domain, slices.Concat(records, known))
			}
			return strings.Contains(shown, "Add "+host+"? [y/N] ")
		}},
		typed{prompt: host + " is added", answer: "\x03", does: func(shown string) bool { return strings.Contains(shown, host+" is added\n") }})
	shown, _ := self.ur.enter(self.t.Context(), answers, urOwnPage(port, host, domain)...)
	if !strings.Contains(shown, host+" is added\n") {
		self.t.Fatalf("ur doesn't bring a page to their own domain: %s", shown)
	}
	if !strings.Contains(shown, "you agree to Let's Encrypt's terms: https://") {
		self.t.Errorf("ur has the person agree to the authority's terms and doesn't say to which: %s", shown)
	}
	self.awaitUr("the page at "+host, func() bool {
		return strings.Contains(self.Ur("bridge", "public-tls", "--status"), "own address  "+host+"  port "+strconv.Itoa(port)+"  open\n")
	})
	shown = self.Ur(urOwnPage(port, host, domain)...)
	published, second := urPublishedPattern.FindStringSubmatch(shown), urAlsoAtPattern.FindStringSubmatch(shown)
	if published == nil || second == nil {
		self.t.Fatalf("ur doesn't say where the page is: %s", shown)
	}
	return published[1], second[1]
}

//go:build sidecar_alone

package alone

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A domain that the person bought elsewhere takes mail like the network's own: the app says which records to set, and the person
// sets those and no others at their provider (DESIGN-UI.md TM's own domain and B17; owner decision UI-60: on every plan).
func TestJourneyMailToTheirOwnDomain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.startMail()
		app.MakeAddress("dana")
		app.AllowReceiving()
		domain := "dana-" + app.Name + ".example"

		records := app.addDomain(domain)
		app.world.serveDomain(t, domain, records)
		app.verifyDomain(domain)
		records = append(records, app.setUpDomainsMail(domain)...)
		app.world.serveDomain(t, domain, records)

		first := &letter{From: "bookings", To: "dana@" + domain, Subject: "To your own domain", Text: "Table for two."}
		app.world.deliver(t, first)
		app.ReadMail(app.AwaitMail(first.Subject), "dana@"+domain, "Table for two.")
		app.Restart()
		app.AwaitOnline()
		again := &letter{From: "bookings", To: "dana@" + domain, Subject: "And after a restart", Text: "Table for three."}
		app.world.deliver(t, again)
		app.AwaitMail(again.Subject)

		// their DNS host loses the record that leads the mail here: the app says which, and is content once it is back
		app.world.serveDomain(t, domain, slices.DeleteFunc(slices.Clone(records), func(record dnsRecord) bool { return record.Type == "MX" }))
		app.awaitMailRecord(domain, "MX", false)
		app.world.serveDomain(t, domain, records)
		app.awaitMailRecord(domain, "MX", true)
	})
}

// Has the domain's records looked at, until those of the type are as they should be, or one isn't.
func (self *App) awaitMailRecord(domain string, recordType string, stands bool) {
	self.t.Helper()
	is := func(states []string) bool {
		if stands {
			// ur's word, and the pages'
			return len(states) != 0 && !slices.ContainsFunc(states, func(state string) bool { return state != "ok" && state != "set" })
		}
		return slices.Contains(states, "missing") || slices.Contains(states, "wrong") || slices.Contains(states, "unexpected")
	}
	what := fmt.Sprintf("the %s record of %s to be right: %v", recordType, domain, stands)
	if self.ur != nil {
		self.awaitUr(what, func() bool {
			states := []string{}
			for _, line := range strings.Split(self.Ur("mail", "records", "--check"), "\n") {
				if fields := strings.Fields(line); 2 < len(fields) && strings.TrimSuffix(fields[0], ".") == domain && fields[1] == recordType {
					states = append(states, fields[2])
				}
			}
			return is(states)
		})
		return
	}
	page := self.Open("MailRecords")
	defer page.Close()
	page.Act("ShowDomain", domain)
	for end := time.Now().Add(waitTimeout); ; {
		page.Await("that it can be checked", func(page Snapshot) bool { return page.Bool("can_check") })
		page.Act("CheckNow")
		states := []string{}
		shown := page.Await("what the check found", func(page Snapshot) bool { return !page.Bool("checking") && page.Text("page.domain.key") == domain })
		for _, record := range shown.List("page.records") {
			if record.Text("type") == recordType {
				states = append(states, record.Text("state_id"))
			}
		}
		if is(states) {
			return
		}
		if !time.Now().Before(end) {
			self.t.Fatalf("%s waited for %s, and shows %s", self.Name, what, shown)
		}
		time.Sleep(3 * time.Second)
	}
}

// The person names their domain, and the app says which record shows that it is theirs.
func (self *App) addDomain(domain string) []dnsRecord {
	self.t.Helper()
	if self.ur != nil {
		shown := self.UrSigningIn(nil, "admin", "domains", "add", domain)
		_, text, found := strings.Cut(shown, "publish TXT ")
		name, value, valued := strings.Cut(text, " with the value ")
		value, _, ended := strings.Cut(value, ",")
		if !found || !valued || !ended {
			self.t.Fatalf("ur admin domains add: %s", shown)
		}
		return []dnsRecord{{Name: name, Type: "TXT", Value: value}}
	}
	page := self.Open("TeamDomains")
	defer page.Close()
	page.Await("the domains", func(page Snapshot) bool { return contentIs(page) || page.Text("read.state") == "empty" })
	page.Act("OpenAdd")
	form := page.Await("the form", func(page Snapshot) bool { return page.Number("form.id") != 0 })
	page.Act("SetDomain", int64(form.Number("form.id")), domain)
	page.Await("Add", func(page Snapshot) bool { return page.Bool("form.can_send") })
	page.Act("Add", int64(form.Number("form.id")))
	row := Snapshot(nil)
	page.Await("the record to set", func(page Snapshot) bool {
		for _, each := range page.List("domains") {
			if each.Text("domain") == domain && len(each.List("records")) != 0 {
				row = each
			}
		}
		return row != nil
	})
	records := []dnsRecord{}
	for _, record := range row.List("records") {
		records = append(records, dnsRecord{Name: record.Text("name"), Type: record.Text("type"), Value: record.Text("value")})
	}
	return records
}

func (self *App) verifyDomain(domain string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrSigningIn(nil, "admin", "domains", "verify", domain); !strings.Contains(shown, "is verified") {
			self.t.Fatalf("ur admin domains verify: %s", shown)
		}
		return
	}
	page := self.Open("TeamDomains")
	defer page.Close()
	page.Await("the domain", func(page Snapshot) bool { return len(page.List("domains")) == 1 })
	page.Act("CheckNow", domain)
	page.Await("the domain as theirs", func(page Snapshot) bool { return page.List("domains")[0].Text("state_id") == "verified" })
}

// The records that bring the domain's mail here, once the person allowed the host that takes it.
func (self *App) setUpDomainsMail(domain string) []dnsRecord {
	self.t.Helper()
	records := []dnsRecord{}
	if self.ur != nil {
		// a line for each record: its name, type, how it stands, and value
		shown := self.UrAnswering(append(self.personSigningIn(), typed{prompt: "[y/N] ", answer: "y"}), "admin", "domain-mail", domain)
		for _, line := range strings.Split(shown, "\n") {
			if fields := strings.Fields(line); 3 < len(fields) && strings.HasSuffix(strings.TrimSuffix(fields[0], "."), domain) {
				records = append(records, dnsRecord{Name: fields[0], Type: fields[1], Value: strings.Join(fields[3:], " ")})
			}
		}
		if len(records) == 0 {
			self.t.Fatalf("ur doesn't say which records bring the mail of %s here: %s", domain, shown)
		}
		return records
	}
	page := self.Open("MailRecords")
	defer page.Close()
	page.Act("ShowDomain", domain)
	host := page.Await("who takes the domain's mail", func(page Snapshot) bool { return page.Text("page.host.state") == "review" })
	page.Act("AllowHost", host.Text("page.host.review_id"))
	page.Await("Set up", func(page Snapshot) bool {
		return page.Text("page.host.state") == "approved" && page.Bool("page.needs_set_up")
	})
	page.Act("SetUpDomain", domain, true)
	copied := page.Await("the records to set", func(page Snapshot) bool { return !page.Bool("copy.loading") && len(page.List("copy.rows")) != 0 })
	for _, row := range copied.List("copy.rows") {
		for _, value := range strings.Split(row.Text("want"), "\n") {
			records = append(records, dnsRecord{Name: row.Text("owner"), Type: row.Text("type"), Value: value})
		}
	}
	return records
}

//go:build sidecar_alone

package alone

// journey_own_page_test.go -- a page at an address on the person's own domain (owner decisions 1532, 1544 and 1546; DESIGN-UI.md's BR6,
// plan/PORTING-OWN-DOMAIN-PAGE.md). Row page-own-domain of plan/w8/EVERY-APP.md. The certificate authority is the tests' own, at the
// real one's name, and looks at the domain's records as the real one does.

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	urAlsoAtPattern    = regexp.MustCompile(`(?m)^also at    (\S+)$`)
	urOwnRecordPattern = regexp.MustCompile(`(?m)^  (\S+)  (CNAME|CAA|A|AAAA)  (.+)$`)
)

// On the free plan and in the network's first week, which has one public address: the person's site at their own domain is that one,
// with the name of ours that it has too. The domain is offered once it is shown to be theirs. The person agrees to the authority's
// terms, says yes to the page, sets the records that the app names and no others, and adds the host. A stranger opens the page at the
// domain, and nobody does once it is stopped. Taken off the list, it leaves the network's zone as well.
func TestJourneyServesAPageAtTheirOwnDomain(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUp()
		app.AddApprovalKey()
		computer := app.computerOfTheirs()
		stranger := app.Beside(app.colleague())
		port, domain := computer.StartServer(), "garden-"+app.Name+".example"
		host := "www." + domain
		opens := func(address string) bool {
			seen := stranger.visit(address, "none")
			return seen.Status == 200 && seen.Body == "the person's page"
		}

		app.RefusesOwnDomain(computer, port, host, domain)
		records := app.addDomain(domain)
		app.world.serveDomain(t, domain, records)
		app.verifyDomain(domain)

		address, also := app.PublishAtOwnDomain(computer, port, host, domain, records)
		if address != "https://"+host || also == address || !strings.HasPrefix(also, "https://") {
			t.Fatalf("%s publishes %s at %q and %q", app.Name, host, address, also)
		}
		if !opens(address) || !opens(also) {
			t.Fatalf("a stranger opens %s: %t, and %s: %t", address, opens(address), also, opens(also))
		}

		app.StopOwnPage(computer, host)
		app.Until("closing the page", func() bool { return !opens(address) && !opens(also) })
		app.ForgetOwnPage(computer, host)
	})
}

func urOwnPage(port int, host string, domain string) []string {
	return []string{"bridge", "public-tls", host + ":" + strconv.Itoa(port), "--domain=" + domain, "--audience=public", "--expires=1h"}
}

// A domain that nobody has shown to be theirs is no choice.
func (self *App) RefusesOwnDomain(computer *App, port int, host string, domain string) {
	self.t.Helper()
	if self.ur != nil {
		if shown, err := self.ur.enter(self.t.Context(), self.personSigningIn(), urOwnPage(port, host, domain)...); err == nil || !strings.Contains(shown, "ur admin domains add "+domain) {
			self.t.Fatalf("ur publishes at a domain that isn't theirs (%v): %s", err, shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	names.Act("OpenForm", port)
	form := names.Await("whether there is a domain", func(page Snapshot) bool {
		return page.at("form") != nil && !page.Bool("form.reading") && !slices.Contains([]string{"", "reading"}, page.Text("form.domains_reason_id"))
	})
	if len(form.Texts("form.domains")) != 0 || form.Text("form.domains_reason_id") != "none" {
		self.t.Fatalf("%s offers a domain that isn't theirs, or doesn't say that there is none: %s", self.Name, form)
	}
	names.Act("CloseForm")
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

func (self *App) StopOwnPage(computer *App, host string) {
	self.t.Helper()
	if self.ur != nil {
		self.Ur("bridge", "public-tls", "--stop", host)
		return
	}
	self.StopName(computer, "https://"+host)
}

// Takes the page that has ended off the list, and its host out of the network's zone with it.
func (self *App) ForgetOwnPage(computer *App, host string) {
	self.t.Helper()
	if self.ur != nil {
		if shown := self.UrAnswering(append(self.personSigningIn(), urYes), "bridge", "public-tls", "--remove", host); !strings.Contains(shown, host+" is out of your network's DNS") {
			self.t.Fatalf("ur leaves %s in the network: %s", host, shown)
		}
		return
	}
	names := self.openNames(computer)
	defer names.Close()
	ended := names.Await("the page that ended", func(page Snapshot) bool { return page.Row("names", "host", host).Bool("can_forget") }).Row("names", "host", host)
	names.Act("ForgetName", ended.Text("key"))
	names.Await("the list without it", func(page Snapshot) bool {
		return page.Text("read.state") != "loading" && page.Row("names", "host", host) == nil
	})
}

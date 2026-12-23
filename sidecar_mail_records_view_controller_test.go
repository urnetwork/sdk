//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_records_view_controller_test.go -- the mail records against a
// network of the test's own: that DNS is changed for exactly what was shown and
// once, that a review ends with the next read, and what an app may copy.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

// A network with mail domains.
type testMailDomains struct {
	*testMailbox
	mail      string
	mailErr   error
	admin     bool
	records   *sidecarDeskRecords
	preview   *sidecarDeskRecords
	host      *sidecarDeskMailHost
	step      *sidecarDeskPolicyStep
	change    *sidecarDeskDomainChange
	page      *sidecarDeskDomainChange
	recordErr error
	writeErr  error
	waiting   time.Duration
	// changes what a preview of the host answers after the first
	hostMoves func(host *sidecarDeskMailHost)

	hostReads int
	reads     []string
	writes    []string
}

const testMailCustom = "shop.example"

func testMailDomain(domain string, kind string, prompt string, records ...*sidecarDeskRecord) *sidecarDeskDomain {
	return &sidecarDeskDomain{domain: domain, kind: kind, prompt: prompt, checkedMillis: 1000, records: records}
}

func testMailRecord(owner string, kind string, state string, want string, have string) *sidecarDeskRecord {
	return &sidecarDeskRecord{owner: owner, kind: kind, state: state, want: want, have: have}
}

// A custom domain before its set up, whose own mail records are missing.
func testMailShopRecords() *sidecarDeskDomain {
	return testMailDomain(testMailCustom, "custom", "fix",
		testMailRecord("shop.example.", "MX", "missing", "10 mx.net.example.", ""),
		testMailRecord("_dmarc.shop.example.", "TXT", "ok", "v=DMARC1; p=none", ""),
		testMailRecord("_mta-sts.shop.example.", "CNAME", "missing", "_mta-sts.k7.net.example.", ""),
		testMailRecord("mta-sts.shop.example.", "CNAME", "missing", "mta-sts.k7.net.example.", ""),
		testMailRecord("k1._domainkey.shop.example.", "CNAME", "missing", "k1.k7.net.example.", ""),
	)
}

func newTestMailDomains(domains ...*sidecarDeskDomain) *testMailDomains {
	self := &testMailDomains{
		testMailbox: newTestMailbox(0),
		mail:        SidecarNetworkMailOn,
		admin:       true,
		records:     &sidecarDeskRecords{domains: domains},
		host: &sidecarDeskMailHost{
			state: SidecarMailHostReview, host: "mta-sts.shop.example", owner: "mta-sts.k7.net.example.", challenge: "c1",
			disclosure: sidecarMailHostDisclosure,
		},
		step: &sidecarDeskPolicyStep{current: "none", next: "quarantine", challenge: "s1"},
		change: &sidecarDeskDomainChange{records: []*sidecarDeskRecord{
			testMailRecord("_mta-sts.shop.example.", "CNAME", "missing", "_mta-sts.k7.net.example.", ""),
			testMailRecord("mta-sts.shop.example.", "CNAME", "missing", "mta-sts.k7.net.example.", ""),
		}},
	}
	self.book.people = []*sidecarDeskPerson{{memberId: "01", role: "owner", me: true}}
	return self
}

func (self *testMailDomains) read(what string) {
	self.do(func() { self.reads = append(self.reads, what) })
}

func (self *testMailDomains) write(ctx context.Context, what string) error {
	var delay time.Duration
	self.do(func() {
		self.writes = append(self.writes, what)
		delay = self.waiting
	})
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.writeErr
}

func (self *testMailDomains) readStatus(ctx context.Context) (*sidecarDeskStatus, error) {
	return &sidecarDeskStatus{indexer: SidecarMailIndexerStanding}, nil
}

func (self *testMailDomains) readNetworkMail(ctx context.Context) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.mail, self.mailErr
}

func (self *testMailDomains) turnOnNetworkMail(ctx context.Context) error {
	err := self.write(ctx, "turn on")
	if err == nil {
		self.do(func() { self.mail = SidecarNetworkMailOn })
	}
	return err
}

func (self *testMailDomains) answer(ctx context.Context) (*sidecarDeskRecords, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.recordErr != nil {
		return nil, self.recordErr
	}
	records := *self.records
	return &records, nil
}

func (self *testMailDomains) readRecords(ctx context.Context, refresh bool) (*sidecarDeskRecords, error) {
	self.read(fmt.Sprintf("records refresh=%t", refresh))
	return self.answer(ctx)
}

func (self *testMailDomains) checkRecords(ctx context.Context) (*sidecarDeskRecords, error) {
	if err := self.write(ctx, "check"); err != nil {
		return nil, err
	}
	return self.answer(ctx)
}

func (self *testMailDomains) previewFix(ctx context.Context) (*sidecarDeskRecords, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.preview, nil
}

func (self *testMailDomains) applyFix(ctx context.Context, reviewId string) (*sidecarDeskRecords, error) {
	if err := self.write(ctx, "fix "+reviewId); err != nil {
		return nil, err
	}
	return self.answer(ctx)
}

func (self *testMailDomains) replaceKey(ctx context.Context, replacement string) (*sidecarDeskRecords, error) {
	if err := self.write(ctx, "replace "+replacement); err != nil {
		return nil, err
	}
	return self.answer(ctx)
}

func (self *testMailDomains) readMailAdmin(ctx context.Context) (bool, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.admin, nil
}

func (self *testMailDomains) previewHost(ctx context.Context, domain string) (*sidecarDeskMailHost, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.hostReads += 1
	if self.host == nil {
		return nil, &sidecarReadError{offline: true}
	}
	host := *self.host
	if self.hostMoves != nil && 1 < self.hostReads {
		self.hostMoves(&host)
	}
	return &host, nil
}

func (self *testMailDomains) allowHost(ctx context.Context, domain string, host *sidecarDeskMailHost) (*sidecarDeskMailHost, error) {
	if err := self.write(ctx, "allow "+host.host+" "+host.owner+" "+host.challenge); err != nil {
		return nil, err
	}
	allowed := &sidecarDeskMailHost{state: SidecarMailHostApproved, host: host.host, owner: host.owner}
	self.do(func() { self.host = allowed })
	return allowed, nil
}

func (self *testMailDomains) previewStep(ctx context.Context, domain string) (*sidecarDeskPolicyStep, error) {
	self.read("step")
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.step, nil
}

func (self *testMailDomains) copyStep(ctx context.Context, domain string, challenge string) (*sidecarDeskPolicyStep, error) {
	if err := self.write(ctx, "step "+challenge); err != nil {
		return nil, err
	}
	return &sidecarDeskPolicyStep{current: "none", next: "quarantine", record: "v=DMARC1; p=quarantine; adkim=s"}, nil
}

func (self *testMailDomains) domainRecords(ctx context.Context, domain string, groups []string) (*sidecarDeskDomainChange, error) {
	if err := self.write(ctx, "records "+domain+" "+strings.Join(groups, "+")); err != nil {
		return nil, err
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.page != nil {
		return self.page, nil
	}
	return self.change, nil
}

func (self *testMailDomains) manageDomain(ctx context.Context, domain string, manage bool) (*sidecarDeskDomainChange, error) {
	if err := self.write(ctx, fmt.Sprintf("manage %s %t", domain, manage)); err != nil {
		return nil, err
	}
	kind := "TXT"
	if manage {
		kind = "CNAME"
	}
	return &sidecarDeskDomainChange{records: []*sidecarDeskRecord{testMailRecord("_dmarc.shop.example.", kind, "missing", "value", "")}}, nil
}

func (self *testMailDomains) checkWrites(t *testing.T, writes ...string) {
	t.Helper()
	var got []string
	self.do(func() {
		got = self.writes
		self.writes = nil
	})
	if !slices.Equal(got, writes) {
		t.Fatalf("wrote %q, not %q", got, writes)
	}
}

func openTestMailRecords(ctx context.Context, domains *testMailDomains, show string) *SidecarMailRecordsViewController {
	desk := newSidecarMailDesk(ctx, domains, defaultSidecarMailDeskSettings())
	records := newSidecarMailRecordsViewController(ctx, domains, desk, defaultSidecarMailRecordsSettings())
	records.ShowDomain(show)
	records.Start()
	sidecarViewSettle()
	return records
}

func TestMailRecordsListsWhatNeedsThePersonFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		left := testMailDomain("left.example", "custom", "hidden")
		left.departedMillis = 5
		domains := newTestMailDomains(
			testMailDomain("b.example", "custom", "hidden"),
			testMailDomain("sam.net.example", "label", "checking"),
			testMailDomain("team.example", "scope", "fix", testMailRecord("team.example.", "MX", "wrong", "a", "b"), testMailRecord("team.example.", "TXT", "ok", "a", "a")),
			left,
			testMailDomain("other.example", "alias", "later"),
		)
		records := openTestMailRecords(ctx, domains, "")
		snapshot := records.GetSnapshot()
		rows := []string{}
		for i := range snapshot.Domains.Len() {
			row := snapshot.Domains.Get(i)
			rows = append(rows, fmt.Sprintf("%s %s %d", row.Key, row.PromptId, row.FixCount))
		}
		// a prompt of a later version is not known, and never set
		if !slices.Equal(rows, []string{"team.example fix 1", "left.example remove 0", "sam.net.example checking 0", "other.example unknown 0", "b.example set 0"}) {
			t.Fatalf("the domains are %q", rows)
		}
		if snapshot.NeedCount != 2 || snapshot.MailState != SidecarNetworkMailOn || snapshot.Indexer != SidecarMailIndexerStanding || snapshot.CanTurnOn || snapshot.Page != nil {
			t.Fatalf("it is %+v", snapshot)
		}
		records.ShowDomain("nobody.example")
		sidecarViewSettle()
		if records.GetSnapshot().Page != nil {
			t.Fatal("a domain there is not shows")
		}
	})
}

func TestMailIsTurnedOnOnceAndOnlyWhenOff(t *testing.T) {
	for _, test := range []struct {
		shown  string
		now    string
		admin  bool
		writes []string
		task   string
	}{
		{SidecarNetworkMailOff, SidecarNetworkMailOff, true, []string{"turn on"}, SidecarMailTaskDone},
		// turned on elsewhere meanwhile
		{SidecarNetworkMailOff, SidecarNetworkMailOn, true, nil, SidecarMailTaskDone},
		{SidecarNetworkMailOff, SidecarNetworkMailUnknown, true, nil, SidecarMailTaskRefused},
		{SidecarNetworkMailOff, SidecarNetworkMailOff, false, nil, SidecarMailTaskRefused},
		{SidecarNetworkMailUnknown, SidecarNetworkMailOff, true, nil, SidecarMailTaskNone},
		{SidecarNetworkMailOn, SidecarNetworkMailOff, true, nil, SidecarMailTaskNone},
	} {
		t.Run(fmt.Sprintf("%s then %s admin=%t", test.shown, test.now, test.admin), func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				domains := newTestMailDomains()
				domains.mail = test.shown
				records := openTestMailRecords(ctx, domains, "")
				if snapshot := records.GetSnapshot(); snapshot.MailState != test.shown || snapshot.CanTurnOn != (test.shown == SidecarNetworkMailOff) {
					t.Fatalf("it is %+v", snapshot)
				}
				domains.do(func() {
					domains.mail = test.now
					domains.admin = test.admin
				})
				records.TurnOnMail()
				records.TurnOnMail()
				sidecarViewSettle()
				domains.checkWrites(t, test.writes...)
				if task := records.GetSnapshot().Task; task.State != test.task {
					t.Fatalf("it is %+v", task)
				}
			})
		})
	}
}

// The text the core lists for a change, and so what a review is of.
func testMailPreview() *sidecarDeskRecords {
	key := testMailRecord("s1._domainkey.team.example.", "TXT", "wrong", "v=DKIM1; p=ours", "v=DKIM1; p=theirs")
	key.replacement = "k1"
	return &sidecarDeskRecords{
		domains: []*sidecarDeskDomain{testMailDomain("team.example", "scope", "fix",
			testMailRecord("team.example.", "TXT", "missing", "v=spf1 -all", ""),
			testMailRecord("_smtp._tls.team.example.", "TXT", "ok", "v=TLSRPTv1", "v=TLSRPTv1"),
			key,
		)},
		fixes:    []string{"team.example. TXT   → v=spf1 -all"},
		reviewId: "r1",
	}
}

func TestMailFixAppliesWhatItShowsOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailPreview().domains...)
		domains.preview = testMailPreview()
		records := openTestMailRecords(ctx, domains, "team.example")
		if page := records.GetSnapshot().Page; page == nil || !page.CanFix || page.CanChange || page.Policy != nil {
			t.Fatalf("the page is %+v", page)
		}
		records.OpenFix()
		sidecarViewSettle()
		fix := records.GetSnapshot().Fix
		if fix == nil || fix.Changes.Len() != 1 || fix.Replacements.Len() != 1 || !fix.CanApply || fix.Changes.Get(0).PurposeId != SidecarMailRecordSender {
			t.Fatalf("fix is %+v", fix)
		}
		if key := fix.Replacements.Get(0); key.PurposeId != SidecarMailRecordSigning || key.Have != "v=DKIM1; p=theirs" {
			t.Fatalf("the key is %+v", key)
		}
		records.ApplyFix("another")
		records.ReplaceKey(fix.Id, "nothing")
		records.ApplyFix(fix.Id)
		records.ApplyFix(fix.Id)
		records.ReplaceKey(fix.Id, fix.Replacements.Get(0).Key)
		sidecarViewSettle()
		domains.checkWrites(t, "fix r1")
		if snapshot := records.GetSnapshot(); snapshot.Fix != nil || snapshot.Act != SidecarMailRecordsActFix {
			t.Fatalf("after it, it is %+v", snapshot)
		}

		records.OpenFix()
		sidecarViewSettle()
		fix = records.GetSnapshot().Fix
		domains.do(func() { domains.writeErr = &sidecarMailRefusal{unknown: true} })
		records.ReplaceKey(fix.Id, fix.Replacements.Get(0).Key)
		sidecarViewSettle()
		domains.checkWrites(t, "replace k1")
		if snapshot := records.GetSnapshot(); snapshot.Fix != nil || snapshot.Task.State != SidecarMailTaskUnknown || snapshot.ActKey != fix.Replacements.Get(0).Key {
			t.Fatalf("with no answer it is %+v, %+v", snapshot, snapshot.Task)
		}
	})
}

// A preview that would change what does not show cannot be applied.
func TestMailFixIsRefusedWhenItListsMoreThanItShows(t *testing.T) {
	for name, change := range map[string]func(preview *sidecarDeskRecords){
		"another change":  func(preview *sidecarDeskRecords) { preview.fixes = append(preview.fixes, "team.example. MX  a → b") },
		"another value":   func(preview *sidecarDeskRecords) { preview.domains[0].records[0].want = "v=spf1 +all" },
		"listed twice":    func(preview *sidecarDeskRecords) { preview.fixes = append(preview.fixes, preview.fixes[0]) },
		"another's to do": func(preview *sidecarDeskRecords) { preview.domains[0].prompt = "ask_admin" },
		"it left":         func(preview *sidecarDeskRecords) { preview.domains[0].departedMillis = 1 },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				domains := newTestMailDomains(testMailPreview().domains...)
				domains.preview = testMailPreview()
				change(domains.preview)
				records := openTestMailRecords(ctx, domains, "")
				records.OpenFix()
				sidecarViewSettle()
				fix := records.GetSnapshot().Fix
				if fix.CanApply || fix.Changes.Len() != 0 || fix.Read.State != SidecarReadFailed || fix.Read.ErrorId != SidecarMailErrorRecordsChanged {
					t.Fatalf("fix is %+v, %+v", fix, fix.Read)
				}
				records.ApplyFix(fix.Id)
				sidecarViewSettle()
				domains.checkWrites(t)
			})
		})
	}
}

func TestMailCheckIsFollowedForAWhile(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, "")
		domains.do(func() { domains.reads = nil })
		records.CheckNow()
		sidecarViewSettle()
		domains.checkWrites(t, "check")
		if snapshot := records.GetSnapshot(); !snapshot.Checking || !snapshot.CanCheck {
			t.Fatalf("it is %+v", snapshot)
		}
		time.Sleep(time.Hour)
		count := 0
		domains.do(func() { count = len(domains.reads) })
		if snapshot := records.GetSnapshot(); count != 20 || snapshot.Checking {
			t.Fatalf("%d reads, checking %t", count, snapshot.Checking)
		}

		// not while nobody looks
		records.CheckNow()
		sidecarViewSettle()
		records.Stop()
		sidecarViewSettle()
		domains.do(func() { domains.reads = nil })
		time.Sleep(time.Hour)
		domains.do(func() { count = len(domains.reads) })
		if count != 0 || records.GetSnapshot().Checking {
			t.Fatalf("%d reads while hidden", count)
		}
	})
}

func TestMailSetUpNeedsItsHostAllowed(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, "Shop.Example.")
		page := records.GetSnapshot().Page
		if page == nil || !page.CanChange || page.CanFix || !page.NeedsSetUp || !page.CanAddDelivery || page.Host.State != SidecarMailHostReview || page.Host.DisclosureId != SidecarMailHostDisclosureWeak {
			t.Fatalf("the page is %+v", page)
		}
		// its own MX and policy can be copied, and nothing that needs the host
		copies := func() string {
			text := ""
			rows := records.GetSnapshot().Page.Records
			for i := range rows.Len() {
				text += map[bool]string{true: "y", false: "n"}[rows.Get(i).CanCopy]
			}
			return text
		}
		if copies() != "yynnn" {
			t.Fatalf("the rows that copy are %q", copies())
		}
		records.SetUpDomain(testMailCustom, false)
		records.AllowHost("another")
		sidecarViewSettle()
		domains.checkWrites(t)

		records.AllowHost(page.Host.ReviewId)
		records.AllowHost(page.Host.ReviewId)
		sidecarViewSettle()
		domains.checkWrites(t, "allow mta-sts.shop.example mta-sts.k7.net.example. c1")
		if page := records.GetSnapshot().Page; page.Host.State != SidecarMailHostApproved || page.Host.ReviewId != "" || copies() != "yyyyy" {
			t.Fatalf("the host is %+v, the rows %q", page.Host, copies())
		}
		records.SetUpDomain(testMailCustom, true)
		sidecarViewSettle()
		domains.checkWrites(t, "records shop.example delegate+mx")
		copied := records.GetSnapshot().Copy
		if copied == nil || copied.Act != SidecarMailRecordsActSetUp || copied.Loading || copied.Rows.Len() != 2 || !copied.Rows.Get(0).CanCopy {
			t.Fatalf("to copy is %+v", copied)
		}

		// away to the DNS host and back: nothing shows before its host is seen again
		records.Stop()
		sidecarViewSettle()
		if copied := records.GetSnapshot().Copy; copied == nil || !copied.Loading || copied.Rows.Len() != 0 {
			t.Fatalf("hidden it is %+v", copied)
		}
		records.Start()
		sidecarViewSettle()
		if copied := records.GetSnapshot().Copy; copied == nil || copied.Loading || copied.Rows.Len() != 2 {
			t.Fatalf("back it is %+v", copied)
		}
		domains.do(func() { domains.host.owner = "mta-sts.other.example." })
		records.Stop()
		records.Start()
		sidecarViewSettle()
		if snapshot := records.GetSnapshot(); snapshot.Copy != nil || snapshot.Page.Host.State != SidecarMailHostFailed {
			t.Fatalf("with another host it is %+v, %+v", snapshot.Copy, snapshot.Page.Host)
		}
	})
}

// The host as it is right before the records are asked for.
func TestMailSetUpStopsWhenItsHostMoved(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		domains.host = &sidecarDeskMailHost{state: SidecarMailHostApproved, host: "mta-sts.shop.example", owner: "mta-sts.k7.net.example."}
		domains.hostMoves = func(host *sidecarDeskMailHost) {
			host.state, host.challenge, host.disclosure = SidecarMailHostReview, "c2", sidecarMailHostDisclosure
		}
		records := openTestMailRecords(ctx, domains, testMailCustom)
		records.SetUpDomain(testMailCustom, false)
		sidecarViewSettle()
		domains.checkWrites(t)
		if snapshot := records.GetSnapshot(); snapshot.Copy != nil || snapshot.Task.ErrorId != SidecarMailErrorRecordsChanged {
			t.Fatalf("it is %+v, %+v", snapshot, snapshot.Task)
		}
	})
}

func TestMailHostIsRefused(t *testing.T) {
	for name, change := range map[string]func(host *sidecarDeskMailHost){
		"another host":    func(host *sidecarDeskMailHost) { host.host = "mta-sts.other.example" },
		"another owner":   func(host *sidecarDeskMailHost) { host.owner = "mta-sts.k8.net.example." },
		"other words":     func(host *sidecarDeskMailHost) { host.disclosure += " And more." },
		"no words":        func(host *sidecarDeskMailHost) { host.disclosure = "" },
		"no challenge":    func(host *sidecarDeskMailHost) { host.challenge = "" },
		"approved, asked": func(host *sidecarDeskMailHost) { host.state = SidecarMailHostApproved },
		"a later state":   func(host *sidecarDeskMailHost) { host.state = "maybe" },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				domains := newTestMailDomains(testMailShopRecords())
				change(domains.host)
				records := openTestMailRecords(ctx, domains, testMailCustom)
				if host := records.GetSnapshot().Page.Host; host.State != SidecarMailHostFailed || host.ReviewId != "" {
					t.Fatalf("the host is %+v", host)
				}
			})
		})
	}
}

func TestMailDomainOfAnotherIsReadOnly(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		domains.book.people[0].role = "member"
		records := openTestMailRecords(ctx, domains, testMailCustom)
		page := records.GetSnapshot().Page
		if page.CanChange || page.Host != nil || page.NeedsSetUp || page.Records.Get(0).CanCopy || domains.hostReads != 0 {
			t.Fatalf("the page is %+v after %d reads of its host", page, domains.hostReads)
		}
		records.SetUpDomain(testMailCustom, false)
		records.AddDelivery(testMailCustom)
		records.ManageDomain(testMailCustom)
		records.OpenStep()
		sidecarViewSettle()
		domains.checkWrites(t)
	})
}

// The role is read again before each change.
func TestMailDomainNeedsTheRoleNow(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
		domains.do(func() { domains.admin = false })
		records.ManageDomain(testMailCustom)
		sidecarViewSettle()
		domains.checkWrites(t)
		if task := records.GetSnapshot().Task; task.State != SidecarMailTaskRefused || task.ErrorId != SidecarMailErrorRecordsRole {
			t.Fatalf("it is %+v", task)
		}
	})
}

func TestMailPolicyIsManagedAndLetGo(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
		records.StopManaging(testMailCustom)
		sidecarViewSettle()
		domains.checkWrites(t)
		domains.do(func() {
			domains.page = &sidecarDeskDomainChange{provider: "Example DNS", applyUrl: "https://dns.example/v2/apply?sig=x"}
		})
		records.ManageDomain(testMailCustom)
		sidecarViewSettle()
		domains.checkWrites(t, "manage shop.example true", "records shop.example managed")
		if copied := records.GetSnapshot().Copy; copied.ApplyUrl == "" || copied.ApplyHost != "dns.example" || copied.Provider != "Example DNS" || copied.Rows.Len() != 0 {
			t.Fatalf("the page is %+v", copied)
		}

		// the person opens it, and the records are checked when they are back
		records.OpenedProvider()
		records.Stop()
		records.Start()
		sidecarViewSettle()
		domains.checkWrites(t, "check")
		if snapshot := records.GetSnapshot(); snapshot.Copy != nil || !snapshot.Checking {
			t.Fatalf("back it is %+v", snapshot)
		}

		domains.do(func() {
			shop := *domains.records.domains[0]
			shop.management, shop.stage, shop.hold = "managed", "quarantine", "unsigned 210 203.0.113.0/24"
			domains.records = &sidecarDeskRecords{domains: []*sidecarDeskDomain{&shop}}
		})
		records.Refresh()
		sidecarViewSettle()
		policy := records.GetSnapshot().Page.Policy
		if !policy.Managed || policy.HoldId != SidecarMailPolicyHoldUnsigned || policy.HoldCount != 210 || policy.HoldNetwork != "203.0.113.0/24" {
			t.Fatalf("the policy is %+v", policy)
		}
		records.StopManaging(testMailCustom)
		sidecarViewSettle()
		domains.checkWrites(t, "manage shop.example false")
		if copied := records.GetSnapshot().Copy; copied.Act != SidecarMailRecordsActStop || copied.Rows.Get(0).Type != "TXT" {
			t.Fatalf("to copy is %+v", copied)
		}
	})
}

func TestMailPolicyStepIsApprovedInTime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
		records.OpenStep()
		sidecarViewSettle()
		step := records.GetSnapshot().Page.Step
		if step == nil || step.Id != "s1" || step.Current != "none" || step.Next != "quarantine" || step.Record != "" {
			t.Fatalf("the step is %+v", step)
		}
		records.CopyStep("another")
		records.CopyStep("s1")
		records.CopyStep("s1")
		sidecarViewSettle()
		domains.checkWrites(t, "step s1")
		if step := records.GetSnapshot().Page.Step; step.Record != "v=DMARC1; p=quarantine; adkim=s" || step.Id != "" {
			t.Fatalf("approved it is %+v", step)
		}

		records.CloseStep()
		records.OpenStep()
		sidecarViewSettle()
		time.Sleep(5 * time.Minute)
		sidecarViewSettle()
		if step := records.GetSnapshot().Page.Step; !step.None || step.Id != "" {
			t.Fatalf("after its time it is %+v", step)
		}
		records.CopyStep("s1")
		sidecarViewSettle()
		domains.checkWrites(t)
	})
}

// A read of the records ends what was reviewed before it, though it is the same.
func TestMailReviewEndsWithTheNextRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
		records.OpenStep()
		sidecarViewSettle()
		domains.do(func() {
			domains.host.challenge = "c2"
			domains.step = &sidecarDeskPolicyStep{current: "none", next: "quarantine", challenge: "s2"}
		})
		records.Refresh()
		sidecarViewSettle()
		records.AllowHost("c1")
		records.CopyStep("s1")
		sidecarViewSettle()
		domains.checkWrites(t)
		if page := records.GetSnapshot().Page; page.Host.ReviewId != "c2" || page.Step.Id != "s2" {
			t.Fatalf("the reviews are %+v and %+v", page.Host, page.Step)
		}
	})
}

func TestMailDeliveryIsNeverReplaced(t *testing.T) {
	strict := testMailShopRecords()
	strict.records = append(strict.records, testMailRecord("mta-sts.shop.example.", "A", "ok", "192.0.2.1", "192.0.2.1"))
	standing := testMailShopRecords()
	standing.records[0].state, standing.records[0].have = "wrong", "10 mail.other.example."
	unread := testMailShopRecords()
	unread.records[0].state = "unreachable"
	other := testMailShopRecords()
	other.records[0].want = "10 mail.other.example."
	two := testMailShopRecords()
	two.records = append(two.records, two.records[0])
	left := testMailShopRecords()
	left.departedMillis = 1
	for name, domain := range map[string]*sidecarDeskDomain{
		"strict hosts": strict, "a provider's": standing, "not read": unread, "not ours": other, "two": two, "it left": left,
	} {
		if domain.canIncludeDelivery() {
			t.Errorf("%s: its MX would be set", name)
		}
	}
	if !testMailShopRecords().canIncludeDelivery() {
		t.Error("a missing MX cannot be set")
	}
}

func TestMailRecordEvents(t *testing.T) {
	now := time.UnixMilli(100 * 24 * time.Hour.Milliseconds())
	at := func(before time.Duration) int64 { return now.Add(-before).UnixMilli() }
	domain := testMailShopRecords()
	domain.checkedMillis = at(time.Hour)
	domain.events = []*sidecarDeskRecordEvent{
		// after the last check, in the future, and older than 30 days
		{"shop.example.", "MX", "check.ok", at(time.Minute)},
		{"shop.example.", "MX", "repair", now.Add(time.Minute).UnixMilli()},
		{"shop.example.", "MX", "repair", at(31 * 24 * time.Hour)},
		{"shop.example.", "MX", "repair", at(2 * time.Hour)},
		{"shop.example.", "MX", "check.propagating", at(3 * time.Hour)},
		{"_dmarc.shop.example.", "TXT", "check.dmarc_weakened", at(4 * time.Hour)},
		{"_dmarc.shop.example.", "TXT", "step.quarantine", at(5 * time.Hour)},
		{"_dmarc.shop.example.", "TXT", "dance.quarantine", at(6 * time.Hour)},
		{"shop.example.", "MX", "step.reject", at(6 * time.Hour)},
	}
	texts := func(admin bool) []string {
		texts := []string{}
		rows := domain.eventRows(admin, now, defaultSidecarMailRecordsSettings())
		for i := range rows.Len() {
			texts = append(texts, strings.TrimSpace(rows.Get(i).PurposeId+" "+rows.Get(i).ActionId+" "+rows.Get(i).Stage))
		}
		return texts
	}
	if got := texts(true); !slices.Equal(got, []string{"delivery fixed", "delivery checking", "policy weakened", "policy managed quarantine"}) {
		t.Errorf("an admin sees %q", got)
	}
	if got := texts(false); !slices.Equal(got, []string{"delivery fixed", "delivery checking"}) {
		t.Errorf("a member sees %q", got)
	}
	for i := range 40 {
		domain.events = append(domain.events, &sidecarDeskRecordEvent{"k1._domainkey.shop.example.", "CNAME", "check.ok", at(7*time.Hour + time.Duration(i)*time.Minute)})
	}
	if got := texts(false); len(got) != 2+32 {
		t.Errorf("%d events, of 32 checks of one record at most", len(got))
	}
}

func TestMailRecordsBySize(t *testing.T) {
	for _, size := range []struct {
		count     int
		rowCount  int
		grouped   bool
		canSearch bool
	}{{12, 12, false, false}, {13, 13, true, false}, {100, 100, true, false}, {101, 100, true, true}} {
		t.Run(fmt.Sprint(size.count), func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				all := []*sidecarDeskDomain{}
				for i := range size.count {
					all = append(all, testMailDomain(fmt.Sprintf("scope%03d.example", i), "scope", "hidden"))
					all[0].records = append(all[0].records, testMailRecord(fmt.Sprintf("k%d._domainkey.scope000.example.", i), "TXT", "ok", "v", "v"))
				}
				records := openTestMailRecords(ctx, newTestMailDomains(all...), "scope000.example")
				snapshot := records.GetSnapshot()
				if snapshot.Domains.Len() != size.rowCount || snapshot.Grouped != size.grouped || snapshot.CanSearch != size.canSearch ||
					snapshot.Page.Records.Len() != size.rowCount || snapshot.Page.CanSearch != size.canSearch {
					t.Fatalf("%d domains and %d records, %+v", snapshot.Domains.Len(), snapshot.Page.Records.Len(), snapshot)
				}
				if !size.canSearch {
					return
				}
				version := snapshot.Version
				records.SearchDomains("SCOPE100")
				records.LoadMoreRecords()
				sidecarViewSettle()
				snapshot = records.GetSnapshotSince(version)
				if snapshot.DomainList.TotalCount != 1 || snapshot.Page.Records.Len() != 1 || snapshot.Page.RecordList.Reset {
					t.Fatalf("the search finds %d, and %d more records", snapshot.DomainList.TotalCount, snapshot.Page.Records.Len())
				}
			})
		})
	}
}

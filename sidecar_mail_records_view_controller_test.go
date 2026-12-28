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

	"github.com/urnetwork/sidecar"
)

// A network with mail domains.
type testMailDomains struct {
	*testMailbox
	mail    string
	mailErr error
	// what another device left of turning it on
	unfinished *sidecarDeskMailUnfinished
	// an Owner or Admin turned it off for the whole network
	turnedOff bool
	admin     bool
	records   *sidecarDeskRecords
	preview   *sidecarDeskRecords
	host      *sidecarDeskMailHost
	step      *sidecarDeskPolicyStep
	stepErr   error
	change    *sidecarDeskDomainChange
	page      *sidecarDeskDomainChange
	recordErr error
	writeErr  error
	waiting   time.Duration
	// what a preview of Fix answers, nil for none
	previewErr error
	// changes what a preview of the host answers after the first
	hostMoves func(host *sidecarDeskMailHost)

	// this device's own mail, and whether another receives
	status sidecarDeskStatus
	others string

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
	self.lock.Lock()
	defer self.lock.Unlock()
	status := self.status
	status.indexer = SidecarMailIndexerStanding
	return &status, nil
}

func (self *testMailDomains) turnOffMailHere(ctx context.Context) error {
	err := self.write(ctx, "turn off here")
	if err == nil {
		self.do(func() { self.status.receiving, self.status.offHere = false, true })
	}
	return err
}

func (self *testMailDomains) receiveMailHere(ctx context.Context) error {
	err := self.write(ctx, "receive here")
	if err == nil {
		self.do(func() {
			self.status.receiving, self.status.offHere = true, false
			book := *self.book
			book.place = &sidecarDeskPlace{mode: SidecarMailPlaceStore}
			self.book = &book
		})
	}
	return err
}

func (self *testMailDomains) readOtherReceivers(ctx context.Context) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.others, nil
}

func (self *testMailDomains) readNetworkMail(ctx context.Context) (*sidecarNetworkMail, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return &sidecarNetworkMail{state: self.mail, unfinished: self.unfinished, turnedOff: self.turnedOff}, self.mailErr
}

func (self *testMailDomains) switchNetworkMail(ctx context.Context, on bool) error {
	what, mail := "off for all", SidecarNetworkMailOff
	if on {
		what, mail = "on again", SidecarNetworkMailOn
	}
	err := self.write(ctx, what)
	if err == nil {
		self.do(func() { self.mail, self.turnedOff = mail, !on })
	}
	return err
}

func (self *testMailDomains) turnOnNetworkMail(ctx context.Context, over string) error {
	what := "turn on"
	if over != "" {
		what += " over " + over
	}
	err := self.write(ctx, what)
	if err == nil {
		self.do(func() {
			self.mail = SidecarNetworkMailOn
			self.unfinished = nil
			self.status.receiving, self.status.offHere = self.status.enabled, false
		})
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
	return self.preview, self.previewErr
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
	if self.stepErr != nil {
		return nil, self.stepErr
	}
	return self.step, nil
}

func (self *testMailDomains) readCount(what string) int {
	self.lock.Lock()
	defer self.lock.Unlock()
	count := 0
	for _, read := range self.reads {
		if read == what {
			count += 1
		}
	}
	return count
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

// Another device began to turn mail on and is gone. The screen names it, and turns
// nothing on by itself: the person starts again here, for exactly what they were
// shown, once, and where this device may.
func TestMailStartsAgainInThePlaceOfWhatWasLeft(t *testing.T) {
	left := func(mayReplace bool) *sidecarDeskMailUnfinished {
		return &sidecarDeskMailUnfinished{id: "r1", device: "Ada's\u202e phone", mayReplace: mayReplace}
	}
	for _, test := range []struct {
		name    string
		left    *sidecarDeskMailUnfinished
		mail    string
		admin   bool
		id      string
		err     error
		writes  []string
		task    string
		errorId string
	}{
		{name: "it starts again", left: left(true), mail: SidecarNetworkMailOff, admin: true, id: "r1", writes: []string{"turn on over r1"}, task: SidecarMailTaskDone},
		// a mailbox of one's own, which needs no admin, also with the network's mail on
		{name: "a member's own", left: left(true), mail: SidecarNetworkMailOn, id: "r1", writes: []string{"turn on over r1"}, task: SidecarMailTaskDone},
		{name: "not this device's", left: left(false), mail: SidecarNetworkMailOff, admin: true, id: "r1", task: SidecarMailTaskNone},
		{name: "what was shown before", left: left(true), mail: SidecarNetworkMailOff, admin: true, id: "r0", task: SidecarMailTaskNone},
		{name: "nothing was left", mail: SidecarNetworkMailOff, admin: true, id: "r1", task: SidecarMailTaskNone},
		{name: "finished meanwhile", left: left(true), mail: SidecarNetworkMailOff, admin: true, id: "r1", err: sidecarMailRefusalOf(sidecar.ErrMailNotUnfinished),
			writes: []string{"turn on over r1"}, task: SidecarMailTaskRefused, errorId: SidecarMailErrorRecordsChanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				domains := newTestMailDomains()
				domains.mail = test.mail
				domains.unfinished = test.left
				domains.admin = test.admin
				if !test.admin {
					domains.book.people[0].role = "member"
				}
				domains.writeErr = test.err
				records := openTestMailRecords(ctx, domains, "")
				now := records.GetSnapshot()
				if test.left == nil {
					if now.Unfinished != nil || !now.CanTurnOn {
						t.Fatalf("with nothing left it is %+v", now)
					}
				} else if now.CanTurnOn || now.Unfinished == nil || *now.Unfinished != (SidecarMailUnfinished{Id: "r1", Device: sidecarMailLine(test.left.device), CanStartAgain: test.left.mayReplace}) {
					t.Fatalf("it is %+v, left %+v", now, now.Unfinished)
				}
				if test.left != nil {
					// a plain turning on makes nothing over what was left
					records.TurnOnMail()
					sidecarViewSettle()
					domains.checkWrites(t)
				}
				records.StartAgain(test.id)
				records.StartAgain(test.id)
				sidecarViewSettle()
				domains.checkWrites(t, test.writes...)
				now = records.GetSnapshot()
				if now.Task.State != test.task || now.Task.ErrorId != test.errorId {
					t.Fatalf("it ended as %+v", now.Task)
				}
				if done := test.task == SidecarMailTaskDone; done && (now.Unfinished != nil || now.MailState != SidecarNetworkMailOn) || !done && test.left != nil && now.Unfinished == nil {
					t.Fatalf("after it, it is %+v, left %+v", now, now.Unfinished)
				}
			})
		})
	}
}

// Mail off for the whole network, and on again: an Owner's or Admin's alone, once a press, after they could read which
// domains of their own it leaves. Everybody else reads that it is off, and has no button.
func TestMailIsTurnedOffForTheWholeNetworkAndOnAgain(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		left := testMailDomain("gone.example", "custom", "hidden")
		left.departedMillis = 5
		domains := newTestMailDomains(testMailDomain("sam.net.example", "label", "hidden"), testMailDomain("shop.example", "custom", "hidden"), left)
		domains.status = sidecarDeskStatus{enabled: true, receiving: true}
		domains.recordErr = &sidecarReadError{offline: true}
		records := openTestMailRecords(ctx, domains, "")
		check := func(what string, mail string, turnedOff bool, canTurnOff bool, canTurnOn bool, task string) *SidecarMailRecordsSnapshot {
			t.Helper()
			sidecarViewSettle()
			now := records.GetSnapshot()
			if now.MailState != mail || now.TurnedOff != turnedOff || now.CanTurnOff != canTurnOff || now.CanTurnOn != canTurnOn || now.Task.State != task {
				t.Fatalf("%s: %+v, task %+v", what, now, now.Task)
			}
			return now
		}
		// what it would leave isn't known yet
		check("the domains unread", SidecarNetworkMailOn, false, false, false, SidecarMailTaskNone)
		domains.do(func() { domains.recordErr = nil })
		records.Refresh()
		if now := check("on", SidecarNetworkMailOn, false, true, false, SidecarMailTaskNone); now.OwnDomains.Len() != 1 || now.OwnDomains.Get(0) != "shop.example" {
			t.Fatalf("its own domains: %+v", now.OwnDomains)
		}

		domains.do(func() { domains.writeErr = &sidecarMailRefusal{code: sidecarTeamCodeRole} })
		records.TurnOffMail()
		if now := check("refused", SidecarNetworkMailOn, false, true, false, SidecarMailTaskRefused); now.Task.ErrorId != sidecarTeamCodeRole || now.Act != SidecarMailRecordsActTurnOff {
			t.Fatalf("the refusal: %+v", now.Task)
		}
		domains.checkWrites(t, "off for all")
		domains.do(func() { domains.writeErr = nil })
		records.TurnOffMail()
		records.TurnOffMail()
		if now := check("off", SidecarNetworkMailOff, true, false, true, SidecarMailTaskDone); now.OwnDomains.Len() != 1 {
			t.Fatalf("its own domains once it is off: %+v", now.OwnDomains)
		}
		domains.checkWrites(t, "off for all")

		// no device's own enable takes it back
		records.TurnOnMail()
		records.TurnOnMail()
		check("on again", SidecarNetworkMailOn, false, true, false, SidecarMailTaskDone)
		domains.checkWrites(t, "on again")

		// one who may not reads why it is off
		member := newTestMailDomains(testMailDomain("shop.example", "custom", "hidden"))
		member.book.people = []*sidecarDeskPerson{{memberId: "01", role: "member", me: true}}
		member.admin = false
		records = openTestMailRecords(ctx, member, "")
		check("a member's, on", SidecarNetworkMailOn, false, false, false, SidecarMailTaskNone)
		member.do(func() { member.mail, member.turnedOff = SidecarNetworkMailOff, true })
		records.TurnOffMail()
		records.Refresh()
		check("a member's, off", SidecarNetworkMailOff, true, false, false, SidecarMailTaskNone)
		records.TurnOnMail()
		check("a member's press", SidecarNetworkMailOff, true, false, false, SidecarMailTaskNone)
		member.checkWrites(t)
	})
}

// Turned off for the whole network after the person read that it never was on: their press is of another act.
func TestMailTurnedOffMeanwhileIsNotTurnedOnUnread(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains()
		domains.mail = SidecarNetworkMailOff
		records := openTestMailRecords(ctx, domains, "")
		domains.do(func() { domains.turnedOff = true })
		records.TurnOnMail()
		sidecarViewSettle()
		if now := records.GetSnapshot(); now.Task.State != SidecarMailTaskRefused || now.Task.ErrorId != SidecarMailErrorRecordsChanged || !now.TurnedOff || !now.CanTurnOn {
			t.Fatalf("it is %+v, task %+v", now, now.Task)
		}
		domains.checkWrites(t)
		records.TurnOnMail()
		sidecarViewSettle()
		domains.checkWrites(t, "on again")
	})
}

// The page of another device follows by itself while it shows: off, and on again. A read that fails leaves what shows, and
// a page that was left asks nothing.
func TestMailRecordsFollowMailThatWasTurnedOffElsewhere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailDomain("sam.net.example", "label", "hidden"), testMailDomain("shop.example", "custom", "hidden"))
		domains.status = sidecarDeskStatus{enabled: true, receiving: true}
		records := openTestMailRecords(ctx, domains, "")
		check := func(what string, mail string, turnedOff bool, here string, domainCount int) {
			t.Helper()
			sidecarViewSettle()
			sidecarViewSettle()
			now := records.GetSnapshot()
			if now.MailState != mail || now.TurnedOff != turnedOff || now.CanTurnOff == turnedOff || now.CanTurnOn != turnedOff || now.HereState != here || now.Domains.Len() != domainCount {
				t.Fatalf("%s: %+v, %d domains", what, now, now.Domains.Len())
			}
		}
		check("on", SidecarNetworkMailOn, false, SidecarMailHereOn, 2)
		domains.do(func() {
			domains.mail, domains.turnedOff, domains.status = SidecarNetworkMailOff, true, sidecarDeskStatus{off: true, turnedOff: true}
		})
		// the network's own names have no records while it is off
		check("turned off elsewhere", SidecarNetworkMailOff, true, SidecarMailHereUnknown, 1)
		domains.do(func() { domains.mailErr = &sidecarReadError{offline: true} })
		check("offline", SidecarNetworkMailOff, true, SidecarMailHereUnknown, 1)
		domains.do(func() {
			domains.mail, domains.turnedOff, domains.status = SidecarNetworkMailOn, false, sidecarDeskStatus{enabled: true, receiving: true}
			domains.mailErr = nil
		})
		check("on again elsewhere", SidecarNetworkMailOn, false, SidecarMailHereOn, 2)

		records.Stop()
		domains.do(func() { domains.mail, domains.turnedOff = SidecarNetworkMailOff, true })
		check("left", SidecarNetworkMailOn, false, SidecarMailHereOn, 2)
		records.Start()
		sidecarViewSettle()
		if now := records.GetSnapshot(); !now.TurnedOff {
			t.Fatalf("back on the page: %+v", now)
		}
		domains.checkWrites(t)
	})
}

// Another device takes the network's mail from now on, or no longer does: that changes nothing of the network's own, and the open
// page says so all the same.
func TestMailRecordsFollowTheOtherDevicesThatTakeMail(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains()
		domains.others = SidecarMailOthersNone
		records := openTestMailRecords(ctx, domains, "")
		for _, others := range []string{SidecarMailOthersReceive, SidecarMailOthersNone} {
			domains.do(func() { domains.others = others })
			time.Sleep(records.settings.MailInterval)
			sidecarViewSettle()
			if snapshot := records.GetSnapshot(); snapshot.Others != others {
				t.Fatalf("the page says %q of the other devices, not %q", snapshot.Others, others)
			}
		}
	})
}

// While a device that was just allowed to receive waits for its key to be known, the switch says from when mail comes in.
func TestMailRecordsSayWhenMailComesInHere(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains()
		domains.status = sidecarDeskStatus{enabled: true, receiving: true, startsAtMillis: 7000}
		records := openTestMailRecords(ctx, domains, "")
		if now := records.GetSnapshot(); now.HereState != SidecarMailHereOn || now.StartsAtMillis != 7000 {
			t.Fatalf("while it starts: %+v", now)
		}
		domains.do(func() { domains.status = sidecarDeskStatus{enabled: true, receiving: true, serving: true} })
		records.Refresh()
		sidecarViewSettle()
		if now := records.GetSnapshot(); now.StartsAtMillis != 0 {
			t.Fatalf("once it serves: %+v", now)
		}
	})
}

// The switch of this one device: what the person hears before and after, one write a press, and the network's mail on all
// the while. Turned on again it is the network's enable, which asks for the permission anew.
func TestMailIsTurnedOffOnThisDeviceAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains()
		domains.status, domains.others = sidecarDeskStatus{enabled: true, receiving: true}, SidecarMailOthersNone
		records := openTestMailRecords(ctx, domains, "")
		check := func(what string, here string, canTurnOff bool, canTurnOn bool, task string) {
			t.Helper()
			sidecarViewSettle()
			snapshot := records.GetSnapshot()
			if snapshot.HereState != here || snapshot.CanTurnOffHere != canTurnOff || snapshot.CanTurnOnHere != canTurnOn ||
				snapshot.Task.State != task || snapshot.MailState != SidecarNetworkMailOn || snapshot.Others != SidecarMailOthersNone {
				t.Fatalf("%s: %+v, task %+v", what, snapshot, snapshot.Task)
			}
		}
		check("on here", SidecarMailHereOn, true, false, SidecarMailTaskNone)
		records.TurnOnHere()
		check("already on", SidecarMailHereOn, true, false, SidecarMailTaskNone)
		domains.checkWrites(t)

		records.TurnOffHere()
		records.TurnOffHere()
		check("off", SidecarMailHereOff, false, true, SidecarMailTaskDone)
		domains.checkWrites(t, "turn off here")

		records.TurnOnHere()
		check("on again", SidecarMailHereOn, true, false, SidecarMailTaskDone)
		domains.checkWrites(t, "turn on")

		domains.do(func() { domains.writeErr = &sidecarMailRefusal{code: sidecarMailErrorRefused} })
		records.TurnOffHere()
		check("not turned off", SidecarMailHereOn, true, false, SidecarMailTaskRefused)
	})
}

// Turned off here, and its mailbox left unfinished by another device: turning it on here would be refused, so the screen
// offers to start again alone, which has this device receive again.
func TestMailStartsAgainOnADeviceWhereItWasOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains()
		domains.status = sidecarDeskStatus{enabled: true, offHere: true}
		domains.unfinished = &sidecarDeskMailUnfinished{id: "r1", device: "a phone", mayReplace: true}
		records := openTestMailRecords(ctx, domains, "")
		records.TurnOnHere()
		sidecarViewSettle()
		domains.checkWrites(t)
		if now := records.GetSnapshot(); now.HereState != SidecarMailHereOff || now.CanTurnOnHere || now.Unfinished == nil || !now.Unfinished.CanStartAgain {
			t.Fatalf("it is %+v, left %+v", now, now.Unfinished)
		}
		records.StartAgain("r1")
		sidecarViewSettle()
		domains.checkWrites(t, "turn on over r1")
		if now := records.GetSnapshot(); now.HereState != SidecarMailHereOn || !now.CanTurnOffHere || now.Unfinished != nil || now.Task.State != SidecarMailTaskDone {
			t.Fatalf("after it, it is %+v, left %+v, task %+v", now, now.Unfinished, now.Task)
		}
	})
}

// A device that nobody turned on or off here shows no switch, nor does one whose network has no mail.
func TestMailOnThisDeviceHasNoSwitchWhereItDoesNotReceive(t *testing.T) {
	for here, status := range map[string]sidecarDeskStatus{
		SidecarMailHereNot:     {enabled: true},
		SidecarMailHereUnknown: {offHere: true},
	} {
		sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
			domains := newTestMailDomains()
			domains.status = status
			records := openTestMailRecords(ctx, domains, "")
			records.TurnOffHere()
			records.TurnOnHere()
			sidecarViewSettle()
			if snapshot := records.GetSnapshot(); snapshot.HereState != here || snapshot.CanTurnOffHere || snapshot.CanTurnOnHere {
				t.Errorf("%q: %+v", here, snapshot)
			}
			domains.checkWrites(t)
		})
	}
}

// On Community the mail is on a device that is gone. This one receives in its place on the person's word alone, and offers
// it only while nobody else receives and that device is away; a device that is only turned off here isn't told to turn on
// what it can't.
func TestMailIsReceivedHereInThePlaceOfADeviceThatIsGone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		gone := func() *testMailDomains {
			domains := newTestMailDomains()
			domains.status, domains.others = sidecarDeskStatus{enabled: true}, SidecarMailOthersNone
			domains.book.place = &sidecarDeskPlace{mode: SidecarMailPlaceElsewhere, receiver: "a laptop"}
			return domains
		}
		for what, change := range map[string]func(domains *testMailDomains){
			"another receives":          func(domains *testMailDomains) { domains.others = SidecarMailOthersReceive },
			"it isn't known who does":   func(domains *testMailDomains) { domains.others = SidecarMailOthersUnknown },
			"its device is there":       func(domains *testMailDomains) { domains.book.place.receiverOnline = true },
			"the store has the mail":    func(domains *testMailDomains) { domains.book.place.mode = SidecarMailPlaceStore },
			"mail is off":               func(domains *testMailDomains) { domains.mail = SidecarNetworkMailOff },
			"it receives":               func(domains *testMailDomains) { domains.status.receiving = true },
			"something else stands":     func(domains *testMailDomains) { domains.unfinished = &sidecarDeskMailUnfinished{id: "r1"} },
			"where the mail is unknown": func(domains *testMailDomains) { domains.book.place = nil },
		} {
			domains := gone()
			change(domains)
			records := openTestMailRecords(ctx, domains, "")
			records.ReceiveHere()
			sidecarViewSettle()
			if records.GetSnapshot().CanReceiveHere {
				t.Errorf("%s: it is offered", what)
			}
			domains.checkWrites(t)
		}

		for what, offHere := range map[string]bool{"never on here": false, "turned off here": true} {
			domains := gone()
			domains.status.offHere = offHere
			records := openTestMailRecords(ctx, domains, "")
			if now := records.GetSnapshot(); !now.CanReceiveHere || now.CanTurnOnHere || now.Receiver == nil || now.Receiver.Name != "a laptop" {
				t.Fatalf("%s: %+v, %+v", what, now, now.Receiver)
			}
			domains.do(func() { domains.writeErr = &sidecarMailRefusal{code: SidecarMailErrorReceiveHere} })
			records.ReceiveHere()
			sidecarViewSettle()
			if now := records.GetSnapshot(); now.Act != SidecarMailRecordsActReceiveHere || now.Task.State != SidecarMailTaskRefused ||
				now.Task.ErrorId != SidecarMailErrorReceiveHere || !now.CanReceiveHere {
				t.Errorf("%s: refused it is %+v, %+v", what, now, now.Task)
			}
			domains.do(func() { domains.writeErr = nil })
			records.ReceiveHere()
			records.ReceiveHere()
			sidecarViewSettle()
			domains.checkWrites(t, "receive here", "receive here")
			if now := records.GetSnapshot(); now.HereState != SidecarMailHereOn || now.CanReceiveHere || now.Task.State != SidecarMailTaskDone {
				t.Errorf("%s: after it, it is %+v, %+v", what, now, now.Task)
			}
		}
	})
}

// Mail is off: the network's own names have no records yet and none is said to be
// set. They show once it is on, and one that is not as it should be is checked again.
func TestMailRecordsOfANetworkWithMailOff(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		label := func() *sidecarDeskDomain {
			return testMailDomain("sam.net.example", "label", "hidden", testMailRecord("sam.net.example.", "MX", "unreachable", "a", ""))
		}
		domains := newTestMailDomains(label())
		domains.mail = SidecarNetworkMailOff
		records := openTestMailRecords(ctx, domains, "")
		if now := records.GetSnapshot(); now.Domains.Len() != 0 || now.Read.State != SidecarReadEmpty || now.CanCheck || !now.CanTurnOn || now.NeedCount != 0 {
			t.Fatalf("with mail off it is %+v, read %+v", now, now.Read)
		}
		records.TurnOnMail()
		sidecarViewSettle()
		now := records.GetSnapshot()
		if now.MailState != SidecarNetworkMailOn || now.Read.State != SidecarReadContent || !now.CanCheck || now.Domains.Len() != 1 ||
			now.Domains.Get(0).PromptId != SidecarMailDomainChecking {
			t.Fatalf("turned on it is %+v, read %+v", now, now.Read)
		}

		// the person's own domain is theirs before
		own := newTestMailDomains(label(), testMailDomain("shop.example", "custom", "hidden"))
		own.mail = SidecarNetworkMailOff
		if now := openTestMailRecords(ctx, own, "").GetSnapshot(); now.Domains.Len() != 1 || now.Domains.Get(0).Key != "shop.example" || !now.CanCheck {
			t.Fatalf("with a domain of theirs it is %+v", now)
		}
	})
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
		if fix == nil || fix.Step != SidecarMailFixStepKey || fix.KeyNumber != 1 || fix.KeyCount != 1 || !fix.CanReplace || fix.CanApply || fix.Changes.Len() != 0 {
			t.Fatalf("fix is %+v", fix)
		}
		key := fix.Key
		if key.PurposeId != SidecarMailRecordSigning || key.Have != "v=DKIM1; p=theirs" {
			t.Fatalf("the key is %+v", key)
		}
		// the other changes are not applied ahead of their step
		records.ApplyFix(fix.Id)
		records.ReplaceKey(fix.Id, "nothing")
		records.ReplaceKey("another", key.Key)
		records.SkipKey("another", key.Key)
		sidecarViewSettle()
		domains.checkWrites(t)
		records.SkipKey(fix.Id, key.Key)
		sidecarViewSettle()
		fix = records.GetSnapshot().Fix
		if fix.Step != SidecarMailFixStepChanges || fix.Key != nil || fix.Changes.Len() != 1 || !fix.CanApply || fix.Changes.Get(0).PurposeId != SidecarMailRecordSender {
			t.Fatalf("after the key it is %+v", fix)
		}
		records.ApplyFix("another")
		records.ReplaceKey(fix.Id, key.Key)
		records.ApplyFix(fix.Id)
		records.ApplyFix(fix.Id)
		sidecarViewSettle()
		domains.checkWrites(t, "fix r1")
		if snapshot := records.GetSnapshot(); snapshot.Fix != nil || snapshot.Act != SidecarMailRecordsActFix {
			t.Fatalf("after it, it is %+v", snapshot)
		}

		records.OpenFix()
		sidecarViewSettle()
		fix = records.GetSnapshot().Fix
		domains.do(func() { domains.writeErr = &sidecarMailRefusal{unknown: true} })
		records.ReplaceKey(fix.Id, key.Key)
		sidecarViewSettle()
		domains.checkWrites(t, "replace k1")
		if snapshot := records.GetSnapshot(); snapshot.Fix != nil || snapshot.Task.State != SidecarMailTaskUnknown || snapshot.ActKey != key.Key {
			t.Fatalf("with no answer it is %+v, %+v", snapshot, snapshot.Task)
		}
	})
}

// A preview with as many keys to put back as count, k1 first.
func testMailPreviewOf(count int, reviewId string) *sidecarDeskRecords {
	preview := testMailPreview()
	preview.reviewId = reviewId
	records := preview.domains[0].records[:2]
	for i := range count {
		key := testMailRecord(fmt.Sprintf("s%d._domainkey.team.example.", i+1), "TXT", "wrong", "v=DKIM1; p=ours", "v=DKIM1; p=theirs")
		key.replacement = fmt.Sprintf("k%d", i+1)
		records = append(records, key)
	}
	preview.domains[0].records = records
	return preview
}

func TestMailFixTakesOneKeyAtATime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailPreviewOf(3, "r1").domains...)
		domains.preview = testMailPreviewOf(3, "r1")
		records := openTestMailRecords(ctx, domains, "team.example")
		shows := func(step string, key string, number int, count int) *SidecarMailFix {
			t.Helper()
			testMailSettle()
			fix := records.GetSnapshot().Fix
			if fix == nil || fix.Step != step || fix.KeyNumber != number || fix.KeyCount != count || (fix.Key == nil) != (key == "") ||
				fix.Key != nil && fix.Key.Key != key {
				t.Fatalf("it shows %+v, not %s of %s, %d of %d", fix, step, key, number, count)
			}
			return fix
		}
		records.OpenFix()
		first := "s1._domainkey.team.example. TXT"
		fix := shows(SidecarMailFixStepKey, first, 1, 3)

		// while it is put back it stays, and nothing else can be asked for
		domains.do(func() { domains.waiting = time.Second })
		records.ReplaceKey(fix.Id, first)
		records.ReplaceKey(fix.Id, first)
		records.SkipKey(fix.Id, first)
		if fix := shows(SidecarMailFixStepKey, first, 1, 3); fix.CanReplace {
			t.Fatal("a key is put back twice")
		}
		// the servers may still answer the key that was there
		domains.do(func() { domains.preview = testMailPreviewOf(3, "r2") })
		time.Sleep(2 * time.Second)
		domains.checkWrites(t, "replace k1")
		second := "s2._domainkey.team.example. TXT"
		fix = shows(SidecarMailFixStepKey, second, 2, 3)
		records.SkipKey(fix.Id, second)
		third := "s3._domainkey.team.example. TXT"
		fix = shows(SidecarMailFixStepKey, third, 3, 3)
		// one tap more on the last step does not skip this one
		records.SkipKey(fix.Id, second)
		shows(SidecarMailFixStepKey, third, 3, 3)

		// another key there by now is asked about, whichever was gone through
		moved := testMailPreviewOf(3, "r3")
		moved.domains[0].records[2].have = "v=DKIM1; p=another"
		domains.do(func() { domains.preview = moved })
		records.ReplaceKey(fix.Id, third)
		time.Sleep(2 * time.Second)
		domains.checkWrites(t, "replace k3")
		fix = shows(SidecarMailFixStepKey, first, 4, 4)
		records.SkipKey(fix.Id, first)
		fix = shows(SidecarMailFixStepChanges, "", 0, 0)
		records.ApplyFix(fix.Id)
		time.Sleep(2 * time.Second)
		domains.checkWrites(t, "fix r3")
		if records.GetSnapshot().Fix != nil {
			t.Fatal("it stays once all is asked for")
		}

		// opened again, it begins again
		records.OpenFix()
		shows(SidecarMailFixStepKey, first, 1, 3)
	})
}

func TestMailFixClosesOnceNothingIsLeft(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		only := func(count int) *sidecarDeskRecords {
			preview := testMailPreviewOf(count, "")
			preview.fixes = nil
			preview.domains[0].records = preview.domains[0].records[1:]
			return preview
		}
		domains := newTestMailDomains(testMailPreview().domains...)
		domains.preview = only(1)
		records := openTestMailRecords(ctx, domains, "team.example")
		open := func() *SidecarMailFix {
			records.OpenFix()
			testMailSettle()
			fix := records.GetSnapshot().Fix
			if fix == nil || fix.Step != SidecarMailFixStepKey {
				t.Fatalf("it is %+v", fix)
			}
			return fix
		}
		fix := open()
		records.SkipKey(fix.Id, fix.Key.Key)
		testMailSettle()
		if records.GetSnapshot().Fix != nil {
			t.Fatal("it stays with nothing left")
		}
		fix = open()
		records.ReplaceKey(fix.Id, fix.Key.Key)
		domains.do(func() { domains.preview = only(0) })
		testMailSettle()
		domains.checkWrites(t, "replace k1")
		if snapshot := records.GetSnapshot(); snapshot.Fix != nil || snapshot.Task.State != SidecarMailTaskDone || snapshot.Act != SidecarMailRecordsActReplace {
			t.Fatalf("after the last key it is %+v", snapshot)
		}

		// closed, or gone with the screen, while a key is put back: it does not open
		// by itself
		for name, leave := range map[string]func(){
			"closed": records.CloseFix,
			"hidden": func() {
				records.Stop()
				records.Start()
			},
		} {
			domains.do(func() {
				domains.preview = only(2)
				domains.waiting = time.Second
			})
			fix = open()
			records.ReplaceKey(fix.Id, fix.Key.Key)
			testMailSettle()
			leave()
			records.OpenFix()
			time.Sleep(5 * time.Second)
			domains.checkWrites(t, "replace k1")
			if fix := records.GetSnapshot().Fix; fix != nil {
				t.Fatalf("%s, it is %+v", name, fix)
			}
		}

		// what is left could not be read: Retry reads it, past the key
		domains.do(func() {
			domains.waiting = 0
			domains.preview = only(2)
		})
		fix = open()
		domains.do(func() { domains.previewErr = &sidecarReadError{offline: true} })
		records.ReplaceKey(fix.Id, fix.Key.Key)
		testMailSettle()
		if fix := records.GetSnapshot().Fix; fix == nil || fix.Step != SidecarMailFixStepNone || fix.Read.State != SidecarReadFailed {
			t.Fatalf("with no answer it is %+v", fix)
		}
		domains.do(func() { domains.previewErr = nil })
		records.OpenFix()
		testMailSettle()
		if fix := records.GetSnapshot().Fix; fix == nil || fix.KeyNumber != 2 || fix.KeyCount != 2 {
			t.Fatalf("read again it is %+v", fix)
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

// The check is over once every domain was looked at again, and a domain that isn't listed yet is waited for.
func TestMailCheckEndsWithWhatItFound(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		checked := func(millis int64) *sidecarDeskDomain {
			domain := testMailShopRecords()
			domain.checkedMillis = millis
			return domain
		}
		domains := newTestMailDomains(checked(1000))
		records := openTestMailRecords(ctx, domains, "")
		records.CheckNow()
		sidecarViewSettle()
		domains.do(func() { domains.records = &sidecarDeskRecords{domains: []*sidecarDeskDomain{checked(2000)}} })
		if !records.GetSnapshot().Checking {
			t.Fatal("the check is over before it was read")
		}
		time.Sleep(31 * time.Second)
		sidecarViewSettle()
		if records.GetSnapshot().Checking {
			t.Fatal("the check is read, and still runs")
		}
		records.ShowDomain("new.example")
		sidecarViewSettle()
		if snapshot := records.GetSnapshot(); !snapshot.Checking || snapshot.Page != nil {
			t.Fatalf("a domain that isn't listed yet is not waited for: %+v", snapshot)
		}
		found := testMailShopRecords()
		found.domain = "new.example"
		domains.do(func() { domains.records = &sidecarDeskRecords{domains: []*sidecarDeskDomain{checked(3000), found}} })
		time.Sleep(31 * time.Second)
		sidecarViewSettle()
		if snapshot := records.GetSnapshot(); snapshot.Checking || snapshot.Page == nil {
			t.Fatalf("the domain is listed, and it is %+v", snapshot)
		}
	})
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
		if page == nil || !page.CanChange || page.CanFix || page.NeedsSetUp || page.CanAddDelivery || page.Host.State != SidecarMailHostReview || page.Host.DisclosureId != SidecarMailHostDisclosureWeak {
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
		if page := records.GetSnapshot().Page; page.Host.State != SidecarMailHostApproved || page.Host.ReviewId != "" || !page.NeedsSetUp || !page.CanAddDelivery || copies() != "yyyyy" {
			t.Fatalf("the page is %+v, the host %+v, the rows %q", page, page.Host, copies())
		}
		records.SetUpDomain(testMailCustom, true)
		sidecarViewSettle()
		domains.checkWrites(t, "records shop.example delegate+mx")
		copied := records.GetSnapshot().CopyRecords
		if copied == nil || copied.Act != SidecarMailRecordsActSetUp || copied.Loading || copied.Rows.Len() != 2 || !copied.Rows.Get(0).CanCopy {
			t.Fatalf("to copy is %+v", copied)
		}

		// away to the DNS host and back: nothing shows before its host is seen again
		records.Stop()
		sidecarViewSettle()
		if copied := records.GetSnapshot().CopyRecords; copied == nil || !copied.Loading || copied.Rows.Len() != 0 {
			t.Fatalf("hidden it is %+v", copied)
		}
		records.Start()
		sidecarViewSettle()
		if copied := records.GetSnapshot().CopyRecords; copied == nil || copied.Loading || copied.Rows.Len() != 2 {
			t.Fatalf("back it is %+v", copied)
		}
		domains.do(func() { domains.host.owner = "mta-sts.other.example." })
		records.Stop()
		records.Start()
		sidecarViewSettle()
		if snapshot := records.GetSnapshot(); snapshot.CopyRecords != nil || snapshot.Page.Host.State != SidecarMailHostFailed {
			t.Fatalf("with another host it is %+v, %+v", snapshot.CopyRecords, snapshot.Page.Host)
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
		if snapshot := records.GetSnapshot(); snapshot.CopyRecords != nil || snapshot.Task.ErrorId != SidecarMailErrorRecordsChanged {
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
		if copied := records.GetSnapshot().CopyRecords; copied.ApplyUrl == "" || copied.ApplyHost != "dns.example" || copied.Provider != "Example DNS" || copied.Rows.Len() != 0 {
			t.Fatalf("the page is %+v", copied)
		}

		// the person opens it, and the records are checked when they are back
		records.OpenedProvider()
		records.Stop()
		records.Start()
		sidecarViewSettle()
		domains.checkWrites(t, "check")
		if snapshot := records.GetSnapshot(); snapshot.CopyRecords != nil || !snapshot.Checking {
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
		if copied := records.GetSnapshot().CopyRecords; copied.Act != SidecarMailRecordsActStop || copied.Rows.Get(0).Type != "TXT" {
			t.Fatalf("to copy is %+v", copied)
		}
	})
}

// The step up is suggested by itself (TM10), and shows once there is one.
func TestMailPolicyStepIsApprovedInTime(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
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

		// one that is not approved in its time is another when it is looked at again
		records.Refresh()
		sidecarViewSettle()
		domains.do(func() {
			domains.step = &sidecarDeskPolicyStep{current: "none", next: "quarantine", challenge: "s2"}
		})
		time.Sleep(5 * time.Minute)
		sidecarViewSettle()
		if step := records.GetSnapshot().Page.Step; step == nil || step.Id != "s2" || step.Loading || step.None {
			t.Fatalf("after its time it is %+v", step)
		}
		records.CopyStep("s1")
		sidecarViewSettle()
		domains.checkWrites(t)
	})
}

// Most domains have no step to take, and why is not known: nothing is said of it,
// and it is not looked for again and again.
func TestMailPolicyStepSaysNothingWhereThereIsNone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		domains.stepErr = &sidecarReadError{offline: true}
		records := openTestMailRecords(ctx, domains, testMailCustom)
		if step := records.GetSnapshot().Page.Step; step != nil {
			t.Fatalf("the step is %+v", step)
		}
		if count := domains.readCount("step"); count != 1 {
			t.Fatalf("it was looked for %d times", count)
		}
		time.Sleep(time.Hour)
		sidecarViewSettle()
		if count := domains.readCount("step"); count != 1 {
			t.Fatalf("within the hour it was looked for %d times", count)
		}
		// one who asks is told
		records.OpenStep()
		sidecarViewSettle()
		if step := records.GetSnapshot().Page.Step; step == nil || !step.None || step.Loading || step.Id != "" {
			t.Fatalf("asked for it is %+v", step)
		}
	})
}

// A step that was put away stays so over a read, until the page is shown again.
func TestMailPolicyStepStaysPutAway(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
		records.CloseStep()
		records.CopyStep("s1")
		records.Refresh()
		sidecarViewSettle()
		domains.checkWrites(t)
		if step := records.GetSnapshot().Page.Step; step != nil {
			t.Fatalf("put away it is %+v", step)
		}
		records.Stop()
		records.Start()
		sidecarViewSettle()
		if step := records.GetSnapshot().Page.Step; step == nil || step.Id != "s1" {
			t.Fatalf("shown again it is %+v", step)
		}
		records.CloseStep()
		records.ShowDomain("")
		records.ShowDomain(testMailCustom)
		sidecarViewSettle()
		if step := records.GetSnapshot().Page.Step; step == nil || step.Id != "s1" {
			t.Fatalf("opened again it is %+v", step)
		}
	})
}

// An approval that did not go through is spent. Another is asked for, and never
// given by itself.
func TestMailPolicyStepIsAskedForAgainAfterARefusal(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
		domains.do(func() {
			domains.writeErr = &sidecarMailRefusal{code: SidecarMailErrorRecordsChanged}
			domains.step = &sidecarDeskPolicyStep{current: "none", next: "quarantine", challenge: "s2"}
		})
		records.CopyStep("s1")
		sidecarViewSettle()
		domains.checkWrites(t, "step s1")
		snapshot := records.GetSnapshot()
		if snapshot.Task.State != SidecarMailTaskRefused || snapshot.Page.Step == nil || snapshot.Page.Step.Id != "s2" || snapshot.Page.Step.Record != "" {
			t.Fatalf("refused it is %+v and %+v", snapshot.Task, snapshot.Page.Step)
		}
	})
}

// A step is suggested only to who may approve it, and only where the person
// approves the policy themselves.
func TestMailPolicyStepIsSuggestedToWhoMayApproveIt(t *testing.T) {
	for name, change := range map[string]func(domains *testMailDomains){
		"a member":       func(domains *testMailDomains) { domains.book.people[0].role = "member" },
		"managed for me": func(domains *testMailDomains) { domains.records.domains[0].management = "managed" },
		"leaving":        func(domains *testMailDomains) { domains.records.domains[0].management = "leaving" },
	} {
		t.Run(name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
				domains := newTestMailDomains(testMailShopRecords())
				change(domains)
				records := openTestMailRecords(ctx, domains, testMailCustom)
				if step := records.GetSnapshot().Page.Step; step != nil || domains.readCount("step") != 0 {
					t.Fatalf("the step is %+v after %d looks", step, domains.readCount("step"))
				}
			})
		})
	}
}

// A read of the records ends what was reviewed before it, though it is the same.
func TestMailReviewEndsWithTheNextRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ctx context.Context) {
		domains := newTestMailDomains(testMailShopRecords())
		records := openTestMailRecords(ctx, domains, testMailCustom)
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

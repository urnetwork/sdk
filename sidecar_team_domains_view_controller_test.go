//go:build !ios_extension

package sdk

// sidecar_team_domains_view_controller_test.go -- a Team's domains over a source
// a test sets: what each role sees, what a domain's state is, and the life of an
// addition, a check and a removal.

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type testTeamDomainsSource struct {
	*testTeamSource
	written  []string
	writeErr error
	found    bool
}

func newTestTeamDomainsSource() *testTeamDomainsSource {
	self := &testTeamDomainsSource{testTeamSource: newTestTeamSource()}
	self.now.domainFacts = sidecarTeamDomainFacts{known: true, whole: true, domains: []sidecarTeamDomainFact{
		{domain: "a.example", verified: true, verifyMillis: 1000, checkMillis: 2000, records: []SidecarTeamDomainRecord{
			{UseId: SidecarTeamRecordOwnership, Type: "TXT", Name: "_urnetwork-challenge.a.example", Value: "proof"},
			{UseId: SidecarTeamRecordCertificate, Type: "CNAME", Name: "_acme-challenge.a.example", Value: "token.acme.example"},
		}},
		{domain: "b.example", verified: true, checkMillis: 5000, failMillis: 3000},
		{domain: "c.example"},
		{domain: "d.example", checkMillis: 4000, failMillis: 4000},
	}}
	return self
}

func (self *testTeamDomainsSource) write(ctx context.Context, what string) error {
	if err := self.held(ctx); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.written = append(self.written, what)
	return self.writeErr
}

func (self *testTeamDomainsSource) addDomain(ctx context.Context, domain string) error {
	return self.write(ctx, "add "+domain)
}

func (self *testTeamDomainsSource) checkDomain(ctx context.Context, domain string) (bool, error) {
	return self.found, self.write(ctx, "check "+domain)
}

func (self *testTeamDomainsSource) removeDomain(ctx context.Context, domain string) error {
	return self.write(ctx, "remove "+domain)
}

type testTeamDomainsListener func()

func (self testTeamDomainsListener) TeamDomainsChanged() {
	self()
}

type testTeamDomainsView struct {
	*SidecarTeamDomainsViewController
	source *testTeamDomainsSource
	app    *sidecarTestApp[SidecarTeamDomainsSnapshot]
}

func openTestTeamDomainsView(t *testing.T, ownerCtx context.Context, source *testTeamDomainsSource) *testTeamDomainsView {
	t.Helper()
	self := &testTeamDomainsView{source: source}
	self.SidecarTeamDomainsViewController = newSidecarTeamDomainsViewController(ownerCtx, source, &testTeamMember{}, defaultSidecarTeamDomainsSettings())
	self.app = &sidecarTestApp[SidecarTeamDomainsSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamDomainsSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(testTeamDomainsListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

// The snapshot once every action before was made.
func (self *testTeamDomainsView) settled() *SidecarTeamDomainsSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

// Each domain has one state, and a failing one says when it is dropped.
func TestSidecarTeamDomainsStates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestTeamDomainsView(t, ownerCtx, newTestTeamDomainsSource())
		snapshot := view.GetSnapshot()
		states := map[string]string{}
		for _, row := range snapshot.Domains.getAll() {
			states[row.Domain] = row.StateId
		}
		if want := map[string]string{"a.example": SidecarTeamDomainVerified, "b.example": SidecarTeamDomainFailing, "c.example": SidecarTeamDomainWaiting, "d.example": SidecarTeamDomainMissing}; !reflect.DeepEqual(states, want) {
			t.Fatalf("states %v", states)
		}
		rows := snapshot.Domains.getAll()
		if rows[0].DropMillis != 0 || rows[1].DropMillis != 3000+7*24*60*60*1000 || rows[0].Records.Len() != 2 {
			t.Fatalf("rows %+v, %+v", rows[0], rows[1])
		}
		if !snapshot.Whole || snapshot.Full || snapshot.ChangeReasonId != "" || snapshot.MaxCount != 20 {
			t.Fatalf("snapshot %+v", snapshot)
		}
	})
}

// Someone who may not read the settings sees the verified domains, and changes
// none.
func TestSidecarTeamDomainsForOtherRoles(t *testing.T) {
	for _, role := range []string{SidecarTeamRoleAdmin, SidecarTeamRoleMember} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamDomainsSource()
			source.now.standing.role = role
			source.now.domainFacts.whole = role == SidecarTeamRoleAdmin
			source.now.domainFacts.domains = source.now.domainFacts.domains[:2]
			view := openTestTeamDomainsView(t, ownerCtx, source)
			view.OpenAdd()
			view.CheckNow("a.example")
			view.OpenRemoval("a.example")
			snapshot := view.settled()
			if snapshot.ChangeReasonId != SidecarTeamNotRole || snapshot.Whole != (role == SidecarTeamRoleAdmin) || snapshot.Domains.Len() != 2 {
				t.Fatalf("%s sees %+v", role, snapshot)
			}
			if snapshot.Form != nil || snapshot.Check != nil || snapshot.Removal != nil || len(source.written) != 0 {
				t.Fatalf("%s did %v", role, source.written)
			}
		})
	}
}

// A network that is no Team has the same page: its person adds, checks and
// removes its domains.
func TestSidecarTeamDomainsOfAPersonalNetwork(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		source.now.team, source.now.tier, source.now.memberId = false, "free", ""
		source.now.standing = sidecarTeamStanding{personal: true, planRead: true, readsConfig: true}
		view := openTestTeamDomainsView(t, ownerCtx, source)
		snapshot := view.GetSnapshot()
		if snapshot.ChangeReasonId != "" || !snapshot.Whole || snapshot.Domains.Len() != 4 || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("the person sees %+v, read %+v", snapshot, snapshot.Read)
		}
		// a server without the list of them all: the zone's domains and those that were added now
		source.read(func(facts *sidecarTeamFacts) { facts.domainFacts.whole = false })
		if snapshot = view.settled(); snapshot.Whole || snapshot.Domains.Len() != 4 || snapshot.Read.State != SidecarReadContent || snapshot.Read.ErrorId != "" {
			t.Fatalf("without the whole list the person sees %+v, read %+v", snapshot, snapshot.Read)
		}
		// the list fails for a moment: what is shown stays, and the page says so
		source.read(func(facts *sidecarTeamFacts) {
			facts.unread = map[string]*sidecarTeamError{sidecarTeamViewDomains: {code: SidecarTeamErrorUnavailable}}
		})
		if snapshot = view.settled(); snapshot.Domains.Len() != 4 || snapshot.Read.ErrorId != SidecarTeamErrorUnavailable {
			t.Fatalf("after a failed read the person sees %+v, read %+v", snapshot, snapshot.Read)
		}
		source.read(func(facts *sidecarTeamFacts) { facts.unread = map[string]*sidecarTeamError{} })
		view.OpenAdd()
		form := view.settled().Form
		if form == nil {
			t.Fatal("no form for a domain")
		}
		view.SetDomain(form.Id, "mine.example")
		view.Add(form.Id)
		if snapshot = view.settled(); snapshot.Form.StateId != SidecarTeamStepDone {
			t.Fatalf("adding ends as %+v", snapshot.Form)
		}
		view.CheckNow("a.example")
		view.settled()
		view.OpenRemoval("a.example")
		view.ConfirmRemoval(view.settled().Removal.Id)
		view.settled()
		if want := []string{"add mine.example", "check a.example", "remove a.example"}; !reflect.DeepEqual(source.written, want) {
			t.Fatalf("written %v, want %v", source.written, want)
		}
	})
}

// Before a personal network's plan was read nobody is told that it is no Team:
// the read failed, and can be made again.
func TestSidecarTeamDomainsBeforeThePlanWasRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		source.now.team, source.now.tier, source.now.memberId = false, "", ""
		source.now.standing = sidecarTeamStanding{personal: true}
		source.now.domainFacts = sidecarTeamDomainFacts{}
		view := openTestTeamDomainsView(t, ownerCtx, source)
		snapshot := view.GetSnapshot()
		if snapshot.ChangeReasonId != SidecarTeamNotUnread || snapshot.Read.State == SidecarReadNotAllowed || snapshot.Read.ErrorId != SidecarTeamNotUnread {
			t.Fatalf("the person sees %+v, read %+v", snapshot, snapshot.Read)
		}
	})
}

// What is typed is held to a DNS name, as the server does.
func TestSidecarTeamDomainNames(t *testing.T) {
	settings := defaultSidecarTeamDomainsSettings()
	for typed, want := range map[string]string{
		" Mail.Example. ":                     "mail.example",
		"xn--bcher-kva.example":               "xn--bcher-kva.example",
		"":                                    "",
		"example":                             "",
		"b\u00fccher.example":                 "",
		"-a.example":                          "",
		"a-.example":                          "",
		"a..example":                          "",
		"192.0.2.1":                           "",
		"https://a.example":                   "",
		"a.example/path":                      "",
		"some one.example":                    "",
		strings.Repeat("a", 64) + ".example":  "",
		strings.Repeat("a", 63) + ".example":  strings.Repeat("a", 63) + ".example",
		strings.Repeat("a.", 120) + "example": "",
	} {
		if domain := settings.domainOf(typed); domain != want {
			t.Errorf("%q is %q, want %q", typed, domain, want)
		}
	}
}

// A domain is added once, a refusal can be sent again, and the form closes with
// the role.
func TestSidecarTeamDomainsAdd(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		source.writeErr = &sidecarTeamError{code: "refused", message: "A network holds at most 20 domains."}
		view := openTestTeamDomainsView(t, ownerCtx, source)
		view.OpenAdd()
		id := view.settled().Form.Id
		view.SetDomain(id, "example")
		view.Add(id)
		if form := view.settled().Form; form.DomainErrorId != "" || form.CanSend || len(source.written) != 0 {
			t.Fatalf("typed: %+v", form)
		}
		view.LeaveDomain(id)
		if form := view.settled().Form; form.DomainErrorId != SidecarTeamFieldInvalid {
			t.Fatalf("left: %+v", form)
		}
		view.SetDomain(id, "New.Example")
		view.Add(id)
		view.Add(id)
		if form := view.settled().Form; form.StateId != SidecarTeamStepFailed || form.ErrorMessage == "" || !form.CanSend || len(source.written) != 1 {
			t.Fatalf("refused: %+v after %v", form, source.written)
		}
		source.set(func(*testTeamSource) { source.writeErr = nil })
		view.Add(id)
		if form := view.settled().Form; form.StateId != SidecarTeamStepDone || form.Domain != "new.example" || !reflect.DeepEqual(source.written, []string{"add new.example", "add new.example"}) {
			t.Fatalf("added: %+v after %v", form, source.written)
		}
		view.CloseAdd(id)
		view.OpenAdd()
		if view.settled().Form.Domain != "" {
			t.Fatal("the last domain stayed in the form")
		}
		source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAdmin }, false)
		if form := view.settled().Form; form != nil {
			t.Fatalf("the form outlived the role: %+v", form)
		}
	})
}

// A check says whether it found the record.
func TestSidecarTeamDomainsCheck(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		view := openTestTeamDomainsView(t, ownerCtx, source)
		hold := make(chan struct{})
		source.set(func(source *testTeamSource) { source.hold = hold })
		view.CheckNow("c.example")
		view.CheckNow("d.example")
		view.CheckNow("unknown.example")
		if check := view.settled().Check; check.Domain != "c.example" || check.StateId != SidecarTeamStepSending {
			t.Fatalf("looking: %+v", check)
		}
		close(hold)
		if check := view.settled().Check; check.StateId != SidecarTeamStepDone || check.Found {
			t.Fatalf("not there: %+v", check)
		}
		source.set(func(*testTeamSource) { source.found = true })
		view.CheckNow("c.example")
		if check := view.settled().Check; !check.Found || len(source.written) != 2 || source.refreshCount != 2 {
			t.Fatalf("there: %+v after %v", check, source.written)
		}
	})
}

// A removal is confirmed for one domain, sent once, and gone with the domain.
func TestSidecarTeamDomainsRemove(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		view := openTestTeamDomainsView(t, ownerCtx, source)
		view.OpenRemoval("a.example")
		first := view.settled().Removal
		view.CancelRemoval(first.Id)
		view.ConfirmRemoval(first.Id)
		view.OpenRemoval("b.example")
		removal := view.settled().Removal
		if len(source.written) != 0 || removal.Domain != "b.example" || removal.StateId != SidecarTeamStepConfirm {
			t.Fatalf("%v: %+v", source.written, removal)
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.domainFacts.domains = facts.domainFacts.domains[:1:1]
		})
		if removal := view.settled().Removal; removal != nil {
			t.Fatalf("a domain that is gone is still asked about: %+v", removal)
		}
		view.OpenRemoval("a.example")
		id := view.settled().Removal.Id
		view.ConfirmRemoval(id)
		view.ConfirmRemoval(id)
		if removal := view.settled().Removal; removal.StateId != SidecarTeamStepDone || !reflect.DeepEqual(source.written, []string{"remove a.example"}) {
			t.Fatalf("%v: %+v", source.written, removal)
		}
	})
}

// A read that failed keeps the domains, and one that never came says why.
func TestSidecarTeamDomainsReadFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		view := openTestTeamDomainsView(t, ownerCtx, source)
		source.read(func(facts *sidecarTeamFacts) {
			facts.domainFacts = sidecarTeamDomainFacts{known: true, domains: facts.domainFacts.domains[:2]}
			facts.unread = map[string]*sidecarTeamError{sidecarTeamViewSettings: {code: SidecarTeamErrorFailed}}
		})
		snapshot := view.settled()
		if snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale == SidecarStaleNone || snapshot.Domains.Len() != 4 || !snapshot.Whole {
			t.Fatalf("after a failure: %+v, %d domains", snapshot.Read, snapshot.Domains.Len())
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.unread = map[string]*sidecarTeamError{sidecarTeamViewSettings: {code: SidecarTeamErrorRole}}
			facts.standing.role = SidecarTeamRoleMember
		})
		if snapshot = view.settled(); snapshot.Whole || snapshot.Domains.Len() != 2 {
			t.Fatalf("what only an admin sees stayed: %+v", snapshot)
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		source.now.domainFacts = sidecarTeamDomainFacts{}
		source.now.unread = map[string]*sidecarTeamError{sidecarTeamViewDns: {code: SidecarTeamErrorFailed}}
		view := openTestTeamDomainsView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadFailed {
			t.Fatalf("never read: %+v", read)
		}
		source.read(func(facts *sidecarTeamFacts) {
			facts.domainFacts, facts.unread = sidecarTeamDomainFacts{known: true}, nil
		})
		if read := view.settled().Read; read.State != SidecarReadEmpty {
			t.Fatalf("none: %+v", read)
		}
	})
}

// It opens on the Team's last read, and a burst of reads is a few calls.
func TestSidecarTeamDomainsCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		view := newSidecarTeamDomainsViewController(ownerCtx, source, &testTeamMember{}, defaultSidecarTeamDomainsSettings())
		view.Start()
		// no time passes
		synctest.Wait()
		if snapshot := view.GetSnapshot(); snapshot.Domains.Len() != 4 || source.factsCount != 1 || source.refreshCount != 0 {
			t.Fatalf("%d domains after %d looks and %d reads", snapshot.Domains.Len(), source.factsCount, source.refreshCount)
		}
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamDomainsSource()
		view := openTestTeamDomainsView(t, ownerCtx, source)
		calls := view.app.calls()
		for i := range 1000 {
			source.read(func(facts *sidecarTeamFacts) {
				facts.domainFacts.domains = []sidecarTeamDomainFact{{domain: "a.example", checkMillis: int64(i + 1)}}
			})
		}
		time.Sleep(time.Second)
		if snapshot := view.settled(); snapshot.Domains.getAll()[0].CheckMillis != 1000 {
			t.Fatalf("the last read was lost: %+v", snapshot.Domains.getAll()[0])
		}
		if burst := view.app.calls() - calls; 5 < burst {
			t.Fatalf("%d calls for 1000 reads", burst)
		}
	})
}

//go:build !ios_extension

package sdk

// sidecar_team_audit_view_controller_test.go -- the audit log over a log of any
// size that is read forward alone, as the server reads it: the newest events are
// found, older ones are read by number, and who may read it. And the webhooks'
// life.

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A log whose events are first to last, and the Team's webhooks.
type testTeamAuditSource struct {
	*testTeamSource
	first int64
	last  int64
	// when an event was, one second after the other where it is nil
	millisOf func(seq int64) int64
	// events added while a page is read, for a log that never rests
	growth     int64
	eventsErr  error
	eventReads int
	eventCount int

	decidedRows  []*SidecarTeamAuditDecidedRow
	decidedErr   error
	decidedReads int

	hooks        []SidecarTeamWebhookRow
	webhooksErr  error
	webhookReads int
	written      []string
	writeErr     error
	key          []byte
}

func newTestTeamAuditSource(first int64, last int64) *testTeamAuditSource {
	return &testTeamAuditSource{
		testTeamSource: newTestTeamSource(), first: first, last: last, key: []byte("signing key"),
		hooks: []SidecarTeamWebhookRow{{Id: "hook", Url: "https://siem.example/in", DeliveredSeq: 3}},
	}
}

func (self *testTeamAuditSource) events(ctx context.Context, after int64, count int) ([]*SidecarTeamAuditRow, bool, error) {
	if err := self.held(ctx); err != nil {
		return nil, false, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.eventReads += 1
	if self.eventsErr != nil {
		return nil, false, self.eventsErr
	}
	rows := []*SidecarTeamAuditRow{}
	seq := max(after+1, self.first)
	for ; seq <= self.last && len(rows) < count; seq += 1 {
		eventMillis := seq * 1000
		if self.millisOf != nil {
			eventMillis = self.millisOf(seq)
		}
		rows = append(rows, &SidecarTeamAuditRow{Key: sidecarTeamAuditKey(seq), Seq: seq, EventMillis: eventMillis, ActionId: "member.add", ResultId: "ok"})
	}
	self.eventCount += len(rows)
	more := seq <= self.last
	self.last += self.growth
	return rows, more, nil
}

func (self *testTeamAuditSource) decided(ctx context.Context) ([]*SidecarTeamAuditDecidedRow, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.decidedReads += 1
	return self.decidedRows, self.decidedErr
}

func (self *testTeamAuditSource) webhooks(ctx context.Context) ([]SidecarTeamWebhookRow, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.webhookReads += 1
	if self.webhooksErr != nil {
		return nil, self.webhooksErr
	}
	return append([]SidecarTeamWebhookRow{}, self.hooks...), nil
}

func (self *testTeamAuditSource) addWebhook(ctx context.Context, webhookUrl string) (*sidecarTeamSecret, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.written = append(self.written, "add "+webhookUrl)
	if self.writeErr != nil {
		return nil, self.writeErr
	}
	self.hooks = append(self.hooks, SidecarTeamWebhookRow{Id: "new", Url: webhookUrl})
	return newSidecarTeamSecret(self.key), nil
}

func (self *testTeamAuditSource) removeWebhook(ctx context.Context, id string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.written = append(self.written, "remove "+id)
	if self.writeErr == nil {
		self.hooks = nil
	}
	return self.writeErr
}

type testTeamAuditListener func()

func (self testTeamAuditListener) TeamAuditChanged() {
	self()
}

type testTeamAuditView struct {
	*SidecarTeamAuditViewController
	t      *testing.T
	source *testTeamAuditSource
	app    *sidecarTestApp[SidecarTeamAuditSnapshot]
	holder *sidecarTestHolder[SidecarTeamAuditRow]
}

func openTestTeamAuditView(t *testing.T, ownerCtx context.Context, source *testTeamAuditSource) *testTeamAuditView {
	t.Helper()
	self := &testTeamAuditView{t: t, source: source, holder: &sidecarTestHolder[SidecarTeamAuditRow]{}}
	self.SidecarTeamAuditViewController = newSidecarTeamAuditViewController(ownerCtx, source, &testTeamMember{}, defaultSidecarTeamAuditSettings())
	self.app = &sidecarTestApp[SidecarTeamAuditSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarTeamAuditSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarTeamAuditSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(testTeamAuditListener(self.app.changed))
	self.Start()
	sidecarViewSettle()
	return self
}

// The numbers the app shows, which follow one another from the first to the last.
func (self *testTeamAuditView) shows() (first int64, last int64) {
	self.t.Helper()
	sidecarViewSettle()
	rows := self.holder.rows
	if len(rows) == 0 {
		return 0, 0
	}
	for i, row := range rows {
		if row.Seq != rows[0].Seq-int64(i) {
			self.t.Fatalf("event %d is at place %d from %d", row.Seq, i, rows[0].Seq)
		}
	}
	return rows[len(rows)-1].Seq, rows[0].Seq
}

func (self *testTeamAuditView) mustShow(first int64, last int64) {
	self.t.Helper()
	if shownFirst, shownLast := self.shows(); shownFirst != first || shownLast != last {
		self.t.Fatalf("shows %d to %d, want %d to %d", shownFirst, shownLast, first, last)
	}
}

// The newest events are shown whatever the log's length, and where its oldest
// events are gone.
func TestSidecarTeamAuditOpensOnTheNewest(t *testing.T) {
	for _, test := range []struct{ first, last, shown int64 }{
		{1, 0, 0}, {1, 1, 1}, {1, 49, 49}, {1, 50, 50}, {1, 51, 50}, {1, 100, 50}, {1, 101, 50}, {1, 149, 50}, {1, 1234, 50},
		{1, 99999, 50}, {40000, 40010, 11}, {40000, 52345, 50},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view := openTestTeamAuditView(t, ownerCtx, newTestTeamAuditSource(test.first, test.last))
			if test.shown == 0 {
				if read := view.GetSnapshot().Read; read.State != SidecarReadEmpty {
					t.Fatalf("an empty log: %+v", read)
				}
				return
			}
			view.mustShow(test.last-test.shown+1, test.last)
			if snapshot := view.GetSnapshot(); snapshot.List.HasNewer || snapshot.List.HasOlder != (test.first < test.last-test.shown+1) {
				t.Fatalf("%d to %d: %+v", test.first, test.last, snapshot.List)
			}
		})
	}
}

// Older events come by number to the first that is kept, and the newest are read
// again on the way back.
func TestSidecarTeamAuditScrolls(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view := openTestTeamAuditView(t, ownerCtx, newTestTeamAuditSource(301, 700))
		for i := 0; view.GetSnapshot().List.HasOlder; i += 1 {
			if 10 < i {
				t.Fatal("the log has no end")
			}
			view.LoadOlder()
			sidecarViewSettle()
		}
		view.mustShow(301, 500)
		for view.GetSnapshot().List.HasNewer {
			view.LoadNewer()
			sidecarViewSettle()
		}
		view.mustShow(501, 700)
		view.OpenNewest()
		view.mustShow(651, 700)
	})
}

// The events shown are grouped by the person's own days, and again as the next day
// begins there.
func TestSidecarTeamAuditDays(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		days := func(view *testTeamAuditView) string {
			sidecarViewSettle()
			shown, count := []string{}, 0
			for _, day := range view.GetSnapshot().Days.getAll() {
				shown = append(shown, fmt.Sprintf("%s=%d", day.Day, day.Count))
				count += day.Count
			}
			if count != len(view.holder.rows) {
				t.Fatalf("%s of %d rows", strings.Join(shown, " "), len(view.holder.rows))
			}
			return strings.Join(shown, " ")
		}
		// the test's clock begins at midnight UTC. The events are six hours apart,
		// the newest an hour ago
		start := time.Now()
		source := newTestTeamAuditSource(1, 12)
		source.millisOf = func(seq int64) int64 { return start.Add(-time.Hour - time.Duration(12-seq)*6*time.Hour).UnixMilli() }
		view := openTestTeamAuditView(t, ownerCtx, source)
		if shown := days(view); shown != "yesterday=4 week=8" {
			t.Fatalf("in UTC: %s", shown)
		}
		// it is three hours before midnight there
		view.SetTimeZone("", -3*60*60)
		if shown := days(view); shown != "today=4 yesterday=4 week=4" {
			t.Fatalf("three hours west: %s", shown)
		}
		time.Sleep(3 * time.Hour)
		if shown := days(view); shown != "yesterday=4 week=8" {
			t.Fatalf("after midnight: %s", shown)
		}
		view.app.checkGiven()
	})
}

// New events come in at the top while the person is there, and wait while they
// read older ones.
func TestSidecarTeamAuditNewEvents(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 1000)
		view := openTestTeamAuditView(t, ownerCtx, source)
		source.set(func(*testTeamSource) { source.last = 1003 })
		source.read(nil)
		view.mustShow(951, 1003)
		// more than a page since: it is read from the newest again
		source.set(func(*testTeamSource) { source.last = 1500 })
		source.read(nil)
		sidecarViewSettle()
		if _, last := view.shows(); last != 1500 {
			t.Fatalf("shows to %d", last)
		}
		for range 5 {
			view.LoadOlder()
			sidecarViewSettle()
		}
		first, last := view.shows()
		source.set(func(*testTeamSource) { source.last = 1510 })
		source.read(nil)
		view.mustShow(first, last)
		if !view.GetSnapshot().List.HasNewer {
			t.Fatal("the new events are not told of")
		}
	})
}

// A log that grows as fast as it is read is shown all the same.
func TestSidecarTeamAuditThatNeverRests(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 10000)
		source.growth = 200
		view := openTestTeamAuditView(t, ownerCtx, source)
		if first, last := view.shows(); last < 10000 || last-first != 49 {
			t.Fatalf("shows %d to %d", first, last)
		}
		if 60 < source.eventReads {
			t.Fatalf("%d reads", source.eventReads)
		}
	})
}

// A member does not read the log, only an Owner has the webhooks, and what was
// shown goes with the role.
func TestSidecarTeamAuditForEachRole(t *testing.T) {
	for role, reads := range map[string]bool{
		SidecarTeamRoleOwner: true, SidecarTeamRoleAdmin: true, SidecarTeamRoleNetworkAdmin: true, SidecarTeamRoleItAdmin: true,
		SidecarTeamRoleBillingAdmin: true, SidecarTeamRoleAuditor: true, SidecarTeamRoleMember: false,
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamAuditSource(1, 20)
			source.now.standing.role = role
			view := openTestTeamAuditView(t, ownerCtx, source)
			snapshot := view.GetSnapshot()
			owns := role == SidecarTeamRoleOwner
			if (snapshot.Read.State == SidecarReadContent) != reads || (snapshot.Read.State == SidecarReadNotAllowed) == reads || (0 < source.eventReads) != reads {
				t.Fatalf("%s: %+v after %d reads", role, snapshot.Read, source.eventReads)
			}
			if snapshot.ShowWebhooks != owns || (snapshot.Webhooks.Len() == 1) != owns || (source.webhookReads == 1) != owns {
				t.Fatalf("%s: %d webhooks after %d reads", role, snapshot.Webhooks.Len(), source.webhookReads)
			}
			view.OpenAddWebhook()
			sidecarViewSettle()
			if (view.GetSnapshot().Change != nil) != owns {
				t.Fatalf("%s opened %+v", role, view.GetSnapshot().Change)
			}
			source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleMember }, false)
			view.mustShow(0, 0)
			if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadNotAllowed || snapshot.Webhooks.Len() != 0 || snapshot.Change != nil {
				t.Fatalf("%s left behind %+v", role, snapshot)
			}
			source.move(func(facts *sidecarTeamFacts) { facts.standing.role = SidecarTeamRoleAuditor }, false)
			view.mustShow(1, 20)
		})
	}
}

// A read that fails keeps what is shown, and one that is refused does not.
func TestSidecarTeamAuditReadFailures(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 20)
		view := openTestTeamAuditView(t, ownerCtx, source)
		source.set(func(*testTeamSource) { source.eventsErr = &sidecarTeamError{code: SidecarTeamErrorFailed} })
		source.read(nil)
		view.mustShow(1, 20)
		if read := view.GetSnapshot().Read; read.State != SidecarReadContent || read.Stale != SidecarStaleRefreshFailed {
			t.Fatalf("after a failure: %+v", read)
		}
		source.set(func(*testTeamSource) { source.eventsErr = &sidecarTeamError{code: SidecarTeamErrorRole} })
		view.Refresh()
		view.mustShow(0, 0)
		if read := view.GetSnapshot().Read; read.State != SidecarReadNotAllowed {
			t.Fatalf("after a refusal: %+v", read)
		}
	})
}

// What this device took from a shortened log is an Owner's to see, and is no part of the page where there is none.
func TestSidecarTeamAuditShowsAnOwnerWhatALogDecided(t *testing.T) {
	for _, role := range testSidecarTeamRoles {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := newTestTeamAuditSource(1, 1)
			source.now.standing.role = role
			source.decidedRows = []*SidecarTeamAuditDecidedRow{{Key: "7-aa", KindId: SidecarTeamDecidedAddDevice, Took: true, DeviceId: "a device"}}
			view := openTestTeamAuditView(t, ownerCtx, source)
			owns := role == SidecarTeamRoleOwner
			snapshot := view.GetSnapshot()
			if snapshot.ShowDecided != owns || (snapshot.Decided.Len() == 1) != owns || (source.decidedReads == 1) != owns {
				t.Fatalf("%s: %d after %d reads", role, snapshot.Decided.Len(), source.decidedReads)
			}
			if !owns {
				return
			}
			source.stateLock.Lock()
			source.decidedRows = nil
			source.stateLock.Unlock()
			view.Refresh()
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.ShowDecided || snapshot.DecidedRead.State != SidecarReadEmpty {
				t.Fatalf("none: %+v", snapshot.DecidedRead)
			}
		})
	}
}

// A webhook is added once to an address the server takes, with a key given once,
// and removed once it was confirmed.
func TestSidecarTeamAuditWebhooks(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestTeamAuditSource(1, 1)
		view := openTestTeamAuditView(t, ownerCtx, source)
		change := func() *SidecarTeamWebhookChange {
			sidecarViewSettle()
			return view.GetSnapshot().Change
		}
		view.OpenAddWebhook()
		id := change().Id
		for _, webhookUrl := range []string{"", "siem.example", "http://siem.example", "https://", "https://user@siem.example", "https://siem.example#a", "https://siem.example/" + strings.Repeat("a", 2048)} {
			view.SetWebhookUrl(id, webhookUrl)
			view.ConfirmChange(id)
			if change := change(); change.CanSend || change.UrlErrorId != "" || len(source.written) != 0 {
				t.Fatalf("%q: %+v", webhookUrl, change)
			}
		}
		view.LeaveWebhookUrl(id)
		if change := change(); change.UrlErrorId != SidecarTeamFieldInvalid {
			t.Fatalf("left: %+v", change)
		}
		view.SetWebhookUrl(id, " https://siem.example/two ")
		view.ConfirmChange(id)
		view.ConfirmChange(id)
		added := change()
		if added.StateId != SidecarTeamStepDone || added.Secret != "signing key" || !reflect.DeepEqual(source.written, []string{"add https://siem.example/two"}) {
			t.Fatalf("added: %+v after %v", added, source.written)
		}
		if view.GetSnapshot().Webhooks.Len() != 2 {
			t.Fatal("the new webhook is not listed")
		}
		view.Stop()
		if view.GetSnapshot().Change != nil || strings.Trim(string(source.key), "\x00") != "" {
			t.Fatalf("the key outlived its screen: %q", source.key)
		}
		view.Start()
		view.OpenRemoveWebhook("unknown")
		if change() != nil {
			t.Fatal("a webhook that is not listed was offered")
		}
		view.OpenRemoveWebhook("hook")
		asked := change()
		if asked.StateId != SidecarTeamStepConfirm || asked.Url != "https://siem.example/in" || !asked.CanSend {
			t.Fatalf("asked: %+v", asked)
		}
		view.ConfirmChange(asked.Id)
		view.ConfirmChange(asked.Id)
		if removed := change(); removed.StateId != SidecarTeamStepDone || !reflect.DeepEqual(source.written[1:], []string{"remove hook"}) || view.GetSnapshot().WebhooksRead.State != SidecarReadEmpty {
			t.Fatalf("removed: %+v after %v", removed, source.written)
		}
	})
}

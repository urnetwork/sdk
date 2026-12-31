//go:build !ios_extension

package sdk

// sidecar_connected_apps_view_controller_test.go -- the Connected apps page over
// sites a test sets: no address is shown that is not a site's exact one, what is
// taken back is what was shown and once, and an answer that is no yes is not
// taken for one. These are the Android app's ConnectedAppsStateTest,
// ConnectedAppsChangesTest and ConnectedAppsScreenModelTest, carried over with
// its code.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const (
	testSiteGrant  = "00000000-0000-4000-8000-000000000302"
	testSiteClient = "00000001-0002-0003-0004-000000000005"
)

// A site as the core's state has it, with what a test changes.
func testSite(host string, change func(site map[string]any)) map[string]any {
	site := map[string]any{"origin": "https://" + host, "host": host, "port": 443, "last_sign_in_ms": 1000, "accept_charge": false}
	if change != nil {
		change(site)
	}
	return site
}

func testSiteCharge(expireMillis int64, revoked bool) map[string]any {
	return map[string]any{"grant_id": testSiteGrant, "month_start": "2026-11-01", "month_byte_count": 7, "expire_ms": expireMillis, "revoked": revoked}
}

// A site that charges until expireMillis.
func testPayingSite(host string, expireMillis int64) map[string]any {
	return testSite(host, func(site map[string]any) { site["charge"] = testSiteCharge(expireMillis, false) })
}

// The person's sites. Safe for concurrent use.
type testConnectedAppsSource struct {
	t         *testing.T
	stateLock sync.Mutex
	state     map[string]any
	names     map[string]string
	namesErr  error
	nextId    int
	changed   map[int]func()

	siteReads    int
	nameReads    int
	refreshCount int
	acts         []string
	actErr       error
	acted        func(source *testConnectedAppsSource)
	delay        time.Duration
}

func newTestConnectedAppsSource(t *testing.T, sites ...map[string]any) *testConnectedAppsSource {
	source := &testConnectedAppsSource{t: t, names: map[string]string{}, changed: map[int]func(){}}
	source.show("scope", sites...)
	return source
}

func (self *testConnectedAppsSource) show(scope string, sites ...map[string]any) {
	self.state = map[string]any{"signed_in": true, "confirmation_scope": scope, "sites": append([]map[string]any{}, sites...)}
}

func (self *testConnectedAppsSource) set(change func(source *testConnectedAppsSource)) {
	told := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		change(self)
		told := []func(){}
		for _, each := range self.changed {
			told = append(told, each)
		}
		return told
	}()
	for _, each := range told {
		each()
	}
}

func (self *testConnectedAppsSource) did() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.Join(self.acts, " ")
}

func (self *testConnectedAppsSource) sites() ([]byte, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.siteReads += 1
	return []byte(sidecarTestJson(self.t, self.state)), nil
}

func (self *testConnectedAppsSource) listen(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nextId += 1
	id := self.nextId
	self.changed[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.changed, id)
	})
}

func (self *testConnectedAppsSource) refresh() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.refreshCount += 1
}

func (self *testConnectedAppsSource) deviceNames(ctx context.Context) (map[string]string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.nameReads += 1
	return self.names, self.namesErr
}

func (self *testConnectedAppsSource) act(ctx context.Context, act string) error {
	self.stateLock.Lock()
	delay := self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, act)
	if self.actErr == nil && self.acted != nil {
		self.acted(self)
	}
	return self.actErr
}

func (self *testConnectedAppsSource) revoke(ctx context.Context, scope string, grantId string) error {
	return self.act(ctx, "revoke:"+scope+":"+grantId)
}

func (self *testConnectedAppsSource) forget(ctx context.Context, scope string, origin string) error {
	return self.act(ctx, "forget:"+scope+":"+origin)
}

type testConnectedAppsViewListener func()

func (self testConnectedAppsViewListener) ConnectedAppsViewChanged() {
	self()
}

type testConnectedAppsView struct {
	*SidecarConnectedAppsViewController
	t      *testing.T
	source *testConnectedAppsSource
	member *testTeamMember
	app    *sidecarTestApp[SidecarConnectedAppsSnapshot]
	holder *sidecarTestHolder[SidecarConnectedAppRow]
}

func openTestConnectedAppsView(t *testing.T, ownerCtx context.Context, source *testConnectedAppsSource) *testConnectedAppsView {
	t.Helper()
	self := &testConnectedAppsView{t: t, source: source, member: &testTeamMember{}, holder: &sidecarTestHolder[SidecarConnectedAppRow]{}}
	self.SidecarConnectedAppsViewController = newSidecarConnectedAppsViewController(ownerCtx, source, self.member, defaultSidecarConnectedAppsViewSettings())
	self.app = &sidecarTestApp[SidecarConnectedAppsSnapshot]{
		t:         t,
		since:     self.GetSnapshotSince,
		versionOf: func(snapshot *SidecarConnectedAppsSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarConnectedAppsSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	self.AddListener(testConnectedAppsViewListener(self.app.changed))
	self.Start()
	// less than the harness's minute, so that a payment can end in a test
	time.Sleep(time.Second)
	synctest.Wait()
	return self
}

func testConnectedAppsSettle() {
	time.Sleep(time.Second)
	synctest.Wait()
}

func (self *testConnectedAppsView) row(address string) *SidecarConnectedAppRow {
	self.t.Helper()
	for _, row := range self.holder.rows {
		if row.Address == address {
			return row
		}
	}
	self.t.Fatalf("no row %s in %s", address, self.shown())
	return nil
}

// The rows as the app has them, those that may be paid with a star.
func (self *testConnectedAppsView) shown() string {
	rows := []string{}
	for _, row := range self.holder.rows {
		text := row.Address
		if row.Paying {
			text += "*"
		}
		rows = append(rows, text)
	}
	return strings.Join(rows, " ")
}

func testConnectedAppsOf(t *testing.T, sites ...map[string]any) (*sidecarConnectedAppsAnswer, error) {
	return sidecarConnectedAppsAnswerOf([]byte(sidecarTestJson(t, map[string]any{"signed_in": true, "confirmation_scope": "scope", "sites": sites})))
}

// Only the exact origin of a DNS name is a site.
func TestSidecarConnectedAppsRefusesOriginsThatAreNotExact(t *testing.T) {
	good := testSite("good.example", nil)
	port := func(host string, port int) map[string]any {
		return testSite(host, func(site map[string]any) { site["port"] = port })
	}
	origin := func(origin string) map[string]any {
		return testSite("site.example", func(site map[string]any) { site["origin"] = origin })
	}
	for _, bad := range []map[string]any{
		testSite("site\u202e.example", nil), testSite("site\x00.example", nil), testSite("site\\.example", nil), testSite("site%2e.example", nil),
		testSite("site。example", nil), testSite("site..example", nil), testSite("-site.example", nil), testSite("Site.example", nil), testSite("site.example.", nil),
		testSite("[2001:db8::1]", nil), testSite("127.0.0.1", nil), testSite("site.123", nil), testSite("", nil),
		origin("http://site.example"), origin("https://site.example:443"), origin("https://site.example:08443"), origin("https://site.example/"), origin("https://user@site.example"),
		port("site.example", 65536), port("site.example", 0), port("site.example", 8443),
		testSite("good.example", nil),
	} {
		if answer, err := testConnectedAppsOf(t, good, bad); err == nil {
			t.Fatalf("%v reads as %+v", bad, answer)
		}
	}
	answer, err := testConnectedAppsOf(t, testSite("shop.example", func(site map[string]any) {
		site["port"], site["origin"], site["client_id"] = 8443, "https://shop.example:8443", testSiteClient
	}), testSite("xn--bcher-kva.example", nil))
	if err != nil || len(answer.sites) != 2 || answer.sites[0].address != "shop.example:8443" || answer.sites[0].clientId != testSiteClient || answer.sites[1].address != "xn--bcher-kva.example" {
		t.Fatalf("read as %+v, %v", answer, err)
	}
	for _, id := range []any{"1-2-3-4-5", "00000000-0000-0000-0000-000000000000", "opaque-value", 123, nil} {
		answer, err := testConnectedAppsOf(t, testSite("shop.example", func(site map[string]any) { site["client_id"] = id }))
		if err != nil || answer.sites[0].clientId != "" {
			t.Fatalf("%v reads as %+v, %v", id, answer, err)
		}
	}
	// a device in any spelling of its id is that device
	for _, id := range []string{strings.ToUpper(testSiteClient), idDigitsOf(testSiteClient)} {
		answer, err := testConnectedAppsOf(t, testSite("shop.example", func(site map[string]any) { site["client_id"] = id }))
		if err != nil || answer.sites[0].clientId != testSiteClient {
			t.Fatalf("%v reads as %+v, %v", id, answer, err)
		}
	}
	for what, charge := range map[string]map[string]any{
		"a month's middle": {"month_start": "2026-11-02", "expire_ms": 1}, "no month": {"expire_ms": 1}, "less than nothing": {"month_start": "2026-11-01", "month_byte_count": -1},
	} {
		if answer, err := testConnectedAppsOf(t, testSite("shop.example", func(site map[string]any) { site["charge"] = charge })); err == nil {
			t.Fatalf("%s reads as %+v", what, answer)
		}
	}
}

// Each refusal of the core is its own state, and a state that says nothing yet is
// none.
func TestSidecarConnectedAppsReadStates(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestConnectedAppsSource(t, testSite("shop.example", nil))
		held := source.state
		source.state = map[string]any{"signed_in": false, "sites": []any{}}
		view := openTestConnectedAppsView(t, ownerCtx, source)
		if read := view.GetSnapshot().Read; read.State != SidecarReadLoading {
			t.Fatalf("read as %+v", read)
		}
		refused := func(code string) map[string]any {
			return map[string]any{"signed_in": false, "sites": []any{}, "unavailable": []any{map[string]any{"part": "sites", "code": code}}}
		}
		for code, id := range map[string]string{
			"credential": SidecarConnectedAppsSignedOut, "signed_out": SidecarConnectedAppsSignedOut, "wrong_network": SidecarConnectedAppsWrongNetwork,
			"wrong_member": SidecarViewNotReady, "session_changed": SidecarViewNotReady, SidecarViewNotBuilt: SidecarViewNotBuilt,
		} {
			source.set(func(source *testConnectedAppsSource) { source.state = held })
			testConnectedAppsSettle()
			source.set(func(source *testConnectedAppsSource) { source.state = refused(code) })
			testConnectedAppsSettle()
			if snapshot := view.GetSnapshot(); snapshot.Read.State != SidecarReadUnavailable || snapshot.Read.ErrorId != id || len(view.holder.rows) != 0 || snapshot.SiteCount != 0 {
				t.Fatalf("%s reads as %+v with %s", code, snapshot.Read, view.shown())
			}
		}
		source.set(func(source *testConnectedAppsSource) { source.state = held })
		testConnectedAppsSettle()
		source.set(func(source *testConnectedAppsSource) { source.state = refused("unavailable") })
		testConnectedAppsSettle()
		// an earlier answer is shown with its date, and nothing of it is taken back
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadContent || snapshot.Read.Stale != SidecarStaleRefreshFailed || snapshot.Read.UpdatedAtMillis == 0 || view.row("shop.example").CanForget {
			t.Fatalf("a failed refresh is %+v", snapshot.Read)
		}
		source.set(func(source *testConnectedAppsSource) { source.show("scope") })
		testConnectedAppsSettle()
		if read := view.GetSnapshot().Read; read.State != SidecarReadEmpty {
			t.Fatalf("no sites are %+v", read)
		}
	})
}

// The name of the device a person signed in from is one line of its row.
func TestSidecarConnectedAppsNamesADeviceOnOneLine(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestConnectedAppsSource(t, testSite("plain.example", func(site map[string]any) { site["client_id"] = testSiteClient }))
		source.names[testSiteClient] = "dana\nMay charge you\u2028laptop"
		view := openTestConnectedAppsView(t, ownerCtx, source)
		if name := view.row("plain.example").DeviceName; name != "dana May charge you laptop" {
			t.Fatalf("named %q", name)
		}
	})
}

// Those that may charge come first, by a payment that runs or by the person's
// remembered choice. What was used stays after it ended.
func TestSidecarConnectedAppsShowsWhatMayChargeFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		now := time.Now().UnixMilli()
		later, before := now+time.Hour.Milliseconds(), now-1
		source := newTestConnectedAppsSource(t,
			testSite("plain.example", func(site map[string]any) { site["client_id"] = testSiteClient }),
			testPayingSite("expired.example", before),
			testSite("revoked.example", func(site map[string]any) { site["charge"] = testSiteCharge(later, true) }),
			testPayingSite("active.example", later),
			testSite("remembered.example", func(site map[string]any) { site["accept_charge"] = true }),
			testSite("refreshing.example", func(site map[string]any) {
				site["accept_charge"], site["charge"], site["charge_refreshing"] = true, testSiteCharge(later, true), true
			}),
		)
		source.names[testSiteClient] = "dana-laptop"
		view := openTestConnectedAppsView(t, ownerCtx, source)
		if view.shown() != "active.example* remembered.example* refreshing.example plain.example expired.example revoked.example" {
			t.Fatalf("shown as %s", view.shown())
		}
		active, expired, refreshing := view.row("active.example"), view.row("expired.example"), view.row("refreshing.example")
		if !active.CanRevoke || !active.CanForget || !active.HasUsage || active.ByteCount != 7 || active.UsageYear != 2026 || active.UsageMonth != 11 {
			t.Fatalf("a payment that runs is %+v", active)
		}
		if expired.CanRevoke || !expired.HasUsage || refreshing.HasUsage || refreshing.CanRevoke || !refreshing.Refreshing || view.row("remembered.example").CanRevoke {
			t.Fatalf("ended: %+v, read again: %+v", expired, refreshing)
		}
		if snapshot := view.GetSnapshot(); snapshot.SiteCount != 6 || snapshot.PayingCount != 2 || view.row("plain.example").DeviceName != "dana-laptop" || source.nameReads != 1 {
			t.Fatalf("read as %+v after %d reads of names", snapshot, source.nameReads)
		}
		view.SetQuery("DANA")
		testConnectedAppsSettle()
		if view.shown() != "plain.example" || view.GetSnapshot().SiteCount != 6 {
			t.Fatalf("the search shows %s", view.shown())
		}
	})
}

// A payment that ends is one no more at its hour, with nobody asking.
func TestSidecarConnectedAppsAPaymentEndsAtItsHour(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		now := time.Now().UnixMilli()
		source := newTestConnectedAppsSource(t, testSite("plain.example", nil), testPayingSite("first.example", now+time.Hour.Milliseconds()), testPayingSite("second.example", now+2*time.Hour.Milliseconds()))
		view := openTestConnectedAppsView(t, ownerCtx, source)
		view.OpenSite("https://first.example")
		view.OpenChange(SidecarConnectedAppsRevoke)
		testConnectedAppsSettle()
		if view.GetSnapshot().Change == nil {
			t.Fatal("nothing to confirm")
		}
		reads, calls := source.siteReads, view.app.calls()
		time.Sleep(time.Hour)
		synctest.Wait()
		if snapshot := view.GetSnapshot(); view.shown() != "second.example* plain.example first.example" || snapshot.Change != nil || snapshot.PayingCount != 1 || source.siteReads != reads || 4 < view.app.calls()-calls {
			t.Fatalf("shown as %s after %d calls: %+v", view.shown(), view.app.calls()-calls, snapshot.Change)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if view.shown() != "plain.example first.example second.example" {
			t.Fatalf("shown as %s", view.shown())
		}
	})
}

// What is taken back is what was shown and confirmed, and once.
func TestSidecarConnectedAppsTakesBackWhatWasConfirmedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		later := time.Now().Add(time.Hour).UnixMilli()
		source := newTestConnectedAppsSource(t, testPayingSite("shop.example", later), testSite("plain.example", nil))
		view := openTestConnectedAppsView(t, ownerCtx, source)
		for act, did := range map[string]string{SidecarConnectedAppsRevoke: "revoke:scope:" + testSiteGrant, SidecarConnectedAppsForget: "forget:scope:https://shop.example"} {
			source.set(func(source *testConnectedAppsSource) { source.acts = nil })
			// a site whose page is not open is not asked about, nor anything else of one
			// that is
			view.OpenSite("https://other.example")
			view.OpenChange(act)
			view.OpenSite("https://shop.example")
			view.OpenChange("delete")
			testConnectedAppsSettle()
			if view.GetSnapshot().Change != nil {
				t.Fatal("asks about what was not shown")
			}
			view.OpenChange(act)
			testConnectedAppsSettle()
			change := view.GetSnapshot().Change
			if change == nil || change.Address != "shop.example" || change.StateId != SidecarConnectedAppsConfirm || source.did() != "" {
				t.Fatalf("%s asks %+v after %s", act, change, source.did())
			}
			// the same answer again takes nothing off the screen
			source.set(func(source *testConnectedAppsSource) {})
			testConnectedAppsSettle()
			view.ConfirmChange(change.Id)
			view.ConfirmChange(change.Id)
			testConnectedAppsSettle()
			view.ConfirmChange(change.Id)
			testConnectedAppsSettle()
			if change := view.GetSnapshot().Change; source.did() != did || change.StateId != SidecarConnectedAppsDone {
				t.Fatalf("did %s: %+v", source.did(), change)
			}
			view.CloseChange(change.Id)
			view.CloseSite()
			testConnectedAppsSettle()
			if snapshot := view.GetSnapshot(); snapshot.Change != nil || snapshot.Site != nil {
				t.Fatal("a change or a page that was closed is shown")
			}
		}
		if row := view.row("plain.example"); row.CanRevoke || !row.CanForget {
			t.Fatalf("a site that charges nothing is %+v", row)
		}
	})
}

// Another sign-in, or another answer, is not what was confirmed.
func TestSidecarConnectedAppsDropsAConfirmationOfSomethingElse(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		later := time.Now().Add(time.Hour).UnixMilli()
		site := testPayingSite("shop.example", later)
		source := newTestConnectedAppsSource(t, site)
		view := openTestConnectedAppsView(t, ownerCtx, source)
		view.OpenSite("https://shop.example")
		open := func() *SidecarConnectedAppsChange {
			view.OpenChange(SidecarConnectedAppsRevoke)
			testConnectedAppsSettle()
			return view.GetSnapshot().Change
		}
		change := open()
		source.set(func(source *testConnectedAppsSource) { source.show("another", site) })
		testConnectedAppsSettle()
		view.ConfirmChange(change.Id)
		testConnectedAppsSettle()
		if view.GetSnapshot().Change != nil || source.did() != "" {
			t.Fatalf("did %s", source.did())
		}
		// it was changed, and the word of it has not come yet
		change = open()
		source.show("another", testSite("shop.example", nil))
		view.Refresh()
		view.ConfirmChange(change.Id)
		testConnectedAppsSettle()
		if view.GetSnapshot().Change != nil || source.did() != "" {
			t.Fatalf("did %s", source.did())
		}
		// a state that is not whole has no scope to act in
		source.set(func(source *testConnectedAppsSource) {
			source.show("", site)
			source.state["unavailable"] = []any{map[string]any{"part": "grants", "code": "offline"}}
		})
		testConnectedAppsSettle()
		if view.GetSnapshot().Site.CanRevoke || open() != nil {
			t.Fatal("a part of an answer can be changed")
		}
	})
}

// A site's page follows the site, whatever the search shows, and has nothing of one
// that is not listed any more. What a site uses while the person is asked does not
// close the question.
func TestSidecarConnectedAppsSitePage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		site := testPayingSite("shop.example", time.Now().Add(time.Hour).UnixMilli())
		source := newTestConnectedAppsSource(t, site, testSite("plain.example", nil))
		view := openTestConnectedAppsView(t, ownerCtx, source)
		view.OpenSite("https://shop.example")
		view.SetQuery("plain")
		testConnectedAppsSettle()
		snapshot := view.GetSnapshot()
		if view.shown() != "plain.example" || snapshot.SiteKey != "https://shop.example" || snapshot.Site == nil || !snapshot.Site.Paying || !snapshot.Site.CanRevoke {
			t.Fatalf("shows %s and the page of %+v", view.shown(), snapshot.Site)
		}
		view.OpenChange(SidecarConnectedAppsRevoke)
		testConnectedAppsSettle()
		source.set(func(source *testConnectedAppsSource) { site["charge"].(map[string]any)["month_byte_count"] = 4096 })
		testConnectedAppsSettle()
		if snapshot := view.GetSnapshot(); snapshot.Change == nil || snapshot.Site.ByteCount != 4096 {
			t.Fatalf("after more was used: %+v of %+v", snapshot.Change, snapshot.Site)
		}
		source.set(func(source *testConnectedAppsSource) { source.show("scope", testSite("plain.example", nil)) })
		testConnectedAppsSettle()
		if snapshot := view.GetSnapshot(); snapshot.Site != nil || snapshot.SiteKey != "https://shop.example" || snapshot.Change != nil {
			t.Fatalf("a site that has gone is %+v", snapshot.Site)
		}
		view.app.checkGiven()
	})
}

// An outcome that is not a yes is said to be unconfirmed, read again, and never
// sent again.
func TestSidecarConnectedAppsNeverRepeatsAChange(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestConnectedAppsSource(t, testPayingSite("shop.example", time.Now().Add(time.Hour).UnixMilli()))
		source.actErr = errors.New("unknown_grant")
		view := openTestConnectedAppsView(t, ownerCtx, source)
		view.OpenSite("https://shop.example")
		view.OpenChange(SidecarConnectedAppsRevoke)
		testConnectedAppsSettle()
		view.ConfirmChange(view.GetSnapshot().Change.Id)
		testConnectedAppsSettle()
		if change := view.GetSnapshot().Change; change.StateId != SidecarConnectedAppsUnconfirmed || strings.Count(source.did(), "revoke") != 1 || source.refreshCount != 1 {
			t.Fatalf("did %s and read %d times: %+v", source.did(), source.refreshCount, change)
		}
		view.Refresh()
		testConnectedAppsSettle()
		if strings.Count(source.did(), "revoke") != 1 {
			t.Fatalf("did %s", source.did())
		}
	})
}

// Someone else is signed in when the answer comes: nothing of the one before is
// shown.
func TestSidecarConnectedAppsEndsWithThePerson(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestConnectedAppsSource(t, testPayingSite("shop.example", time.Now().Add(time.Hour).UnixMilli()))
		source.delay = 10 * time.Second
		view := openTestConnectedAppsView(t, ownerCtx, source)
		view.OpenSite("https://shop.example")
		view.OpenChange(SidecarConnectedAppsForget)
		testConnectedAppsSettle()
		view.ConfirmChange(view.GetSnapshot().Change.Id)
		testConnectedAppsSettle()
		view.member.leave()
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		if snapshot.Read.State != SidecarReadUnavailable || snapshot.Change != nil || len(view.holder.rows) != 0 {
			t.Fatalf("after the sign-out: %+v with %d rows", snapshot, len(view.holder.rows))
		}
		view.Close()
		sidecarViewSettle()
		if len(source.changed) != 0 {
			t.Fatal("still listens once closed")
		}
		view.app.checkGiven()
	})
}

// The person signs out while a change is being made. Its answer finds nothing to
// read again.
func TestSidecarConnectedAppsAnswersAfterTheSignOut(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestConnectedAppsSource(t, testPayingSite("shop.example", time.Now().Add(time.Hour).UnixMilli()))
		view := openTestConnectedAppsView(t, ownerCtx, source)
		view.member.leave()
		done := false
		view.do(func() {
			view.readSites()
			done = true
		})
		testConnectedAppsSettle()
		if !done || view.GetSnapshot().Read.State != SidecarReadUnavailable {
			t.Fatal("the read after the sign-out did not end")
		}
	})
}

// One read before the first rows and one for the names of all devices, which
// shows the rows held again with the page after them, no more rows held than the
// window, and a burst as a few calls.
func TestSidecarConnectedAppsCost(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		sites := []map[string]any{}
		for i := range 1000 {
			sites = append(sites, testSite(fmt.Sprintf("site-%04d.example", i), func(site map[string]any) {
				site["client_id"] = fmt.Sprintf("00000001-0002-0003-0004-%012d", 1+i%20)
			}))
		}
		source := newTestConnectedAppsSource(t, sites...)
		view := openTestConnectedAppsView(t, ownerCtx, source)
		snapshot, byteCount := view.app.lastSnapshot()
		if source.siteReads != 1 || source.nameReads != 1 || snapshot.List.Count != 100 || snapshot.SiteCount != 1000 || snapshot.SizeId != SidecarSizeLarge {
			t.Fatalf("%d reads and %d of names for %+v", source.siteReads, source.nameReads, snapshot.List)
		}
		t.Logf("a page of %d sites crosses as %d B", snapshot.List.Count, byteCount)
		for snapshot := view.GetSnapshot(); snapshot.List.HasOlder; snapshot = view.GetSnapshot() {
			view.LoadMore()
			testConnectedAppsSettle()
		}
		if source.siteReads != 1 || len(view.holder.rows) != 200 {
			t.Fatalf("%d reads to the end, %d rows held", source.siteReads, len(view.holder.rows))
		}
		calls := view.app.calls()
		for i := range 1000 {
			source.set(func(source *testConnectedAppsSource) { sites[999]["last_sign_in_ms"] = 2000 + i })
		}
		testConnectedAppsSettle()
		if burst := view.app.calls() - calls; 8 < burst || view.row("site-0999.example").SignedInMillis != 2999 {
			t.Fatalf("%d calls for a burst", burst)
		}
		if last, _ := view.app.lastSnapshot(); last.Rows.Len() != 1 {
			t.Fatalf("%d rows cross for one", last.Rows.Len())
		}
	})
}

// The core's own answers read here, so that a field renamed there fails here.
func TestSidecarConnectedAppsReadsTheCoresState(t *testing.T) {
	encoded, err := json.Marshal(map[string]any{"signed_in": true, "confirmation_scope": "scope", "sites": []any{testPayingSite("shop.example", 5)}})
	if err != nil {
		t.Fatal(err)
	}
	answer, err := sidecarConnectedAppsAnswerOf(encoded)
	if err != nil || answer.scope != "scope" || len(answer.sites) != 1 || answer.sites[0].grantId != testSiteGrant || answer.sites[0].expireMillis != 5 {
		t.Fatalf("read as %+v, %v", answer, err)
	}
}

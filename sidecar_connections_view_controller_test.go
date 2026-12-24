//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Connected services over connections that stand in, with what Android's
// ConnectionServicesScreenModelTest held.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testConnectionsSource struct {
	stateLock sync.Mutex
	held      []*sidecarConnection
	err       error
	listed    []*SidecarConnectService
	noBrowser bool
	acts      []string
	// how the next act ends, after a second, or when the person comes back
	ended    *sidecarConnectionEnd
	endedErr error
	person   chan struct{}
	planErr  error
	then     func()
	// opens the page of a sign-in that has one, nil for a source with none
	open func() bool
}

func (self *testConnectionsSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testConnectionsSource) connections(ctx context.Context) (connections []*sidecarConnection, err error) {
	if err := sidecarViewWait(ctx, 100*time.Millisecond); err != nil {
		return nil, err
	}
	self.set(func() { connections, err = slices.Clone(self.held), self.err })
	return
}

func (self *testConnectionsSource) services(ctx context.Context) (services []*SidecarConnectService, err error) {
	self.set(func() { services = slices.Clone(self.listed) })
	return
}

func (self *testConnectionsSource) connects() (connects bool) {
	self.set(func() { connects = !self.noBrowser })
	return
}

func (self *testConnectionsSource) end(ctx context.Context, act string) (ended *sidecarConnectionEnd, err error) {
	var person chan struct{}
	self.set(func() {
		self.acts = append(self.acts, act)
		person = self.person
	})
	if person != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-person:
		}
	} else if err := sidecarViewWait(ctx, time.Second); err != nil {
		return nil, err
	}
	self.set(func() {
		ended, err = self.ended, self.endedErr
		if self.then != nil {
			self.then()
		}
	})
	return
}

func (self *testConnectionsSource) signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	var open func() bool
	self.set(func() { open = self.open })
	if open != nil {
		ask.paged(open, open())
	}
	return self.end(ctx, strings.TrimSpace(fmt.Sprintf("%s %s%s %s", ask.actId, ask.serviceId, ask.key, strings.Join(ask.featureIds, " "))))
}

func (self *testConnectionsSource) plan(ctx context.Context, row *SidecarConnectionRow) (plan *sidecarConnectionPlan, err error) {
	self.set(func() {
		err = self.planErr
		plan = &sidecarConnectionPlan{key: row.Key, calendarNames: []string{"Work"}, calendarIds: []string{"1"}}
	})
	return
}

func (self *testConnectionsSource) disconnect(ctx context.Context, plan *sidecarConnectionPlan, anyway bool) (*sidecarConnectionEnd, error) {
	return self.end(ctx, fmt.Sprintf("disconnect %s %t", plan.key, anyway))
}

func testConnectService(id string, featureIds ...string) *SidecarConnectService {
	service := &SidecarConnectService{Id: id, Name: strings.ToUpper(id), Features: NewSidecarConnectionFeatureList(), DisclosureId: "connect:" + id}
	for _, featureId := range featureIds {
		service.Features.Add(&SidecarConnectionFeature{Id: featureId, Words: "read " + featureId})
	}
	return service
}

func testConnection(key string, serviceId string, stateId string, features ...SidecarConnectionFeature) *sidecarConnection {
	return &sidecarConnection{
		row:      SidecarConnectionRow{Key: key, Label: key, ServiceId: serviceId, AccountName: "sam", StateId: stateId},
		features: features,
	}
}

type testConnectionsPage struct {
	*SidecarConnectionsViewController
	source *testConnectionsSource
	member *testShownMember
	app    *sidecarTestApp[SidecarConnectionsSnapshot]
	rows   sidecarTestHolder[SidecarConnectionRow]
}

func (self *testConnectionsPage) ConnectionsViewChanged() {
	self.app.changed()
}

func (self *testConnectionsPage) settled() *SidecarConnectionsSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

func testConnectionsPageShown(t *testing.T, test func(t *testing.T, page *testConnectionsPage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testConnectionsPage{
			source: &testConnectionsSource{
				held: []*sidecarConnection{
					testConnection("mail", "one", "active", SidecarConnectionFeature{Id: "mail", On: true}),
					testConnection("desk", "one", "active", SidecarConnectionFeature{Id: "files"}),
					testConnection("old", "two", "rejected", SidecarConnectionFeature{Id: "notes"}),
				},
				listed: []*SidecarConnectService{testConnectService("one", "files", "mail"), testConnectService("two", "notes")},
				ended:  &sidecarConnectionEnd{},
			},
			member: &testShownMember{},
		}
		page.SidecarConnectionsViewController = newSidecarConnectionsViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		page.app = &sidecarTestApp[SidecarConnectionsSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarConnectionsSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarConnectionsSnapshot) {
				page.rows.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
				if snapshot.Read.State == SidecarReadContent && len(page.rows.rows) == 0 {
					t.Error("the page was shown as read before its rows were in")
				}
			},
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func (self *testConnectionsPage) row(t *testing.T, key string) *SidecarConnectionRow {
	t.Helper()
	i := slices.IndexFunc(self.rows.rows, func(row *SidecarConnectionRow) bool { return row.Key == key })
	if i < 0 {
		t.Fatalf("no row %s", key)
	}
	return self.rows.rows[i]
}

// A row says what it may be used for in the service's words, what could be
// added, and what is left to do for it to work here.
func TestSidecarConnectionsRows(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		connect.AssertEqual(t, page.app.read().Services.Len(), 2)
		mail := page.row(t, "mail")
		connect.AssertEqual(t, mail.ServiceName, "ONE")
		connect.AssertEqual(t, mail.StateId, SidecarConnectionActive)
		connect.AssertEqual(t, *mail.Features.Get(0), SidecarConnectionFeature{Id: "mail", Words: "read mail", On: true})
		connect.AssertEqual(t, *mail.Features.Get(1), SidecarConnectionFeature{Id: "files", Words: "read files", CanAdd: true})
		connect.AssertEqual(t, page.row(t, "desk").StateId, SidecarConnectionElsewhere)
		connect.AssertEqual(t, page.row(t, "desk").Features.Len(), 1)
		connect.AssertEqual(t, page.row(t, "old").StateId, SidecarConnectionRejected)
	})
}

// Nothing is chosen ahead, and a sign-in begins only with a choice.
func TestSidecarConnectionsConnect(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.ChooseService("three")
		page.Connect("one")
		connect.AssertEqual(t, page.settled().Service == nil, true)
		page.ChooseService("one")
		connect.AssertEqual(t, page.settled().Service.Features.Get(0).On, false)
		page.Connect("one")
		page.SetFeatureOn("notes", true)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.SetFeatureOn("mail", true)
		page.SetFeatureOn("files", true)
		page.SetFeatureOn("mail", false)
		page.source.ended = &sidecarConnectionEnd{featuresOff: true}
		page.Connect("one")
		page.Connect("one")
		synctest.Wait()
		snapshot := page.app.read()
		connect.AssertEqual(t, snapshot.ActId, SidecarConnectionActConnect)
		connect.AssertEqual(t, snapshot.Service.Features.Get(0).On, true)
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"new one files"})
		connect.AssertEqual(t, snapshot.NoticeId, SidecarConnectionNoticeFeaturesOff)
		connect.AssertEqual(t, snapshot.NoticeName, "ONE")
		connect.AssertEqual(t, snapshot.Service == nil, true)
	})
}

// A disclosure that was not acknowledged stops the sign-in before it begins,
// which goes on as it was asked.
func TestSidecarConnectionsDisclosure(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.source.ended = &sidecarConnectionEnd{refusalId: SidecarConnectionErrorDisclosure, disclosureId: "connect:one"}
		page.ContinueSignIn()
		page.ChooseService("one")
		page.SetFeatureOn("mail", true)
		page.Connect("one")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.DisclosureId, "connect:one")
		connect.AssertEqual(t, snapshot.NoticeId, "")
		page.source.ended = &sidecarConnectionEnd{}
		page.ContinueSignIn()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.DisclosureId, "")
		connect.AssertEqual(t, snapshot.NoticeId, SidecarConnectionNoticeConnected)
		connect.AssertEqual(t, page.source.acts, []string{"new one mail", "new one mail"})

		page.source.ended = &sidecarConnectionEnd{refusalId: SidecarConnectionErrorDisclosure, disclosureId: "connect:one"}
		page.UseHere("desk")
		page.settled()
		page.CancelSignIn()
		page.ContinueSignIn()
		connect.AssertEqual(t, page.settled().DisclosureId, "")
		connect.AssertEqual(t, len(page.source.acts), 3)
	})
}

// The browser hides the page on a phone: the sign-in goes on, and its end shows
// when the page is back. Leaving it is no error.
func TestSidecarConnectionsSignInOutlivesThePage(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.source.person = make(chan struct{})
		page.Reconnect("mail")
		page.Reconnect("old")
		page.settled()
		page.Stop()
		sidecarViewSettle()
		page.source.person <- struct{}{}
		sidecarViewSettle()
		page.Start()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.NoticeId, SidecarConnectionNoticeConnected)
		connect.AssertEqual(t, snapshot.NoticeName, "old")
		connect.AssertEqual(t, page.source.acts, []string{"reconnect old"})

		page.AddFeature("mail", "mail")
		page.AddFeature("mail", "files")
		connect.AssertEqual(t, page.settled().ActKey, "mail")
		page.CancelSignIn()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.ActId, "")
		connect.AssertEqual(t, snapshot.NoticeId, "")
		connect.AssertEqual(t, page.source.acts[1], "add_feature mail files")

		page.source.ended = &sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined}
		page.UseHere("desk")
		page.settled()
		page.source.person <- struct{}{}
		connect.AssertEqual(t, page.settled().NoticeId, "")
	})
}

// The page of a sign-in through ur can be opened again while it runs, as the same
// sign-in, and never after it ended.
func TestSidecarConnectionsOpenThePageAgain(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		opened, opens := 0, false
		page.source.person = make(chan struct{})
		page.source.open = func() (ok bool) {
			page.source.set(func() {
				opened += 1
				ok = opens
			})
			return
		}
		openedCount := func() (count int) {
			page.source.set(func() { count = opened })
			return
		}
		page.OpenSignInPageAgain()
		connect.AssertEqual(t, openedCount(), 0)
		page.UseHere("desk")
		connect.AssertEqual(t, page.settled().SignInPageId, SidecarSignInPageNotOpened)
		page.source.set(func() { opens = true })
		page.OpenSignInPageAgain()
		connect.AssertEqual(t, page.settled().SignInPageId, SidecarSignInPageOpened)
		connect.AssertEqual(t, openedCount(), 2)
		connect.AssertEqual(t, len(page.source.acts), 1)
		page.source.person <- struct{}{}
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarConnectionNoticeConnected)
		page.OpenSignInPageAgain()
		page.settled()
		connect.AssertEqual(t, openedCount(), 2)

		// each end has an id of its own, and leaves no page to open
		page.source.ended = &sidecarConnectionEnd{refusalId: SidecarConnectionErrorReplaced}
		page.UseHere("desk")
		page.settled()
		page.source.person <- struct{}{}
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NoticeErrorId, SidecarConnectionErrorReplaced)
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
		page.UseHere("desk")
		page.settled()
		page.CancelSignIn()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.SignInPageId, SidecarSignInPageNone)
		connect.AssertEqual(t, snapshot.NoticeId, "")
	})
}

func TestSidecarConnectionsWithoutABrowser(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.source.set(func() { page.source.noBrowser = true })
		page.Refresh()
		connect.AssertEqual(t, page.settled().CanConnect, false)
		page.UseHere("desk")
		connect.AssertEqual(t, page.settled().NoticeErrorId, SidecarConnectionErrorNoBrowser)
		connect.AssertEqual(t, len(page.source.acts), 0)
	})
}

// What goes with a connection is shown before it is ended, and what was shown
// is what is ended.
func TestSidecarConnectionsDisconnect(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.source.planErr = errors.New("no answer")
		page.AskDisconnect("mail")
		connect.AssertEqual(t, page.settled().Ending.Failed, true)
		page.Disconnect(0, false)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.source.set(func() { page.source.planErr = nil })
		page.AskDisconnect("mail")
		ending := page.settled().Ending
		connect.AssertEqual(t, ending.CalendarNames.getAll(), []string{"Work"})
		page.KeepConnection()
		page.Disconnect(ending.Version, false)
		connect.AssertEqual(t, page.settled().Ending == nil, true)
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.AskDisconnect("mail")
		ending = page.settled().Ending
		page.Disconnect(ending.Version-1, false)
		page.Disconnect(ending.Version, true)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)
		page.source.set(func() {
			page.source.ended = &sidecarConnectionEnd{refusalId: SidecarConnectionErrorNotRevoked, providerPageUrl: "https://one.example/apps"}
			page.source.held = page.source.held[1:]
		})
		page.Disconnect(ending.Version, false)
		page.Disconnect(ending.Version, false)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Ending.NotRevoked, true)
		connect.AssertEqual(t, snapshot.PageUrl, "https://one.example/apps")
		connect.AssertEqual(t, len(page.rows.rows), 2)

		page.source.set(func() { page.source.ended = &sidecarConnectionEnd{providerPageUrl: "https://one.example/apps"} })
		page.Disconnect(snapshot.Ending.Version, true)
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"disconnect mail false", "disconnect mail true"})
		connect.AssertEqual(t, snapshot.Ending == nil, true)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarConnectionNoticeDisconnected)
		connect.AssertEqual(t, snapshot.NoticeName, "mail")
	})
}

func TestSidecarConnectionsReadsAndLeaves(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.source.set(func() { page.source.err = errors.New("no answer") })
		page.Refresh()
		connect.AssertEqual(t, page.settled().Read.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, len(page.rows.rows), 3)
		page.source.set(func() { page.source.err, page.source.held = nil, nil })
		page.Refresh()
		connect.AssertEqual(t, page.settled().Read.State, SidecarReadEmpty)

		page.ChooseService("one")
		page.SetFeatureOn("mail", true)
		page.member.left.Store(true)
		page.Connect("one")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Services.Len(), 0)
		connect.AssertEqual(t, len(page.source.acts), 0)
	})
}

// 2,000 connections are given a window at a time, and a change of one as one
// row.
func TestSidecarConnectionsViewPerf(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		held := func(stateId string) []*sidecarConnection {
			connections := []*sidecarConnection{}
			for i := range 2000 {
				connections = append(connections, testConnection(fmt.Sprintf("c%04d", i), "one", "active", SidecarConnectionFeature{Id: "mail", On: true}))
				connections[i].row.ConnectedAtMillis = int64(i + 1)
			}
			connections[1].row.StateId = stateId
			return connections
		}
		page.source.set(func() { page.source.held = held("active") })
		page.Refresh()
		page.settled()
		testWindowGrown(func() int { return len(page.rows.rows) }, func() {
			page.Refresh()
			page.settled()
		})
		connect.AssertEqual(t, len(page.rows.rows), defaultSidecarListSettings().RowLimit)
		added := page.rows.addedRowCount
		page.source.set(func() { page.source.held = held("rejected") })
		page.Refresh()
		page.settled()
		connect.AssertEqual(t, page.rows.addedRowCount-added, 1)
	})
}

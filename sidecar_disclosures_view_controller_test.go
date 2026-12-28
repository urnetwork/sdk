//go:build !ios_extension && (!js || sidecar_page)

package sdk

// Disclosures over reads that stand in, ported from Android's
// PersonalDisclosuresModelTest and NetworkDisclosuresModelTest.

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
)

type testDisclosuresSource struct {
	stateLock  sync.Mutex
	changed    func()
	person     []*sidecarDisclosureItem
	personErr  error
	network    []*sidecarDisclosureItem
	networkErr error
	readCount  int
	// each act as it was named, with the read it went through
	acts   []string
	ackErr error
	// an acknowledgment is in the next read
	saves bool
}

func (self *testDisclosuresSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testDisclosuresSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
}

func (self *testDisclosuresSource) read(ctx context.Context, groupId string) (*sidecarDisclosureRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	items, err := self.person, self.personErr
	if groupId == SidecarDisclosureGroupNetwork {
		items, err = self.network, self.networkErr
	} else {
		self.readCount += 1
	}
	if err != nil {
		return nil, err
	}
	read := &sidecarDisclosureRead{proof: fmt.Sprintf("read %d", self.readCount)}
	for _, item := range items {
		copied, text := *item, *item.text
		copied.text = &text
		read.items = append(read.items, &copied)
	}
	return read, nil
}

func (self *testDisclosuresSource) opened(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) error {
	self.set(func() {
		self.acts = append(self.acts, fmt.Sprintf("open %s v%d", text.Id, text.TextVersion))
		self.item(self.person, text.Id).text.Changed = false
	})
	return nil
}

func (self *testDisclosuresSource) acknowledge(ctx context.Context, read *sidecarDisclosureRead, text *SidecarDisclosureText) (err error) {
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return err
	}
	self.set(func() {
		self.acts = append(self.acts, fmt.Sprintf("ack %s %s v%d.%d %s", read.items[0].groupId, text.Id, text.TextVersion, text.TextRevision, text.Locale))
		err = self.ackErr
		if self.saves {
			items := self.person
			if read.items[0].groupId == SidecarDisclosureGroupNetwork {
				items = self.network
			}
			item := self.item(items, text.Id)
			item.standingId = SidecarDisclosureAcknowledged
			item.canAcknowledge = false
		}
	})
	return
}

func (self *testDisclosuresSource) item(items []*sidecarDisclosureItem, id string) *sidecarDisclosureItem {
	for _, item := range items {
		if item.text.Id == id {
			return item
		}
	}
	return nil
}

func testDisclosure(groupId string, id string, standingId string) *sidecarDisclosureItem {
	return &sidecarDisclosureItem{
		groupId: groupId,
		text: &SidecarDisclosureText{
			Id: id, TextVersion: 3, TextRevision: 1, Locale: "de", Summary: "what " + id + " sees",
			Exposed: NewStringList(), Private: NewStringList(), AsksText: "asks before use",
		},
		standingId:     standingId,
		canAcknowledge: standingId == SidecarDisclosureNeeded || standingId == SidecarDisclosureEarlier,
	}
}

type testDisclosures struct {
	*SidecarDisclosuresViewController
	source *testDisclosuresSource
	member *testShownMember
	app    *sidecarTestApp[SidecarDisclosuresSnapshot]
	holder sidecarTestHolder[SidecarDisclosureRow]
}

func (self *testDisclosures) DisclosuresViewChanged() {
	self.app.changed()
}

func (self *testDisclosures) settled() *SidecarDisclosuresSnapshot {
	sidecarViewSettle()
	return self.app.read()
}

func (self *testDisclosures) keys() []string {
	keys := []string{}
	for _, row := range self.holder.rows {
		keys = append(keys, row.Key+" "+row.StandingId)
	}
	return keys
}

func testDisclosuresShown(t *testing.T, set func(source *testDisclosuresSource), test func(t *testing.T, page *testDisclosures)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testDisclosures{
			source: &testDisclosuresSource{
				person: []*sidecarDisclosureItem{
					testDisclosure(SidecarDisclosureGroupPerson, "inference:ap", SidecarDisclosureNeeded),
					testDisclosure(SidecarDisclosureGroupPerson, "inference:local", SidecarDisclosureAsksNothing),
				},
				network: []*sidecarDisclosureItem{
					testDisclosure(SidecarDisclosureGroupNetwork, "inference:ap", SidecarDisclosureEarlier),
				},
				saves: true,
			},
			member: &testShownMember{},
		}
		page.source.person[0].text.Changed = true
		if set != nil {
			set(page.source)
		}
		page.SidecarDisclosuresViewController = newSidecarDisclosuresViewController(ownerCtx, page.member, page.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
		page.app = &sidecarTestApp[SidecarDisclosuresSnapshot]{
			t:         t,
			since:     page.GetSnapshotSince,
			versionOf: func(snapshot *SidecarDisclosuresSnapshot) int64 { return snapshot.Version },
			apply: func(snapshot *SidecarDisclosuresSnapshot) {
				page.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
			},
		}
		page.AddListener(page)
		page.Start()
		page.settled()
		test(t, page)
		page.app.checkGiven()
	})
}

func TestSidecarDisclosuresAcknowledges(t *testing.T) {
	testDisclosuresShown(t, nil, func(t *testing.T, page *testDisclosures) {
		connect.AssertEqual(t, page.keys(), []string{"person/inference:ap needed", "person/inference:local asks_nothing", "network/inference:ap earlier"})
		connect.AssertEqual(t, page.holder.rows[0].Changed, true)
		// nothing is acknowledged before its text is shown
		page.Acknowledge(0)
		page.Acknowledge(1)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 0)

		page.OpenDisclosure("inference:ap")
		detail := page.settled().Detail
		connect.AssertEqual(t, detail.CanAcknowledge, true)
		connect.AssertEqual(t, detail.Text.Changed, false)
		connect.AssertEqual(t, page.holder.rows[0].Changed, false)
		page.Acknowledge(detail.Version)
		page.Acknowledge(detail.Version)
		synctest.Wait()
		connect.AssertEqual(t, page.app.read().Detail.Acknowledging, true)
		snapshot := page.settled()
		connect.AssertEqual(t, page.source.acts, []string{"open inference:ap v3", "ack person inference:ap v3.1 de"})
		connect.AssertEqual(t, snapshot.Detail.StandingId, SidecarDisclosureAcknowledged)
		connect.AssertEqual(t, snapshot.Detail.CanAcknowledge, false)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarDisclosuresNoticeNone)

		// the network's is its own act
		page.Open("network/inference:ap")
		page.Acknowledge(page.settled().Detail.Version)
		snapshot = page.settled()
		connect.AssertEqual(t, page.source.acts[2:], []string{"ack network inference:ap v3.1 de"})
		connect.AssertEqual(t, page.keys()[2], "network/inference:ap acknowledged")
		page.CloseDetail()
		connect.AssertEqual(t, page.settled().Detail == nil, true)
	})
}

// A screen that names a disclosure opens it in one go: it comes with the first read, once, and not after the person went on.
func TestSidecarDisclosuresOpensTheOneNamedBeforeItIsRead(t *testing.T) {
	testDisclosuresShown(t, nil, func(t *testing.T, shown *testDisclosures) {
		for _, closes := range []bool{false, true} {
			page := newSidecarDisclosuresViewController(t.Context(), shown.member, shown.source, defaultSidecarViewSettings(), defaultSidecarListSettings())
			page.OpenDisclosure("inference:local")
			if closes {
				page.CloseDetail()
			}
			page.Start()
			sidecarViewSettle()
			detail := page.GetSnapshot().Detail
			if closes {
				connect.AssertEqual(t, detail == nil, true)
			} else {
				connect.AssertEqual(t, detail.Text.Id, "inference:local")
				page.CloseDetail()
				page.Refresh()
				sidecarViewSettle()
				connect.AssertEqual(t, page.GetSnapshot().Detail == nil, true)
			}
			page.Close()
		}
	})
}

// The words change while they are open: the new ones show, and a tap under the
// old ones acknowledges nothing.
func TestSidecarDisclosuresATapNamesTheTextShown(t *testing.T) {
	testDisclosuresShown(t, nil, func(t *testing.T, page *testDisclosures) {
		page.Open("person/inference:ap")
		detail := page.settled().Detail
		page.source.set(func() {
			page.source.person[0].text.TextVersion = 4
			page.source.person[0].text.Summary = "it sees more"
		})
		page.source.changed()
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Detail.Text.Summary, "it sees more")
		connect.AssertEqual(t, snapshot.NoticeId, SidecarDisclosuresNoticeChanged)
		page.Acknowledge(detail.Version)
		page.settled()
		connect.AssertEqual(t, len(page.source.acts), 1)
		page.Acknowledge(snapshot.Detail.Version)
		page.settled()
		connect.AssertEqual(t, page.source.acts[1], "ack person inference:ap v4.1 de")

		// a disclosure the policy no longer has closes
		page.source.set(func() { page.source.person = page.source.person[1:] })
		page.source.changed()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.Detail == nil, true)
		connect.AssertEqual(t, snapshot.NoticeId, SidecarDisclosuresNoticeChanged)
		page.DismissNotice()
		connect.AssertEqual(t, page.settled().NoticeId, SidecarDisclosuresNoticeNone)
	})
}

func TestSidecarDisclosuresOutcomes(t *testing.T) {
	for _, test := range []struct {
		name     string
		err      error
		saves    bool
		noticeId string
	}{
		{"the text changed", &sidecarReadError{id: sidecarDisclosureChangedId}, false, SidecarDisclosuresNoticeChanged},
		{"not on this device", &sidecarReadError{id: SidecarDisclosuresNoticeRefused}, false, SidecarDisclosuresNoticeRefused},
		{"no answer", errors.New("the connection went"), false, SidecarDisclosuresNoticeCheck},
		// read again, it is seen to be saved
		{"no answer to one that was saved", errors.New("the connection went"), true, SidecarDisclosuresNoticeNone},
	} {
		t.Run(test.name, func(t *testing.T) {
			testDisclosuresShown(t, func(source *testDisclosuresSource) {
				source.ackErr, source.saves = test.err, test.saves
			}, func(t *testing.T, page *testDisclosures) {
				page.Open("network/inference:ap")
				page.Acknowledge(page.settled().Detail.Version)
				snapshot := page.settled()
				connect.AssertEqual(t, snapshot.NoticeId, test.noticeId)
				connect.AssertEqual(t, snapshot.Detail.Acknowledging, false)
				// it is never sent again by itself
				time.Sleep(time.Minute)
				page.settled()
				connect.AssertEqual(t, len(page.source.acts), 1)
			})
		})
	}
}

// The network's group is not shown to one who may not give it, and one that
// could not be read is not one that is empty.
func TestSidecarDisclosuresNetworkGroup(t *testing.T) {
	testDisclosuresShown(t, func(source *testDisclosuresSource) {
		source.networkErr = &sidecarReadError{state: SidecarReadNotAllowed}
	}, func(t *testing.T, page *testDisclosures) {
		snapshot := page.app.read()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.NetworkRead.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, len(page.holder.rows), 2)

		page.source.set(func() { page.source.networkErr = nil })
		page.Refresh()
		connect.AssertEqual(t, page.settled().NetworkRead.State, SidecarReadContent)
		connect.AssertEqual(t, len(page.holder.rows), 3)

		page.source.set(func() { page.source.networkErr = errors.New("no answer") })
		page.Refresh()
		snapshot = page.settled()
		connect.AssertEqual(t, snapshot.NetworkRead.State, SidecarReadContent)
		connect.AssertEqual(t, snapshot.NetworkRead.Stale, SidecarStaleRefreshFailed)
		connect.AssertEqual(t, len(page.holder.rows), 3)

		page.source.set(func() { page.source.networkErr = &sidecarReadError{state: SidecarReadNotAllowed} })
		page.Refresh()
		page.settled()
		connect.AssertEqual(t, len(page.holder.rows), 2)
	})
}

func TestSidecarDisclosuresLeavesWithTheMember(t *testing.T) {
	testDisclosuresShown(t, nil, func(t *testing.T, page *testDisclosures) {
		page.Open("person/inference:ap")
		version := page.settled().Detail.Version
		actCount := len(page.source.acts)
		page.member.left.Store(true)
		page.Acknowledge(version)
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadNotAllowed)
		connect.AssertEqual(t, snapshot.Detail == nil, true)
		connect.AssertEqual(t, len(page.holder.rows), 0)
		connect.AssertEqual(t, len(page.source.acts), actCount)
	})
}

// A burst of the policy's changes is a few reads, one that changed nothing tells
// the app nothing, and one row's change is one row.
func TestSidecarDisclosuresViewPerf(t *testing.T) {
	testDisclosuresShown(t, func(source *testDisclosuresSource) {
		for i := range 300 {
			source.person = append(source.person, testDisclosure(SidecarDisclosureGroupPerson, fmt.Sprintf("inference:model-%d", i), SidecarDisclosureNeeded))
		}
	}, func(t *testing.T, page *testDisclosures) {
		connect.AssertEqual(t, len(page.holder.rows), defaultSidecarListSettings().PageRowCount)
		testWindowGrown(func() int { return len(page.holder.rows) }, func() {
			page.source.changed()
			page.settled()
		})
		readCount, callCount, rowCount := page.source.readCount, page.app.calls(), page.holder.addedRowCount
		for range 1000 {
			page.source.changed()
			time.Sleep(time.Millisecond)
		}
		page.settled()
		if count := page.source.readCount - readCount; 8 < count {
			t.Errorf("1,000 changes in a second were read %d times", count)
		}
		connect.AssertEqual(t, page.app.calls(), callCount)
		connect.AssertEqual(t, page.holder.addedRowCount, rowCount)

		page.source.set(func() { page.source.person[5].standingId = SidecarDisclosureAcknowledged })
		page.source.changed()
		page.settled()
		connect.AssertEqual(t, page.holder.addedRowCount, rowCount+1)
	})
}

//go:build !ios_extension && !js

package sdk

import (
	"context"
	"errors"
	"maps"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The person's answers as one vault keeps them for all of their devices.
type testCalendarOfferSource struct {
	stateLock sync.Mutex
	idAnswers map[string]string
	readErr   error
	answerErr error
	left      bool
	acts      []string
	follows   map[int]func()
	next      int
	// closed once the answers read, nil for at once
	reads chan struct{}
}

func (self *testCalendarOfferSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testCalendarOfferSource) answers(ctx context.Context) (map[string]string, error) {
	if self.reads != nil {
		select {
		case <-self.reads:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return maps.Clone(self.idAnswers), self.readErr
}

func (self *testCalendarOfferSource) answer(ctx context.Context, id string, answer string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.acts = append(self.acts, answer)
	if self.answerErr != nil {
		return self.answerErr
	}
	self.idAnswers[id] = answer
	return nil
}

func (self *testCalendarOfferSource) follow(changed func()) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.next += 1
	id := self.next
	self.follows[id] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.follows, id)
	})
}

func (self *testCalendarOfferSource) change(change func(source *testCalendarOfferSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testCalendarOfferSource) tell() {
	self.stateLock.Lock()
	follows := []func(){}
	for _, follow := range self.follows {
		follows = append(follows, follow)
	}
	self.stateLock.Unlock()
	for _, follow := range follows {
		follow()
	}
}

func testCalendarOfferResult() *sidecar.CalendarWriteResult {
	return &sidecar.CalendarWriteResult{
		Kind: "calendar_write", Tool: sidecar.CalendarToolAdd,
		Events: []*sidecar.CalendarEventAnswer{
			{Index: 0, State: sidecar.CalendarStateFailed, Code: sidecar.CalendarCodeNoLink},
			{Index: 1, State: sidecar.CalendarStateFailed, Code: sidecar.CalendarCodeNoLink},
		},
		Proposals: []*sidecar.CalendarProposal{
			{Index: 0, Title: "Planning\u202egnp.exe", Start: "2026-12-29T23:30:00+01:00", End: "2026-12-30T00:30:00+01:00", Zone: "Europe/Berlin", Location: "Room 2",
				Description: "Bring the numbers", Recurrence: "FREQ=WEEKLY;COUNT=3", Reminders: []int{15}, Attendees: []string{"a@example.com"}},
			{Index: 1, Title: "Holiday", Start: "2026-12-30", End: "2027-01-02", AllDay: true},
		},
	}
}

func openTestCalendarOffer(t *testing.T, ownerCtx context.Context, source *testCalendarOfferSource) *SidecarCalendarOfferViewController {
	t.Helper()
	if source.idAnswers == nil {
		source.idAnswers = map[string]string{}
	}
	source.follows = map[int]func(){}
	offer := sidecarCalendarOfferTextOf(sidecarTestThreadRunId, "c1", testCalendarOfferResult())
	if offer == "" {
		t.Fatal("the call offers no event")
	}
	vc := newSidecarCalendarOfferViewController(ownerCtx, source, offer, func() time.Time { return time.Unix(1798000000, 0) }, defaultSidecarViewSettings())
	vc.SetTimeZone("", 9*60*60)
	vc.Start()
	return vc
}

// The card has both events in the person's own zone, one that is there all day by its days, with the agent's words as
// plain text. Add gives one event at a time to the calendar app, and what the app saw becomes the answer.
func TestCalendarOfferAddsAnEvent(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testCalendarOfferSource{reads: make(chan struct{})}
		vc := openTestCalendarOffer(t, ownerCtx, source)
		defer vc.Close()
		// the zone is set
		synctest.Wait()
		// before an answer is read, the events are there and Add works
		first := vc.GetSnapshot().Events.Get(0)
		connect.AssertEqual(t, true, first.CanAdd)
		connect.AssertEqual(t, false, strings.Contains(first.Title, "\u202e"))
		connect.AssertEqual(t, "2026-12-30", first.Day)
		connect.AssertEqual(t, "2026-12-30", first.LastDay)
		connect.AssertEqual(t, time.Date(2026, 12, 29, 22, 30, 0, 0, time.UTC).UnixMilli(), first.StartMillis)
		connect.AssertEqual(t, "a@example.com", first.People.Get(0))
		connect.AssertEqual(t, "weekly", first.RepeatEvery)
		connect.AssertEqual(t, 3, first.RepeatCount)
		connect.AssertEqual(t, true, first.FitsSheet)
		second := vc.GetSnapshot().Events.Get(1)
		connect.AssertEqual(t, true, second.AllDay)
		connect.AssertEqual(t, "2026-12-30", second.Day)
		connect.AssertEqual(t, "2027-01-01", second.LastDay)
		connect.AssertEqual(t, int64(0), second.StartMillis)
		connect.AssertEqual(t, false, second.Repeats)
		close(source.reads)
		// the person travels: an event's day moves with the clock, a whole day stays
		vc.SetTimeZone("Europe/Berlin", 60*60)
		sidecarViewSettle()
		connect.AssertEqual(t, "2026-12-29", vc.GetSnapshot().Events.Get(0).Day)
		connect.AssertEqual(t, "2026-12-30", vc.GetSnapshot().Events.Get(0).LastDay)
		connect.AssertEqual(t, "2026-12-30", vc.GetSnapshot().Events.Get(1).Day)
		vc.SetTimeZone("", 9*60*60)
		sidecarViewSettle()

		vc.Add(first.Id)
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, first.Id, snapshot.File.EventId)
		connect.AssertEqual(t, true, strings.Contains(snapshot.File.Content, "SUMMARY:Planning"))
		connect.AssertEqual(t, false, strings.Contains(snapshot.File.Content, "ATTENDEE"))
		connect.AssertEqual(t, false, snapshot.Events.Get(1).CanAdd)
		vc.Add(second.Id)
		// the other event's isn't open
		vc.FileSaved(second.Id)
		sidecarViewSettle()
		connect.AssertEqual(t, int64(1), vc.GetSnapshot().File.Number)
		vc.FileOpened(first.Id)
		sidecarViewSettle()
		snapshot = vc.GetSnapshot()
		connect.AssertEqual(t, true, snapshot.File == nil)
		connect.AssertEqual(t, SidecarCalendarOfferOpened, snapshot.Events.Get(0).StateId)
		connect.AssertEqual(t, true, snapshot.Events.Get(0).CanAdd)
		connect.AssertEqual(t, false, snapshot.Events.Get(0).CanDecline)

		// closed without saving: nothing is said of it
		vc.Add(second.Id)
		vc.FileClosed(second.Id)
		vc.Add(second.Id)
		vc.FileNotOpened(second.Id)
		sidecarViewSettle()
		connect.AssertEqual(t, SidecarCalendarOfferErrorNotOpened, vc.GetSnapshot().Events.Get(1).ErrorId)
		vc.Add(second.Id)
		vc.FileSaved(second.Id)
		sidecarViewSettle()
		event := vc.GetSnapshot().Events.Get(1)
		connect.AssertEqual(t, SidecarCalendarOfferAdded, event.StateId)
		connect.AssertEqual(t, false, event.CanAdd || event.CanDecline || event.CanUndo)
		connect.AssertEqual(t, "", event.ErrorId)
		connect.AssertEqual(t, "opened added", strings.Join(source.acts, " "))
	})
}

// No is kept and can be taken back, here and from another device. One that can't be kept is taken back with why.
func TestCalendarOfferNoIsTakenBack(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testCalendarOfferSource{}
		vc := openTestCalendarOffer(t, ownerCtx, source)
		defer vc.Close()
		sidecarViewSettle()
		id := vc.GetSnapshot().Events.Get(0).Id
		vc.Decline(id)
		sidecarViewSettle()
		event := vc.GetSnapshot().Events.Get(0)
		connect.AssertEqual(t, SidecarCalendarOfferDeclined, event.StateId)
		connect.AssertEqual(t, true, event.CanUndo)
		connect.AssertEqual(t, false, event.CanAdd)
		vc.Undo(id)
		sidecarViewSettle()
		connect.AssertEqual(t, SidecarCalendarOfferOpen, vc.GetSnapshot().Events.Get(0).StateId)

		source.change(func(source *testCalendarOfferSource) { source.answerErr = errors.New("the vault is full") })
		vc.Decline(id)
		sidecarViewSettle()
		event = vc.GetSnapshot().Events.Get(0)
		connect.AssertEqual(t, SidecarCalendarOfferOpen, event.StateId)
		connect.AssertEqual(t, SidecarCalendarOfferErrorFailed, event.ErrorId)

		// the person says no on another device
		source.change(func(source *testCalendarOfferSource) { source.idAnswers[id] = sidecar.CalendarOfferDeclined })
		source.tell()
		sidecarViewSettle()
		connect.AssertEqual(t, SidecarCalendarOfferDeclined, vc.GetSnapshot().Events.Get(0).StateId)
	})
}

// Where the vault is closed the events can still be added, but there is no No that nobody would keep. Another member who
// signs in sees none of them.
func TestCalendarOfferWithoutItsVault(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testCalendarOfferSource{readErr: &sidecarReadError{state: SidecarReadLocked, cause: sidecar.ErrCalendarOfferUnavailable}}
		vc := openTestCalendarOffer(t, ownerCtx, source)
		defer vc.Close()
		sidecarViewSettle()
		snapshot := vc.GetSnapshot()
		connect.AssertEqual(t, SidecarReadLocked, snapshot.Read.State)
		connect.AssertEqual(t, true, snapshot.Events.Get(0).CanAdd)
		connect.AssertEqual(t, false, snapshot.Events.Get(0).CanDecline)
		source.change(func(source *testCalendarOfferSource) { source.left = true })
		vc.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, 0, vc.GetSnapshot().Events.Len())
	})
}

// The thread's row carries what the card opens with, and a text that is none opens an empty card.
func TestCalendarOfferComesFromTheThreadsRow(t *testing.T) {
	tool := testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, testCalendarOfferResult())
	if tool.CalendarNotAdded == nil || tool.CalendarNotAdded.Offer == "" {
		t.Fatal("the row opens no card")
	}
	offers := sidecarCalendarOffersOfText(tool.CalendarNotAdded.Offer)
	connect.AssertEqual(t, 2, len(offers))
	runId, err := sidecar.ParseId(sidecarTestThreadRunId)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, sidecar.CalendarOffersOf(runId, "c1", testCalendarOfferResult())[0].Uid, offers[0].Uid)
	for _, text := range []string{"", "{", `{"run":"x"}`, "null"} {
		connect.AssertEqual(t, 0, len(sidecarCalendarOffersOfText(text)))
	}
}

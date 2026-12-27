//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_calendar_offer_view_controller.go -- the card of the events that an agent
// proposed and no linked calendar took (DESIGN-COMPUTE §23.11): each with Add and No.
//
// ur writes nothing into a calendar here. Add gives the app one event, which it opens in
// the device's own calendar app or event sheet, and the person saves it there. The app
// then says what it saw: the sheet saved it, the file was opened, or nothing opened it.
// The answer is kept in the person's vault, so the card says the same on every device.
//
// The events' words are the agent's: plain text, never markup or links to open.

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/urnetwork/sidecar"
)

// What became of a proposed event.
const (
	// the person has not answered
	SidecarCalendarOfferOpen = "open"
	// it was given to a calendar app that doesn't say whether it is saved
	SidecarCalendarOfferOpened = "opened"
	// the device's event sheet saved it
	SidecarCalendarOfferAdded = "added"
	// the person said no
	SidecarCalendarOfferDeclined = "declined"
)

// Why an event's last act came to nothing, beside SidecarStaleOffline.
const (
	// no app on this device opens an .ics file
	SidecarCalendarOfferErrorNotOpened = "not_opened"
	// the answer could not be kept
	SidecarCalendarOfferErrorFailed = "failed"
)

type SidecarCalendarOfferChangeListener interface {
	CalendarOfferChanged()
}

// One proposed event. Immutable.
type SidecarCalendarOfferEvent struct {
	Id string `json:"id"`
	// a SidecarCalendarOffer* state
	StateId string `json:"state_id"`
	Title   string `json:"title"`
	Place   string `json:"place"`
	Notes   string `json:"notes"`
	// its first and last day, as "2026-12-29", in the person's zone unless it is AllDay
	Day     string `json:"day"`
	LastDay string `json:"last_day"`
	AllDay  bool   `json:"all_day"`
	// 0 for whole days
	StartMillis int64 `json:"start_millis"`
	EndMillis   int64 `json:"end_millis"`
	// the zone that it is set in, such as "Europe/Berlin", "" for whole days
	TimeZone string `json:"zone"`
	// whom the agent named. Neither the sheet nor the file invites them: the card says so
	People *StringList `json:"people"`
	// a reminder each, in minutes before the start
	RemindMinutes *Int64List `json:"remind_minutes"`

	Repeats bool `json:"repeats"`
	// for Android's insert intent, the whole rule as RFC 5545 writes it
	RepeatRule string `json:"repeat_rule"`
	// for an event sheet that takes parts: "daily", "weekly", "monthly" or "yearly", every
	// so many of them, so many times or until then, 0 for neither
	RepeatEvery       string `json:"repeat_every"`
	RepeatInterval    int    `json:"repeat_interval"`
	RepeatCount       int    `json:"repeat_count"`
	RepeatUntilMillis int64  `json:"repeat_until_millis"`
	// the parts above say the whole event. Where they don't, a sheet that takes only parts
	// would lose some: the app opens the file
	FitsSheet bool `json:"fits_sheet"`

	// offer Add, or for one that was opened Open again; No; and the way back from No
	CanAdd     bool `json:"can_add"`
	CanDecline bool `json:"can_decline"`
	CanUndo    bool `json:"can_undo"`
	// why the last act on it came to nothing: a SidecarCalendarOfferError* value or
	// SidecarStaleOffline, "" for none
	ErrorId string `json:"error_id"`
}

type SidecarCalendarOfferEventList struct {
	exportedList[*SidecarCalendarOfferEvent]
}

func NewSidecarCalendarOfferEventList() *SidecarCalendarOfferEventList {
	return &SidecarCalendarOfferEventList{
		exportedList: *newExportedList[*SidecarCalendarOfferEvent](),
	}
}

// The event that the app opens now. Immutable.
type SidecarCalendarOfferFile struct {
	// another one for each Add: the app opens each number once
	Number  int64  `json:"number"`
	EventId string `json:"event_id"`
	Name    string `json:"name"`
	// an .ics file's text, in UTF-8
	Content string `json:"content"`
}

// The card as it is now. Immutable.
type SidecarCalendarOfferSnapshot struct {
	Version int64 `json:"version"`
	// of the answers. The events are there from the start, whatever it says
	Read   *SidecarReadState              `json:"read"`
	Events *SidecarCalendarOfferEventList `json:"events"`
	// what Add gave the app to open, nil for nothing. It stays until the app says
	// FileSaved, FileOpened, FileClosed or FileNotOpened
	File *SidecarCalendarOfferFile `json:"file"`
}

type sidecarCalendarOfferState struct {
	read sidecarRead
	zone sidecarZone
	// by the event's id, a core's answer each. Replaced whole, never changed
	idAnswers map[string]string
	idErrors  map[string]string
	file      *SidecarCalendarOfferFile
	fileCount int64
}

// The person's answers, wherever they are kept.
type sidecarCalendarOfferSource interface {
	sidecarViewMember
	// by the event's id
	answers(ctx context.Context) (map[string]string, error)
	// "" takes the answer back
	answer(ctx context.Context, id string, answer string) error
	follow(changed func()) Sub
}

type SidecarCalendarOfferViewController struct {
	*sidecarView[sidecarCalendarOfferState]
	source sidecarCalendarOfferSource
	offers []*sidecar.CalendarOffer
	now    func() time.Time

	// the goroutine's own
	reader *sidecarReader[sidecarCalendarOfferState, map[string]string]
	pace   sidecarViewPace
	sends  sidecarViewSends
}

// What a thread's row carries for its card.
type sidecarCalendarOfferText struct {
	RunId  string                       `json:"run"`
	CallId string                       `json:"call"`
	Result *sidecar.CalendarWriteResult `json:"result"`
}

// "" where the call left no event that the person could add.
func sidecarCalendarOfferTextOf(runId string, callId string, result *sidecar.CalendarWriteResult) string {
	id, err := sidecar.ParseId(runId)
	if err != nil || len(sidecar.CalendarOffersOf(id, callId, result)) == 0 {
		return ""
	}
	text, err := json.Marshal(&sidecarCalendarOfferText{RunId: runId, CallId: callId, Result: result})
	if err != nil {
		return ""
	}
	return string(text)
}

func sidecarCalendarOffersOfText(text string) []*sidecar.CalendarOffer {
	offer := &sidecarCalendarOfferText{}
	if err := json.Unmarshal([]byte(text), offer); err != nil {
		return nil
	}
	runId, err := sidecar.ParseId(offer.RunId)
	if err != nil {
		return nil
	}
	return sidecar.CalendarOffersOf(runId, offer.CallId, offer.Result)
}

// Opens the card of a thread's row, by its CalendarNotAdded.Offer. The app keeps it while
// the row is on the screen.
func (self *Sidecar) OpenCalendarOfferViewController(api *Api, offer string) *SidecarCalendarOfferViewController {
	return newSidecarCalendarOfferViewController(self.ctx, newSidecarCalendarOfferSource(self, api), offer, time.Now, defaultSidecarViewSettings())
}

func newSidecarCalendarOfferViewController(
	ownerCtx context.Context,
	source sidecarCalendarOfferSource,
	offer string,
	now func() time.Time,
	settings *sidecarViewSettings,
) *SidecarCalendarOfferViewController {
	self := &SidecarCalendarOfferViewController{source: source, offers: sidecarCalendarOffersOfText(offer), now: now}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarCalendarOfferState{}, sidecarViewHooks[sidecarCalendarOfferState]{
		member: source,
		left: func(state *sidecarCalendarOfferState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.pace, source.follow, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		forget: func(state *sidecarCalendarOfferState) {
			state.file = nil
		},
	})
	self.reader = &sidecarReader[sidecarCalendarOfferState, map[string]string]{
		view:   self.sidecarView,
		readOf: func(state *sidecarCalendarOfferState) *sidecarRead { return &state.read },
		read:   source.answers,
		set: func(state *sidecarCalendarOfferState, idAnswers map[string]string) bool {
			state.idAnswers = idAnswers
			return false
		},
	}
	return self
}

func (self *SidecarCalendarOfferViewController) AddListener(listener SidecarCalendarOfferChangeListener) Sub {
	return self.listen(listener.CalendarOfferChanged)
}

func (self *SidecarCalendarOfferViewController) GetSnapshot() *SidecarCalendarOfferSnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarCalendarOfferViewController) GetSnapshotSince(version int64) *SidecarCalendarOfferSnapshot {
	state, nowVersion, _ := self.since(version)
	snapshot := &SidecarCalendarOfferSnapshot{Version: nowVersion, Read: state.read.snapshot(), Events: NewSidecarCalendarOfferEventList(), File: state.file}
	if state.read.hidden == SidecarReadNotAllowed {
		// another person is signed in now
		return snapshot
	}
	for _, offer := range self.offers {
		snapshot.Events.Add(self.eventOf(state, offer))
	}
	return snapshot
}

func (self *sidecarCalendarOfferState) stateOf(id string) string {
	switch self.idAnswers[id] {
	case sidecar.CalendarOfferOpened:
		return SidecarCalendarOfferOpened
	case sidecar.CalendarOfferAdded:
		return SidecarCalendarOfferAdded
	case sidecar.CalendarOfferDeclined:
		return SidecarCalendarOfferDeclined
	}
	return SidecarCalendarOfferOpen
}

// One event is opened at a time.
func (self *sidecarCalendarOfferState) canAdd(id string) bool {
	stateId := self.stateOf(id)
	return self.read.hidden != SidecarReadNotAllowed && self.file == nil && (stateId == SidecarCalendarOfferOpen || stateId == SidecarCalendarOfferOpened)
}

func (self *sidecarCalendarOfferState) canDecline(id string) bool {
	return self.read.hidden == "" && (self.file == nil || self.file.EventId != id) && self.stateOf(id) == SidecarCalendarOfferOpen
}

func (self *sidecarCalendarOfferState) canUndo(id string) bool {
	return self.read.hidden == "" && self.stateOf(id) == SidecarCalendarOfferDeclined
}

func (self *SidecarCalendarOfferViewController) eventOf(state *sidecarCalendarOfferState, offer *sidecar.CalendarOffer) *SidecarCalendarOfferEvent {
	proposal, repeat := offer.Proposal(), offer.Repeat()
	start, end := offer.Times()
	event := &SidecarCalendarOfferEvent{
		Id: offer.Uid, StateId: state.stateOf(offer.Uid), Title: sidecarThreadWords(proposal.Title), Place: sidecarShownText(proposal.Location),
		Notes: sidecarShownText(proposal.Description), AllDay: proposal.AllDay, TimeZone: proposal.Zone, People: NewStringList(), RemindMinutes: NewInt64List(),
		FitsSheet: true, CanAdd: state.canAdd(offer.Uid), CanDecline: state.canDecline(offer.Uid), CanUndo: state.canUndo(offer.Uid), ErrorId: state.idErrors[offer.Uid],
	}
	if !event.AllDay {
		event.StartMillis, event.EndMillis = start.UnixMilli(), end.UnixMilli()
		start, end = state.zone.at(event.StartMillis), state.zone.at(event.EndMillis)
	}
	event.Day, event.LastDay = start.Format(sidecarCalendarDayLayout), start.Format(sidecarCalendarDayLayout)
	if start.Before(end) {
		// the end is the first moment after it
		event.LastDay = end.Add(-time.Nanosecond).Format(sidecarCalendarDayLayout)
	}
	for _, person := range proposal.Attendees {
		event.People.Add(sidecarThreadWords(person))
	}
	for _, minutes := range proposal.Reminders {
		event.RemindMinutes.Add(int64(minutes))
	}
	if repeat != nil {
		event.Repeats, event.RepeatRule, event.RepeatEvery, event.FitsSheet = true, repeat.Rule, repeat.Every, repeat.Simple
		event.RepeatInterval, event.RepeatCount = repeat.Interval, repeat.Count
		if !repeat.Until.IsZero() {
			event.RepeatUntilMillis = repeat.Until.UnixMilli()
		}
	} else if proposal.Recurrence != "" {
		event.Repeats, event.FitsSheet = true, false
	}
	return event
}

// The person's time zone, by its IANA name and its offset from UTC now, which
// counts where the name is not known. Set it before Start, and as it changes: Day and
// LastDay are in UTC until then.
func (self *SidecarCalendarOfferViewController) SetTimeZone(name string, offsetSeconds int) {
	zone := sidecarZoneOf(name, offsetSeconds)
	self.do(func() {
		before := self.current().zone
		if before.name == zone.name && before.offsetSeconds == zone.offsetSeconds {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarCalendarOfferState) {
			state.zone = zone
		})
	})
}

// Reads the answers again: the person's pull or Retry.
func (self *SidecarCalendarOfferViewController) Refresh() {
	self.do(func() {
		if !self.stopped {
			self.reader.ask(true)
		}
	})
}

// Add, or Open again: File then holds what the app opens.
func (self *SidecarCalendarOfferViewController) Add(eventId string) {
	self.do(func() {
		if self.stopped || !self.current().canAdd(eventId) {
			return
		}
		for _, offer := range self.offers {
			if offer.Uid != eventId {
				continue
			}
			content, err := offer.Ics(self.now())
			sidecarViewSet(self.sidecarView, func(state *sidecarCalendarOfferState) {
				if err != nil {
					state.setError(eventId, SidecarCalendarOfferErrorFailed)
					return
				}
				state.setError(eventId, "")
				state.fileCount += 1
				state.file = &SidecarCalendarOfferFile{Number: state.fileCount, EventId: eventId, Name: "event.ics", Content: string(content)}
			})
		}
	})
}

// The device's event sheet saved the event.
func (self *SidecarCalendarOfferViewController) FileSaved(eventId string) {
	self.fileEnded(eventId, "", sidecar.CalendarOfferAdded)
}

// Another app has it, or the browser saved the file: whether the person keeps the event
// there isn't known.
func (self *SidecarCalendarOfferViewController) FileOpened(eventId string) {
	self.fileEnded(eventId, "", sidecar.CalendarOfferOpened)
}

// The person closed the event sheet without saving.
func (self *SidecarCalendarOfferViewController) FileClosed(eventId string) {
	self.fileEnded(eventId, "", "")
}

// Nothing on this device opens it.
func (self *SidecarCalendarOfferViewController) FileNotOpened(eventId string) {
	self.fileEnded(eventId, SidecarCalendarOfferErrorNotOpened, "")
}

func (self *SidecarCalendarOfferViewController) fileEnded(eventId string, errorId string, answer string) {
	self.do(func() {
		if file := self.current().file; file == nil || file.EventId != eventId {
			return
		}
		sidecarViewSet(self.sidecarView, func(state *sidecarCalendarOfferState) {
			state.file = nil
			state.setError(eventId, errorId)
		})
		if answer != "" {
			self.send(eventId, answer)
		}
	})
}

// No: the person doesn't want the event.
func (self *SidecarCalendarOfferViewController) Decline(eventId string) {
	self.do(func() {
		if self.current().canDecline(eventId) {
			self.send(eventId, sidecar.CalendarOfferDeclined)
		}
	})
}

// Takes No back.
func (self *SidecarCalendarOfferViewController) Undo(eventId string) {
	self.do(func() {
		if self.current().canUndo(eventId) {
			self.send(eventId, "")
		}
	})
}

// Shows the answer at once and keeps it. One that isn't kept is taken back, with why.
func (self *SidecarCalendarOfferViewController) send(eventId string, answer string) {
	before := self.current().idAnswers[eventId]
	sidecarViewSet(self.sidecarView, func(state *sidecarCalendarOfferState) {
		state.setAnswer(eventId, answer)
		state.setError(eventId, "")
	})
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, self.source.answer(ctx, eventId, answer)
	}, func(_ bool, err error) {
		if err != nil {
			sidecarViewSet(self.sidecarView, func(state *sidecarCalendarOfferState) {
				if state.idAnswers[eventId] == answer {
					state.setAnswer(eventId, before)
				}
				errorId := SidecarCalendarOfferErrorFailed
				if sidecarIsOffline(err) {
					errorId = SidecarStaleOffline
				}
				state.setError(eventId, errorId)
			})
		}
		if !self.stopped {
			self.reader.ask(false)
		}
	})
}

func (self *sidecarCalendarOfferState) setAnswer(id string, answer string) {
	self.idAnswers = sidecarCalendarOfferSet(self.idAnswers, id, answer)
}

func (self *sidecarCalendarOfferState) setError(id string, errorId string) {
	self.idErrors = sidecarCalendarOfferSet(self.idErrors, id, errorId)
}

// A copy with id's text, or without it for "".
func sidecarCalendarOfferSet(idTexts map[string]string, id string, text string) map[string]string {
	next := maps.Clone(idTexts)
	if next == nil {
		next = map[string]string{}
	}
	if text == "" {
		delete(next, id)
	} else {
		next[id] = text
	}
	return next
}

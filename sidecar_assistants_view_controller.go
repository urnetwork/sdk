//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_assistants_view_controller.go -- Settings > Agents > Assistants: the assistants outside URnetwork, such as Claude
// and ChatGPT, that use the person's network through a computer of theirs (owner decisions 1593, 1596 and 1597).
//
// Four parts, in this order: this computer's own switch and address, the person's other computers that serve, their cloud
// computers, which any of their devices turns on (sidecar_assistants_cloud.go), and the assistants that are let in, on
// whichever computer. A phone, a tablet and a browser approve and remove, and never serve: Here.RefusalId says so. The yes to
// an assistant is a request like any other, under Approvals.
//
// An assistant is a row of the lasting approvals (SidecarStandingKindAssistant), with that page's outcomes. Its name and
// its site are the assistant's own words: draw them as text, and never as checked.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"
)

// How this computer stands (SidecarAssistantsHere.StateId). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// this device can't serve: RefusalId
	SidecarAssistantsCantServe = "cant_serve"
	// it serves nobody. The person can turn it on
	SidecarAssistantsOff = "off"
	// it is on, and its address isn't up: it is being set up, or this computer has no connection
	SidecarAssistantsConnecting = "connecting"
	// it is on. New assistants are refused until the person chooses Connect an assistant
	SidecarAssistantsOn = "on"
	// it is on and takes new assistants' requests until WindowEndMillis
	SidecarAssistantsTaking = "taking"
	// what this computer kept about its assistants can't be read, so it serves nobody. Turning it on starts anew, and every
	// assistant connects again
	SidecarAssistantsUnread = "unread"
)

// Why this device can't serve (SidecarAssistantsHere.RefusalId), "" where it can.
const (
	// a phone or a tablet, which approves and removes
	SidecarAssistantsRefusedPhone = "phone"
	// a browser, which approves and removes
	SidecarAssistantsRefusedPage = "page"
	// a cloud computer
	SidecarAssistantsRefusedEnclave = "enclave"
	// this device only reads, was paired by a code, or its place in the Team gives it no address
	SidecarAssistantsRefusedDevice = "device"
	// it isn't signed in to a network, or the network has no name
	SidecarAssistantsRefusedNetwork = "network"
	// this app has no server in it: `ur assistants on` on the same computer turns it on
	SidecarAssistantsRefusedApp = "app"
)

// What runs or is asked about (ActId of the snapshot and of the question).
const (
	SidecarAssistantsActNone    = ""
	SidecarAssistantsActTurnOn  = "turn_on"
	SidecarAssistantsActTurnOff = "turn_off"
	SidecarAssistantsActConnect = "connect"
	SidecarAssistantsActRemove  = "remove"
)

// How the last act went (SidecarAssistantsNotice.Id).
const (
	// it is off, and every assistant of this computer was removed
	SidecarAssistantsNoticeTurnedOff = "turned_off"
	// it is off now, and this computer couldn't keep that: it may be on again after a restart. Offer Turn off again
	SidecarAssistantsNoticeNotKept = "not_kept"
	// nothing changed: this device can't serve, and Here says why
	SidecarAssistantsNoticeRefused = "refused"
	// no answer came from the service on this computer: the page shows what holds
	SidecarAssistantsNoticeUnanswered = "unanswered"
	// what became of a removal: OutcomeId, a SidecarStandingOutcome* value, for Assistant
	SidecarAssistantsNoticeRemove = "remove"
)

// How this computer stands as one that serves assistants. Immutable.
type SidecarAssistantsHere struct {
	// a SidecarAssistants* state
	StateId string `json:"state_id"`
	// a SidecarAssistantsRefused* value
	RefusalId string `json:"refusal_id"`
	// what the person gives the assistant, "" while it isn't known
	Address string `json:"address"`
	// new assistants' requests are taken until then, 0 while they aren't
	WindowEndMillis int64 `json:"window_end_millis"`
	// how many requests wait for an answer under Approvals
	WaitingCount int64 `json:"waiting_count"`
	// which buttons to offer now
	CanTurnOn  bool `json:"can_turn_on"`
	CanTurnOff bool `json:"can_turn_off"`
	CanConnect bool `json:"can_connect"`
}

// Another computer of the person's that is turned on. That it is awake now isn't known. Immutable.
type SidecarAssistantsComputer struct {
	DeviceId string `json:"device_id"`
	// "" for a computer without a name
	DeviceName string `json:"device_name"`
	Address    string `json:"address"`
	OnAtMillis int64  `json:"on_at_millis"`
}

type SidecarAssistantsComputerList struct {
	exportedList[*SidecarAssistantsComputer]
}

func NewSidecarAssistantsComputerList() *SidecarAssistantsComputerList {
	return &SidecarAssistantsComputerList{exportedList: *newExportedList[*SidecarAssistantsComputer]()}
}

// The question before something is done.
type SidecarAssistantsReview struct {
	// names what is asked about, for Confirm
	Revision string `json:"revision"`
	// SidecarAssistantsActTurnOn, SidecarAssistantsActTurnOff or SidecarAssistantsActRemove
	ActId string `json:"act_id"`
	// how many assistants turning it off removes
	AssistantCount int64 `json:"assistant_count"`
	// the cloud computer that the switch is about, nil for this computer's
	Cloud *SidecarAssistantsCloud `json:"cloud"`
	// what to say above the button, a SidecarAssistantsWarning* value, "" for nothing
	WarningId string `json:"warning_id"`
	// the one to remove, nil for the switch
	Assistant *SidecarStandingApproval `json:"assistant"`
}

type SidecarAssistantsNotice struct {
	// a SidecarAssistantsNotice* value
	Id        string                   `json:"id"`
	OutcomeId string                   `json:"outcome_id"`
	Assistant *SidecarStandingApproval `json:"assistant"`
	// the cloud computer of the act, nil for this computer's
	Cloud *SidecarAssistantsCloud `json:"cloud"`
}

// What the page draws.
type SidecarAssistantsSnapshot struct {
	Version int64 `json:"version"`
	// never empty: the page has this computer's part in any case
	Read *SidecarReadState `json:"read"`
	// never nil
	Here *SidecarAssistantsHere `json:"here"`
	// the person's other computers that serve, by name. ComputersUnread: they can't be read now, so the list says nothing
	Computers       *SidecarAssistantsComputerList `json:"computers"`
	ComputersUnread bool                           `json:"computers_unread"`
	// the person's cloud computers that run now, by name, on or off. CloudsUnread: they can't be read now, so the list says
	// nothing
	Clouds       *SidecarAssistantsCloudList `json:"clouds"`
	CloudsUnread bool                        `json:"clouds_unread"`
	// the assistants that are let in, the newest first, and a SidecarSize* value for how to draw them. AssistantsUnread: they
	// can't be read now, so the list says nothing
	Assistants       *SidecarStandingApprovalList `json:"assistants"`
	AssistantsSizeId string                       `json:"assistants_size_id"`
	AssistantsUnread bool                         `json:"assistants_unread"`
	// what runs for the switch, a SidecarAssistantsAct* value
	ActId string `json:"act_id"`
	// nil for none
	Review *SidecarAssistantsReview `json:"review"`
	Notice *SidecarAssistantsNotice `json:"notice"`
}

type SidecarAssistantsListener interface {
	AssistantsChanged()
}

// What one read found. Only read once made.
type sidecarAssistantsReading struct {
	here            SidecarAssistantsHere
	computers       []*SidecarAssistantsComputer
	computersUnread bool
	clouds          []*SidecarAssistantsCloud
	cloudsUnread    bool
	// as the lasting approvals have them, the newest first
	assistants       []*SidecarStandingApproval
	assistantsUnread bool
	// the id of this device, "" where that isn't known
	deviceId string
}

// Where the page is read and changed. Safe for concurrent use.
type sidecarAssistantsSource interface {
	// calls changed, on any goroutine, for what may have changed the page
	follow(changed func()) Sub
	read(ctx context.Context) (*sidecarAssistantsReading, error)
	// turns it on or off, or takes new assistants, as actId says: the person's own act. A SidecarAssistantsNotice* value, ""
	// for done. An error is an answer that didn't come
	turn(ctx context.Context, actId string) (noticeId string, err error)
	// the same for the person's cloud computer key
	turnCloud(ctx context.Context, key string, actId string) (noticeId string, err error)
	// takes back what stands under key, as the person's own act. A SidecarStandingOutcome* value
	remove(ctx context.Context, key string) (outcomeId string, err error)
}

type sidecarAssistantsState struct {
	read    sidecarRead
	reading sidecarAssistantsReading
	actId   string
	// what runs for the switch of a cloud computer, by its key. A new map for each change
	cloudActIds map[string]string
	// "" for no question
	reviewId  string
	reviewKey string
	notice    *SidecarAssistantsNotice
}

// The page's controller. Safe for concurrent use.
type SidecarAssistantsViewController struct {
	*sidecarView[sidecarAssistantsState]
	source sidecarAssistantsSource

	// the rest is the view's goroutine's
	news    sidecarViewPace
	reader  sidecarReader[sidecarAssistantsState, *sidecarAssistantsReading]
	turns   sidecarViewSends
	removes sidecarViewSends
	// the versions given to rows so far
	versionCount int64
	// those whose removal runs, and what came of one that left them standing, by key
	removing map[string]bool
	outcomes map[string]string
	// when the page is read again for the end of the time in which requests are taken
	wakeMillis int64
	// the page is read again soon, for a cloud computer that nothing tells of
	isLooking bool
}

func newSidecarAssistantsViewController(ownerCtx context.Context, source sidecarAssistantsSource, member sidecarViewMember, settings *sidecarViewSettings) *SidecarAssistantsViewController {
	self := &SidecarAssistantsViewController{source: source, removing: map[string]bool{}, outcomes: map[string]string{}}
	opening := sidecarAssistantsState{reading: sidecarAssistantsReading{here: SidecarAssistantsHere{StateId: SidecarAssistantsOff}}}
	self.sidecarView = newSidecarView(ownerCtx, settings, opening, sidecarViewHooks[sidecarAssistantsState]{
		member: member,
		left: func(state *sidecarAssistantsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.follow, func() { self.reader.ask(false) })
			self.reader.ask(false)
		},
		stop: func() { self.reader.drop() },
		forget: func(state *sidecarAssistantsState) {
			// a question isn't answered by whoever opens the page next
			state.reviewId, state.reviewKey = "", ""
			if state.read.hidden != "" {
				state.reading, state.notice = opening.reading, nil
			}
		},
	})
	self.reader = sidecarReader[sidecarAssistantsState, *sidecarAssistantsReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAssistantsState) *sidecarRead { return &state.read },
		read:   source.read,
		set:    self.set,
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarAssistantsViewController) AddListener(listener SidecarAssistantsListener) Sub {
	return self.listen(listener.AssistantsChanged)
}

// Reads the page again: the person's Retry or pull.
func (self *SidecarAssistantsViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Sets an answer in state. For the state's change.
func (self *SidecarAssistantsViewController) set(state *sidecarAssistantsState, reading *sidecarAssistantsReading) (empty bool) {
	stands := map[string]bool{}
	for _, assistant := range reading.assistants {
		stands[assistant.Key] = true
	}
	for key, outcomeId := range self.outcomes {
		if !stands[key] && !reading.assistantsUnread {
			delete(self.outcomes, key)
		} else if outcomeId == SidecarStandingOutcomeUnsure {
			self.outcomes[key] = SidecarStandingOutcomeStillThere
		}
	}
	next := *reading
	next.assistants = nil
	held := map[string]*SidecarStandingApproval{}
	for _, assistant := range state.reading.assistants {
		held[assistant.Key] = assistant
	}
	for _, assistant := range reading.assistants {
		if !slices.ContainsFunc(next.assistants, func(other *SidecarStandingApproval) bool { return other.Key == assistant.Key }) {
			next.assistants = append(next.assistants, self.settled(assistant, held[assistant.Key]))
		}
	}
	state.reading = next
	if notice := state.notice; notice != nil && notice.OutcomeId == SidecarStandingOutcomeUnsure && !reading.assistantsUnread {
		outcomeId := SidecarStandingOutcomeDone
		if stands[notice.Assistant.Key] {
			outcomeId = SidecarStandingOutcomeStillThere
		}
		state.notice = &SidecarAssistantsNotice{Id: notice.Id, OutcomeId: outcomeId, Assistant: notice.Assistant}
	}
	if !state.asks(state.reviewId, state.reviewKey) {
		state.reviewId, state.reviewKey = "", ""
	}
	self.wakeAt(reading.here.WindowEndMillis)
	self.lookAgain(next.clouds)
	return false
}

// Reads the page again once requests aren't taken any more, which nothing tells of.
func (self *SidecarAssistantsViewController) wakeAt(endMillis int64) {
	if endMillis == 0 || endMillis == self.wakeMillis {
		return
	}
	self.wakeMillis = endMillis
	go func() {
		if sidecarViewWait(self.ctx, time.Until(time.UnixMilli(endMillis))) != nil {
			return
		}
		self.do(func() {
			if !self.stopped {
				self.reader.ask(false)
			}
		})
	}()
}

// read as the page has it: with its removal where that runs, and the held value itself when nothing changed.
func (self *SidecarAssistantsViewController) settled(read *SidecarStandingApproval, held *SidecarStandingApproval) *SidecarStandingApproval {
	next := *read
	next.IsTakingBack = self.removing[read.Key]
	next.CanTakeBack = read.BlockedId == "" && !next.IsTakingBack
	next.OutcomeId = self.outcomes[read.Key]
	if held != nil {
		next.Version = held.Version
		if next == *held {
			return held
		}
	}
	self.versionCount += 1
	next.Version = self.versionCount
	return &next
}

// Whether the question for an act can stand now.
func (self *sidecarAssistantsState) asks(actId string, key string) bool {
	if key != "" && actId != SidecarAssistantsActRemove {
		return self.asksCloud(actId, key)
	}
	switch here := &self.reading.here; actId {
	case SidecarAssistantsActTurnOn:
		return here.CanTurnOn && self.actId == ""
	case SidecarAssistantsActTurnOff:
		return here.CanTurnOff && self.actId == ""
	case SidecarAssistantsActRemove:
		assistant := self.assistantOf(key)
		return assistant != nil && assistant.CanTakeBack
	}
	return false
}

func (self *sidecarAssistantsState) assistantOf(key string) *SidecarStandingApproval {
	for _, assistant := range self.reading.assistants {
		if key != "" && assistant.Key == key {
			return assistant
		}
	}
	return nil
}

// Names what the open question asks about, "" for none: what it is about now, so one that changed is another question.
func (self *sidecarAssistantsState) revision() string {
	switch self.reviewId {
	case "":
		return ""
	case SidecarAssistantsActRemove:
		if assistant := self.assistantOf(self.reviewKey); assistant != nil {
			return self.reviewId + ":" + assistant.revision()
		}
		return ""
	}
	deviceId := self.reading.deviceId
	if cloud := self.cloudOf(self.reviewKey); cloud != nil {
		return self.reviewId + ":" + cloud.Key + ":" + strconv.FormatInt(self.countAt(cloud.DeviceId), 10)
	}
	return self.reviewId + ":" + strconv.FormatInt(self.countAt(deviceId), 10)
}

// How many assistants use the computer deviceId.
func (self *sidecarAssistantsState) countAt(deviceId string) int64 {
	count := int64(0)
	for _, assistant := range self.reading.assistants {
		if deviceId != "" && assistant.DeviceId == deviceId {
			count += 1
		}
	}
	return count
}

func (self *SidecarAssistantsViewController) ask(actId string, key string) {
	self.do(func() {
		if !self.current().asks(actId, key) {
			return
		}
		if self.outcomes[key] != "" {
			delete(self.outcomes, key)
			self.renew(key)
		}
		self.change(func(state *sidecarAssistantsState) { state.reviewId, state.reviewKey, state.notice = actId, key, nil })
	})
}

// Asks before this computer serves assistants. While StateId is SidecarAssistantsUnread it starts anew.
func (self *SidecarAssistantsViewController) AskTurnOn() { self.ask(SidecarAssistantsActTurnOn, "") }

// Asks before this computer stops, which removes every assistant of it at once.
func (self *SidecarAssistantsViewController) AskTurnOff() { self.ask(SidecarAssistantsActTurnOff, "") }

// Asks before the assistant of key is removed.
func (self *SidecarAssistantsViewController) AskRemove(key string) {
	self.ask(SidecarAssistantsActRemove, key)
}

// Leaves the question with nothing done.
func (self *SidecarAssistantsViewController) CancelReview() {
	self.do(func() {
		self.change(func(state *sidecarAssistantsState) { state.reviewId, state.reviewKey = "", "" })
	})
}

func (self *SidecarAssistantsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarAssistantsState) { state.notice = nil })
	})
}

// Takes new assistants' requests from now on for 15 minutes: Connect an assistant. It lets nobody in by itself, so it asks
// nothing.
func (self *SidecarAssistantsViewController) Connect() {
	self.do(func() {
		if self.current().reading.here.CanConnect {
			self.turn(SidecarAssistantsActConnect)
		}
	})
}

// Does what the open question asks about, by its Revision. Nothing for another one: it changed since, and the question is
// about what it is now.
func (self *SidecarAssistantsViewController) Confirm(revision string) {
	self.do(func() {
		state := self.current()
		if state.reviewId == "" || state.revision() != revision {
			return
		}
		actId, assistant, cloud := state.reviewId, state.assistantOf(state.reviewKey), state.cloudOf(state.reviewKey)
		self.change(func(state *sidecarAssistantsState) { state.reviewId, state.reviewKey = "", "" })
		if actId == SidecarAssistantsActRemove {
			self.remove(assistant)
		} else if cloud != nil {
			self.turnCloud(actId, cloud)
		} else {
			self.turn(actId)
		}
	})
}

// Turns this computer's switch, or takes requests.
func (self *SidecarAssistantsViewController) turn(actId string) {
	if self.current().actId != "" {
		return
	}
	self.change(func(state *sidecarAssistantsState) { state.actId, state.notice = actId, nil })
	sidecarViewSend(self.sidecarView, &self.turns, func(ctx context.Context) (string, error) {
		return self.source.turn(ctx, actId)
	}, func(noticeId string, err error) {
		if err != nil {
			noticeId = SidecarAssistantsNoticeUnanswered
		} else if noticeId == "" && actId == SidecarAssistantsActTurnOff {
			noticeId = SidecarAssistantsNoticeTurnedOff
		}
		self.change(func(state *sidecarAssistantsState) {
			state.actId = ""
			if noticeId != "" && !errors.Is(err, errSidecarViewLeft) {
				state.notice = &SidecarAssistantsNotice{Id: noticeId}
			}
		})
		self.readAnew()
	})
}

func (self *SidecarAssistantsViewController) remove(assistant *SidecarStandingApproval) {
	key := assistant.Key
	self.removing[key] = true
	self.renew(key)
	sidecarViewSend(self.sidecarView, &self.removes, func(ctx context.Context) (string, error) {
		return self.source.remove(ctx, key)
	}, func(outcomeId string, err error) {
		delete(self.removing, key)
		if errors.Is(err, errSidecarViewLeft) {
			return
		}
		if err != nil {
			outcomeId = SidecarStandingOutcomeUnsure
		}
		ended := outcomeId == SidecarStandingOutcomeDone || outcomeId == SidecarStandingOutcomeDoneUntold || outcomeId == SidecarStandingOutcomeGone
		if !ended {
			self.outcomes[key] = outcomeId
		}
		self.renew(key)
		self.change(func(state *sidecarAssistantsState) {
			state.notice = &SidecarAssistantsNotice{Id: SidecarAssistantsNoticeRemove, OutcomeId: outcomeId, Assistant: assistant}
			if ended {
				state.reading.assistants = slices.DeleteFunc(slices.Clone(state.reading.assistants), func(held *SidecarStandingApproval) bool { return held.Key == key })
			}
		})
		self.readAnew()
	})
}

// A read from now on: one that began before may still have what an act changed.
func (self *SidecarAssistantsViewController) readAnew() {
	if !self.stopped {
		self.reader.drop()
		self.reader.ask(false)
	}
}

// Shows the row of key with what became of its removal.
func (self *SidecarAssistantsViewController) renew(key string) {
	self.change(func(state *sidecarAssistantsState) {
		i := slices.IndexFunc(state.reading.assistants, func(held *SidecarStandingApproval) bool { return held.Key == key })
		if 0 <= i {
			state.reading.assistants = slices.Clone(state.reading.assistants)
			state.reading.assistants[i] = self.settled(state.reading.assistants[i], state.reading.assistants[i])
		}
	})
}

// The page as it is now, never nil.
func (self *SidecarAssistantsViewController) GetSnapshot() *SidecarAssistantsSnapshot {
	return self.GetSnapshotSince(0)
}

// The page as it is now, never nil. Its rows come whole whatever version the app holds, and each row's own Version says
// which changed.
func (self *SidecarAssistantsViewController) GetSnapshotSince(heldVersion int64) *SidecarAssistantsSnapshot {
	state, version, _ := self.since(heldVersion)
	here := state.reading.here
	busy := state.actId != "" || state.read.hidden != ""
	here.CanTurnOn, here.CanTurnOff, here.CanConnect = here.CanTurnOn && !busy, here.CanTurnOff && !busy, here.CanConnect && !busy
	snapshot := &SidecarAssistantsSnapshot{
		Version:          version,
		Read:             state.read.snapshot(),
		Here:             &here,
		Computers:        NewSidecarAssistantsComputerList(),
		ComputersUnread:  state.reading.computersUnread,
		Clouds:           NewSidecarAssistantsCloudList(),
		CloudsUnread:     state.reading.cloudsUnread,
		Assistants:       NewSidecarStandingApprovalList(),
		AssistantsSizeId: sidecarSizeOf(len(state.reading.assistants)),
		AssistantsUnread: state.reading.assistantsUnread,
		ActId:            state.actId,
	}
	for _, computer := range state.reading.computers {
		copied := *computer
		snapshot.Computers.Add(&copied)
	}
	for _, cloud := range state.reading.clouds {
		snapshot.Clouds.Add(state.shownCloud(cloud))
	}
	for _, assistant := range state.reading.assistants {
		snapshot.Assistants.Add(assistant.copied())
	}
	if state.reviewId != "" {
		snapshot.Review = &SidecarAssistantsReview{Revision: state.revision(), ActId: state.reviewId, Assistant: state.assistantOf(state.reviewKey).copied()}
		deviceId := state.reading.deviceId
		if cloud := state.cloudOf(state.reviewKey); cloud != nil {
			deviceId, snapshot.Review.Cloud = cloud.DeviceId, state.shownCloud(cloud)
			if state.reviewId == SidecarAssistantsActTurnOn && cloud.isCathedral {
				snapshot.Review.WarningId = SidecarAssistantsWarningCathedral
			}
		}
		if state.reviewId == SidecarAssistantsActTurnOff {
			snapshot.Review.AssistantCount = state.countAt(deviceId)
		}
	}
	if notice := state.notice; notice != nil {
		snapshot.Notice = &SidecarAssistantsNotice{Id: notice.Id, OutcomeId: notice.OutcomeId, Assistant: notice.Assistant.copied(), Cloud: notice.Cloud.copied()}
	}
	return snapshot
}

//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_harnesses_view_controller.go -- where the member's agents can run (DESIGN-UI.md's T2): this device, their
// other devices and their enclaves, with the agents that are open on each, and the review of this device's SSH key.
//
//   - The list is the member's own, read from the signed settings when the page shows, when the person asks and when the
//     device says that it changed. The rows stay while it is read again, and a refusal takes them all away.
//   - A row is what one harness is and does now. Nothing in it lets this device attach: that is asked of the harness.
//   - The SSH key is read for one review, which counts once: agreeing sends it, and declining, or leaving the page,
//     sends that it was declined. Any failure needs a new review.

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
)

// What a harness is (SidecarHarnessRow.Kind).
const (
	SidecarHarnessDevice  = "device"
	SidecarHarnessEnclave = "enclave"
)

// How a harness is (SidecarHarnessRow.Status, SidecarHarnessHere.Status).
const (
	// an agent there works
	SidecarHarnessWorking = "working"
	// it answers, and nothing there works
	SidecarHarnessReady = "ready"
	// this device may not attach to it
	SidecarHarnessDenied = "denied"
	// it was asked and did not answer
	SidecarHarnessNotAnswering = "not_answering"
	// an enclave that does not run now
	SidecarHarnessStopped = "stopped"
	// nothing was heard of it yet
	SidecarHarnessUnknown = "unknown"
	// this device alone: the bot has not opened its harness
	SidecarHarnessNotOpen = "not_open"
)

// What keeps the person's own devices apart (SidecarHarnessesSnapshot.DevicesDeniedBy, SidecarHarnessRow.DeniedBy).
const (
	// the network can't do it yet: it isn't open there
	SidecarHarnessDeniedByFeature = "enclaves_off"
	// the network's access policy has no rule that allows it
	SidecarHarnessDeniedByPolicy = "access_policy"
	// one device's alone, never the whole list's: this device or the other is suspended, removed, tagged, read-only or
	// no longer approved
	SidecarHarnessDeniedByDevice = "device_not_standing"
)

// What the rows are limited to (SetFilter), "" for all.
const (
	SidecarHarnessFilterWorking = "working"
	SidecarHarnessFilterReady   = "ready"
	// neither
	SidecarHarnessFilterAway = "away"
)

// What an agent on a harness does (SidecarHarnessAgentRow.Status).
const (
	SidecarHarnessAgentWorking = "working"
	// for the person
	SidecarHarnessAgentWaiting = "waiting"
	SidecarHarnessAgentIdle    = "idle"
	SidecarHarnessAgentBlocked = "blocked"
	SidecarHarnessAgentOffline = "offline"
)

// Where the review of this device's SSH key stands (SidecarHarnessKey.State).
const (
	SidecarHarnessKeyNone    = "none"
	SidecarHarnessKeyReading = "reading"
	// shown, and not decided
	SidecarHarnessKeyReview = "review"
	// agreed to, and not answered yet
	SidecarHarnessKeySending    = "sending"
	SidecarHarnessKeyRegistered = "registered"
	SidecarHarnessKeyFailed     = "failed"
)

// The list is refused for this account now (SidecarReadState.ErrorId).
const SidecarHarnessErrorRefused = "refused"

// A session that is open on a harness, by the agent that leads it, or by one of its helpers once that one closed.
type SidecarHarnessAgentRow struct {
	AgentId string `json:"agent_id"`
	// a person's or a model's text
	Name  string `json:"name"`
	Model string `json:"model"`
	// the model as every screen names it, "" where Model is
	ModelName string `json:"model_name"`
	// a SidecarHarnessAgent* value
	Status string `json:"status"`
	// the session it has open, "" for none
	RunId string `json:"run_id"`
	// how many agents the session has there: this one and its helpers
	AgentCount int `json:"agent_count"`
}

type SidecarHarnessAgentRowList struct {
	exportedList[*SidecarHarnessAgentRow]
}

func NewSidecarHarnessAgentRowList() *SidecarHarnessAgentRowList {
	return &SidecarHarnessAgentRowList{
		exportedList: *newExportedList[*SidecarHarnessAgentRow](),
	}
}

// One of the member's other devices or enclaves.
type SidecarHarnessRow struct {
	// its id, as a call to it takes it
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// SidecarHarnessDevice or SidecarHarnessEnclave
	Kind string `json:"kind"`
	// a person's text, "" for none
	Name string `json:"name"`
	// a SidecarHarness* status
	Status string `json:"status"`
	// of an enclave, a SidecarModelTier* value, "" for a device and where nothing
	// says one
	TierId string `json:"tier_id"`
	// its tier is off, by the person or the network: it gets no new work
	TierOff bool `json:"tier_off"`
	// a SidecarHarnessDeniedBy* value where the network's setting is why it is denied, else ""
	DeniedBy string                      `json:"denied_by"`
	Agents   *SidecarHarnessAgentRowList `json:"agents"`
}

func (self *SidecarHarnessRow) rowKey() string {
	return self.Key
}

func (self *SidecarHarnessRow) rowVersion() *int64 {
	return &self.Version
}

type SidecarHarnessRowList struct {
	exportedList[*SidecarHarnessRow]
}

func NewSidecarHarnessRowList() *SidecarHarnessRowList {
	return &SidecarHarnessRowList{
		exportedList: *newExportedList[*SidecarHarnessRow](),
	}
}

// The harness of this device.
type SidecarHarnessHere struct {
	// SidecarHarnessWorking, SidecarHarnessReady or SidecarHarnessNotOpen
	Status string `json:"status"`
	// how many sessions it has: one counts once, however many agents it has
	AgentCount int `json:"agent_count"`
}

// The review of this device's SSH key.
type SidecarHarnessKey struct {
	// a SidecarHarnessKey* value
	State string `json:"state"`
	// the review shown, for DecideKey: it rises with each one
	Review int64 `json:"review"`
	// what the key is registered as, and its fingerprint, "SHA256:…", to compare
	NetworkId   string `json:"network_id"`
	DeviceId    string `json:"device_id"`
	Fingerprint string `json:"fingerprint"`
}

// What the harnesses screen draws.
type SidecarHarnessesSnapshot struct {
	Version int64 `json:"version"`
	// nil until it is read
	Here *SidecarHarnessHere `json:"here"`

	Read *SidecarReadState      `json:"read"`
	List *SidecarListWindow     `json:"list"`
	Rows *SidecarHarnessRowList `json:"rows"`

	// of all of them, whatever the rows are limited to
	DeviceCount  int `json:"device_count"`
	EnclaveCount int `json:"enclave_count"`
	WorkingCount int `json:"working_count"`
	ReadyCount   int `json:"ready_count"`
	AwayCount    int `json:"away_count"`
	// the enclaves are among them. When not, this build cannot list them
	EnclavesListed bool `json:"enclaves_listed"`
	// why none of the person's devices can be opened from here, "" for no such reason: a SidecarHarnessDeniedBy* value for
	// a setting of the network, or SidecarUnlockUnsupported on a computer that has no unlock to ask the person for. With
	// SidecarHarnessDeniedByFeature no device is in the rows, however many the person has. A screen says it in words, and
	// offers to open none of them
	DevicesDeniedBy string `json:"devices_denied_by"`

	// what the rows are limited to: the words, and a SidecarHarnessFilter* value or ""
	Query   string `json:"query"`
	Filter  string `json:"filter"`
	NoMatch bool   `json:"no_match"`

	Key *SidecarHarnessKey `json:"key"`
}

// A new snapshot can be read. Several changes are one call.
type SidecarHarnessesListener interface {
	HarnessesChanged()
}

// The member's harnesses, as a source reads them. Immutable once given.
type sidecarHarnessesAnswer struct {
	rows           []*SidecarHarnessRow
	enclavesListed bool
	// see SidecarHarnessesSnapshot
	devicesDeniedBy string
	// the list is refused for this account now, so there are no rows. It is an answer, not an error: nothing of an
	// earlier one stays
	refused bool
}

// The key of this device as it would be registered.
type sidecarHarnessKeyReview struct {
	networkId   string
	deviceId    string
	fingerprint string
	// registers it, or says that the person declined, on the harness that gave the review. Once
	decide func(ctx context.Context, agreed bool) error
}

// The review that was read and is not decided. The core keeps a review until it is answered, so none may be lost between
// the read and the screen. Safe for concurrent use.
type sidecarHarnessKeySlot struct {
	stateLock sync.Mutex
	review    *sidecarHarnessKeyReview
}

// Keeps review for the one who takes it, unless its read ended: then the slot was emptied already.
func (self *sidecarHarnessKeySlot) keep(ctx context.Context, review *sidecarHarnessKeyReview) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if ctx.Err() != nil {
		return false
	}
	self.review = review
	return true
}

// The review, nil for none, which is the caller's to answer.
func (self *sidecarHarnessKeySlot) take() *sidecarHarnessKeyReview {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	review := self.review
	self.review = nil
	return review
}

// What the harnesses are read from. Each call is made off the controller's goroutine.
type sidecarHarnessesSource interface {
	// this device's, from memory
	here(ctx context.Context) (*SidecarHarnessHere, error)
	list(ctx context.Context) (*sidecarHarnessesAnswer, error)
	// calls changed, on any goroutine, when either may have changed
	watch(changed func()) Sub
	reviewKey(ctx context.Context) (*sidecarHarnessKeyReview, error)
}

// What an answer says beside its rows.
type sidecarHarnessesFacts struct {
	deviceCount    int
	enclaveCount   int
	workingCount   int
	readyCount     int
	awayCount      int
	enclavesListed bool
	// see SidecarHarnessesSnapshot
	devicesDeniedBy string
	refused         bool
}

type sidecarHarnessesState struct {
	here *SidecarHarnessHere

	read   sidecarRead
	window sidecarWindow[SidecarHarnessRow]
	facts  sidecarHarnessesFacts
	query  string
	filter string

	key SidecarHarnessKey
}

// The controller. Its methods are safe for concurrent use; its fields are its goroutine's.
type SidecarHarnessesViewController struct {
	*sidecarView[sidecarHarnessesState]

	source sidecarHarnessesSource
	pages  *sidecarHarnessPages
	list   *sidecarList[sidecarHarnessesState, SidecarHarnessRow]

	news      sidecarViewPace
	hereReads sidecarViewAsks

	keyReads sidecarViewAsks
	keySends sidecarViewSends
	// how many reviews were shown, and the one that the person has not decided
	reviewCount int64
	undecided   sidecarHarnessKeySlot
}

// The harnesses of the member signed in to api.
func (self *Sidecar) OpenHarnessesViewController(api *Api) *SidecarHarnessesViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarHarnessesViewController(self.ctx, newSidecarHarnessesSource(self, member), member,
		defaultSidecarViewSettings(), defaultSidecarListSettings())
}

func newSidecarHarnessesViewController(ctx context.Context, source sidecarHarnessesSource, member sidecarViewMember,
	settings *sidecarViewSettings, listSettings *sidecarListSettings) *SidecarHarnessesViewController {
	self := &SidecarHarnessesViewController{
		source: source,
		pages:  &sidecarHarnessPages{source: source},
	}
	self.sidecarView = newSidecarView(ctx, settings, sidecarHarnessesState{
		key: SidecarHarnessKey{State: SidecarHarnessKeyNone},
	}, sidecarViewHooks[sidecarHarnessesState]{
		member: member,
		left: func(state *sidecarHarnessesState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.shown,
		stop: func() {
			self.pages.keep(nil)
			self.declineKey()
		},
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarHarnessesState, SidecarHarnessRow]{
		source:   self.pages,
		settings: listSettings,
		windowOf: func(state *sidecarHarnessesState) *sidecarWindow[SidecarHarnessRow] {
			return &state.window
		},
		readOf: func(state *sidecarHarnessesState) *sidecarRead {
			return &state.read
		},
		compare:     compareSidecarHarnessRows,
		newestFirst: true,
		setFacts: func(state *sidecarHarnessesState, facts any) {
			state.facts = facts.(sidecarHarnessesFacts)
		},
	})
	return self
}

// The row that is shown later first, as a list's compare has it: the devices are shown before the enclaves, and each by
// their names, those without one last.
func compareSidecarHarnessRows(a *SidecarHarnessRow, b *SidecarHarnessRow) int {
	unnamed := func(row *SidecarHarnessRow) int {
		if row.Name == "" {
			return 1
		}
		return 0
	}
	// "enclave" is after "device"
	return cmp.Or(strings.Compare(b.Kind, a.Kind), cmp.Compare(unnamed(b), unnamed(a)),
		strings.Compare(strings.ToLower(b.Name), strings.ToLower(a.Name)))
}

// Adds a listener for a changed snapshot.
func (self *SidecarHarnessesViewController) AddListener(listener SidecarHarnessesListener) Sub {
	return self.listen(listener.HarnessesChanged)
}

// The screen now, whole.
func (self *SidecarHarnessesViewController) GetSnapshot() *SidecarHarnessesSnapshot {
	return self.GetSnapshotSince(0)
}

// The screen now, its rows as what changed since the snapshot of version.
func (self *SidecarHarnessesViewController) GetSnapshotSince(version int64) *SidecarHarnessesSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarHarnessRow]
	if held != nil {
		heldWindow = &held.window
	}
	facts := &state.facts
	key := state.key
	snapshot := &SidecarHarnessesSnapshot{
		Version:         nowVersion,
		Read:            state.read.snapshot(),
		Rows:            NewSidecarHarnessRowList(),
		DeviceCount:     facts.deviceCount,
		EnclaveCount:    facts.enclaveCount,
		WorkingCount:    facts.workingCount,
		ReadyCount:      facts.readyCount,
		AwayCount:       facts.awayCount,
		EnclavesListed:  facts.enclavesListed,
		DevicesDeniedBy: facts.devicesDeniedBy,
		Query:           state.query,
		Filter:          state.filter,
		NoMatch:         state.read.answered && state.window.empty() && 0 < facts.deviceCount+facts.enclaveCount,
		Key:             &key,
	}
	snapshot.List = sidecarListWindowOf(&state.window, heldWindow, snapshot.Rows.Add)
	if facts.refused && snapshot.Read.State == SidecarReadEmpty {
		snapshot.Read.State = SidecarReadFailed
		snapshot.Read.CanRetry = true
		snapshot.Read.ErrorId = SidecarHarnessErrorRefused
	}
	if state.here != nil {
		here := *state.here
		snapshot.Here = &here
	}
	return snapshot
}

// Reads all of it again.
func (self *SidecarHarnessesViewController) Retry() {
	self.do(func() {
		self.readAgain(true)
	})
}

// Reads the next rows, as the end of those shown comes near.
func (self *SidecarHarnessesViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

// Reads the rows before those shown, as the start of them comes near.
func (self *SidecarHarnessesViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the list is scrolled to its start.
func (self *SidecarHarnessesViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
	})
}

// Limits the rows to those with text in their name or an agent's, whatever its case, and to a SidecarHarnessFilter*
// value, "" for all. Call it at each key typed.
func (self *SidecarHarnessesViewController) Search(filter string, text string) {
	self.do(func() {
		state := self.current()
		if state.filter == filter && state.query == text {
			return
		}
		self.pages.limitTo(filter, text)
		self.change(func(state *sidecarHarnessesState) {
			state.filter = filter
			state.query = text
		})
		self.list.openNewest()
	})
}

// Reads this device's SSH key for the person to compare. Nothing is registered.
func (self *SidecarHarnessesViewController) ReviewKey() {
	self.do(func() {
		switch self.current().key.State {
		case SidecarHarnessKeyReading, SidecarHarnessKeyReview, SidecarHarnessKeySending:
			return
		}
		self.setKey(&SidecarHarnessKey{State: SidecarHarnessKeyReading})
		sidecarViewAskOnce(self.sidecarView, &self.keyReads, func(ctx context.Context) (*sidecarHarnessKeyReview, error) {
			review, err := self.source.reviewKey(ctx)
			if err == nil && review != nil && !self.undecided.keep(ctx, review) {
				review.decide(self.ownerCtx, false)
				return nil, ctx.Err()
			}
			return review, err
		}, func(review *sidecarHarnessKeyReview, err error) {
			if err != nil || review == nil {
				self.setKey(&SidecarHarnessKey{State: SidecarHarnessKeyFailed})
				return
			}
			self.reviewCount += 1
			self.setKey(&SidecarHarnessKey{
				State:       SidecarHarnessKeyReview,
				Review:      self.reviewCount,
				NetworkId:   review.networkId,
				DeviceId:    review.deviceId,
				Fingerprint: review.fingerprint,
			})
		})
	})
}

// Registers the key as the review numbered review showed it, or declines it. A review that is not the one shown does
// nothing.
func (self *SidecarHarnessesViewController) DecideKey(review int64, agreed bool) {
	self.do(func() {
		if key := &self.current().key; key.State != SidecarHarnessKeyReview || key.Review != review {
			return
		}
		if !agreed {
			self.declineKey()
			return
		}
		shown := self.undecided.take()
		if shown == nil {
			return
		}
		self.setKey(&SidecarHarnessKey{State: SidecarHarnessKeySending})
		sidecarViewSend(self.sidecarView, &self.keySends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, shown.decide(ctx, true)
		}, func(_ struct{}, err error) {
			state := SidecarHarnessKeyRegistered
			if err != nil {
				state = SidecarHarnessKeyFailed
			}
			self.setKey(&SidecarHarnessKey{State: state})
		})
		// nothing is written for a member who left meanwhile, and the review is answered still
		self.decline(shown)
	})
}

// The page shows.
func (self *SidecarHarnessesViewController) shown() {
	sidecarViewFollow(self.sidecarView, &self.news, self.source.watch, func() { self.readAgain(false) })
	self.readHere()
	self.list.open()
}

func (self *SidecarHarnessesViewController) readAgain(asked bool) {
	self.pages.keep(nil)
	self.readHere()
	self.list.refresh(asked)
}

func (self *SidecarHarnessesViewController) readHere() {
	sidecarViewAsk(self.sidecarView, &self.hereReads, self.source.here, func(here *SidecarHarnessHere, err error) {
		if err == nil {
			self.change(func(state *sidecarHarnessesState) {
				state.here = here
			})
		}
	})
}

func (self *SidecarHarnessesViewController) setKey(key *SidecarHarnessKey) {
	self.change(func(state *sidecarHarnessesState) {
		state.key = *key
	})
}

// Declines the review that is shown, or leaves the one that is read. One that was agreed to goes on.
func (self *SidecarHarnessesViewController) declineKey() {
	self.keyReads.drop()
	switch self.current().key.State {
	case SidecarHarnessKeyReading, SidecarHarnessKeyReview:
		self.setKey(&SidecarHarnessKey{State: SidecarHarnessKeyNone})
	}
	if review := self.undecided.take(); review != nil {
		self.decline(review)
	}
}

// Declines review after the answers before it. It counts once, so one that was answered stays as it was. It is not a send
// of the view's: a review is answered whoever is signed in by now.
func (self *SidecarHarnessesViewController) decline(review *sidecarHarnessKeyReview) {
	self.keySends.add(func() {
		sidecarViewCall(self.ownerCtx, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, review.decide(ctx, false)
		})
	})
}

// Whether a row is one of filter's.
func (self *SidecarHarnessRow) isIn(filter string) bool {
	switch self.Status {
	case SidecarHarnessWorking:
		return filter == SidecarHarnessFilterWorking
	case SidecarHarnessReady:
		return filter == SidecarHarnessFilterReady
	}
	return filter == SidecarHarnessFilterAway
}

// Whether text, in lower case, is in the names a row shows.
func (self *SidecarHarnessRow) has(text string) bool {
	if strings.Contains(strings.ToLower(self.Name), text) {
		return true
	}
	for i := range self.Agents.Len() {
		if strings.Contains(strings.ToLower(self.Agents.Get(i).Name), text) {
			return true
		}
	}
	return false
}

func (self *sidecarHarnessesAnswer) facts() sidecarHarnessesFacts {
	facts := sidecarHarnessesFacts{enclavesListed: self.enclavesListed, devicesDeniedBy: self.devicesDeniedBy, refused: self.refused}
	for _, row := range self.rows {
		if row.Kind == SidecarHarnessEnclave {
			facts.enclaveCount += 1
		} else {
			facts.deviceCount += 1
		}
		switch {
		case row.isIn(SidecarHarnessFilterWorking):
			facts.workingCount += 1
		case row.isIn(SidecarHarnessFilterReady):
			facts.readyCount += 1
		default:
			facts.awayCount += 1
		}
	}
	return facts
}

// The rows of filter, "" for all, with text in them.
func (self *sidecarHarnessesAnswer) matching(filter string, text string) []*SidecarHarnessRow {
	text = strings.ToLower(strings.TrimSpace(text))
	if filter == "" && text == "" {
		return self.rows
	}
	return slices.DeleteFunc(slices.Clone(self.rows), func(row *SidecarHarnessRow) bool {
		return filter != "" && !row.isIn(filter) || !row.has(text)
	})
}

// The list's source: the rows that match, out of the one answer the harnesses come as. Safe for concurrent use.
type sidecarHarnessPages struct {
	source sidecarHarnessesSource

	stateLock sync.Mutex
	// nil when it must be read
	answer *sidecarHarnessesAnswer
	// rises with each keep, so that a read begun before one does not undo it
	generation uint64
	filter     string
	query      string
}

// Pages answer from now on, nil to read it again.
func (self *sidecarHarnessPages) keep(answer *sidecarHarnessesAnswer) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answer = answer
	self.generation += 1
}

func (self *sidecarHarnessPages) limitTo(filter string, query string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.filter = filter
	self.query = query
}

func (self *sidecarHarnessPages) readPage(ctx context.Context, request *sidecarPageRequest[SidecarHarnessRow]) (*sidecarPage[SidecarHarnessRow], error) {
	for {
		answer, generation, filter, query := func() (*sidecarHarnessesAnswer, uint64, string, string) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.answer, self.generation, self.filter, self.query
		}()
		if answer != nil {
			page := sidecarPageOf(answer.matching(filter, query), request, compareSidecarHarnessRows)
			page.facts = answer.facts()
			return page, nil
		}
		answer, err := self.source.list(ctx)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.generation == generation {
				self.answer = answer
			}
		}()
	}
}

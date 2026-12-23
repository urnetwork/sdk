//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

// Settings and run review share a private, owner-bound projection (T38–41).
// A view never contains a selected value, its fingerprint or a saved value.
// Call actions off the main thread. The SDK owns all eligibility decisions.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Keep these untyped so gomobile exports them on every app platform.
const (
	// what waits for the person's decision, before what is decided
	SidecarPrivacySectionQuestions = "questions"
	SidecarPrivacySectionDecided   = "decided"
	// decided too, by a person who kept the value
	SidecarPrivacySectionKept  = "kept"
	SidecarPrivacySectionSaved = "saved"
)

// The most rows either list has while the two are on one page (T40, T41).
const sidecarPrivacyPageRowCount = 12

// What the page says of a redaction, before it and after it (NoteId).
const (
	SidecarPrivacyNoteNone = ""
	// commits aren't changed, so a password or key that is in one is to be changed
	SidecarPrivacyNoteCommits = "commits"
)

// One decision or saved-input row. The ordinal belongs to the displayed
// version and is never a durable id or a credential handle.
type SidecarPrivacyRow struct {
	// The same row while this controller is open, and nothing outside it.
	Key string
	// its place among all the rows of its list, which an action names. It is the
	// place in the list read here only while nothing narrows it.
	Index int
	// a SidecarPrivacySection constant
	SectionId string
	Kind      string
	// Of a decision, what Kind is a name of: a provider's format where it is
	// "vendor", else this app's own rule, which no page names.
	KindClass     string
	State         string
	Label         string
	MaskedContext string
	Tail          string
	Run           string
	Place         string
	DecidedBy     string
	DecidedMs     int64
	Destination   string
	FirstSeenMs   int64
	LastUsedMs    int64
	Kept          bool
	CanRedact     bool
	CanKeep       bool
	CanRedactAll  bool
	CanErase      bool
	Recommended   bool
	// where it can be redacted, a SidecarPrivacyNote* value to show beside Redact
	NoteId  string
	Caveats *SidecarPrivacyCaveatList
	Version int64
}

// One prior recipient. Possible is set for tentative delivery evidence.
type SidecarPrivacyCaveat struct {
	Kind     string
	Provider string
	Model    string
	Label    string
	AtMs     int64
	Possible bool
	Rotate   bool
}

// The ordered caveats for one row or a preview.
type SidecarPrivacyCaveatList struct {
	exportedList[*SidecarPrivacyCaveat]
}

// Questions precede decisions. Saved inputs have a separate list.
type SidecarPrivacyRowList struct {
	exportedList[*SidecarPrivacyRow]
}

// A local preview names only matched kinds and times, never the matched
// text or the previous export's contents.
type SidecarPrivacyPreview struct {
	PlaceCount  int
	RunCount    int
	ExportCount int
	// Only verified repository URLs, with no file paths.
	FileRepositories *StringList
	Complete         bool
	Standalone       bool
	Sample           bool
	Places           *SidecarPrivacyRowList
	Caveats          *SidecarPrivacyCaveatList
	// a SidecarPrivacyNote* value, to show before the person confirms
	NoteId  string
	Version int64
}

// A single application snapshot. A missing vault is independent of an
// unreadable list. Never imply that an earlier copy has been removed.
type SidecarPrivacySnapshot struct {
	Version int64
	// nothing was read since Start, so empty lists say nothing
	Loading             bool
	Busy                bool
	DeviceOnly          bool
	ListUnavailable     bool
	SavedUnavailable    bool
	RewritePending      bool
	RescanPending       bool
	TeamDeliveryPending bool
	// after a redaction, a SidecarPrivacyNote* value until the next decision
	NoteId    string
	Questions int
	// how many there are before SetSearch and SetSection
	DecidedCount int
	KeptCount    int
	SavedCount   int
	// one of the two lists is long, so each has a page of its own (T40, T41)
	Split   bool
	Run     string
	Entries *SidecarPrivacyRowList
	Saved   *SidecarPrivacyRowList
	Preview *SidecarPrivacyPreview
}

// What the person looks for in a long list.
type sidecarPrivacyFilter struct {
	// a SidecarPrivacySection constant, "" for every one
	sectionId string
	// in lower case, "" for every row
	text string
}

// Whether the row is one the person looks for: by what the page calls it, and
// never by what is around the value.
func (self sidecarPrivacyFilter) shows(row *SidecarPrivacyRow) bool {
	if self.sectionId != "" && row.SectionId != SidecarPrivacySectionSaved && row.SectionId != self.sectionId {
		return false
	}
	words := []string{row.Label, row.Destination, row.Tail, row.Place}
	if row.KindClass == string(sidecar.ScrubClassVendor) {
		words = append(words, row.Kind)
	}
	return strings.Contains(strings.ToLower(strings.Join(words, "\n")), self.text)
}

// The rows of a list that are shown.
func (self sidecarPrivacyFilter) narrow(rows *SidecarPrivacyRowList) *SidecarPrivacyRowList {
	if rows == nil || self == (sidecarPrivacyFilter{}) {
		return rows
	}
	shown := &SidecarPrivacyRowList{}
	for _, row := range rows.getAll() {
		if self.shows(row) {
			shown.Add(row)
		}
	}
	return shown
}

// A new version can be read. Several field changes produce one callback.
type SidecarPrivacyListener interface{ PrivacyChanged() }

// Calls carry the exact confirmation shown, independent of whether the
// app subsequently mutates a row it holds.
type sidecarPrivacyRecord struct {
	id        string
	ask       string
	canKeep   bool
	canRedact bool
}

// The complete state owned by a single screen. Only the selected bytes
// are sensitive. Stop, cancellation and every new action clear them.
type sidecarPrivacyState struct {
	snapshot SidecarPrivacySnapshot
	// the version the rows and the selection came with. What the person looks for
	// raises the snapshot's and leaves this one.
	readVersion int64
	// a read ended since Start, with an answer or without
	loaded    bool
	records   []sidecarPrivacyRecord
	saved     []sidecar.HumanSecret
	selection []byte
	scope     sidecarAutoApprovalsRemoteScope
}

// One operation at a time. No lock is held during reads, writes, or
// callbacks. A result from an earlier lifecycle cannot repopulate a view.
type SidecarPrivacyViewController struct {
	ctx        context.Context
	cancel     context.CancelFunc
	redactions *SidecarRedactions
	run        string
	stateLock  sync.Mutex
	state      sidecarPrivacyState
	active     bool
	abort      context.CancelFunc
	listeners  *connect.CallbackList[SidecarPrivacyListener]
	// each row's key by its own id, for one paired identity
	keys   map[string]string
	filter sidecarPrivacyFilter
}

// Opens on a local or paired app even if the VPN is disconnected.
func (self *Sidecar) OpenPrivacyViewController() *SidecarPrivacyViewController {
	view, _ := traceWithReturn(func() *SidecarPrivacyViewController {
		redactions := self.Redactions()
		if redactions == nil {
			return nil
		}
		ctx, cancel := context.WithCancel(redactions.ctx)
		controller := &SidecarPrivacyViewController{
			ctx: ctx, cancel: cancel, redactions: redactions, listeners: connect.NewCallbackList[SidecarPrivacyListener](),
		}
		controller.state.snapshot.Version = 1
		context.AfterFunc(ctx, controller.Stop)
		return controller
	})
	return view
}

// Limit an inline card to questions on precisely this run. It must
// never fetch saved inputs or show a different run's questions.
func (self *Sidecar) OpenRunPrivacyViewController(run string) *SidecarPrivacyViewController {
	if run == "" {
		return nil
	}
	view := self.OpenPrivacyViewController()
	if view != nil {
		view.run = run
	}
	return view
}

// Subscribe before the first read. No callback carries a value.
func (self *SidecarPrivacyViewController) AddListener(listener SidecarPrivacyListener) Sub {
	id := self.listeners.Add(listener)
	return newSub(func() { self.listeners.Remove(id) })
}

// Publish the completed operation, including a disabled or empty view.
func (self *SidecarPrivacyViewController) notify() {
	for _, listener := range self.listeners.Get() {
		connect.HandleError(listener.PrivacyChanged)
	}
}

// Capture the paired identity at both ends of a request.
func (self *SidecarPrivacyViewController) scope() sidecarAutoApprovalsRemoteScope {
	if remote := self.redactions.args.remote; remote != nil {
		return sidecarAutoApprovalsRemoteScopeOf(remote)
	}
	return sidecarAutoApprovalsRemoteScope{}
}

// Read a detached view. Native binding setters must never influence the
// decision made for an already-approved screen.
func (self *SidecarPrivacyViewController) GetSnapshot() *SidecarPrivacySnapshot {
	scope := self.scope()
	snapshot, filter := func() (SidecarPrivacySnapshot, sidecarPrivacyFilter) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.active && (scope.closed || scope != self.state.scope || self.ctx.Err() != nil) {
			self.discardWithLock(scope)
		}
		if !self.active {
			return SidecarPrivacySnapshot{Version: self.state.snapshot.Version, ListUnavailable: true, SavedUnavailable: true}, self.filter
		}
		snapshot := self.state.snapshot
		snapshot.Loading = !self.state.loaded
		return snapshot, self.filter
	}()
	snapshot.Entries, snapshot.Saved = filter.narrow(snapshot.Entries), filter.narrow(snapshot.Saved)
	data, err := json.Marshal(snapshot)
	var detached SidecarPrivacySnapshot
	if err != nil || json.Unmarshal(data, &detached) != nil {
		return &SidecarPrivacySnapshot{Version: snapshot.Version, ListUnavailable: true, SavedUnavailable: true}
	}
	return &detached
}

// Shows only the rows with text in what the page calls them, "" for every row.
func (self *SidecarPrivacyViewController) SetSearch(text string) {
	self.setFilter(func(filter *sidecarPrivacyFilter) { filter.text = strings.ToLower(strings.TrimSpace(text)) })
}

// Shows only the entries of a SidecarPrivacySection, "" for every one.
func (self *SidecarPrivacyViewController) SetSection(sectionId string) {
	self.setFilter(func(filter *sidecarPrivacyFilter) { filter.sectionId = sectionId })
}

// Reads nothing, and leaves what was shown before it as good to act on.
func (self *SidecarPrivacyViewController) setFilter(set func(*sidecarPrivacyFilter)) {
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		held := self.filter
		set(&self.filter)
		if self.filter == held {
			return false
		}
		self.state.snapshot.Version++
		return true
	}()
	if changed {
		self.notify()
	}
}

// Starts with a fresh read rather than exposing the previous session.
func (self *SidecarPrivacyViewController) Start() {
	self.stateLock.Lock()
	if self.active || self.ctx.Err() != nil {
		self.stateLock.Unlock()
		return
	}
	self.active = true
	self.stateLock.Unlock()
	go connect.HandleError(func() { _ = self.Refresh() })
}

// Retire pending confirmation and previously displayed rows together.
func (self *SidecarPrivacyViewController) Stop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.active = false
	self.discardWithLock(sidecarAutoApprovalsRemoteScope{})
}

// Drop the displayed identity's buffers and stop any pending call before
// allowing the next session to claim an action.
func (self *SidecarPrivacyViewController) discardWithLock(scope sidecarAutoApprovalsRemoteScope) {
	if self.abort != nil {
		self.abort()
		self.abort = nil
	}
	clear(self.state.selection)
	self.keys = nil
	self.filter = sidecarPrivacyFilter{}
	version := self.state.snapshot.Version + 1
	self.state = sidecarPrivacyState{scope: scope, readVersion: version, snapshot: SidecarPrivacySnapshot{
		Version: version, ListUnavailable: true, SavedUnavailable: true,
	}}
}

// Close ends the controller, leaving the shared Sidecar in service.
func (self *SidecarPrivacyViewController) Close() { self.cancel(); self.Stop() }

// Only one operation claims a displayed version. When the owner changes,
// its selection cannot be confirmed or its previous rows shown.
func (self *SidecarPrivacyViewController) perform(version int64, work func(*SidecarRedactions, *sidecarPrivacyState) error) error {
	return traceWithError(func() error {
		scope := self.scope()
		self.stateLock.Lock()
		if self.state.scope != scope {
			self.discardWithLock(scope)
			if version != 0 {
				self.stateLock.Unlock()
				return sidecar.ErrSidecarClosed
			}
		}
		if self.ctx.Err() != nil || !self.active || self.state.snapshot.Busy || scope.closed ||
			(version != 0 && (version < self.state.readVersion || self.state.snapshot.Version < version || self.state.scope != scope)) {
			self.stateLock.Unlock()
			return sidecar.ErrSidecarClosed
		}
		next := self.state
		ctx, cancel := context.WithCancel(self.ctx)
		defer cancel()
		self.abort = cancel
		self.state.selection = nil
		current := next.snapshot.Version + 1
		self.state.snapshot = next.snapshot.busy(current)
		self.state.readVersion = current
		self.state.scope = scope
		self.stateLock.Unlock()
		self.notify()
		defer func() { clear(next.selection) }()
		next.scope = scope
		operation := &SidecarRedactions{
			args:    self.redactions.args,
			ctx:     ctx,
			cancel:  cancel,
			current: func() bool { return scope == self.scope() },
		}
		err := work(operation, &next)
		stale := self.scope() != scope || self.ctx.Err() != nil
		self.stateLock.Lock()
		if !self.active || self.state.readVersion != current {
			self.stateLock.Unlock()
			return sidecar.ErrSidecarClosed
		}
		self.abort = nil
		if stale || err != nil {
			clear(next.selection)
			next = sidecarPrivacyState{snapshot: SidecarPrivacySnapshot{ListUnavailable: true, SavedUnavailable: true}}
		}
		next.loaded = true
		next.readVersion = self.state.snapshot.Version + 1
		next.snapshot.stamp(next.readVersion)
		self.state = next
		next.selection = nil
		self.stateLock.Unlock()
		self.notify()
		if stale {
			return sidecar.ErrSidecarClosed
		}
		return err
	})
}

// What stays on the screen while an action runs: the rows, with nothing to do on
// them, and never a preview.
func (self SidecarPrivacySnapshot) busy(version int64) SidecarPrivacySnapshot {
	held := func(rows *SidecarPrivacyRowList) *SidecarPrivacyRowList {
		if rows == nil {
			return nil
		}
		list := &SidecarPrivacyRowList{}
		for _, row := range rows.getAll() {
			copied := *row
			copied.CanRedact, copied.CanKeep, copied.CanRedactAll, copied.CanErase = false, false, false, false
			copied.Version = version
			list.Add(&copied)
		}
		return list
	}
	self.Version, self.Busy, self.Preview = version, true, nil
	self.Entries, self.Saved = held(self.Entries), held(self.Saved)
	return self
}

// Every row and the preview carry the version they are shown with.
func (self *SidecarPrivacySnapshot) stamp(version int64) {
	self.Version = version
	lists := []*SidecarPrivacyRowList{self.Entries, self.Saved}
	if self.Preview != nil {
		self.Preview.Version = version
		lists = append(lists, self.Preview.Places)
	}
	for _, list := range lists {
		if list != nil {
			for _, row := range list.getAll() {
				row.Version = version
			}
		}
	}
}

// The key of the row whose own id, which the app never holds, is id.
func (self *SidecarPrivacyViewController) keyOf(id string) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.keys == nil {
		self.keys = map[string]string{}
	}
	key, ok := self.keys[id]
	if !ok {
		key = strconv.Itoa(len(self.keys) + 1)
		self.keys[id] = key
	}
	return key
}

// Each provider caveat carries the label recorded when the text left.
func sidecarPrivacyCaveats(caveats []sidecar.RedactionCaveat) *SidecarPrivacyCaveatList {
	result := &SidecarPrivacyCaveatList{}
	for _, caveat := range caveats {
		sent := caveat.Sent
		result.Add(&SidecarPrivacyCaveat{Kind: sent.Kind, Provider: sent.Provider, Model: sent.Model, Label: sent.Label, AtMs: sent.AtMs, Possible: caveat.Possible, Rotate: caveat.Rotate})
	}
	return result
}

// Read each list independently. Read-only metadata is all a saved row
// can contain. The full signed destination stays with the SDK.
func (self *SidecarPrivacyViewController) read(operation *SidecarRedactions, state *sidecarPrivacyState) error {
	clear(state.selection)
	state.selection = nil
	state.records = nil
	state.saved = nil
	view := SidecarPrivacySnapshot{Run: self.run, DeviceOnly: true, Entries: &SidecarPrivacyRowList{}, Saved: &SidecarPrivacyRowList{},
		RewritePending: state.snapshot.RewritePending, NoteId: state.snapshot.NoteId}
	raw, err := operation.List()
	var list sidecar.RedactionListView
	view.ListUnavailable = err != nil || json.Unmarshal([]byte(raw), &list) != nil
	if !view.ListUnavailable {
		view.DeviceOnly = list.DeviceOnly
		view.RewritePending = view.RewritePending || list.HistoryRewritePending
		view.RescanPending = list.RescanPending
		view.TeamDeliveryPending = list.TeamDeliveryPending
		runs := map[string]string{}
		for _, ask := range list.Asks {
			if ask != nil && ask.RunId != nil && ask.Open() {
				runs[ask.Id] = ask.RunId.String()
			}
		}
		for _, pending := range []bool{true, false} {
			for _, entry := range list.Entries {
				if entry == nil || entry.Id == "" || (entry.State == sidecar.RedactionStateAsked) != pending {
					continue
				}
				if self.run != "" && (!pending || runs[entry.AskId] != self.run) {
					continue
				}
				if pending {
					view.Questions++
				}
				row := &SidecarPrivacyRow{
					Key: self.keyOf("entry " + entry.Id), Index: len(state.records), SectionId: SidecarPrivacySectionDecided,
					Kind: entry.Rule, KindClass: string(entry.Class), State: string(entry.State), MaskedContext: entry.Surroundings,
					Tail: entry.LastCharacters, FirstSeenMs: entry.FirstSeenMs, Place: entry.FirstSeenPlace, DecidedBy: entry.DecidedBy, DecidedMs: entry.DecidedMs,
					Kept: entry.State == sidecar.RedactionStateKept, CanRedact: pending || entry.State == sidecar.RedactionStateKept, CanKeep: pending,
					CanRedactAll: pending && entry.AskId != "", Recommended: pending && entry.RedactRecommended(),
					Caveats: sidecarPrivacyCaveats(entry.Caveats()),
				}
				switch {
				case pending:
					row.SectionId = SidecarPrivacySectionQuestions
				case row.Kept:
					row.SectionId = SidecarPrivacySectionKept
					view.KeptCount++
				default:
					view.DecidedCount++
				}
				if row.CanRedact {
					row.NoteId = SidecarPrivacyNoteCommits
				}
				if entry.FirstSeenRunId != nil {
					row.Run = entry.FirstSeenRunId.String()
				}
				view.Entries.Add(row)
				state.records = append(state.records, sidecarPrivacyRecord{id: entry.Id, ask: entry.AskId, canKeep: row.CanKeep, canRedact: row.CanRedact})
			}
		}
	}
	if self.run != "" {
		state.snapshot = view
		return nil
	}
	state.saved, err = operation.savedSecrets(nil)
	view.SavedUnavailable = err != nil
	if err == nil {
		for i, entry := range state.saved {
			view.Saved.Add(&SidecarPrivacyRow{Key: self.keyOf(sidecarPrivacySavedId(&entry)), Index: i, SectionId: SidecarPrivacySectionSaved, Kind: entry.Kind, Label: entry.Name, Destination: entry.Destination.Origin,
				FirstSeenMs: entry.SavedAtMs, LastUsedMs: entry.LastUsedAtMs, CanErase: true})
		}
	}
	view.SavedCount = view.Saved.Len()
	view.Split = sidecarPrivacyPageRowCount < max(view.Entries.Len(), view.SavedCount)
	state.snapshot = view
	return nil
}

// A saved value has no id: its name, where it is bound and when it was saved are
// one, as Erase matches it.
func sidecarPrivacySavedId(entry *sidecar.HumanSecret) string {
	return fmt.Sprintf("saved %q %q %d", entry.Name, entry.Destination.Origin, entry.SavedAtMs)
}

// Reads new questions, cancelling any previous selection.
func (self *SidecarPrivacyViewController) Refresh() error {
	return self.perform(0, self.read)
}

// The UI supplies only the current ordinal and an explicit choice.
func (self *SidecarPrivacyViewController) Decide(version int64, index int, keep bool, all bool) error {
	if version <= 0 {
		return sidecar.ErrRedactionAnswer
	}
	return self.perform(version, func(operation *SidecarRedactions, state *sidecarPrivacyState) error {
		if index < 0 || index >= len(state.records) {
			return sidecar.ErrRedactionAnswer
		}
		item := state.records[index]
		if (keep && (!item.canKeep || all)) || (!keep && !item.canRedact) || (all && (!item.canKeep || item.ask == "")) {
			return sidecar.ErrRedactionAnswer
		}
		answer := sidecar.RedactionAnswerRedact
		if keep {
			answer = sidecar.RedactionAnswerKeep
		}
		decisions := []sidecar.RedactionDecision{}
		for i, target := range state.records {
			if i == index || (all && target.canKeep && item.ask == target.ask) {
				decisions = append(decisions, sidecar.RedactionDecision{EntryId: target.id, Answer: answer})
			}
		}
		data, err := json.Marshal(decisions)
		if err != nil {
			return err
		}
		result, err := operation.Decide(string(data))
		if err != nil {
			return err
		}
		var decided sidecar.RedactionDecided
		if json.Unmarshal([]byte(result), &decided) != nil {
			return sidecar.ErrRedactionAnswer
		}
		state.snapshot.RewritePending = state.snapshot.RewritePending || decided.HistoryRewritePending
		state.snapshot.NoteId = SidecarPrivacyNoteNone
		if !keep {
			state.snapshot.NoteId = SidecarPrivacyNoteCommits
		}
		return self.read(operation, state)
	})
}

// The prior item must still match the exact name, binding and timestamps.
func (self *SidecarPrivacyViewController) Erase(version int64, index int) error {
	if version <= 0 {
		return sidecar.ErrHumanInputField
	}
	return self.perform(version, func(operation *SidecarRedactions, state *sidecarPrivacyState) error {
		if index < 0 || index >= len(state.saved) {
			return sidecar.ErrHumanInputField
		}
		if _, err := operation.savedSecrets(&state.saved[index]); err != nil {
			return err
		}
		state.snapshot.NoteId = SidecarPrivacyNoteNone
		return self.read(operation, state)
	})
}

// Called directly from a selection. No clipboard, history or chat copy.
func (self *SidecarPrivacyViewController) Preview(version int64, value []byte) error {
	if version <= 0 {
		return sidecar.ErrRedactionAnswer
	}
	return self.perform(version, func(operation *SidecarRedactions, state *sidecarPrivacyState) error {
		clear(state.selection)
		state.selection = bytes.Clone(value)
		raw, err := operation.Preview(state.selection)
		if err != nil {
			return err
		}
		var preview sidecar.RedactionPreview
		if json.Unmarshal([]byte(raw), &preview) != nil || preview.Length != len(value) {
			return sidecar.ErrRedactionAnswer
		}
		view := &SidecarPrivacyPreview{PlaceCount: preview.PlaceCount, RunCount: preview.RunCount, ExportCount: len(preview.Exports),
			Sample: preview.Sample, Complete: preview.PlacesCounted, Standalone: preview.Standalone,
			FileRepositories: NewStringList(), Places: &SidecarPrivacyRowList{}, Caveats: sidecarPrivacyCaveats(preview.Caveats), NoteId: SidecarPrivacyNoteCommits}
		for _, repo := range preview.FileRepositories {
			view.FileRepositories.Add(repo)
		}
		for _, place := range preview.Places {
			view.Places.Add(&SidecarPrivacyRow{Kind: place.Kind, FirstSeenMs: place.AtMs})
		}
		state.snapshot = SidecarPrivacySnapshot{Run: self.run, Preview: view, DeviceOnly: state.snapshot.DeviceOnly}
		state.records = nil
		state.saved = nil
		return nil
	})
}

// Confirm exactly the pending selection or clear it without any write.
func (self *SidecarPrivacyViewController) ConfirmPreview(version int64, confirm bool) error {
	if version <= 0 {
		return sidecar.ErrRedactionAnswer
	}
	return self.perform(version, func(operation *SidecarRedactions, state *sidecarPrivacyState) error {
		if state.snapshot.Preview == nil || len(state.selection) == 0 {
			return sidecar.ErrRedactionAnswer
		}
		if confirm {
			result, err := operation.Redact(state.selection)
			if err != nil {
				return err
			}
			var decided sidecar.RedactionDecided
			if json.Unmarshal([]byte(result), &decided) != nil {
				return sidecar.ErrRedactionAnswer
			}
			state.snapshot.RewritePending = decided.HistoryRewritePending
			state.snapshot.NoteId = SidecarPrivacyNoteCommits
		}
		return self.read(operation, state)
	})
}

//go:build !ios_extension && !sidecar_http && !js

// Settings and run review share a private, owner-bound projection (T38–41).
// A view never contains a selected value, its fingerprint or a saved value.
// Call actions off the main thread. The SDK owns all eligibility decisions.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// One decision or saved-input row. The ordinal belongs to the displayed
// version and is never a durable id or a credential handle.
type SidecarPrivacyRow struct {
	Kind          string
	State         string
	Label         string
	MaskedContext string
	Tail          string
	Run           string
	Place         string
	DecidedBy     string
	Destination   string
	FirstSeenMs   int64
	LastUsedMs    int64
	Kept          bool
	CanRedact     bool
	CanKeep       bool
	CanRedactAll  bool
	CanErase      bool
	Recommended   bool
	// How far a redaction came across the person's devices: "Redacting: waits for dana-phone", then "Redacted from 14
	// places on 3 devices". Empty until a device has said so.
	Progress string
	// What else it took out of history, a model provider's encrypted reasoning. Empty for nothing.
	Reasoning string
	Caveats   *SidecarPrivacyCaveatList
	Version   int64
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

// One file an attached harness keeps itself that holds a redacted value, or one the person had redacted there too
// (T39): State and Reason are sidecar's RedactionStore values. CanRedact offers "Redact there too", asked each time.
type SidecarPrivacyStore struct {
	Harness string
	Kind    string
	// Its path on this device, the value itself masked.
	Path  string
	Count int
	// Places that keep the value, since the harness reads them itself.
	Left int
	// It stands in reasoning its provider sealed, so the session may not resume.
	Sealed    bool
	State     string
	Reason    string
	CanRedact bool
	Version   int64
}

// The files of one answer, then the ones still waiting or done.
type SidecarPrivacyStoreList struct {
	exportedList[*SidecarPrivacyStore]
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
	// The record's entries that hold it, then where it stands as T39 counts it: runs, the memory's notes, threads,
	// other records and exports.
	PlaceCount  int
	RunCount    int
	MemoryCount int
	ThreadCount int
	OtherCount  int
	ExportCount int
	// Only verified repository URLs, with no file paths.
	FileRepositories *StringList
	Complete         bool
	Standalone       bool
	Sample           bool
	Places           *SidecarPrivacyRowList
	Caveats          *SidecarPrivacyCaveatList
	// Nothing on record says that the text left the person's devices in the clear, or could have.
	NeverLeft bool
	Version   int64
}

// A single application snapshot. A missing vault is independent of an
// unreadable list. Never imply that an earlier copy has been removed.
type SidecarPrivacySnapshot struct {
	Version             int64
	Busy                bool
	DeviceOnly          bool
	ListUnavailable     bool
	SavedUnavailable    bool
	RewritePending      bool
	RescanPending       bool
	TeamDeliveryPending bool
	// How many entries of the Team's record this person's devices flag to its Owners and Admins, and how many are flagged
	// to this person, to erase or as their author. "ur redactions" names them.
	TeamNoticeCount int
	TeamFlagCount   int
	// After an answer that redacted a value, the places no program reaches, to show with its result.
	Unreached string
	// With it, each place the value went that no redaction changes, once each. ExportCount is how many exports hold it and
	// NeverLeft says that the record knows of no place outside the person's devices: both are of a value the person
	// redacted themselves (ConfirmPreview), whose history was read, and 0 and false after an answer to a question.
	Caveats     *SidecarPrivacyCaveatList
	ExportCount int
	NeverLeft   bool
	Questions   int
	Run         string
	Entries     *SidecarPrivacyRowList
	Saved       *SidecarPrivacyRowList
	Preview     *SidecarPrivacyPreview
	// The attached harnesses' own files for the newest redaction here. More of them may be found by SearchStores
	// while StoresRemaining is set, and may hold it unfound while StoresIncomplete is.
	Stores           *SidecarPrivacyStoreList
	StoresRemaining  bool
	StoresIncomplete bool
	// The harnesses that met the value and keep files that can't be searched.
	StoresUnsearched *StringList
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
	snapshot  SidecarPrivacySnapshot
	records   []sidecarPrivacyRecord
	saved     []sidecar.HumanSecret
	selection []byte
	scope     sidecarAutoApprovalsRemoteScope
	// the entries of the newest redaction, what it named, and the id of each store shown
	storeEntryIds []string
	stores        *sidecar.RedactionStoresView
	storeIds      []string
	// the answer given in this operation turned a value to redact, until the read after it
	answered bool
	// what the newest answer said of the value it redacted, the zero value after one that redacted nothing
	decided sidecar.RedactionDecided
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
}

// Opens against the selected network, independently of the VPN's session.
func (self *viewControllerManager) OpenSidecarPrivacyViewController(owner *Sidecar) *SidecarPrivacyViewController {
	if owner == nil {
		return nil
	}
	view := owner.OpenPrivacyViewController()
	if view != nil {
		self.openViewController(view)
	}
	return view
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
	snapshot := func() SidecarPrivacySnapshot {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.active && (scope.closed || scope != self.state.scope || self.ctx.Err() != nil) {
			self.discardWithLock(scope)
		}
		if !self.active {
			return SidecarPrivacySnapshot{Version: self.state.snapshot.Version, ListUnavailable: true, SavedUnavailable: true}
		}
		return self.state.snapshot
	}()
	data, err := json.Marshal(snapshot)
	var detached SidecarPrivacySnapshot
	if err != nil || json.Unmarshal(data, &detached) != nil {
		return &SidecarPrivacySnapshot{Version: snapshot.Version, ListUnavailable: true, SavedUnavailable: true}
	}
	return &detached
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
	self.state = sidecarPrivacyState{scope: scope, snapshot: SidecarPrivacySnapshot{
		Version: self.state.snapshot.Version + 1, ListUnavailable: true, SavedUnavailable: true,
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
			(version != 0 && (self.state.snapshot.Version != version || self.state.scope != scope)) {
			self.stateLock.Unlock()
			return sidecar.ErrSidecarClosed
		}
		next := self.state
		ctx, cancel := context.WithCancel(self.ctx)
		defer cancel()
		self.abort = cancel
		self.state.selection = nil
		current := next.snapshot.Version + 1
		self.state.snapshot = SidecarPrivacySnapshot{Version: current, Busy: true}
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
		if !self.active || self.state.snapshot.Version != current {
			self.stateLock.Unlock()
			return sidecar.ErrSidecarClosed
		}
		self.abort = nil
		if stale || err != nil {
			clear(next.selection)
			next = sidecarPrivacyState{snapshot: SidecarPrivacySnapshot{ListUnavailable: true, SavedUnavailable: true}}
		}
		next.snapshot.Version = current + 1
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

// Each provider caveat carries the label recorded when the text left. Several values of one answer may have gone to one
// place, which is said once, as `ur redact` says it.
func sidecarPrivacyCaveats(caveats []sidecar.RedactionCaveat) *SidecarPrivacyCaveatList {
	result := &SidecarPrivacyCaveatList{}
	for _, caveat := range caveats {
		sent := caveat.Sent
		row := SidecarPrivacyCaveat{Kind: sent.Kind, Provider: sent.Provider, Model: sent.Model, Label: sent.Label, AtMs: sent.AtMs, Possible: caveat.Possible, Rotate: caveat.Rotate}
		if !slices.ContainsFunc(result.getAll(), func(other *SidecarPrivacyCaveat) bool { return *other == row }) {
			result.Add(&row)
		}
	}
	return result
}

// Read each list independently. Read-only metadata is all a saved row
// can contain. The full signed destination stays with the SDK.
func (self *SidecarPrivacyViewController) read(operation *SidecarRedactions, state *sidecarPrivacyState) error {
	defer func() { state.answered = false }()
	clear(state.selection)
	state.selection = nil
	state.records = nil
	state.saved = nil
	version := state.snapshot.Version + 2
	view := SidecarPrivacySnapshot{Run: self.run, DeviceOnly: true, Entries: &SidecarPrivacyRowList{}, Saved: &SidecarPrivacyRowList{}, RewritePending: state.snapshot.RewritePending || state.answered}
	raw, err := operation.List()
	var list sidecar.RedactionListView
	view.ListUnavailable = err != nil || json.Unmarshal([]byte(raw), &list) != nil
	view.addStores(state, list.Stores, version)
	view.Unreached, view.Caveats = state.decided.Unreached, sidecarPrivacyCaveats(state.decided.Caveats)
	view.ExportCount, view.NeverLeft = len(state.decided.Exports), state.decided.NeverLeft
	if !view.ListUnavailable {
		view.DeviceOnly = list.DeviceOnly
		// the list says when every device's history is rewritten; an answer just given may not have reached it
		view.RewritePending = state.answered || list.HistoryRewritePending
		view.RescanPending = list.RescanPending
		view.TeamDeliveryPending = list.TeamDeliveryPending
		view.TeamNoticeCount, view.TeamFlagCount = list.TeamNoticeCount, len(list.TeamFlags)+list.TeamFlagMoreCount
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
					Kind: entry.Rule, State: string(entry.State), MaskedContext: entry.Surroundings,
					Tail: entry.LastCharacters, FirstSeenMs: entry.FirstSeenMs, Place: entry.FirstSeenPlace, DecidedBy: entry.DecidedBy,
					Kept: entry.State == sidecar.RedactionStateKept, CanRedact: pending || entry.State == sidecar.RedactionStateKept, CanKeep: pending,
					CanRedactAll: pending && entry.AskId != "", Recommended: pending && entry.RedactRecommended(),
					Caveats: sidecarPrivacyCaveats(entry.Caveats()), Version: version,
				}
				if progress := list.Progress[entry.Id]; progress != nil {
					row.Progress, row.Reasoning = progress.Text(), progress.ReasoningText()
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
		for _, entry := range state.saved {
			view.Saved.Add(&SidecarPrivacyRow{Kind: entry.Kind, Label: entry.Name, Destination: entry.Destination.Origin,
				FirstSeenMs: entry.SavedAtMs, LastUsedMs: entry.LastUsedAtMs, CanErase: true, Version: version})
		}
	}
	state.snapshot = view
	return nil
}

// Lists the files the newest redaction named, then what the person accepted before. A file accepted since reads as the
// list has it.
func (self *SidecarPrivacySnapshot) addStores(state *sidecarPrivacyState, accepted []*sidecar.RedactionStore, version int64) {
	self.Stores, self.StoresUnsearched = &SidecarPrivacyStoreList{}, NewStringList()
	state.storeIds = nil
	stores := []*sidecar.RedactionStore{}
	if state.stores != nil {
		stores = append(stores, state.stores.Stores...)
		// an answer with no list at all looked at nothing yet
		self.StoresRemaining, self.StoresIncomplete = state.stores.Remaining != 0 || state.stores.Stores == nil, !state.stores.Checked
		for _, name := range state.stores.Unsearched {
			self.StoresUnsearched.Add(name)
		}
	}
	for _, store := range append(stores, accepted...) {
		if store == nil || slices.Contains(state.storeIds, store.Id) {
			continue
		}
		if store.State != sidecar.RedactionStoreOffered {
			if index := slices.IndexFunc(accepted, func(other *sidecar.RedactionStore) bool { return other != nil && other.Id == store.Id }); 0 <= index {
				store = accepted[index]
			}
		}
		self.Stores.Add(&SidecarPrivacyStore{Harness: store.Name, Kind: store.Kind, Path: store.Path, Count: store.Count, Left: store.Left, Sealed: store.Sealed,
			State: store.State, Reason: store.Reason, CanRedact: store.State == sidecar.RedactionStoreOffered, Version: version})
		state.storeIds = append(state.storeIds, store.Id)
	}
}

// Keeps what a redaction's answer named of the harnesses' own files, for the next read to list.
func (self *sidecarPrivacyState) takeStores(entryIds []string, view *sidecar.RedactionStoresView) {
	self.storeEntryIds, self.stores = entryIds, view
}

// Looks through the harnesses' own files for the redacted value at index of Entries, or, with an index below 0, on
// through them for the newest redaction here.
func (self *SidecarPrivacyViewController) SearchStores(version int64, index int) error {
	if version <= 0 {
		return sidecar.ErrRedactionAnswer
	}
	return self.perform(version, func(operation *SidecarRedactions, state *sidecarPrivacyState) error {
		if 0 <= index {
			if index >= len(state.records) || state.records[index].canRedact {
				return sidecar.ErrRedactionAnswer
			}
			id := state.records[index].id
			if !slices.Contains(state.decided.EntryIds, id) {
				// who was sent the newest value is not said beside the files of another one
				state.decided = sidecar.RedactionDecided{EntryIds: []string{id}, Unreached: state.decided.Unreached}
			}
			state.takeStores([]string{id}, nil)
		}
		entryIds, err := json.Marshal(state.storeEntryIds)
		if err != nil {
			return err
		}
		return self.answerStores(operation, state, func() (string, error) { return operation.Stores(string(entryIds)) })
	})
}

// "Redact there too": the person's answer for the file at index, or with all, for every one of its harness's offered
// here. One its harness still has open is rewritten when that session ends.
func (self *SidecarPrivacyViewController) RedactStore(version int64, index int, all bool) error {
	if version <= 0 {
		return sidecar.ErrRedactionAnswer
	}
	return self.perform(version, func(operation *SidecarRedactions, state *sidecarPrivacyState) error {
		if index < 0 || index >= len(state.storeIds) || state.stores == nil {
			return sidecar.ErrRedactionAnswer
		}
		offers := map[string]*sidecar.RedactionStore{}
		for _, store := range state.stores.Stores {
			if store != nil && store.State == sidecar.RedactionStoreOffered {
				offers[store.Id] = store
			}
		}
		chosen := offers[state.storeIds[index]]
		if chosen == nil {
			return sidecar.ErrRedactionAnswer
		}
		ids := []string{chosen.Id}
		if all {
			for _, id := range state.storeIds {
				if store := offers[id]; store != nil && store != chosen && store.Harness == chosen.Harness {
					ids = append(ids, id)
				}
			}
		}
		storeIds, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		entryIds, err := json.Marshal(state.storeEntryIds)
		if err != nil {
			return err
		}
		remaining, checked, unsearched := state.stores.Remaining, state.stores.Checked, state.stores.Unsearched
		err = self.answerStores(operation, state, func() (string, error) { return operation.RedactStores(string(entryIds), string(storeIds)) })
		if err == nil {
			// the answer names the files alone: what the search did not reach is as it was
			state.stores.Remaining, state.stores.Checked, state.stores.Unsearched = remaining, checked, unsearched
			state.snapshot.StoresRemaining, state.snapshot.StoresIncomplete = remaining != 0, !checked
			for _, name := range unsearched {
				state.snapshot.StoresUnsearched.Add(name)
			}
		}
		return err
	})
}

// Runs a call that answers with stores, and reads the screen again with them.
func (self *SidecarPrivacyViewController) answerStores(operation *SidecarRedactions, state *sidecarPrivacyState, call func() (string, error)) error {
	encoded, err := call()
	if err != nil {
		return err
	}
	view := &sidecar.RedactionStoresView{}
	if json.Unmarshal([]byte(encoded), view) != nil {
		return sidecar.ErrRedactionAnswer
	}
	state.takeStores(state.storeEntryIds, view)
	return self.read(operation, state)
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
		state.answered, state.decided = decided.HistoryRewritePending, decided
		if !keep {
			state.takeStores(decided.EntryIds, decided.Stores)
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
		version = state.snapshot.Version + 2
		view := &SidecarPrivacyPreview{PlaceCount: preview.PlaceCount, RunCount: preview.RunCount, ExportCount: len(preview.Exports),
			MemoryCount: preview.MemoryCount, ThreadCount: preview.ThreadCount, OtherCount: preview.OtherCount,
			Sample: preview.Sample, Complete: preview.PlacesCounted, Standalone: preview.Standalone,
			FileRepositories: NewStringList(), Places: &SidecarPrivacyRowList{}, Caveats: sidecarPrivacyCaveats(preview.Caveats),
			NeverLeft: preview.NeverLeft, Version: version}
		for _, repo := range preview.FileRepositories {
			view.FileRepositories.Add(repo)
		}
		for _, place := range preview.Places {
			view.Places.Add(&SidecarPrivacyRow{Kind: place.Kind, FirstSeenMs: place.AtMs, Version: version})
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
			state.answered, state.decided = decided.HistoryRewritePending, decided
			state.takeStores(decided.EntryIds, decided.Stores)
		} else {
			// an earlier value's result would read as this one's
			state.decided = sidecar.RedactionDecided{}
		}
		return self.read(operation, state)
	})
}

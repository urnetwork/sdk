//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_privacy_stores.go -- the files that coding tools (attached harnesses) keep themselves and that hold a redacted
// value (T39): which sentence each has, what a yes would break, and what is offered. An app draws this and chooses
// nothing. No field holds the value.

import (
	"slices"

	"github.com/urnetwork/sidecar"
)

// How a file stands, a sentence each (SidecarPrivacyStore.StatusId).
const (
	// it holds the value in Count places, and may be redacted there
	SidecarPrivacyStoreFound = "found"
	// the person said yes, and its turn comes next
	SidecarPrivacyStoreNext = "next"
	// the person said yes, and a session has it open: it is rewritten once that ends
	SidecarPrivacyStoreInUse = "in_use"
	// it was rewritten in Count places
	SidecarPrivacyStoreRedacted = "redacted"
	// It was not changed, and why. The first was moved or removed before its turn, and holds the value where it is now
	SidecarPrivacyStoreGone = "gone"
	// since the yes a model's sealed reasoning came to hold it: a new search asks again, and says that
	SidecarPrivacyStoreAskAgain = "ask_again"
	// from a version of the tool that isn't known here
	SidecarPrivacyStoreVersion = "version"
	// it can't be masked and keep its format
	SidecarPrivacyStoreFormat   = "format"
	SidecarPrivacyStoreDatabase = "database"
	// another place links to it
	SidecarPrivacyStoreLinked = "linked"
	SidecarPrivacyStoreSize   = "size"
	// another account's, or one that may not be replaced
	SidecarPrivacyStorePermission = "permission"
	// not changed, and no words here for why
	SidecarPrivacyStoreKept = "kept"
)

// What to say with a file, and in the question before it is rewritten (SidecarPrivacyStore.NoteIds, AllNoteIds).
const (
	// Left places keep the value, since the tool reads them itself: an id, a path or a number
	SidecarPrivacyStoreNoteLeft = "left"
	// it stands in reasoning that a model's provider sealed, so the session may not resume
	SidecarPrivacyStoreNoteSealed = "sealed"
	// going back to the snapshot would write the marker into the person's own file
	SidecarPrivacyStoreNoteSnapshot = "snapshot"
)

// What a search as a whole has to say (SidecarPrivacySnapshot.StoresNoteId). None says that the value is nowhere else.
const (
	SidecarPrivacyStoresNoteNone = ""
	// not every file was looked through
	SidecarPrivacyStoresNoteMore = "more"
	// some couldn't be read, so more of them may hold it
	SidecarPrivacyStoresNoteUnread = "unread"
	// every file that is known here was read, and it stood in none
	SidecarPrivacyStoresNoteNotFound = "not_found"
)

// What SearchStores with an index below 0 does now (SidecarPrivacySnapshot.StoresSearchId).
const (
	// it isn't offered
	SidecarPrivacyStoresSearchNone = ""
	// it goes on where the last search ran out of time
	SidecarPrivacyStoresSearchGoOn = "go_on"
	// it looks once more: a file was moved, asks again or couldn't be read
	SidecarPrivacyStoresSearchAgain = "again"
)

// The files of one coding tool, a section of the page.
type SidecarPrivacyStoreTool struct {
	// the tool's name, as the person reads it
	Name   string
	Stores *SidecarPrivacyStoreList
	// "Redact in all N files": N, 0 where it isn't offered. RedactStore takes AllIndex, with all set
	AllCount int
	AllIndex int
	// the notes of any of them, for its question
	AllNoteIds *StringList
}

type SidecarPrivacyStoreToolList struct {
	exportedList[*SidecarPrivacyStoreTool]
}

// An entry of the Team's record that holds a value which somebody redacted, flagged to this person as its author or as
// one who may erase it.
type SidecarPrivacyTeamFlag struct {
	EntryId string
	// the log it is in, for SidecarRecordEraseViewController's OpenTeamEntry with EntryId
	LogId string
	// the entry's fields that hold it, as the record names them
	Fields *StringList
	// this person is an Owner or Admin, who may erase it. Else one of them can
	CanErase bool
	// with it, what erases the entry in a terminal with the ur program, for the person to copy. Else ""
	EraseCommand string
}

type SidecarPrivacyTeamFlagList struct {
	exportedList[*SidecarPrivacyTeamFlag]
}

// Whether the files of coding tools can be looked through: those of this device, or of the one whose ur program answers.
func (self *SidecarRedactions) hasToolFiles() bool {
	return sidecarToolFilesHere || self.args != nil && self.args.remote != nil
}

func sidecarPrivacyStoreStatus(store *sidecar.RedactionStore) string {
	switch store.State {
	case sidecar.RedactionStoreOffered:
		return SidecarPrivacyStoreFound
	case sidecar.RedactionStoreRedacted:
		return SidecarPrivacyStoreRedacted
	case sidecar.RedactionStoreWaiting:
		if store.Reason == "" {
			return SidecarPrivacyStoreNext
		}
		return SidecarPrivacyStoreInUse
	}
	switch store.Reason {
	case sidecar.RedactionStoreReasonGone:
		return SidecarPrivacyStoreGone
	case sidecar.RedactionStoreReasonSealed:
		return SidecarPrivacyStoreAskAgain
	case sidecar.RedactionStoreReasonVersion:
		return SidecarPrivacyStoreVersion
	case sidecar.RedactionStoreReasonFormat:
		return SidecarPrivacyStoreFormat
	case sidecar.RedactionStoreReasonDatabase:
		return SidecarPrivacyStoreDatabase
	case sidecar.RedactionStoreReasonLinked:
		return SidecarPrivacyStoreLinked
	case sidecar.RedactionStoreReasonSize:
		return SidecarPrivacyStoreSize
	case sidecar.RedactionStoreReasonPermission:
		return SidecarPrivacyStorePermission
	}
	return SidecarPrivacyStoreKept
}

// The notes of a file that holds the value or was rewritten. One that waits or stays as it is has its sentence alone.
func sidecarPrivacyStoreNotes(store *sidecar.RedactionStore) *StringList {
	notes := NewStringList()
	if store.State != sidecar.RedactionStoreOffered && store.State != sidecar.RedactionStoreRedacted {
		return notes
	}
	if 0 < store.Left {
		notes.Add(SidecarPrivacyStoreNoteLeft)
	}
	if store.Sealed {
		notes.Add(SidecarPrivacyStoreNoteSealed)
	}
	if store.Kind == sidecar.RedactionStoreSnapshot && store.State == sidecar.RedactionStoreOffered {
		notes.Add(SidecarPrivacyStoreNoteSnapshot)
	}
	return notes
}

// Lists the files the newest redaction named, then what the person accepted before. A file accepted since reads as the
// list has it.
func (self *SidecarPrivacySnapshot) addStores(state *sidecarPrivacyState, accepted []*sidecar.RedactionStore, hasToolFiles bool) {
	self.Stores, self.StoreTools, self.StoresUnsearched = &SidecarPrivacyStoreList{}, &SidecarPrivacyStoreToolList{}, NewStringList()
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
	tools := map[string]*SidecarPrivacyStoreTool{}
	looksAgain := false
	for _, store := range append(stores, accepted...) {
		if store == nil || slices.Contains(state.storeIds, store.Id) {
			continue
		}
		if store.State != sidecar.RedactionStoreOffered {
			if index := slices.IndexFunc(accepted, func(other *sidecar.RedactionStore) bool { return other != nil && other.Id == store.Id }); 0 <= index {
				store = accepted[index]
			}
		}
		row := &SidecarPrivacyStore{Index: len(state.storeIds), Harness: store.Name, Kind: store.Kind, Path: store.Path, Count: store.Count, Left: store.Left,
			Sealed: store.Sealed, State: store.State, Reason: store.Reason, StatusId: sidecarPrivacyStoreStatus(store), NoteIds: sidecarPrivacyStoreNotes(store),
			CanRedact: store.State == sidecar.RedactionStoreOffered}
		self.Stores.Add(row)
		state.storeIds = append(state.storeIds, store.Id)
		looksAgain = looksAgain || row.StatusId == SidecarPrivacyStoreGone || row.StatusId == SidecarPrivacyStoreAskAgain
		self.StoresBackups = self.StoresBackups || store.State == sidecar.RedactionStoreRedacted || store.State == sidecar.RedactionStoreWaiting
		tool := tools[store.Harness]
		if tool == nil {
			tool = &SidecarPrivacyStoreTool{Name: store.Name, Stores: &SidecarPrivacyStoreList{}, AllNoteIds: NewStringList()}
			tools[store.Harness] = tool
			self.StoreTools.Add(tool)
		}
		tool.add(row)
		if row.CanRedact {
			self.StoresOfferedCount++
		}
	}
	for _, tool := range self.StoreTools.getAll() {
		if tool.AllCount < 2 {
			// one file has its own button
			tool.AllCount, tool.AllNoteIds = 0, NewStringList()
		}
	}
	if state.stores == nil {
		return
	}
	switch {
	case self.StoresRemaining:
		self.StoresNoteId = SidecarPrivacyStoresNoteMore
	case self.StoresIncomplete:
		self.StoresNoteId = SidecarPrivacyStoresNoteUnread
	case len(state.stores.Stores) == 0 && self.StoresUnsearched.Len() == 0:
		self.StoresNoteId = SidecarPrivacyStoresNoteNotFound
	}
	if !hasToolFiles || len(state.storeEntryIds) == 0 {
		return
	}
	switch {
	case self.StoresRemaining:
		self.StoresSearchId = SidecarPrivacyStoresSearchGoOn
	case self.StoresIncomplete || looksAgain:
		self.StoresSearchId = SidecarPrivacyStoresSearchAgain
	}
}

func (self *SidecarPrivacyStoreTool) add(row *SidecarPrivacyStore) {
	self.Stores.Add(row)
	if !row.CanRedact {
		return
	}
	if self.AllCount == 0 {
		self.AllIndex = row.Index
	}
	self.AllCount++
	for _, noteId := range row.NoteIds.getAll() {
		if !self.AllNoteIds.Contains(noteId) {
			self.AllNoteIds.Add(noteId)
		}
	}
}

// The files while an action runs: as they were, with nothing to do on them.
func (self *SidecarPrivacySnapshot) holdStores(version int64) {
	self.StoresSearchId, self.StoresOfferedCount = SidecarPrivacyStoresSearchNone, 0
	if self.Stores == nil {
		return
	}
	stores, tools := &SidecarPrivacyStoreList{}, &SidecarPrivacyStoreToolList{}
	for _, store := range self.Stores.getAll() {
		copied := *store
		copied.CanRedact, copied.Version = false, version
		stores.Add(&copied)
	}
	for _, tool := range self.StoreTools.getAll() {
		copied := &SidecarPrivacyStoreTool{Name: tool.Name, Stores: &SidecarPrivacyStoreList{}, AllNoteIds: NewStringList()}
		for _, store := range tool.Stores.getAll() {
			copied.Stores.Add(stores.Get(store.Index))
		}
		tools.Add(copied)
	}
	self.Stores, self.StoreTools = stores, tools
}

// The entries of the Team's record that are flagged to this person, in the core's order.
func (self *SidecarPrivacySnapshot) addTeamFlags(flags []*sidecar.RedactionTeamFlag, moreCount int) {
	self.TeamFlags, self.TeamFlagMoreCount = &SidecarPrivacyTeamFlagList{}, moreCount
	for _, flag := range flags {
		if flag == nil {
			continue
		}
		row := &SidecarPrivacyTeamFlag{EntryId: flag.EntryId.String(), LogId: flag.LogId.String(), Fields: NewStringList(), CanErase: flag.Erases}
		row.Fields.addAll(flag.Fields...)
		if flag.Erases {
			row.EraseCommand = "ur record erase --log=" + flag.LogId.String() + " --entry=" + row.EntryId
		}
		self.TeamFlags.Add(row)
	}
}

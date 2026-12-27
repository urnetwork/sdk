//go:build !ios_extension && !sidecar_http && !js

package sdk

import (
	"strings"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

func testPrivacyStore(id string, harness string, state string, reason string) *sidecar.RedactionStore {
	return &sidecar.RedactionStore{Id: id, Harness: harness, Name: strings.ToUpper(harness), Kind: sidecar.RedactionStoreTranscript, Path: "/h/" + id,
		Count: 2, State: state, Reason: reason}
}

// What the page has after a search for one value that answered with view.
func testPrivacyStores(view *sidecar.RedactionStoresView, accepted []*sidecar.RedactionStore, hasToolFiles bool) *SidecarPrivacySnapshot {
	snapshot := &SidecarPrivacySnapshot{}
	snapshot.addStores(&sidecarPrivacyState{storeEntryIds: []string{"first"}, stores: view}, accepted, hasToolFiles)
	return snapshot
}

// Every state and reason of the core's has a sentence of its own, and one that is new here still says that the file was
// not changed.
func TestSidecarPrivacyStoreStatus(t *testing.T) {
	for _, c := range []struct {
		state    string
		reason   string
		statusId string
	}{
		{sidecar.RedactionStoreOffered, "", SidecarPrivacyStoreFound},
		{sidecar.RedactionStoreRedacted, "", SidecarPrivacyStoreRedacted},
		{sidecar.RedactionStoreWaiting, "", SidecarPrivacyStoreNext},
		{sidecar.RedactionStoreWaiting, sidecar.RedactionStoreReasonOpen, SidecarPrivacyStoreInUse},
		{sidecar.RedactionStoreWaiting, sidecar.RedactionStoreReasonChanged, SidecarPrivacyStoreInUse},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonGone, SidecarPrivacyStoreGone},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonSealed, SidecarPrivacyStoreAskAgain},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonVersion, SidecarPrivacyStoreVersion},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonFormat, SidecarPrivacyStoreFormat},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonDatabase, SidecarPrivacyStoreDatabase},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonLinked, SidecarPrivacyStoreLinked},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonSize, SidecarPrivacyStoreSize},
		{sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonPermission, SidecarPrivacyStorePermission},
		{sidecar.RedactionStoreRefused, "a newer reason", SidecarPrivacyStoreKept},
		{"a newer state", "", SidecarPrivacyStoreKept},
	} {
		row := testPrivacyStores(&sidecar.RedactionStoresView{Stores: []*sidecar.RedactionStore{testPrivacyStore("one", "a", c.state, c.reason)}}, nil, true).Stores.Get(0)
		connect.AssertEqual(t, c.statusId, row.StatusId)
		connect.AssertEqual(t, c.state == sidecar.RedactionStoreOffered, row.CanRedact)
	}
}

// What a yes may break is said with an offer, and what a rewrite left with its result. A file that waits says neither.
func TestSidecarPrivacyStoreNotes(t *testing.T) {
	for _, c := range []struct {
		state string
		notes string
	}{
		{sidecar.RedactionStoreOffered, "left sealed snapshot"},
		{sidecar.RedactionStoreRedacted, "left sealed"},
		{sidecar.RedactionStoreWaiting, ""},
		{sidecar.RedactionStoreRefused, ""},
	} {
		store := testPrivacyStore("one", "a", c.state, "")
		store.Kind, store.Left, store.Sealed = sidecar.RedactionStoreSnapshot, 1, true
		row := testPrivacyStores(&sidecar.RedactionStoresView{Stores: []*sidecar.RedactionStore{store}}, nil, true).Stores.Get(0)
		connect.AssertEqual(t, c.notes, strings.Join(row.NoteIds.getAll(), " "))
	}
}

// The files stand by tool, whatever their order. One answer for all of a tool's is offered from two on, names its first
// and has every note of theirs.
func TestSidecarPrivacyStoreTools(t *testing.T) {
	offered := sidecar.RedactionStoreOffered
	sealed, left := testPrivacyStore("four", "b", offered, ""), testPrivacyStore("five", "b", offered, "")
	sealed.Sealed, left.Sealed, left.Left = true, true, 3
	snapshot := testPrivacyStores(&sidecar.RedactionStoresView{Checked: true, Stores: []*sidecar.RedactionStore{
		testPrivacyStore("one", "a", offered, ""), testPrivacyStore("two", "b", sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonSize),
		testPrivacyStore("three", "a", sidecar.RedactionStoreRedacted, ""), sealed, left,
	}}, nil, true)
	connect.AssertEqual(t, 2, snapshot.StoreTools.Len())
	connect.AssertEqual(t, 3, snapshot.StoresOfferedCount)
	connect.AssertEqual(t, true, snapshot.StoresBackups)
	first, second := snapshot.StoreTools.Get(0), snapshot.StoreTools.Get(1)
	if first.Name != "A" || first.Stores.Len() != 2 || first.AllCount != 0 || first.AllNoteIds.Len() != 0 {
		t.Fatalf("a tool with one offer reads %+v", first)
	}
	if second.Name != "B" || second.Stores.Len() != 3 || second.AllCount != 2 || second.AllIndex != 3 || strings.Join(second.AllNoteIds.getAll(), " ") != "sealed left" {
		t.Fatalf("a tool with two offers reads %+v", second)
	}
	for index, store := range snapshot.Stores.getAll() {
		connect.AssertEqual(t, index, store.Index)
	}

	// nothing can be done while an action runs, and the screen as it was read stays as it is
	busy := snapshot.busy(9)
	if busy.StoresOfferedCount != 0 || busy.StoreTools.Get(1).AllCount != 0 || busy.StoreTools.Get(1).Stores.Get(1).CanRedact || busy.StoreTools.Get(1).Stores.Get(1).Version != 9 {
		t.Fatal("a file is offered while an action runs")
	}
	connect.AssertEqual(t, true, second.Stores.Get(1).CanRedact)
	connect.AssertEqual(t, 2, second.AllCount)
}

// What the search says as a whole, and what it can still do. It never says that nothing holds the value while a file was
// left out, and offers no search where no tool's files are.
func TestSidecarPrivacyStoresSearch(t *testing.T) {
	one := func(state string, reason string) []*sidecar.RedactionStore {
		return []*sidecar.RedactionStore{testPrivacyStore("one", "a", state, reason)}
	}
	none := []*sidecar.RedactionStore{}
	for _, c := range []struct {
		name     string
		view     *sidecar.RedactionStoresView
		noteId   string
		searchId string
	}{
		{"nothing was redacted", nil, SidecarPrivacyStoresNoteNone, SidecarPrivacyStoresSearchNone},
		{"nothing was looked at", &sidecar.RedactionStoresView{}, SidecarPrivacyStoresNoteMore, SidecarPrivacyStoresSearchGoOn},
		{"time ran out", &sidecar.RedactionStoresView{Stores: none, Remaining: 4}, SidecarPrivacyStoresNoteMore, SidecarPrivacyStoresSearchGoOn},
		{"one couldn't be read", &sidecar.RedactionStoresView{Stores: none}, SidecarPrivacyStoresNoteUnread, SidecarPrivacyStoresSearchAgain},
		{"in none", &sidecar.RedactionStoresView{Stores: none, Checked: true}, SidecarPrivacyStoresNoteNotFound, SidecarPrivacyStoresSearchNone},
		{"a tool can't be searched", &sidecar.RedactionStoresView{Stores: none, Checked: true, Unsearched: []string{"B"}}, SidecarPrivacyStoresNoteNone, SidecarPrivacyStoresSearchNone},
		{"found", &sidecar.RedactionStoresView{Stores: one(sidecar.RedactionStoreOffered, ""), Checked: true}, SidecarPrivacyStoresNoteNone, SidecarPrivacyStoresSearchNone},
		{"moved", &sidecar.RedactionStoresView{Stores: one(sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonGone), Checked: true},
			SidecarPrivacyStoresNoteNone, SidecarPrivacyStoresSearchAgain},
		{"asks again", &sidecar.RedactionStoresView{Stores: one(sidecar.RedactionStoreRefused, sidecar.RedactionStoreReasonSealed), Checked: true},
			SidecarPrivacyStoresNoteNone, SidecarPrivacyStoresSearchAgain},
	} {
		t.Run(c.name, func(t *testing.T) {
			snapshot := testPrivacyStores(c.view, nil, true)
			connect.AssertEqual(t, c.noteId, snapshot.StoresNoteId)
			connect.AssertEqual(t, c.searchId, snapshot.StoresSearchId)
			connect.AssertEqual(t, SidecarPrivacyStoresSearchNone, testPrivacyStores(c.view, nil, false).StoresSearchId)
		})
	}
	// a file from before stands there without a search
	before := testPrivacyStores(nil, one(sidecar.RedactionStoreRedacted, ""), true)
	if before.StoreTools.Len() != 1 || !before.StoresBackups || before.StoresNoteId != "" {
		t.Fatalf("a file that was rewritten before reads %+v", before)
	}
}

// A value that was redacted can be looked for from its row, and the row says that the files listed are of it.
func TestSidecarPrivacyRowSearchesStores(t *testing.T) {
	view, daemon := newTestPrivacyView(t)
	func() {
		daemon.stateLock.Lock()
		defer daemon.stateLock.Unlock()
		daemon.replies[sidecar.RedactionsDaemonMethodStores] = &sidecar.RedactionStoresView{Stores: []*sidecar.RedactionStore{}, Checked: true}
		daemon.replies[sidecar.RedactionsDaemonMethodList] = &sidecar.RedactionListView{Entries: []*sidecar.RedactionEntry{
			{Id: "asked", State: sidecar.RedactionStateAsked, AskId: "same"}, {Id: "kept", State: sidecar.RedactionStateKept},
			{Id: "earlier", State: sidecar.RedactionStateRedact}, {Id: "other", State: sidecar.RedactionStateRedact}}}
	}()
	if err := view.Refresh(); err != nil {
		t.Fatal(err)
	}
	marks := func() string {
		text := ""
		for _, row := range view.GetSnapshot().Entries.getAll() {
			switch {
			case row.StoresShown:
				text += "shown "
			case row.CanSearchStores:
				text += "search "
			default:
				text += "none "
			}
		}
		return text
	}
	connect.AssertEqual(t, "none none search search ", marks())
	if err := view.SearchStores(view.GetSnapshot().Version, 2); err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, "none none shown search ", marks())
	connect.AssertEqual(t, SidecarPrivacyStoresNoteNotFound, view.GetSnapshot().StoresNoteId)
}

//go:build !ios_extension && !sidecar_http && !js

// One paired owner, one confirmation. Synthetic fixtures only.
package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Reconnect independently of the network name.
type testPrivacyDaemon struct {
	*testComputeDaemon
	revision atomic.Int64
}

// A new session invalidates both a displayed row and a pending selection.
func (self *testPrivacyDaemon) generation() int64 {
	return self.revision.Load()
}

// Synchronous hooks let the tests cancel at the exact point the SDK
// publishes a busy view, before it dispatches anything to the daemon.
type testPrivacyChanged func()

// The same call shape the mobile bindings receive.
func (self testPrivacyChanged) PrivacyChanged() { self() }

// Newly introduced fields, even in nested records, and internal match
// information must not silently cross the app bridge.
func TestSidecarRedactionsProjection(t *testing.T) {
	const extra = "synthetic-private-field"
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.RedactionsDaemonMethodList:    map[string]any{"entries": []map[string]any{{"id": "fixture", "fingerprint": extra, "length": 31, "extra": extra}}},
		sidecar.RedactionsDaemonMethodPreview: map[string]any{"length": 7, "extra": extra},
		sidecar.RedactionsDaemonMethodRedact:  map[string]any{"entry_ids": []string{"fixture"}, "extra": extra},
	})
	api := (&Sidecar{remote: daemon}).Redactions()
	defer api.close()
	if text, err := api.List(); err != nil || !strings.Contains(text, "fixture") || strings.Contains(text, extra) || strings.Contains(text, "length") {
		t.Fatal("list was not projected")
	}
	if text, err := api.Preview([]byte("fixture")); err != nil || !strings.Contains(text, "length") || strings.Contains(text, extra) {
		t.Fatal("preview was not projected")
	}
	if text, err := api.Redact([]byte("fixture")); err != nil || !strings.Contains(text, "fixture") || strings.Contains(text, extra) {
		t.Fatal("decision was not projected")
	}
}

// The synthetic daemon contains two questions and a previously kept row.
func newTestPrivacyView(t *testing.T) (*SidecarPrivacyViewController, *testPrivacyDaemon) {
	t.Helper()
	fixture := &sidecar.RedactionListView{DeviceOnly: true, Entries: []*sidecar.RedactionEntry{
		{Id: "old", Rule: "demo", State: sidecar.RedactionStateKept},
		{Id: "first", Rule: "vendor", Class: sidecar.ScrubClassVendor, State: sidecar.RedactionStateAsked, AskId: "same", Surroundings: "masked", LastCharacters: "1234"},
		{Id: "second", Rule: "demo", State: sidecar.RedactionStateAsked, AskId: "same"},
		{Id: "third", Rule: "other", State: sidecar.RedactionStateAsked, AskId: "other"},
	}}
	destination := sidecar.HumanDestination{Origin: "https://demo.example:443", ConnectionId: sidecar.NewId()}
	return newTestPrivacyViewOf(t, fixture, []sidecar.HumanSecret{{Name: "sample", Kind: "text", Destination: destination, SavedAtMs: 11}})
}

// The view over these entries and saved secrets, after its first read.
func newTestPrivacyViewOf(t *testing.T, fixture *sidecar.RedactionListView, saved []sidecar.HumanSecret) (*SidecarPrivacyViewController, *testPrivacyDaemon) {
	t.Helper()
	daemon := &testPrivacyDaemon{testComputeDaemon: newTestComputeDaemon(map[string]any{
		sidecar.RedactionsDaemonMethodList:    fixture,
		sidecar.RedactionsDaemonMethodPreview: &sidecar.RedactionPreview{Length: len("selection-only"), PlacesCounted: true, PlaceCount: 7, FileRepositories: []string{"ur://acme/ops"}},
		sidecar.RedactionsDaemonMethodDecide:  &sidecar.RedactionDecided{HistoryRewritePending: true},
		sidecar.RedactionsDaemonMethodRedact:  &sidecar.RedactionDecided{HistoryRewritePending: true},
		sidecarControlMethodSecretsList:       saved,
		sidecarControlMethodSecretsRemove:     struct{}{},
	})}
	manager := newViewControllerManager(context.Background(), nil)
	owner := &Sidecar{remote: daemon}
	view := manager.OpenSidecarPrivacyViewController(owner)
	t.Cleanup(func() {
		manager.Close()
		owner.Redactions().close()
	})
	if view == nil {
		t.Fatal("manager returned no privacy controller")
	}
	ready := make(chan struct{}, 1)
	sub := view.AddListener(testPrivacyChanged(func() {
		if !view.GetSnapshot().Busy {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}))
	defer sub.Close()
	view.Start()
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("privacy view did not start")
	}
	return view, daemon
}

// Mutating the displayed snapshot cannot change the set approved by the
// person. All includes only values from that one question.
func TestSidecarPrivacyQuestionsAndSaved(t *testing.T) {
	view, daemon := newTestPrivacyView(t)
	first := view.GetSnapshot()
	if first.Version <= 0 || !first.DeviceOnly || first.ListUnavailable || first.SavedUnavailable ||
		first.Entries.Len() != 4 || first.Saved.Len() != 1 {
		t.Fatal("incomplete initial state")
	}
	row := first.Entries.Get(0)
	if !row.Recommended || !row.CanKeep || !row.CanRedactAll || row.Version != first.Version || row.Tail != "1234" || first.Entries.Get(3).CanKeep {
		t.Fatal("wrong order, recommendation or actions")
	}
	keys := map[string]bool{}
	sections := []string{}
	for _, row := range append(first.Entries.getAll(), first.Saved.getAll()...) {
		if row.Key == "" || row.Key == "first" || keys[row.Key] {
			t.Fatalf("a row's key is %q", row.Key)
		}
		keys[row.Key] = true
		sections = append(sections, row.SectionId)
	}
	connect.AssertEqual(t, sections, []string{
		SidecarPrivacySectionQuestions, SidecarPrivacySectionQuestions, SidecarPrivacySectionQuestions, SidecarPrivacySectionKept, SidecarPrivacySectionSaved,
	})
	row.Tail = "changed"
	if view.GetSnapshot().Entries.Get(0).Tail != "1234" {
		t.Fatal("borrowed a mutable row")
	}
	// the rows stay while the decision is made, with nothing to do on them
	busyRowCount := 0
	busy := view.AddListener(testPrivacyChanged(func() {
		if snapshot := view.GetSnapshot(); snapshot.Busy {
			for _, row := range append(snapshot.Entries.getAll(), snapshot.Saved.getAll()...) {
				if row.CanRedact || row.CanKeep || row.CanRedactAll || row.CanErase {
					t.Error("a row can be decided while another is")
				}
				busyRowCount += 1
			}
		}
	}))
	if err := view.Decide(first.Version, 0, false, true); err != nil {
		t.Fatal(err)
	}
	busy.Close()
	connect.AssertEqual(t, busyRowCount, 5)
	second := view.GetSnapshot()
	if second.Entries.Get(0).Key != first.Entries.Get(0).Key {
		t.Fatal("a row's key changed with the version")
	}
	calls := daemon.taken()
	var decision sidecar.RedactionsDecideParams
	if !second.RewritePending || second.Version <= first.Version || len(calls) != 5 || !calls[2].confirmed ||
		json.Unmarshal(calls[2].params, &decision) != nil || len(decision.Decisions) != 2 ||
		decision.Decisions[0].EntryId != "first" || decision.Decisions[1].EntryId != "second" ||
		decision.Decisions[1].Answer != sidecar.RedactionAnswerRedact {
		t.Fatal("wrong group, confirmation or result")
	}
	if view.Erase(first.Version, 0) == nil || len(daemon.taken()) != len(calls) {
		t.Fatal("a stale view erased a secret")
	}
	second.Saved.Get(0).Label = "different"
	if err := view.Erase(second.Version, 0); err != nil {
		t.Fatal(err)
	}
	calls = daemon.taken()
	var erase sidecarControlSecretsParams
	if len(calls) != 8 || !calls[5].confirmed || json.Unmarshal(calls[5].params, &erase) != nil ||
		erase.Shown == nil || erase.Shown.Name != "sample" || erase.Shown.SavedAtMs != 11 {
		t.Fatal("erase lost its destination or approved metadata")
	}
}

// Past twelve rows a list has a page of its own. What the person looks for
// narrows the rows, never which one an action takes.
func TestSidecarPrivacyLongLists(t *testing.T) {
	entries := func(count int) *sidecar.RedactionListView {
		list := &sidecar.RedactionListView{}
		for i := range count {
			entry := &sidecar.RedactionEntry{
				Id: fmt.Sprintf("entry-%d", i), Rule: "Demo-Token", Class: sidecar.ScrubClassVendor, FirstSeenPlace: fmt.Sprintf("notes/%d.md", i),
				State: []sidecar.RedactionState{sidecar.RedactionStateAsked, sidecar.RedactionStateRedact, sidecar.RedactionStateKept}[i%3],
			}
			if entry.State == sidecar.RedactionStateAsked {
				entry.AskId = "ask"
			}
			list.Entries = append(list.Entries, entry)
		}
		return list
	}
	secrets := func(count int) []sidecar.HumanSecret {
		saved := []sidecar.HumanSecret{}
		for i := range count {
			destination := sidecar.HumanDestination{Origin: "https://demo.example:443", ConnectionId: sidecar.NewId()}
			saved = append(saved, sidecar.HumanSecret{Name: fmt.Sprintf("secret %d", i), Kind: "text", Destination: destination, SavedAtMs: int64(i + 1)})
		}
		return saved
	}
	for _, c := range []struct {
		entryCount, savedCount int
		split                  bool
	}{{0, 0, false}, {12, 12, false}, {13, 0, true}, {0, 13, true}} {
		view, _ := newTestPrivacyViewOf(t, entries(c.entryCount), secrets(c.savedCount))
		snapshot := view.GetSnapshot()
		if snapshot.Split != c.split || snapshot.SavedCount != c.savedCount || snapshot.Questions+snapshot.DecidedCount+snapshot.KeptCount != c.entryCount {
			t.Errorf("%d entries and %d saved are split %v", c.entryCount, c.savedCount, snapshot.Split)
		}
	}

	view, daemon := newTestPrivacyViewOf(t, entries(15), secrets(13))
	first := view.GetSnapshot()
	connect.AssertEqual(t, []int{first.Questions, first.DecidedCount, first.KeptCount, first.SavedCount}, []int{5, 5, 5, 13})
	notifiedCount := 0
	sub := view.AddListener(testPrivacyChanged(func() { notifiedCount++ }))
	view.SetSection(SidecarPrivacySectionKept)
	view.SetSearch(" NOTES/14 ")
	view.SetSearch("notes/14")
	sub.Close()
	connect.AssertEqual(t, notifiedCount, 2)
	narrowed := view.GetSnapshot()
	if narrowed.Entries.Len() != 1 || narrowed.Saved.Len() != 0 || narrowed.Version != first.Version+2 || narrowed.KeptCount != 5 || !narrowed.Split {
		t.Fatalf("a search shows %d entries and %d saved", narrowed.Entries.Len(), narrowed.Saved.Len())
	}
	row := narrowed.Entries.Get(0)
	if row.Place != "notes/14.md" || first.Entries.Get(row.Index).Key != row.Key {
		t.Fatalf("a search shows %q at %d", row.Place, row.Index)
	}
	// a dialog that was open before the search still names its row
	if err := view.Decide(first.Version, row.Index, false, false); err != nil {
		t.Fatal(err)
	}
	decided := ""
	for _, call := range daemon.taken() {
		var decision sidecar.RedactionsDecideParams
		if json.Unmarshal(call.params, &decision) == nil && 0 < len(decision.Decisions) {
			decided = decision.Decisions[0].EntryId
		}
	}
	connect.AssertEqual(t, decided, "entry-14")
	if view.Decide(narrowed.Version, row.Index, false, false) == nil {
		t.Fatal("a row was decided twice")
	}
	view.SetSection("")
	view.SetSearch("Secret 12")
	if saved := view.GetSnapshot().Saved; saved.Len() != 1 || saved.Get(0).Index != 12 {
		t.Fatal("a search for a saved secret's name does not find it")
	}
	view.SetSearch("demo-token")
	if view.GetSnapshot().Entries.Len() != 15 {
		t.Fatal("a search for a provider's format does not find its values")
	}
	// what is typed while the list is read again neither stops the reading nor goes with it
	sub = view.AddListener(testPrivacyChanged(func() {
		if view.GetSnapshot().Busy {
			view.SetSearch("notes/7")
		}
	}))
	if err := view.Refresh(); err != nil {
		t.Fatal(err)
	}
	sub.Close()
	read := view.GetSnapshot()
	if read.Busy || read.ListUnavailable || read.Entries.Len() != 1 || read.Entries.Get(0).Version != read.Version {
		t.Fatalf("a search during a reading shows %d entries, unavailable %v", read.Entries.Len(), read.ListUnavailable)
	}
	view.Stop()
	if view.filter != (sidecarPrivacyFilter{}) {
		t.Fatal("a search outlived the page")
	}
}

// Before the first reading ends the page has nothing to say, and says so.
func TestSidecarPrivacyLoads(t *testing.T) {
	view, _ := newTestPrivacyView(t)
	if snapshot := view.GetSnapshot(); snapshot.Loading {
		t.Fatal("still loading after a reading")
	}
	view.Stop()
	if snapshot := view.GetSnapshot(); snapshot.Loading || !snapshot.ListUnavailable {
		t.Fatal("a closed page is loading")
	}
	loading := make(chan bool, 8)
	sub := view.AddListener(testPrivacyChanged(func() { loading <- view.GetSnapshot().Loading }))
	defer sub.Close()
	view.Start()
	connect.AssertEqual(t, []bool{<-loading, <-loading}, []bool{true, false})
}

// What ur.io's page gets is named field by field. A field that is new to the
// apps' snapshot is added to the page's, or here with why the page has none.
func TestSidecarPrivacyPageShape(t *testing.T) {
	fields := func(value any) []string {
		names := []string{}
		for _, field := range reflect.VisibleFields(reflect.TypeOf(value)) {
			names = append(names, field.Name)
		}
		slices.Sort(names)
		return names
	}
	without := func(names []string, left ...string) []string {
		return slices.DeleteFunc(names, func(name string) bool { return slices.Contains(left, name) })
	}
	// a run's card knows its run, and the page's names are of one kind
	snapshot := append(without(fields(SidecarPrivacySnapshot{}), "Run", "Questions"), "QuestionCount")
	slices.Sort(snapshot)
	connect.AssertEqual(t, fields(sidecarPrivacyPageSnapshot{}), snapshot)
	// the snapshot's version is every row's, and an app's own rule has no name to show
	connect.AssertEqual(t, fields(sidecarPrivacyPageRow{}), without(fields(SidecarPrivacyRow{}), "Version", "KindClass"))
	// the places of a selection are counted, and not listed
	connect.AssertEqual(t, fields(sidecarPrivacyPagePreview{}), without(fields(SidecarPrivacyPreview{}), "Version", "Places", "Sample", "Standalone"))

	caveats := &SidecarPrivacyCaveatList{}
	caveats.Add(&SidecarPrivacyCaveat{Provider: "demo", AtMs: 5, Rotate: true})
	entries := &SidecarPrivacyRowList{}
	entries.Add(&SidecarPrivacyRow{Key: "1", Kind: "demo-token", KindClass: string(sidecar.ScrubClassVendor), Tail: "1234", CanKeep: true, Caveats: caveats})
	entries.Add(&SidecarPrivacyRow{Key: "2", Index: 1, Kind: "own-rule", KindClass: "other"})
	page := newSidecarPrivacyPageSnapshot(&SidecarPrivacySnapshot{Version: 3, Questions: 2, Entries: entries})
	if page.Version != 3 || page.QuestionCount != 2 || len(page.Entries) != 2 || page.Saved == nil {
		t.Fatalf("the page gets %+v", page)
	}
	first, second := page.Entries[0], page.Entries[1]
	if first.Kind != "demo-token" || first.Tail != "1234" || !first.CanKeep || second.Kind != "" || second.Index != 1 || second.Caveats == nil {
		t.Fatalf("the page gets the rows %+v and %+v", first, second)
	}
	connect.AssertEqual(t, []sidecarPrivacyPageCaveat{*first.Caveats[0]}, []sidecarPrivacyPageCaveat{{Provider: "demo", AtMs: 5, Rotate: true}})
	connect.AssertEqual(t, page.Preview == nil, true)

	// of a selection: how much there is and what a redaction doesn't reach, and no place of it
	places := &SidecarPrivacyRowList{}
	places.Add(&SidecarPrivacyRow{Kind: "run", FirstSeenMs: 9})
	repositories := NewStringList()
	repositories.Add("ur://acme/ops")
	preview := newSidecarPrivacyPageSnapshot(&SidecarPrivacySnapshot{Version: 4, Preview: &SidecarPrivacyPreview{
		PlaceCount: 7, RunCount: 2, ExportCount: 1, FileRepositories: repositories, Complete: true, Places: places, Caveats: caveats, NoteId: SidecarPrivacyNoteCommits,
	}}).Preview
	text, err := json.Marshal(preview)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, string(text), `{"place_count":7,"run_count":2,"export_count":1,"file_repositories":["ur://acme/ops"],"complete":true,`+
		`"caveats":[{"kind":"","provider":"demo","model":"","label":"","at_ms":5,"possible":false,"rotate":true}],"note_id":"`+SidecarPrivacyNoteCommits+`"}`)
	empty := newSidecarPrivacyPagePreview(&SidecarPrivacyPreview{})
	connect.AssertEqual(t, empty.FileRepositories != nil && empty.Caveats != nil, true)
}

// A redaction changes no commit. The page says so where the person decides, and
// after each redaction until the next decision, through every new reading.
func TestSidecarPrivacySaysCommitsStay(t *testing.T) {
	view, _ := newTestPrivacyView(t)
	first := view.GetSnapshot()
	for _, row := range append(first.Entries.getAll(), first.Saved.getAll()...) {
		connect.AssertEqual(t, row.NoteId == SidecarPrivacyNoteCommits, row.CanRedact)
	}
	noteAfter := func(name string, act func(version int64) error, noteId string) {
		t.Helper()
		if err := act(view.GetSnapshot().Version); err != nil {
			t.Fatal(name, err)
		}
		if snapshot := view.GetSnapshot(); snapshot.NoteId != noteId {
			t.Errorf("%s says %q", name, snapshot.NoteId)
		}
	}
	selection := func(confirm bool) func(version int64) error {
		return func(version int64) error {
			if err := view.Preview(version, []byte("selection-only")); err != nil {
				return err
			}
			snapshot := view.GetSnapshot()
			connect.AssertEqual(t, []string{snapshot.Preview.NoteId, snapshot.NoteId}, []string{SidecarPrivacyNoteCommits, SidecarPrivacyNoteNone})
			return view.ConfirmPreview(snapshot.Version, confirm)
		}
	}
	noteAfter("a selection that is not confirmed", selection(false), SidecarPrivacyNoteNone)
	noteAfter("a redaction from the list", func(version int64) error { return view.Decide(version, 0, false, false) }, SidecarPrivacyNoteCommits)
	noteAfter("a new reading", func(int64) error { return view.Refresh() }, SidecarPrivacyNoteCommits)
	noteAfter("a kept value", func(version int64) error { return view.Decide(version, 0, true, false) }, SidecarPrivacyNoteNone)
	noteAfter("a redacted selection", selection(true), SidecarPrivacyNoteCommits)
	noteAfter("an erased secret", func(version int64) error { return view.Erase(version, 0) }, SidecarPrivacyNoteNone)
}

// A selection never enters the snapshot. Canceled, stale and switched
// sessions cannot later confirm it, and the owned bytes are cleared.
func TestSidecarPrivacySelection(t *testing.T) {
	view, daemon := newTestPrivacyView(t)
	for _, action := range []string{"decline", "confirm", "reconnect", "stop"} {
		value := []byte("selection-only")
		if err := view.Preview(view.GetSnapshot().Version, value); err != nil {
			t.Fatal(err)
		}
		clear(value)
		snapshot := view.GetSnapshot()
		text, err := json.Marshal(snapshot)
		if err != nil || bytes.Contains(text, []byte("selection-only")) || snapshot.Preview == nil ||
			snapshot.Preview.FileRepositories == nil || !snapshot.Preview.FileRepositories.Contains("ur://acme/ops") || snapshot.Preview.PlaceCount != 7 || snapshot.Preview.Version != snapshot.Version || !snapshot.Preview.Complete {
			t.Fatal("invalid or disclosing preview")
		}
		view.stateLock.Lock()
		owned := view.state.selection
		view.stateLock.Unlock()
		count := len(daemon.taken())
		switch action {
		case "decline", "confirm":
			if err := view.ConfirmPreview(snapshot.Version, action == "confirm"); err != nil {
				t.Fatal(err)
			}
			calls := daemon.taken()
			if action == "decline" && len(calls) != count+2 {
				t.Fatal("declining wrote a decision")
			}
			var params sidecar.RedactionsValueParams
			if action == "confirm" && (len(calls) != count+3 || !calls[count].confirmed ||
				json.Unmarshal(calls[count].params, &params) != nil || string(params.Value) != "selection-only" || !view.GetSnapshot().RewritePending) {
				t.Fatal("did not confirm exactly the displayed selection")
			}
		case "reconnect":
			daemon.revision.Add(1)
			if view.GetSnapshot().Preview != nil || !errors.Is(view.ConfirmPreview(snapshot.Version, true), sidecar.ErrSidecarClosed) ||
				len(daemon.taken()) != count || view.Refresh() != nil {
				t.Fatal("reconnected session retained a selection")
			}
		case "stop":
			view.Stop()
			if view.GetSnapshot().Preview != nil || view.ConfirmPreview(snapshot.Version, true) == nil || len(daemon.taken()) != count {
				t.Fatal("retired confirmation remained available")
			}
		}
		if len(owned) == 0 || !bytes.Equal(owned, make([]byte, len(owned))) {
			t.Fatal("retained selection bytes")
		}
	}
}

// The owner can change synchronously in a callback. Also check that an
// unavailable vault does not disable the independent decision list.
func TestSidecarPrivacySwitchDuringAction(t *testing.T) {
	view, daemon := newTestPrivacyView(t)
	daemon.stateLock.Lock()
	delete(daemon.replies, sidecarControlMethodSecretsList)
	daemon.stateLock.Unlock()
	if err := view.Refresh(); err != nil {
		t.Fatal(err)
	}
	before := view.GetSnapshot()
	if before.ListUnavailable || !before.SavedUnavailable {
		t.Fatal("the two lists must be independent")
	}
	n := len(daemon.taken())
	sub := view.AddListener(testPrivacyChanged(func() {
		if view.GetSnapshot().Busy {
			daemon.revision.Add(1)
		}
	}))
	defer sub.Close()
	if view.Decide(before.Version, 0, true, false) == nil || n != len(daemon.taken()) {
		t.Fatal("sent a decision across an owner change")
	}
}

// A run card reads no saved secrets and cannot decide another run's
// pending group, even if the two first sightings came from one run.
func TestSidecarPrivacyRunCard(t *testing.T) {
	run, another := sidecar.NewId(), sidecar.NewId()
	daemon := newTestComputeDaemon(map[string]any{
		sidecar.RedactionsDaemonMethodList: &sidecar.RedactionListView{
			Entries: []*sidecar.RedactionEntry{
				{Id: "one", AskId: "a", FirstSeenRunId: &run, State: sidecar.RedactionStateAsked},
				{Id: "two", AskId: "b", FirstSeenRunId: &run, State: sidecar.RedactionStateAsked},
				{Id: "three", AskId: "c", FirstSeenRunId: &run, State: sidecar.RedactionStateKept},
			},
			Asks: []*sidecar.RedactionAsk{
				{Id: "a", RunId: &run}, {Id: "b", RunId: &another}, {Id: "c", RunId: &run, ClosedMs: 7},
			},
		},
	})
	owner := &Sidecar{remote: daemon}
	view := owner.OpenRunPrivacyViewController(run.String())
	defer owner.Redactions().close()
	defer view.Close()
	if owner.OpenRunPrivacyViewController("") != nil {
		t.Fatal("missing scope accepted")
	}
	ready := make(chan struct{}, 1)
	sub := view.AddListener(testPrivacyChanged(func() {
		if !view.GetSnapshot().Busy {
			select {
			case ready <- struct{}{}:
			default:
			}
		}
	}))
	defer sub.Close()
	view.Start()
	select {
	case <-ready:
	case <-t.Context().Done():
		t.Fatal("run did not load")
	}
	snapshot := view.GetSnapshot()
	if snapshot.Questions != 1 || snapshot.Entries.Len() != 1 || snapshot.Run != run.String() || snapshot.Saved.Len() != 0 || len(daemon.taken()) != 1 {
		t.Fatal("run fetched information from another scope")
	}
}

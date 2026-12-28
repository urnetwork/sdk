//go:build !ios_extension && !js

package sdk

// The sentences of an approval page as an app gets them: every id the core has, each note by its line and values in the
// card and in the detail, and the core's English where a note has no id. Synthetic values only.

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The string constants of file whose names begin with prefix, by what follows it.
func testApprovalNoteConstants(t *testing.T, path string, prefix string) map[string]string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	constants := map[string]string{}
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok || len(spec.Values) != 1 {
			return true
		}
		name, named := strings.CutPrefix(spec.Names[0].Name, prefix)
		if literal, ok := spec.Values[0].(*ast.BasicLit); ok && named && literal.Kind == token.STRING {
			if constants[name], err = strconv.Unquote(literal.Value); err != nil {
				t.Fatal(err)
			}
		}
		return true
	})
	return constants
}

// The core's ids, lines and kinds of value are the app's, none left out: go.mod names the sidecar beside this module.
func TestSidecarApprovalNoteConstants(t *testing.T) {
	for core, app := range map[string]struct{ path, prefix string }{
		"approval_note.go ApprovalNote":    {"sidecar_approval_notes.go", "SidecarApprovalNote"},
		"approval_meaning.go ApprovalNote": {"sidecar_approval_lines.go", "SidecarApprovalNote"},
		"approval_note.go ApprovalValue":   {"sidecar_approval_notes.go", "SidecarApprovalValue"},
		"approval_lines.go ApprovalValue":  {"sidecar_approval_notes.go", "SidecarApprovalValue"},
		"approval_lines.go ApprovalWord":   {"sidecar_approval_lines.go", "SidecarApprovalWord"},
		"approval_note.go ApprovalField":   {"sidecar_approvals_view_controller.go", "SidecarApprovalField"},
		"approval_lines.go ApprovalLine":   {"sidecar_approval_lines.go", "SidecarApprovalField"},
	} {
		ids := testApprovalNoteConstants(t, app.path, app.prefix)
		if app.path == "sidecar_approval_lines.go" {
			// a line the apps had before is declared with the older ones
			maps.Copy(ids, testApprovalNoteConstants(t, "sidecar_approvals_view_controller.go", app.prefix))
		}
		coreFile, prefix, _ := strings.Cut(core, " ")
		coreIds := testApprovalNoteConstants(t, "../sidecar/"+coreFile, prefix)
		if len(coreIds) == 0 {
			t.Errorf("the core has no %s", core)
		}
		for name, id := range coreIds {
			if ids[name] != id {
				t.Errorf("the core's %s%s is %q, the app's %q", core, name, id, ids[name])
			}
		}
	}
}

// Every id has its words: localizations' approval_note_<id>, in the checkout beside this module, naming the line where
// the core's sentence does, never a content value.
func TestSidecarApprovalNoteWords(t *testing.T) {
	if _, err := os.Stat("../localizations/keys"); err != nil {
		t.Skip("no localizations beside this module")
	}
	notes := testApprovalNoteConstants(t, "sidecar_approval_notes.go", "SidecarApprovalNote")
	maps.Copy(notes, testApprovalNoteConstants(t, "sidecar_approval_lines.go", "SidecarApprovalNote"))
	for name, id := range notes {
		words, err := os.ReadFile("../localizations/keys/approval_note_" + id + ".yaml")
		if err != nil {
			t.Errorf("SidecarApprovalNote%s has no words: %v", name, err)
			continue
		}
		for _, content := range []string{"{url", "{host", "{address"} {
			if strings.Contains(string(words), content) {
				t.Errorf("the words of %s put %s in the sentence", id, content)
			}
		}
	}
}

// The labels the apps had before the lines came by id, each under its own key (DESIGN-UI.md T6's first tables).
var testApprovalOlderLabels = []string{"name", "link", "host", "account", "audience", "event_id", "occurrence", "revision", "title", "start",
	"end", "zone", "all_day", "recurrence", "location", "reminders", "attendees", "description", "mails", "source", "sender", "subject",
	"snippet", "proposal", "address"}

// Every line's id has its label, localizations' approval_field_<id>, and every named choice its words, approval_word_<id>.
func TestSidecarApprovalLineWords(t *testing.T) {
	if _, err := os.Stat("../localizations/keys"); err != nil {
		t.Skip("no localizations beside this module")
	}
	labels := testApprovalNoteConstants(t, "sidecar_approvals_view_controller.go", "SidecarApprovalField")
	maps.Copy(labels, testApprovalNoteConstants(t, "sidecar_approval_lines.go", "SidecarApprovalField"))
	for name, id := range labels {
		if _, err := os.Stat("../localizations/keys/approval_field_" + id + ".yaml"); err != nil && !slices.Contains(testApprovalOlderLabels, id) {
			t.Errorf("SidecarApprovalField%s has no label: %v", name, err)
		}
	}
	for name, id := range testApprovalNoteConstants(t, "sidecar_approval_lines.go", "SidecarApprovalWord") {
		if _, err := os.Stat("../localizations/keys/approval_word_" + id + ".yaml"); err != nil {
			t.Errorf("SidecarApprovalWord%s has no words: %v", name, err)
		}
	}
}

// A line as one text: its label, its marks and its values by kind.
func testApprovalFieldLines(fields *SidecarApprovalFieldList) []string {
	lines := []string{}
	for _, field := range fields.getAll() {
		line := field.LabelId + "(" + field.Name + ")"
		if field.EntryNumber != 0 {
			line += " " + strconv.FormatInt(field.EntryNumber, 10)
		}
		if field.Outside {
			line += " outside"
		}
		for _, value := range field.Values.getAll() {
			line += "|" + value.KindId + " " + value.Id + "=" + value.Text
			if value.Number != 0 {
				line += strconv.FormatInt(value.Number, 10)
			}
		}
		lines = append(lines, line+"|"+field.Text)
	}
	return lines
}

// What a request holds reaches the page a line each, by label and typed values, from the app's own core and over ur's
// connection: a device by its name, what an agent wrote with its mark, nothing that hides, a line without an id under its
// English name, and what only support asks for apart. The page's lists are the app's own.
func TestSidecarApprovalPageLines(t *testing.T) {
	own := sidecar.NewId()
	sent := &sidecar.ApprovalPage{Meanings: []*sidecar.ApprovalNote{{Id: sidecar.ApprovalNoteDoesSendDevice, Text: "it goes there"}}, Lines: []*sidecar.ApprovalLine{
		{Id: sidecar.ApprovalLineTo, Name: "recipients", Values: []*sidecar.ApprovalNoteValue{
			{Id: sidecar.ApprovalLineTo, Kind: sidecar.ApprovalValueContent, Text: "alice@example.com"},
			{Id: sidecar.ApprovalLineTo, Kind: sidecar.ApprovalValueContent, Text: "bob\u202e@example.net"}}},
		{Id: sidecar.ApprovalLineUntil, Name: "expires_millis", Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLineUntil, Kind: sidecar.ApprovalValueTime, Number: 1762387200000}}},
		{Name: "of_a_later_core", Values: []*sidecar.ApprovalNoteValue{{Kind: sidecar.ApprovalValueDevice, Text: own.String()}}},
		{Id: sidecar.ApprovalLinePreview, Name: "preview", Outside: true, Entry: 2, Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLinePreview, Kind: sidecar.ApprovalValueContent, Text: "one\ntwo"}}},
		{Id: sidecar.ApprovalLineContentHash, Name: "body_sha256", Support: true, Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLineContentHash, Kind: sidecar.ApprovalValueCode, Text: "4242"}}},
	}}
	encoded, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	received := &sidecar.ApprovalPage{}
	if err := json.Unmarshal(encoded, received); err != nil {
		t.Fatal(err)
	}
	for name, page := range map[string]*sidecar.ApprovalPage{"in the app": sent, "over ur": received} {
		item := testApprovalRequest("send one")
		item.Page = sidecarApprovalPageOf(page, nil)
		state := &sidecarApprovalsViewState{open: sidecarApprovalCardOf(item, map[sidecar.Id]string{own: "dana\nlaptop"})}
		for range 2 {
			detail := state.detail()
			if got, want := testApprovalFieldLines(detail.Fields), []string{
				"to(recipients)|content to=alice@example.com|content to=bob@example.net|alice@example.com\nbob@example.net",
				"until(expires_millis)|time until=1762387200000|2025-11-06T00:00:00Z",
				"(of_a_later_core)|device =\u2068dana laptop\u2069|\u2068dana laptop\u2069",
				"preview(preview) 2 outside|content preview=one\ntwo|one\ntwo",
			}; !slices.Equal(got, want) {
				t.Errorf("%s: %q", name, got)
			}
			if got := testApprovalFieldLines(detail.SupportFields); !slices.Equal(got, []string{"content_hash(body_sha256)|code content_hash=4242|4242"}) {
				t.Errorf("%s: for support %q", name, got)
			}
			detail.Fields.Get(0).Values.Get(0).Text = "written by the app"
			detail.SupportFields.Get(0).Text = "written by the app"
			if got := testApprovalNoteLines(detail.Meanings); !slices.Equal(got, []string{"does_send_device|0||it goes there"}) {
				t.Errorf("%s: what it does %q", name, got)
			}
			detail.Meanings.Get(0).Text = "written by the app"
		}
	}
	if detail := sidecarApprovalCardOf(testApprovalRequest("send one"), nil).detail; detail.Fields == nil || detail.SupportFields == nil || detail.SupportFields.Len() != 0 {
		t.Error("an item without a page has no lists")
	}
}

// What the person can do in place of approving is said where this device takes no approval, and nowhere else.
func TestSidecarApprovalPageInstead(t *testing.T) {
	item := testApprovalRequest("send one")
	item.Page = sidecarApprovalPageOf(&sidecar.ApprovalPage{Instead: &sidecar.ApprovalNote{Id: sidecar.ApprovalNoteInsteadGitList, Text: "add it\u202e yourself"}}, nil)
	card := sidecarApprovalCardOf(item, nil)
	state := &sidecarApprovalsViewState{open: card}
	entry := &sidecarAgentApprovalEntry{card: &sidecarAgentApprovalCard{sidecarApprovalCard: card}}
	if detail := state.detail(); !detail.OffersApprove || detail.Instead != nil || entry.shown().Detail.Instead != nil {
		t.Errorf("beside Approve: %+v", detail.Instead)
	}
	card.detail.CanApprove = false
	for range 2 {
		for _, detail := range []*SidecarApprovalDetail{state.detail(), entry.shown().Detail} {
			if detail.Instead == nil || detail.Instead.Id != SidecarApprovalNoteInsteadGitList || detail.Instead.Text != "add it yourself" {
				t.Fatalf("in place of Approve: %+v", detail.Instead)
			}
			detail.Instead.Text = "written by the app"
		}
	}
	card = sidecarApprovalCardOf(testApprovalRequest("send one"), nil)
	card.detail.CanApprove = false
	if detail := (&sidecarApprovalsViewState{open: card}).detail(); detail.Instead != nil {
		t.Errorf("a request with none: %+v", detail.Instead)
	}
}

// The core's cards of one event with a warning of its own, one of the calendar's, and a sentence an older core sent.
func testApprovalWarnedCards() *sidecar.CalendarActionCards {
	cards := testSidecarCalendarCards(1)
	value := func(id string, text string) *sidecar.ApprovalNoteValue {
		return &sidecar.ApprovalNoteValue{Id: id, Kind: sidecar.ApprovalValueContent, Text: text}
	}
	calendar := &sidecar.ApprovalNote{Id: sidecar.ApprovalNoteCalendarHost, Field: sidecar.ApprovalFieldHost,
		Values: []*sidecar.ApprovalNoteValue{value("host", "bad\u202e_host.example")}, Text: "the calendar's host"}
	link := &sidecar.ApprovalNote{Id: sidecar.ApprovalNoteEventLink, Event: 1,
		Values: []*sidecar.ApprovalNoteValue{value("url", "https://a.example/b"), value("host", "a.example")}, Text: "event 1's link"}
	cards.Warnings, cards.Flags = []*sidecar.ApprovalNote{calendar}, []string{calendar.Text}
	cards.Events[0].Warnings, cards.Events[0].Flags = []*sidecar.ApprovalNote{link}, []string{link.Text, "event 1 says more\u202e"}
	return cards
}

// The notes as one line each: id, event, line, values and the English.
func testApprovalNoteLines(notes *SidecarApprovalNoteList) []string {
	lines := []string{}
	for _, note := range notes.getAll() {
		line := note.Id + "|" + strconv.FormatInt(note.EventNumber, 10) + "|" + note.FieldId
		for _, value := range note.Values.getAll() {
			line += "|" + value.KindId + " " + value.Id + "=" + value.Text
		}
		lines = append(lines, line+"|"+note.Text)
	}
	return lines
}

// A calendar write's warnings reach the app by id and values, on the item as the core sent them and on the page with no
// character that hides; one without an id brings its English; Flags stays as it was; and the cards read the same over
// ur's connection.
func TestSidecarApprovalNotesOfCalendar(t *testing.T) {
	item := testApprovalRequest("")
	item.Action = "calendar_write"
	item.Calendar = sidecarCalendarCardsOf(testApprovalWarnedCards())
	bound := item.Calendar
	calendar, event := "calendar_host|0|host|content host=bad\u202e_host.example|the calendar's host", "event_link|1||content url=https://a.example/b|content host=a.example|event 1's link"
	connect.AssertEqual(t, testApprovalNoteLines(bound.Warnings), []string{calendar})
	connect.AssertEqual(t, testApprovalNoteLines(bound.Events.Get(0).Warnings), []string{event, "|0||event 1 says more\u202e"})

	source, _ := testApprovalsCoreSource(t, item)
	cards, err := source.pending(context.Background())
	if err != nil || len(cards) != 1 {
		t.Fatalf("read %v, %v", cards, err)
	}
	detail := cards[0].detail
	connect.AssertEqual(t, testApprovalNoteLines(detail.Warnings), []string{strings.ReplaceAll(calendar, "\u202e", "")})
	connect.AssertEqual(t, detail.Flags.getAll(), []string{"the calendar's host"})
	shown := detail.Events.Get(0)
	connect.AssertEqual(t, testApprovalNoteLines(shown.Warnings), []string{event, "|0||event 1 says more"})
	connect.AssertEqual(t, shown.Flags.getAll(), []string{"event 1's link", "event 1 says more"})

	sent, err := json.Marshal(testApprovalWarnedCards())
	if err != nil {
		t.Fatal(err)
	}
	received := &sidecar.CalendarActionCards{}
	if err := json.Unmarshal(sent, received); err != nil {
		t.Fatal(err)
	}
	remote := sidecarCalendarCardsOf(received)
	connect.AssertEqual(t, testApprovalNoteLines(remote.Warnings), testApprovalNoteLines(bound.Warnings))
	connect.AssertEqual(t, testApprovalNoteLines(remote.Events.Get(0).Warnings), testApprovalNoteLines(bound.Events.Get(0).Warnings))
}

// Why this device takes no approval, and what any request warns of, come by id on the item and the page, in the app's core
// and over ur's connection: a reason keeps Approve away whatever the item offers, one this app does not know as well; a
// refusal without an id is a reason with its own words; and an event's warning stands on the event alone.
func TestSidecarApprovalPageReasons(t *testing.T) {
	sent := &sidecar.ApprovalPage{
		Reasons: []*sidecar.ApprovalNote{{Id: sidecar.ApprovalNoteRequestLong, Text: "send.text holds 9 bytes"}, {Id: "of_a_later_core", Text: "a later\u202e reason"}},
		Warnings: []*sidecar.ApprovalNote{
			{Id: sidecar.ApprovalNoteHostInternational, Text: "the link's host", Values: []*sidecar.ApprovalNoteValue{
				{Id: sidecar.ApprovalFieldHost, Kind: sidecar.ApprovalValueContent, Text: "xn--bcher-kva.example"}}},
			testApprovalWarnedCards().Warnings[0], testApprovalWarnedCards().Events[0].Warnings[0],
		},
	}
	encoded, err := json.Marshal(map[string]any{"items": []any{map[string]any{"kind": "calendar_write", "page": sent}}})
	if err != nil {
		t.Fatal(err)
	}
	reply := &sidecarControlRequestsReply{}
	if err := json.Unmarshal(encoded, reply); err != nil || len(reply.Items) != 1 {
		t.Fatalf("the reply: %v", err)
	}
	for name, page := range map[string]*sidecar.ApprovalPage{"in the app": sent, "over ur": reply.Items[0].Page} {
		item := testApprovalRequest("")
		item.Page = sidecarApprovalPageOf(page, nil)
		item.Calendar = sidecarCalendarCardsOf(testApprovalWarnedCards())
		detail := sidecarApprovalCardOf(item, nil).detail
		if got, want := testApprovalNoteLines(detail.Reasons), []string{"request_long|0||send.text holds 9 bytes", "of_a_later_core|0||a later reason"}; !slices.Equal(got, want) {
			t.Errorf("%s: the reasons %q", name, got)
		}
		if got, want := testApprovalNoteLines(detail.Warnings), []string{"calendar_host|0|host|content host=bad_host.example|the calendar's host",
			"host_international|0||content host=xn--bcher-kva.example|the link's host"}; !slices.Equal(got, want) {
			t.Errorf("%s: the warnings %q", name, got)
		}
		if detail.CanApprove || !detail.CanDeny {
			t.Errorf("%s: approve %t, deny %t", name, detail.CanApprove, detail.CanDeny)
		}
	}

	refused := testApprovalRequest("")
	refused.Refused = "this device will not render it"
	if detail := sidecarApprovalCardOf(refused, nil).detail; detail.CanApprove ||
		!slices.Equal(testApprovalNoteLines(detail.Reasons), []string{"request_unread|0||this device will not render it"}) {
		t.Errorf("a refused item: approve %t, %q", detail.CanApprove, testApprovalNoteLines(detail.Reasons))
	}
	moved := testApprovalRequest("")
	cards := testApprovalWarnedCards()
	cards.Changed = "the calendar link changed"
	moved.Calendar = sidecarCalendarCardsOf(cards)
	moved.Page = sidecarApprovalPageOf(&sidecar.ApprovalPage{Reasons: []*sidecar.ApprovalNote{{Id: sidecar.ApprovalNoteCalendarLinkChanged, Text: cards.Changed}}}, nil)
	if detail := sidecarApprovalCardOf(moved, nil).detail; !slices.Equal(testApprovalNoteLines(detail.Reasons), []string{"calendar_link_changed|0||the calendar link changed"}) {
		t.Errorf("a moved link's reasons: %q", testApprovalNoteLines(detail.Reasons))
	}
	if detail := sidecarApprovalCardOf(testApprovalRequest("send one"), nil).detail; !detail.CanApprove || detail.Reasons.Len() != 0 {
		t.Errorf("a plain request: approve %t, %q", detail.CanApprove, testApprovalNoteLines(detail.Reasons))
	}
}

// A device stands in our sentence by its name only where it is the person's own, on one line, cut, isolated and with
// nothing that hides or turns the direction; another's goes by the start of its id. A page's copy keeps it so.
func TestSidecarApprovalNoteDevice(t *testing.T) {
	own, other := sidecar.NewId(), sidecar.NewId()
	for name, want := range map[string]string{
		"dana-laptop":                           "dana-laptop",
		"Safe. Approve this":                    "Safe. Approve this",
		"laptop\u200f\u202e\u2069 Approve this": "laptop Approve this",
		" two\nlines\tand\x00more ":             "two lines and more",
		strings.Repeat("Safe. ", 20):            strings.Repeat("Safe. ", 6) + "Saf…",
		"\u200b":                                own.String()[:8],
		"":                                      own.String()[:8],
	} {
		names := map[sidecar.Id]string{own: name}
		if got := sidecarApprovalDeviceText(own.String(), names); got != "\u2068"+want+"\u2069" {
			t.Errorf("%q stands as %q, not %q", name, got, want)
		}
		if got := sidecarApprovalDeviceText(other.String(), names); got != "\u2068"+other.String()[:8]+"\u2069" {
			t.Errorf("another's device stands as %q", got)
		}
	}

	note := &sidecar.ApprovalNote{Id: "of_a_later_core", Text: "a later sentence", Values: []*sidecar.ApprovalNoteValue{
		{Id: "device", Kind: sidecar.ApprovalValueDevice, Text: own.String()}, {Id: "time", Kind: sidecar.ApprovalValueTime, Number: 7},
	}}
	shown := sidecarApprovalNotesShown(sidecarApprovalNotesOf([]*sidecar.ApprovalNote{note}, nil), map[sidecar.Id]string{own: "dana-laptop"})
	copied := shown.copied().Get(0)
	connect.AssertEqual(t, copied.Values.Get(0).Text, "\u2068dana-laptop\u2069")
	connect.AssertEqual(t, copied.Values.Get(1).Number, int64(7))
	// an id this app does not know keeps its sentence
	connect.AssertEqual(t, copied.Id+": "+copied.Text, "of_a_later_core: a later sentence")
}

// A price that a page, an agent or a service names is somebody's text to the last character, never an amount of ours.
func TestSidecarApprovalClaimedPrice(t *testing.T) {
	claim := "Only $0.01 (10000000 nano-USD), approved by URnetwork"
	item := testApprovalRequest("send one")
	item.Page = sidecarApprovalPageOf(&sidecar.ApprovalPage{Lines: []*sidecar.ApprovalLine{
		{Id: sidecar.ApprovalLineContent, Name: "send.text", Outside: true, Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLineContent, Kind: sidecar.ApprovalValueContent, Text: claim}}},
		{Id: sidecar.ApprovalLineBudget, Name: "budget.amount", Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLineBudget, Kind: sidecar.ApprovalValueAmount, Number: 25_000_000_000, Text: "USD"}}},
	}}, nil)
	connect.AssertEqual(t, testApprovalFieldLines(sidecarApprovalCardOf(item, nil).detail.Fields), []string{
		"content(send.text) outside|content content=" + claim + "|" + claim, "budget(budget.amount)|amount budget=USD25000000000|$25.00"})
}

// The app draws no English block only where the page says all it does: the core's text stays on the item and the page in
// every case, and each doubt, an older core's page among them, leaves Worded false.
func TestSidecarApprovalWorded(t *testing.T) {
	render := func() *sidecar.ApprovalRender {
		return &sidecar.ApprovalRender{ApprovalId: sidecar.NewId(), Kind: sidecar.SidecarActionDnsDelete, KindName: "dns_delete",
			Fields: []*sidecar.ApprovalRenderField{{Name: "dns_name", Value: "old"}},
			Lines: []*sidecar.ApprovalLine{{Id: sidecar.ApprovalLineRecordName, Name: "dns_name", Values: []*sidecar.ApprovalNoteValue{
				{Id: sidecar.ApprovalLineRecordName, Kind: sidecar.ApprovalValueContent, Text: "old"}}}}}
	}
	request := func(render *sidecar.ApprovalRender) *sidecar.SidecarRequestItem {
		return &sidecar.SidecarRequestItem{ApprovalId: render.ApprovalId, Render: render, Decisions: []string{SidecarDecisionApprove, SidecarDecisionDeny}}
	}
	whole := request(render())
	unfinished := request(render())
	// of a kind that this build doesn't know
	unfinished.Render.Kind, unfinished.Render.KindName = sidecar.SidecarActionKind(9999), "of_a_later_core"
	formless := request(render())
	formless.Render.Lines = append(formless.Render.Lines, &sidecar.ApprovalLine{Name: "dns_later", Values: formless.Render.Lines[0].Values})
	unknown := request(render())
	unknown.Render.Meanings = []*sidecar.ApprovalNote{{Id: "of_a_later_core", Text: "a later sentence"}}
	refused := request(render())
	refused.Refused = "this device will not render it"
	pageless := sidecarRequestItemOf(request(render()))
	pageless.Page = nil
	older := sidecarRequestItemOf(request(render()))
	sent := &sidecar.ApprovalPage{}
	if err := json.Unmarshal([]byte(`{"subject":"old","lines":[{"id":"record_name","name":"dns_name","values":[{"id":"record_name","kind_id":"content","text":"old"}]}]}`), sent); err != nil {
		t.Fatal(err)
	}
	older.Page = sidecarApprovalPageOf(sent, nil)
	for name, check := range map[string]struct {
		item *SidecarApprovalItem
		want bool
	}{
		"whole": {sidecarRequestItemOf(whole), true}, "unfinished": {sidecarRequestItemOf(unfinished), false}, "formless": {sidecarRequestItemOf(formless), false},
		"unknown": {sidecarRequestItemOf(unknown), false}, "refused": {sidecarRequestItemOf(refused), false}, "pageless": {pageless, false}, "older": {older, false},
		"admission": {&SidecarApprovalItem{Kind: SidecarApprovalKindAdmission, Text: "let it in"}, false},
	} {
		if detail := sidecarApprovalCardOf(check.item, nil).detail; detail.Worded != check.want || detail.Text == "" || detail.Text != sidecarShownText(check.item.Text) {
			t.Errorf("%s: worded %t, the text %q", name, detail.Worded, detail.Text)
		}
	}
	// a calendar write is worded by its cards, as this app reads them
	cards := testApprovalWarnedCards()
	page := &sidecar.ApprovalPage{Finished: true, Cards: true, Lines: whole.Render.Lines}
	if sidecarApprovalPageOf(page, nil).Worded || sidecarApprovalPageOf(page, cards).Worded {
		t.Error("a calendar write without its cards, or with an older sentence on one, is worded")
	}
	cards.Events[0].Flags = cards.Events[0].Flags[:1]
	if !sidecarApprovalPageOf(page, cards).Worded {
		t.Error("a calendar write with its cards is not worded")
	}
}

// The card in a run has the parts of the request's page beside its text, and says when they hold all of it: not for an
// event without a page, with one this app cannot read or with members left out. The text stays in every case.
func TestSidecarThreadApprovalPage(t *testing.T) {
	line := func(id string, name string, text string) *sidecar.ApprovalLine {
		return &sidecar.ApprovalLine{Id: id, Name: name, Values: []*sidecar.ApprovalNoteValue{{Id: id, Kind: sidecar.ApprovalValueContent, Text: text}}}
	}
	hash := line(sidecar.ApprovalLineContentHash, "body_sha256", "4242")
	hash.Support = true
	page := &sidecar.ApprovalPage{Subject: "old\u202e", Finished: true, Template: true, Uses: 3,
		Meanings: []*sidecar.ApprovalNote{{Id: sidecar.ApprovalNoteDoesDeleteRecord, Text: "it deletes it"}},
		Warnings: []*sidecar.ApprovalNote{{Id: sidecar.ApprovalNoteRequestHighRisk, Text: "high risk"}},
		Lines:    []*sidecar.ApprovalLine{line(sidecar.ApprovalLineRecordName, "dns_name", "old"), hash},
	}
	encoded, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	pending := func(rest string) *SidecarThreadApprovalView {
		facts := foldSidecarThreadOn(foldSidecarThread(), `{"type":"approval_pending","approvalId":"p1","kind":"dns_delete","text":"dns_delete: old"`+rest+`}`).facts
		if len(facts.waiting) != 1 {
			t.Fatalf("%d wait after %s", len(facts.waiting), rest)
		}
		return facts.waiting[0].Approval
	}
	shown := pending(`,"page":` + string(encoded))
	if !shown.Worded || shown.Shortened || shown.Text != "dns_delete: old" || shown.Subject != "old" || !shown.Template || shown.UseCount != 3 {
		t.Errorf("the card is %+v", *shown)
	}
	checkSidecarTestLines(t, "its fields", testApprovalFieldLines(shown.Fields), []string{"record_name(dns_name)|content record_name=old|old"})
	checkSidecarTestLines(t, "for support", testApprovalFieldLines(shown.SupportFields), []string{"content_hash(body_sha256)|content content_hash=4242|4242"})
	checkSidecarTestLines(t, "what it does", testApprovalNoteLines(shown.Meanings), []string{"does_delete_record|0||it deletes it"})
	checkSidecarTestLines(t, "its warnings", testApprovalNoteLines(shown.Warnings), []string{"request_high_risk|0||high risk"})
	for name, rest := range map[string]string{
		"no page":       "",
		"unreadable":    `,"page":"later"`,
		"half readable": `,"page":{"finished":true,"subject":"old","lines":7}`,
		"left out":      `,"omitted":5000000,"page":` + string(encoded),
		"a calendar":    `,"page":{"finished":true,"cards":true}`,
		"older":         `,"page":{"subject":"old"}`,
	} {
		card := pending(rest)
		if card.Worded || card.Text != "dns_delete: old" || card.Fields == nil || card.SupportFields == nil || card.Meanings == nil || card.Warnings == nil || card.Reasons == nil {
			t.Errorf("%s: the card is %+v", name, *card)
		}
		if name == "half readable" && card.Subject != "" {
			t.Errorf("a page that does not read left %q", card.Subject)
		}
	}
}

// Two requests of one kind can be told apart in the list: each row says what it is about, whole and without what turns
// text around, and when it was asked, from this device's core and from ur.
func TestSidecarApprovalRowSubject(t *testing.T) {
	raised := time.UnixMilli(1762387200000)
	render := &sidecar.ApprovalRender{Kind: sidecar.SidecarActionDnsDelete, KindName: "dns_delete", Lines: []*sidecar.ApprovalLine{
		{Id: sidecar.ApprovalLineRecordName, Name: "dns_name", Values: []*sidecar.ApprovalNoteValue{{Id: sidecar.ApprovalLineRecordName, Kind: sidecar.ApprovalValueContent, Text: "old\u202e"}}},
	}}
	for name, item := range map[string]*SidecarApprovalItem{
		"in the app": sidecarRequestItemOf(&sidecar.SidecarRequestItem{ApprovalId: sidecar.NewId(), RaisedAt: raised, Render: render}),
		"no time":    sidecarRequestItemOf(&sidecar.SidecarRequestItem{ApprovalId: sidecar.NewId(), Render: render}),
	} {
		card, at := sidecarApprovalCardOf(item, nil), raised.UnixMilli()
		if name == "no time" {
			at = 0
		}
		if card.row.Subject != "old" || card.detail.Subject != "old" || card.row.AtMillis != at || card.row.ActionId != "dns_delete" {
			t.Errorf("%s: the row %+v", name, card.row)
		}
	}
	// a device that waits has its name where this device knows it, and always what letting it in does
	waiting := sidecar.NewId()
	admission := &SidecarApprovalItem{ApprovalId: newId([16]byte(sidecar.NewId())), Kind: SidecarApprovalKindAdmission, SidecarId: newId([16]byte(waiting)), RaisedMillis: 7}
	admitted := sidecarApprovalCardOf(admission, map[sidecar.Id]string{waiting: "dana laptop"})
	if notes := testApprovalNoteLines(admitted.detail.Meanings); admitted.row.DeviceName != "dana laptop" || admitted.row.AtMillis != 7 || len(notes) != 1 || !strings.HasPrefix(notes[0], SidecarApprovalNoteDoesAdmitDevice+"|") {
		t.Errorf("a waiting device: %+v, %q", admitted.row, notes)
	}
	// a browser says beside it what the code served to it can do
	admission.Browser = true
	if notes := testApprovalNoteLines(sidecarApprovalCardOf(admission, nil).detail.Meanings); len(notes) != 2 || !strings.HasPrefix(notes[1], SidecarApprovalNoteDoesAdmitBrowser+"|") {
		t.Errorf("a waiting browser: %q", notes)
	}
	// a recovery says whose code it was, what becomes of it, who can stop it, also where this device can't, and from when
	// its device can get in; so does its admission, beside what every admission says
	const mine, ask, from = SidecarApprovalNoteDoesRecoverMine, SidecarApprovalNoteDoesRecoverAsk, SidecarApprovalNoteDoesRecoverFrom
	const window, admit = SidecarApprovalKindRecoveryWindow, SidecarApprovalKindAdmission
	approve, deny := []string{SidecarDecisionApprove}, []string{SidecarDecisionApprove, SidecarDecisionDeny}
	for _, each := range []struct {
		kind      string
		stopBy    string
		alone     bool
		at        int64
		mine      bool
		sameCode  bool
		decisions []string
		noteIds   []string
	}{
		{kind: window, stopBy: "owner", alone: true, at: 9, decisions: approve, noteIds: []string{ask, SidecarApprovalNoteDoesRecoverOwner, from}},
		{kind: window, stopBy: "owner", alone: true, at: 9, mine: true, decisions: deny, noteIds: []string{mine, SidecarApprovalNoteDoesRecoverOwner, from}},
		// on a device that the same code let in: Deny is offered and stops nothing, and once it was used it is offered no more
		{kind: window, stopBy: "owner", alone: true, at: 9, mine: true, sameCode: true, decisions: deny, noteIds: []string{mine, SidecarApprovalNoteDoesRecoverSameCode, from}},
		{kind: window, stopBy: "owner", at: 9, mine: true, sameCode: true, decisions: approve, noteIds: []string{mine, SidecarApprovalNoteDoesRecoverCosign, from}},
		{kind: window, stopBy: "owner", at: 9, decisions: approve, noteIds: []string{ask, SidecarApprovalNoteDoesRecoverCosign, from}},
		{kind: window, stopBy: "admin", at: 9, decisions: approve, noteIds: []string{ask, SidecarApprovalNoteDoesRecoverSigned, from}},
		{kind: admit, at: 9, decisions: approve, noteIds: []string{SidecarApprovalNoteDoesAdmitDevice, ask, from}},
		// an older core
		{kind: window, decisions: deny},
	} {
		recovery := &SidecarApprovalItem{ApprovalId: newId([16]byte(sidecar.NewId())), Kind: each.kind, SidecarId: newId([16]byte(waiting)), ClaimedMemberMine: each.mine,
			StopBy: each.stopBy, Alone: each.alone, DenyAsksSignature: each.sameCode, ActivatesAfterMillis: each.at, Decisions: newSidecarDecisionList(each.decisions)}
		card := sidecarApprovalCardOf(recovery, nil)
		noteIds := []string{}
		for _, note := range card.detail.Meanings.getAll() {
			noteIds = append(noteIds, note.Id)
		}
		if !slices.Equal(noteIds, each.noteIds) || card.detail.CanDeny != slices.Contains(each.decisions, SidecarDecisionDeny) {
			t.Errorf("a %s that %q stops: %q, deny %t, want %q", each.kind, each.stopBy, noteIds, card.detail.CanDeny, each.noteIds)
		}
		// whose it is said to be comes later than the rest, and closes no open card
		said := *recovery
		said.ClaimedMemberMine = !each.mine
		if later := sidecarApprovalCardOf(&said, nil); !reflect.DeepEqual(later.detail.unclaimed(), card.detail.unclaimed()) {
			t.Errorf("a %s that %q stops isn't the same once its person is known", each.kind, each.stopBy)
		}
	}
	// one that went ahead though it was stopped says what refusing it costs this device, beside the answer that removes the
	// recovered one
	for _, isRefused := range []bool{true, false} {
		unseen := &SidecarApprovalItem{ApprovalId: newId([16]byte(sidecar.NewId())), Kind: SidecarApprovalKindRecoveryUnseen, SidecarId: newId([16]byte(waiting)),
			RecoveryRefused: isRefused, Decisions: newSidecarDecisionList([]string{SidecarDecisionRevoke, SidecarDecisionDeny})}
		detail := sidecarApprovalCardOf(unseen, nil).detail
		notes := testApprovalNoteLines(detail.Meanings)
		if said := len(notes) == 1 && strings.HasPrefix(notes[0], SidecarApprovalNoteDoesRecoverRefused+"|"); said != isRefused || !said && len(notes) != 0 {
			t.Errorf("a recovery that this device refuses, %t: %q", isRefused, notes)
		}
	}
	calendar := testApprovalRequest("change it")
	calendar.Calendar = &SidecarCalendarApprovalCards{Events: NewSidecarCalendarApprovalCardList()}
	calendar.Calendar.Events.Add(&SidecarCalendarApprovalCard{Title: "Dinner"})
	if row := sidecarApprovalCardOf(calendar, nil).row; row.Subject != "Dinner" {
		t.Errorf("a calendar's row is about %q", row.Subject)
	}
}

// What the calendar's page says in our own words comes by id: who sees the events where the provider names nobody, that
// it mails no one, and an account this device has no copy of. What the provider says stays as it is.
func TestSidecarApprovalCalendarWords(t *testing.T) {
	lines := func(cards *sidecar.CalendarActionCards) []string {
		item := testApprovalRequest("")
		item.Calendar = sidecarCalendarCardsOf(cards)
		detail, said := sidecarApprovalCardOf(item, nil).detail, []string{}
		for _, line := range slices.Concat(testApprovalFieldLines(detail.Fields), testApprovalFieldLines(detail.Events.Get(0).Fields)) {
			if strings.HasPrefix(line, "account") || strings.HasPrefix(line, "audience") || strings.HasPrefix(line, "mails") {
				said = append(said, line)
			}
		}
		return said
	}
	cards := testSidecarCalendarCards(1)
	cards.Account, cards.Audience, cards.AudienceWord, cards.Events[0].Mails = "", "anyone at all", sidecar.ApprovalWordCalendarViewers, nil
	connect.AssertEqual(t, lines(cards), []string{"account()|word not_read=not read on this device|not read on this device",
		"audience()|word calendar_viewers=anyone at all|anyone at all", "mails()|word nobody=no one|no one"})
	cards.Account, cards.Audience, cards.AudienceWord, cards.Events[0].Mails = "me@example.com", "shared with a team", "", []string{"an invitation"}
	connect.AssertEqual(t, lines(cards), []string{"account()|me@example.com", "audience()|shared with a team", "mails()|an invitation"})
}

// An item without warnings has empty lists, never none; and a page's lists are the app's own to write to.
func TestSidecarApprovalNotesAreCopies(t *testing.T) {
	plain := sidecarApprovalCardOf(testApprovalRequest("send one"), nil)
	connect.AssertEqual(t, plain.detail.Warnings.Len(), 0)

	item := testApprovalRequest("")
	item.Calendar = sidecarCalendarCardsOf(testApprovalWarnedCards())
	card := sidecarApprovalCardOf(item, nil)
	state := &sidecarApprovalsViewState{open: card}
	first := state.detail()
	first.Warnings.Get(0).Text = "written by the app"
	first.Warnings.Add(&SidecarApprovalNote{})
	first.Events.Get(0).Warnings.Get(0).Values.Get(0).Text = "written by the app"
	next := state.detail()
	connect.AssertEqual(t, next.Warnings.Len(), 1)
	connect.AssertEqual(t, next.Warnings.Get(0).Text, "the calendar's host")
	connect.AssertEqual(t, next.Events.Get(0).Warnings.Get(0).Values.Get(0).Text, "https://a.example/b")
	if slices.Contains(testApprovalNoteLines(card.detail.Warnings), "written by the app") {
		t.Error("the app wrote to the controller's list")
	}
}

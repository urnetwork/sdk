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
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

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
		"ApprovalNote":  {"sidecar_approval_notes.go", "SidecarApprovalNote"},
		"ApprovalValue": {"sidecar_approval_notes.go", "SidecarApprovalValue"},
		"ApprovalField": {"sidecar_approvals_view_controller.go", "SidecarApprovalField"},
	} {
		ids := testApprovalNoteConstants(t, app.path, app.prefix)
		coreIds := testApprovalNoteConstants(t, "../sidecar/approval_note.go", core)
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
	for name, id := range testApprovalNoteConstants(t, "sidecar_approval_notes.go", "SidecarApprovalNote") {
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
		item.Page = sidecarApprovalPageOf(page)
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
		!slices.Equal(testApprovalNoteLines(detail.Reasons), []string{"|0||this device will not render it"}) {
		t.Errorf("a refused item: approve %t, %q", detail.CanApprove, testApprovalNoteLines(detail.Reasons))
	}
	moved := testApprovalRequest("")
	cards := testApprovalWarnedCards()
	cards.Changed = "the calendar link changed"
	moved.Calendar = sidecarCalendarCardsOf(cards)
	moved.Page = sidecarApprovalPageOf(&sidecar.ApprovalPage{Reasons: []*sidecar.ApprovalNote{{Id: sidecar.ApprovalNoteCalendarLinkChanged, Text: cards.Changed}}})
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

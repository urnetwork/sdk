//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/urnetwork/connect"
)

// The text as an app has it, counted in UTF-16.
func testFileUnits(text string) []uint16 {
	return utf16.Encode([]rune(text))
}

func TestFileBufferFollowsAnyEdits(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	pieces := []string{"", "a", "é", "😀", "line\n", "\r\n", strings.Repeat("0123456789", 20)}
	want := "one\ntwo 😀 three\n"
	buffer := newFileViewBuffer(want)
	for i := range 4000 {
		runes := []rune(want)
		start := random.Intn(len(runes) + 1)
		end := min(len(runes), start+random.Intn(4))
		text := pieces[random.Intn(len(pieces))]
		startUnit, endUnit := fileCursor(string(runes[:start])), fileCursor(string(runes[:end]))
		startOffset, startFits := buffer.offsetOf(startUnit)
		endOffset, endFits := buffer.offsetOf(endUnit)
		if !startFits || !endFits {
			t.Fatalf("edit %d: %d to %d is refused", i, startUnit, endUnit)
		}
		connect.AssertEqual(t, buffer.replace(startOffset, endOffset, text), string(runes[start:end]))
		want = string(runes[:start]) + text + string(runes[end:])
		connect.AssertEqual(t, buffer.unitCount, len(testFileUnits(want)))
		connect.AssertEqual(t, buffer.beforeUnitCount, startUnit+fileCursor(text))
		if i%7 == 0 {
			connect.AssertEqual(t, buffer.text(), want)
		}
		if 8000 < len(want) {
			want = "😀"
			buffer = newFileViewBuffer(want)
		}
	}
	connect.AssertEqual(t, buffer.text(), want)
}

func TestFileBufferRefusesHalfACharacter(t *testing.T) {
	buffer := newFileViewBuffer("a😀b")
	for unit, offset := range map[int]int{0: 0, 1: 1, 3: 5, 4: 6} {
		got, fits := buffer.offsetOf(unit)
		connect.AssertEqual(t, fits, true)
		connect.AssertEqual(t, got, offset)
	}
	for _, unit := range []int{-1, 2, 5} {
		if _, fits := buffer.offsetOf(unit); fits {
			t.Fatalf("%d is a place in the text", unit)
		}
	}
	// the same from the other side of the gap
	buffer.moveTo(6)
	if _, fits := buffer.offsetOf(2); fits {
		t.Fatal("half a character is a place in the text")
	}
}

// Waits for the typed view, as an app that reads nothing else does.
func (self *testFileView) waitView(t *testing.T, view *FileEditorViewController, done func(*FileEditorView) bool) *FileEditorView {
	t.Helper()
	for {
		now := view.GetView()
		if done(now) {
			return now
		}
		select {
		case <-self.changed:
		case <-time.After(20 * time.Second):
			t.Fatalf("the view stays %s", sidecarTestJson(t, now))
		}
	}
}

func TestFileViewTakesTypedRanges(t *testing.T) {
	view, source := newTestFileView(t)
	cards := view.GetView()
	connect.AssertEqual(t, cards.Cards.Len(), 1)
	connect.AssertEqual(t, cards.Cards.Get(0).Key, "a.md")
	connect.AssertEqual(t, cards.File == nil, true)
	source.open(t, view)
	opened := view.GetView()
	text := view.GetText()
	connect.AssertEqual(t, text.Text, "base")
	connect.AssertEqual(t, text.Revision, opened.TextRevision)
	connect.AssertEqual(t, opened.File.Path, "a.md")
	connect.AssertEqual(t, opened.Editable, true)
	connect.AssertEqual(t, opened.Dirty, false)

	// "base" to "b😀se", and then "b😀s!"
	view.EditRange(opened.TextRevision, 1, 2, "😀", 3)
	connect.AssertEqual(t, <-source.drafts, "b😀se")
	view.EditRange(opened.TextRevision, 4, 5, "!", 5)
	typed := view.GetView()
	connect.AssertEqual(t, typed.TextRevision, opened.TextRevision)
	connect.AssertEqual(t, typed.Dirty, true)
	connect.AssertEqual(t, typed.CanUndo, true)
	connect.AssertEqual(t, view.GetText().Text, "b😀s!")
	connect.AssertEqual(t, view.GetText().Cursor, 5)

	// a place inside the 😀: the app takes the controller's text again
	view.EditRange(typed.TextRevision, 2, 3, "x", 3)
	refused := view.GetView()
	connect.AssertEqual(t, refused.TextRevision, typed.TextRevision+1)
	connect.AssertEqual(t, view.GetText().Text, "b😀s!")
	// what was typed over the text before it is not of this one
	view.EditRange(typed.TextRevision, 0, 1, "lost", 4)
	connect.AssertEqual(t, view.GetText().Text, "b😀s!")
	connect.AssertEqual(t, view.GetView().Version, refused.Version)

	view.History(false)
	undone := view.GetView()
	connect.AssertEqual(t, undone.TextRevision, refused.TextRevision+1)
	connect.AssertEqual(t, undone.CanRedo, true)
	connect.AssertEqual(t, view.GetText().Text, "b😀se")
	close(source.allowDraft)
}

// A draft that a thread names opens only from a card that is that file's now, and has
// it once.
func TestFileViewOpensOnlyADraftThatStands(t *testing.T) {
	for _, one := range []struct {
		name  string
		cards string
		opens bool
	}{
		{"stands", `{"cards":[{"path":"a.md","draft_ids":["other","draft"]}]}`, true},
		{"gone", `{"cards":[{"path":"a.md","draft_ids":["other"]}]}`, false},
		{"twice", `{"cards":[{"path":"a.md","draft_ids":["draft","draft"]}]}`, false},
		{"two files", `{"cards":[{"path":"a.md","draft_ids":["draft"]},{"path":"a.md","draft_ids":["draft"]}]}`, false},
		{"another file", `{"cards":[{"path":"b.md","draft_ids":["draft"]}]}`, false},
	} {
		t.Run(one.name, func(t *testing.T) {
			view, source := newTestFileView(t)
			view.Back(false)
			source.waitView(t, view, func(now *FileEditorView) bool { return now.Closed })
			source.cards.Store(&one.cards)
			view.ShowDraft("a.md", "agent", "draft")
			if one.opens {
				<-source.opening
				close(source.allowOpen)
			}
			shown := source.waitView(t, view, func(now *FileEditorView) bool { return !now.Busy })
			connect.AssertEqual(t, shown.File != nil, one.opens)
			connect.AssertEqual(t, shown.Cards != nil, !one.opens)
			connect.AssertEqual(t, shown.Failed, "")
		})
	}
}

// An error of a build opens its file at the line, unless the person has a draft of
// the file to choose from; what they choose then opens there too.
func TestFileViewOpensAtALine(t *testing.T) {
	for _, one := range []struct {
		name   string
		cards  string
		line   int
		opens  bool
		cursor int
	}{
		{"line", `{"cards":[{"path":"a.md"}]}`, 2, true, 4},
		{"past the end", `{"cards":[{"path":"a.md"}]}`, 9, true, 8},
		{"no line", `{"cards":[{"path":"a.md"}]}`, 0, true, 0},
		{"a draft", `{"cards":[{"path":"a.md","draft_ids":["draft"]}]}`, 2, false, 4},
		{"two files", `{"cards":[{"path":"a.md"},{"path":"a.md"}]}`, 2, false, 4},
	} {
		t.Run(one.name, func(t *testing.T) {
			view, source := newTestFileView(t)
			view.Back(false)
			source.waitView(t, view, func(now *FileEditorView) bool { return now.Closed })
			source.cards.Store(&one.cards)
			source.text.Store("a😀\nbcd\nef")
			close(source.allowOpen)
			view.ShowLine("a.md", "agent", one.line)
			shown := source.waitView(t, view, func(now *FileEditorView) bool { return !now.Busy })
			connect.AssertEqual(t, shown.File != nil, one.opens)
			connect.AssertEqual(t, shown.Cards != nil, !one.opens)
			if !one.opens {
				view.Choose("a.md", "")
				source.waitView(t, view, func(now *FileEditorView) bool { return now.File != nil })
			}
			connect.AssertEqual(t, view.GetText().Cursor, one.cursor)
		})
	}
}

func TestFileViewShowsWhatTheOtherChanged(t *testing.T) {
	view, source := newTestFileView(t)
	close(source.allowDraft)
	source.open(t, view)
	view.EditRange(view.GetView().TextRevision, 0, 4, "mine", 4)
	<-source.drafts
	view.Save("")
	conflict := source.waitView(t, view, func(now *FileEditorView) bool { return now.Conflict != nil })
	connect.AssertEqual(t, conflict.Editable, false)
	connect.AssertEqual(t, view.GetText().Text, "mine")
	kinds := []string{}
	for i := range conflict.Conflict.Changes.Len() {
		line := conflict.Conflict.Changes.Get(i)
		kinds = append(kinds, line.Kind+" "+line.Text)
	}
	connect.AssertEqual(t, kinds, []string{"removed mine", "added merge"})

	view.Save("resolve")
	resolving := view.GetView()
	connect.AssertEqual(t, resolving.Conflict == nil, true)
	connect.AssertEqual(t, resolving.TextRevision, conflict.TextRevision+1)
	connect.AssertEqual(t, view.GetText().Text, "merge")
}

func TestFileConflictTheirsIsTheOtherSide(t *testing.T) {
	merged := "top\n<<<<<<< Mine\nmine\n||||||| Opened\nopened\n=======\ntheirs\n>>>>>>> Theirs\nend\n"
	connect.AssertEqual(t, fileConflictTheirs(merged), "top\ntheirs\nend\n")
	connect.AssertEqual(t, fileConflictTheirs(strings.ReplaceAll(merged, "\n", "\r\n")), "top\r\ntheirs\r\nend\r\n")
	// a file's own rules are not marks, and what has no end is shown whole
	for _, text := range []string{"title\n=======\ntext\n", "<<<<<<< Mine\nmine\n", ""} {
		connect.AssertEqual(t, fileConflictTheirs(text), text)
	}
}

func TestFileViewSaysWhatFailed(t *testing.T) {
	view, source := newTestFileView(t)
	source.open(t, view)
	source.failLeave.Store(true)
	view.Back(false)
	<-source.leaves
	failed := source.waitView(t, view, func(now *FileEditorView) bool { return now.Failed != "" && !now.Busy })
	connect.AssertEqual(t, failed.Failed, FileEditorActLeave)
	connect.AssertEqual(t, failed.Offline, false)
	connect.AssertEqual(t, failed.File.Path, "a.md")
}

// Once the member is another, neither the state nor the text says what was held.
func TestFileViewHoldsNothingOnceClosed(t *testing.T) {
	view, source := newTestFileView(t)
	source.open(t, view)
	view.Close()
	closed := view.GetView()
	connect.AssertEqual(t, closed.Closed, true)
	connect.AssertEqual(t, closed.File == nil, true)
	connect.AssertEqual(t, view.GetText().Text, "")
}

func testFileMentions(text string, limit int) []string {
	mentions := FileMentions(text, limit)
	paths := []string{}
	for i := range mentions.Len() {
		paths = append(paths, mentions.Get(i))
	}
	return paths
}

func TestFileMentionsAreNoCommandsOrOrigins(t *testing.T) {
	text := "notes/one.md\nRead `notes/two three.md`.\nnotes/one.md\nhttps://other/x\n../escape\nopen x.txt"
	connect.AssertEqual(t, testFileMentions(text, 5), []string{"notes/one.md", "notes/two three.md"})
	connect.AssertEqual(t, testFileMentions(text, 1), []string{"notes/one.md"})
	connect.AssertEqual(t, testFileMentions("x.md", 0), []string{})
	connect.AssertEqual(t, testFileMentions("a/\u202eb.md", 5), []string{})
}

func TestFileMentionsKeepTheirScope(t *testing.T) {
	text := "Read docs/guide.md, see `a b.txt` and (notes/one.md).\n" +
		"Skip ../other/x.md /absolute/file.md https://other/x.md ur://just-a-host.\n" +
		"ur://network/repo/file.txt"
	connect.AssertEqual(t, testFileMentions(text, 8), []string{"docs/guide.md", "a b.txt", "notes/one.md", "ur://network/repo/file.txt"})
}

// A path on a line of its own is a file only where one is found; one in a sentence
// is a link.
func TestNamedFilesOfAMessage(t *testing.T) {
	view, source := newTestFileView(t)
	named := func(text string, agentId string) []string {
		rows := []string{}
		for _, one := range view.NamedFiles(text, agentId).getAll() {
			row := one.Path
			if one.Card != nil {
				row += " +"
			}
			rows = append(rows, row)
		}
		return rows
	}
	// a.md alone is found
	connect.AssertEqual(t, named("Wrote a.md, see docs/b.md.\n\n  a.md\ndocs/c.md\n`docs/d.md`\nand `e.md`", "agent"), []string{"docs/b.md", "a.md +", "e.md"})
	connect.AssertEqual(t, named("`a.md`\r\n", "agent"), []string{"a.md +"})
	// said in a sentence first, and alone later
	connect.AssertEqual(t, named("I made `a.md`:\na.md", "agent"), []string{"a.md +"})
	// without an agent's folder a path is nowhere
	connect.AssertEqual(t, named("a.md\nin docs/b.md or ur://network/repo/b.md", ""), []string{"ur://network/repo/b.md"})
	connect.AssertEqual(t, named("nothing here", "agent"), []string{})
	source.revoked.Store(true)
	connect.AssertEqual(t, named("a.md in docs/b.md", "agent"), []string{})
	view.Close()
	source.revoked.Store(false)
	connect.AssertEqual(t, named("a.md", "agent"), []string{})
}

// What a keystroke and the state after it take must not grow with the file.
func TestFileViewKeystrokeCost(t *testing.T) {
	costOf := func(byteCount int) sidecarUpdateCost {
		line := "a line of the file, with an é and a 😀 in it\n"
		text := strings.Repeat(line, byteCount/len(line))
		editor := &fileViewEditor{
			fileViewState: fileViewState{
				Selection: &fileViewSelection{Path: "a.md"},
				Revision:  &fileViewRevision{SessionId: "held", Path: "a.md", State: "opened", EditByteCount: 8 << 20},
			},
			buffer: newFileViewBuffer(text),
		}
		at := len(testFileUnits(line)) * (byteCount / len(line) / 2)
		return measureSidecarUpdate(t, func(i int) {
			if !editor.editRange(at, at, "x", at+1) {
				t.Fatal("the edit is refused")
			}
			at += 1
			if view := editor.view(int64(i)); !view.Dirty {
				t.Fatal("the edit is not in the view")
			}
		})
	}
	checkSidecarUpdateCost(t, "a keystroke in a file", costOf(64<<10), costOf(4<<20))
}

func TestFileViewHasNoTextInIt(t *testing.T) {
	editor := &fileViewEditor{
		fileViewState: fileViewState{
			Selection: &fileViewSelection{Path: "a.md"},
			Revision:  &fileViewRevision{SessionId: "held", Path: "a.md", State: "opened", Text: strings.Repeat("secret ", 1000), EditByteCount: 8 << 20},
		},
		buffer: newFileViewBuffer(strings.Repeat("secret ", 1000)),
	}
	if strings.Contains(sidecarTestJson(t, editor.view(1)), "secret") {
		t.Fatal("the state has the file's text")
	}
}

// 1,000 keystrokes in the largest file are far from a frame each.
func TestFileViewTypingInALargeFileIsQuick(t *testing.T) {
	text := strings.Repeat("0123456789abcde\n", 4<<20/16)
	editor := &fileViewEditor{
		fileViewState: fileViewState{Revision: &fileViewRevision{EditByteCount: 8 << 20}},
		buffer:        newFileViewBuffer(text),
	}
	times := []time.Duration{}
	for i := range 1000 {
		start := time.Now()
		if !editor.editRange(1<<20+i, 1<<20+i, "x", 1<<20+i+1) {
			t.Fatal("the edit is refused")
		}
		times = append(times, time.Since(start))
	}
	slices.Sort(times)
	t.Logf("median %v, 99th of 100 %v", times[500], times[990])
	if 2*time.Millisecond < times[500] {
		t.Errorf("a keystroke takes %v", times[500])
	}
	if !utf8.ValidString(editor.buffer.text()) {
		t.Fatal("the text is broken")
	}
}

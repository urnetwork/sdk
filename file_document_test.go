//go:build !ios_extension && !js

package sdk

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar/filedoc"
)

// One file as the core keeps it: a version, and a draft of steps or of a whole file.
type testDocumentCore struct {
	lock    sync.Mutex
	path    string
	content []byte
	version int
	steps   []byte
	edited  []byte
	text    *string
	// the next Save finds another version, which this makes
	other func(content []byte) []byte
	// how Save goes on, for a case of its own
	saving chan struct{}
	// how a draft goes on, and how many were written
	drafting chan struct{}
	drafts   int
	folder   string
	copies   int
	signal   chan struct{}
}

func (self *testDocumentCore) valid() bool { return true }

func (self *testDocumentCore) Card(string) (string, error) {
	return fmt.Sprintf(`{"cards":[{"path":%q}]}`, self.path), nil
}

func (self *testDocumentCore) answer(state string) (string, error) {
	kind := filedoc.KindOf(self.path, self.content)
	answer := &fileViewRevision{SessionId: "one", EditByteCount: 1 << 20, State: state, Path: self.path, Version: fmt.Sprint(self.version), Kind: string(kind)}
	if kind.IsText() {
		answer.Text = string(self.content)
		if self.text != nil {
			answer.Text = *self.text
		}
	} else {
		answer.Content, answer.Steps, answer.Edited = self.content, self.steps, self.edited
	}
	data, err := json.Marshal(answer)
	return string(data), err
}

func (self *testDocumentCore) Open(requestJson string) (string, error) {
	return "", errors.New("the view asked for text alone")
}

func (self *testDocumentCore) openDocument(requestJson string) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if self.steps != nil || self.edited != nil || self.text != nil {
		return self.answer("draft")
	}
	return self.answer("opened")
}

func (self *testDocumentCore) Status(string) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	return fmt.Sprintf(`{"session_id":"one","state":"unchanged","version":"%d","path":%q}`, self.version, self.path), nil
}

func (self *testDocumentCore) Draft(id string, text string) error {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.text = &text
	return nil
}

func (self *testDocumentCore) draftDocument(id string, change *fileViewChange) error {
	if self.drafting != nil {
		<-self.drafting
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	self.steps, self.edited = change.steps, change.content
	self.drafts += 1
	self.OnFileEditorChanged()
	return nil
}

func (self *testDocumentCore) Save(id string, text string, choice string) (string, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.content, self.text = []byte(text), nil
	self.version += 1
	return self.answer("saved")
}

func (self *testDocumentCore) saveDocument(id string, change *fileViewChange, choice string) (string, error) {
	if self.saving != nil {
		<-self.saving
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	tools := filedoc.NewTools(nil)
	mine := change.content
	if mine == nil {
		var err error
		if mine, err = tools.Apply(self.path, self.content, change.steps); err != nil {
			return "", err
		}
	}
	state := "saved"
	switch {
	case choice == "beside":
		state, self.path = "copied", change.name
	case choice == "theirs":
		state = "draft_kept"
		mine = self.content
	case self.other != nil:
		theirs := self.other(self.content)
		self.other = nil
		merged, ok := []byte(nil), false
		if change.steps != nil {
			merged, ok = tools.Merge(self.path, self.content, change.steps, theirs)
		}
		if !ok {
			self.content = theirs
			self.version += 1
			return self.answer("conflict")
		}
		state, mine = "merged", merged
	}
	self.content, self.steps, self.edited = mine, nil, nil
	self.version += 1
	return self.answer(state)
}

func (self *testDocumentCore) Leave(string) error                      { return nil }
func (self *testDocumentCore) Discard(string) error                    { return nil }
func (self *testDocumentCore) Export(string, string) (string, error)   { return "", nil }
func (self *testDocumentCore) ExportTo(string, string) (string, error) { return "", nil }
func (self *testDocumentCore) hasElsewhere(folder string) bool         { return folder != "" }

func (self *testDocumentCore) openElsewhere(id string, folder string) (*fileViewCopy, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.copies += 1
	return writeFileElsewhere(folder, filepath.Base(self.path), self.content)
}

func (self *testDocumentCore) OnFileEditorChanged() {
	select {
	case self.signal <- struct{}{}:
	default:
	}
}

func (self *testDocumentCore) wait(t *testing.T, view *FileEditorViewController, what string, done func(now *FileEditorView) bool) *FileEditorView {
	t.Helper()
	for {
		now := view.GetView()
		if done(now) {
			return now
		}
		select {
		case <-self.signal:
		case <-t.Context().Done():
			t.Fatalf("%s didn't come: %s", what, sidecarTestJson(t, now))
		}
	}
}

func openTestDocument(t *testing.T, path string, content []byte) (*FileEditorViewController, *testDocumentCore) {
	t.Helper()
	core := &testDocumentCore{path: path, content: content, version: 1, signal: make(chan struct{}, 1)}
	return core.open(t), core
}

func (self *testDocumentCore) open(t *testing.T) *FileEditorViewController {
	t.Helper()
	view := newFileEditorViewController(t.Context())
	t.Cleanup(view.Close)
	view.AddListener(self)
	if !view.bind(self) {
		t.Fatal("the view didn't open")
	}
	view.Start()
	view.Show(self.path, "helper", true)
	self.wait(t, view, "the card", func(now *FileEditorView) bool { return now.Cards != nil && !now.Busy })
	view.Choose(self.path, "")
	self.wait(t, view, "the file", func(now *FileEditorView) bool { return now.File != nil && !now.Busy })
	return view
}

func testZip(t *testing.T, parts ...string) []byte {
	t.Helper()
	out := bytes.Buffer{}
	writer := zip.NewWriter(&out)
	for i := 0; i < len(parts); i += 2 {
		part, err := writer.Create(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(parts[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

const testRelations = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`

func testDocumentWord(t *testing.T, paragraphs ...string) []byte {
	t.Helper()
	body := ""
	for _, text := range paragraphs {
		body += `<w:p><w:r><w:t xml:space="preserve">` + text + `</w:t></w:r></w:p>`
	}
	return testZip(t,
		"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels", testRelations+`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+body+`<w:sectPr/></w:body></w:document>`)
}

// Two rows of numbers and their sum.
func testWorkbook(t *testing.T) []byte {
	t.Helper()
	return testZip(t,
		"[Content_Types].xml", `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`,
		"_rels/.rels", testRelations+`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"xl/workbook.xml", `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Costs" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", testRelations+`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml", `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cols><col min="2" max="2" width="12" hidden="1" customWidth="1"/></cols><sheetData><row r="1"><c r="A1"><v>2</v></c></row><row r="2"><c r="A2"><v>3</v></c></row><row r="3"><c r="A3"><f>SUM(A1:A2)</f><v>5</v></c></row></sheetData></worksheet>`)
}

func testPng(t *testing.T, width int, height int) []byte {
	t.Helper()
	picture := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := range width * height {
		picture.Set(i%width, i/width, color.RGBA{R: uint8(i), G: uint8(i / width), B: 90, A: 255})
	}
	out := bytes.Buffer{}
	if err := png.Encode(&out, picture); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// One page with one field, "Name".
func testPdfForm() []byte {
	objects := []string{
		"<</Type/Catalog/Pages 2 0 R/AcroForm<</Fields[4 0 R]/DA(/Helv 0 Tf 0 g)/DR<</Font<</Helv 5 0 R>>>>>>>>",
		"<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 200 300]/Annots[4 0 R]>>",
		"<</Type/Annot/Subtype/Widget/FT/Tx/T(Name)/TU(Your name)/Rect[20 200 180 220]/P 3 0 R/DA(/Helv 10 Tf 0 g)>>",
		"<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>",
	}
	out := strings.Builder{}
	out.WriteString("%PDF-1.7\n")
	offsets := []int{}
	for i, one := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, one)
	}
	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, one := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", one)
	}
	fmt.Fprintf(&out, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return []byte(out.String())
}

func testRowTexts(view *FileEditorViewController) []string {
	texts := []string{}
	for _, row := range view.GetPageRows(0, 100).getAll() {
		texts = append(texts, row.KindId+" "+row.Text)
	}
	return texts
}

func expectRows(t *testing.T, view *FileEditorViewController, want ...string) []*FilePageRow {
	t.Helper()
	if got := testRowTexts(view); !slices.Equal(got, want) {
		t.Fatalf("the page is %q, should be %q", got, want)
	}
	return view.GetPageRows(0, 100).getAll()
}

// A selection over several rows is one act in every app: cut, typed or pasted over, taken back at once.
func TestFileDocumentEditsOverRows(t *testing.T) {
	for name, content := range map[string][]byte{"a.md": []byte("One 😀 row\n\nTwo\n\nThree\n\nFour\n"), "a.docx": testDocumentWord(t, "One 😀 row", "Two", "Three", "Four")} {
		view, core := openTestDocument(t, name, content)
		rows := expectRows(t, view, "text One 😀 row", "text Two", "text Three", "text Four")
		if got := view.CopyRows(rows[0].Id, 7, rows[2].Id, 2); got != "row\nTwo\nTh" {
			t.Fatalf("%s: copied %q", name, got)
		}
		// the two places in the other order are the same selection
		if got := view.CopyRows(rows[2].Id, 2, rows[0].Id, 7); got != "row\nTwo\nTh" {
			t.Fatalf("%s: copied backwards %q", name, got)
		}
		before := view.GetView()
		view.EditRows(rows[0].Id, 7, rows[2].Id, 2, "")
		expectRows(t, view, "text One 😀 ree", "text Four")
		now := view.GetView()
		page := now.Document.Page
		if page.FocusRowId != rows[0].Id || page.FocusRow != 0 || page.FocusAt != 7 || page.FocusRevision <= before.Document.Page.FocusRevision || now.Document.Revision <= before.Document.Revision || !now.Dirty || !now.CanUndo {
			t.Fatalf("%s: after the cut %s", name, sidecarTestJson(t, now))
		}
		view.History(false)
		again := expectRows(t, view, "text One 😀 row", "text Two", "text Three", "text Four")
		if now := view.GetView(); now.CanUndo || !now.CanRedo {
			t.Fatalf("%s: the cut was more than one step", name)
		}
		view.EditRows(again[0].Id, 7, again[2].Id, 2, "x\ny")
		rows = expectRows(t, view, "text One 😀 x", "text yree", "text Four")
		if focus := view.GetView().Document.Page; focus.FocusRow != 1 || focus.FocusAt != 1 || focus.FocusRowId != rows[1].Id {
			t.Fatalf("%s: after the paste the focus is %s", name, sidecarTestJson(t, focus))
		}
		// a place that isn't there does nothing, says so, and gives the rows again
		view.EditRows(rows[0].Id, 5, rows[1].Id, 99, "z")
		refused := expectRows(t, view, "text One 😀 x", "text yree", "text Four")
		if now := view.GetView(); now.Document.RefusedId != "gone" || refused[0].Revision <= rows[0].Revision {
			t.Fatalf("%s: refused as %s", name, sidecarTestJson(t, now.Document))
		}
		view.History(false)
		expectRows(t, view, "text One 😀 row", "text Two", "text Three", "text Four")
		view.History(true)
		view.Save("")
		core.wait(t, view, "the saved file", func(now *FileEditorView) bool { return !now.Busy && !now.Dirty && now.File.State == "saved" })
		saved := expectRows(t, view, "text One 😀 x", "text yree", "text Four")
		for i, row := range saved {
			if row.Id != view.GetPageRows(i, 1).Get(0).Id || row.Id != rows[i].Id && name == "a.docx" {
				t.Fatalf("%s: row %d is another after Save", name, i)
			}
		}
		view.EditRow(saved[2].Id, 4, 4, "!")
		if got := expectRows(t, view, "text One 😀 x", "text yree", "text Four!"); got[2].Revision <= saved[2].Revision {
			t.Fatalf("%s: the changed row is as old as before", name)
		}
	}
}

// Markdown stays the text that it is: a page and the text show the same edits.
func TestFileDocumentPageAndText(t *testing.T) {
	view, core := openTestDocument(t, "a.md", []byte("# Title\n\n- [ ] milk\n- [x] tea\n\nSee [us](https://example.org) *now*\n"))
	rows := expectRows(t, view, "heading Title", "check milk", "check tea", "text See us now")
	view.CheckRow(rows[1].Id, true)
	view.SelectRow(rows[3].Id, -1, 0, 4, 6)
	page := view.GetView().Document.Page
	if page.SelectedLink != "https://example.org" || page.SelectedRow != 3 || !page.StyleIds.Contains("link") {
		t.Fatalf("the selection is %s", sidecarTestJson(t, page))
	}
	view.StyleSelection("bold", true)
	want := "# Title\n\n- [x] milk\n- [x] tea\n\nSee **[us](https://example.org)** *now*\n"
	if got := view.GetText().Text; got != want && got != strings.Replace(want, "**[us](https://example.org)**", "[**us**](https://example.org)", 1) {
		t.Fatalf("the text is %q", got)
	}
	view.ShowSource(true)
	now := view.GetView()
	if now.Document.ShowsId != FileDocumentShowsText || now.Document.Page != nil {
		t.Fatalf("the text shows as %s", sidecarTestJson(t, now.Document))
	}
	view.EditRange(now.TextRevision, 2, 7, "Name", 6)
	view.ShowSource(false)
	expectRows(t, view, "heading Name", "check milk", "check tea", "text See us now")
	for range 3 {
		view.History(false)
	}
	if got := view.GetText().Text; got != string(core.content) || view.GetView().CanUndo {
		t.Fatalf("taken back it is %q", got)
	}
	// upper and lower case are one: Title has two, tea one
	view.Find("T", false)
	found := view.GetView()
	if found.MatchCount != 3 || found.Document.Found == nil || found.Document.Found.RowIndex != 0 {
		t.Fatalf("found %s", sidecarTestJson(t, found.Document))
	}
}

func testCell(view *FileEditorViewController, row int, column int) string {
	for _, one := range view.GetGridRows(row, 1, column, 1).getAll() {
		for _, cell := range one.Cells.getAll() {
			return cell.Text
		}
	}
	return ""
}

func TestFileDocumentWorkbook(t *testing.T) {
	view, core := openTestDocument(t, "a.xlsx", testWorkbook(t))
	if sum := testCell(view, 2, 0); sum != "5" {
		t.Fatalf("the sum is %q", sum)
	}
	view.SetCell(0, 0, "40")
	if sum := testCell(view, 2, 0); sum != "43" {
		t.Fatalf("the sum is %q", sum)
	}
	view.ChooseCell(2, 0)
	grid := view.GetView().Document.Grid
	if grid.Cell != "A3" || grid.Input != "=SUM(A1:A2)" || grid.Result != "43" || grid.Sheets.Len() != 1 || !grid.CanChangeSheets || grid.RowCount < 30 {
		t.Fatalf("the grid is %s", sidecarTestJson(t, grid))
	}
	// Tab goes past the hidden column, and Return back to where it began
	places := []string{}
	for _, way := range []string{"up", "next", "next", "below", "up", "up", "up", "back"} {
		view.MoveCell(way)
		places = append(places, view.GetView().Document.Grid.Cell)
	}
	if want := []string{"A2", "C2", "D2", "A3", "A2", "A1", "A1", "A1"}; !slices.Equal(places, want) {
		t.Fatalf("it went to %q, should be %q", places, want)
	}
	view.AddSheet("")
	if grid := view.GetView().Document.Grid; grid.Sheets.Len() != 2 || grid.Sheets.Get(1).Name != "Sheet2" || grid.SheetId != grid.Sheets.Get(1).Id {
		t.Fatalf("the sheets are %s", sidecarTestJson(t, grid.Sheets))
	}
	view.PasteCells(1, 1, "a\tb\n=1+1\t")
	if got := view.CopyCells(1, 1, 2, 2); got != "a\tb\n2\t" {
		t.Fatalf("copied %q", got)
	}
	view.RenameSheet(view.GetView().Document.Grid.SheetId, "Costs")
	if refused := view.GetView().Document.RefusedId; refused != "name" {
		t.Fatalf("a taken name is refused as %q", refused)
	}
	view.Checkpoint()
	core.wait(t, view, "the draft", func(*FileEditorView) bool {
		core.lock.Lock()
		defer core.lock.Unlock()
		return strings.Contains(string(core.steps), "1+1")
	})
	// another device opens the draft
	other := core.open(t)
	if now := other.GetView(); !now.Dirty || !now.CanUndo || testCell(other, 2, 0) != "43" || now.Document.Grid.Sheets.Len() != 2 {
		t.Fatalf("the draft opens as %s", sidecarTestJson(t, now.Document))
	}
	other.Close()
	view.ChooseSheet(view.GetView().Document.Grid.Sheets.Get(0).Id)
	view.Save("")
	saved := core.wait(t, view, "the saved file", func(now *FileEditorView) bool { return !now.Busy && !now.Dirty })
	if saved.CanUndo || testCell(view, 2, 0) != "43" || saved.Document.Grid.SheetId != saved.Document.Grid.Sheets.Get(0).Id {
		t.Fatalf("saved it is %s", sidecarTestJson(t, saved.Document))
	}
}

// What was typed while a draft was on its way is in the next one, also where the screen is hidden at once.
func TestFileDocumentDraftHasTheLastEdits(t *testing.T) {
	for _, hides := range []bool{false, true} {
		view, core := openTestDocument(t, "a.xlsx", testWorkbook(t))
		drafting := make(chan struct{})
		core.drafting = drafting
		t.Cleanup(func() { close(drafting) })
		view.SetCell(0, 0, "40")
		view.SetCell(0, 0, "=20+21")
		if hides {
			view.Stop()
		} else {
			view.Checkpoint()
		}
		// the one that is on its way, and one for all that came since
		timeout := time.After(10 * time.Second)
		for goes, steps := drafting, ""; !strings.Contains(steps, "20+21"); {
			select {
			case goes <- struct{}{}:
			case <-core.signal:
			case <-timeout:
				t.Fatalf("hidden %v: no draft has what was typed while the first was on its way, the last is %s", hides, steps)
			}
			core.lock.Lock()
			steps = string(core.steps)
			if core.drafts > 2 {
				t.Errorf("hidden %v: %d drafts", hides, core.drafts)
				goes = nil
			}
			core.lock.Unlock()
		}
	}
}

func TestFileDocumentPictureAndForm(t *testing.T) {
	view, core := openTestDocument(t, "a.png", testPng(t, 60, 40))
	picture := view.GetView().Document.Picture
	if picture.Width != 60 || picture.Height != 40 || picture.SavesAs != "" || picture.Colors.Len() != 6 || picture.Widths.Len() != 3 || !bytes.Equal(view.GetFile(), core.content) {
		t.Fatalf("the picture is %s", sidecarTestJson(t, picture))
	}
	view.TurnPicture(true)
	view.CropPicture(0, 0, 40, 30)
	view.MarkPicture("arrow", "#E5484D", 3, "1,1 10,12 20,20")
	view.BlurPicture(0, 0, 10, 10)
	view.MarkPicture("pen", "#E5484D", 3, "1,x")
	now := view.GetView().Document
	if picture := now.Picture; picture.Width != 40 || picture.Height != 30 || picture.TurnCount != 1 || picture.Marks.Len() != 2 || !slices.Equal(picture.Marks.Get(0).Points.getAll(), []int{1, 1, 20, 20}) || now.RefusedId != "value" {
		t.Fatalf("the picture is %s", sidecarTestJson(t, now))
	}
	view.Save("")
	core.wait(t, view, "the saved picture", func(now *FileEditorView) bool { return !now.Busy && !now.Dirty })
	if picture := view.GetView().Document.Picture; picture.Width != 40 || picture.Marks.Len() != 0 || picture.FileRevision <= now.Picture.FileRevision {
		t.Fatalf("saved it is %s", sidecarTestJson(t, picture))
	}

	form, core := openTestDocument(t, "a.pdf", testPdfForm())
	pdf := form.GetView().Document.Pdf
	if pdf.Pages.Len() != 1 || pdf.Fields.Len() != 1 || pdf.Fields.Get(0).Label != "Your name" {
		t.Fatalf("the form is %s", sidecarTestJson(t, pdf))
	}
	form.FillField("Name", "Ana")
	form.AddNote(0, 10, 12.5, "Look")
	form.AddDrawing(0, "#111111", 1.5, "10,10 20.25,20;30,30 40,30")
	filled := form.GetView().Document.Pdf
	if filled.Fields.Get(0).Value != "Ana" || filled.Added.Len() != 2 || filled.Added.Get(0).Top != 12.5 || filled.FileRevision <= pdf.FileRevision || !bytes.Contains(form.GetFile(), []byte("Ana")) {
		t.Fatalf("filled in it is %s", sidecarTestJson(t, filled))
	}
	// letters that the form's own can't write are painted by the app
	form.FillField("Name", "Аня")
	words := form.GetView().Document
	if words.Pdf.Words == nil || words.Pdf.Words.Text != "Аня" || words.Pdf.Fields.Get(0).Value != "Ana" || words.RefusedId != "" {
		t.Fatalf("the app is asked for %s", sidecarTestJson(t, words))
	}
	form.PutWords(testPng(t, words.Pdf.Words.Width, words.Pdf.Words.Height))
	if now := form.GetView().Document; now.Pdf.Words != nil || now.Pdf.Fields.Get(0).Value != "Аня" {
		t.Fatalf("painted it is %s", sidecarTestJson(t, now))
	}
	form.RemoveAdded(filled.Added.Get(0).Id)
	form.Save("")
	core.wait(t, form, "the saved form", func(now *FileEditorView) bool { return !now.Busy && !now.Dirty })
	if now := form.GetView().Document.Pdf; now.Fields.Get(0).Value != "Аня" || now.Added.Len() != 0 {
		t.Fatalf("saved it is %s", sidecarTestJson(t, now))
	}
}

// An act while a save is on its way does nothing, and the app takes the file's rows again.
func TestFileDocumentWhileSaving(t *testing.T) {
	view, core := openTestDocument(t, "a.docx", testDocumentWord(t, "One", "Two"))
	core.saving = make(chan struct{})
	rows := expectRows(t, view, "text One", "text Two")
	view.EditRow(rows[0].Id, 3, 3, "!")
	view.Save("")
	view.EditRow(rows[1].Id, 0, 0, "x")
	if got := expectRows(t, view, "text One!", "text Two"); got[1].Revision <= rows[1].Revision {
		t.Fatal("the app keeps letters that nobody has")
	}
	close(core.saving)
	core.wait(t, view, "the saved file", func(now *FileEditorView) bool { return !now.Busy && !now.Dirty })
	expectRows(t, view, "text One!", "text Two")
}

func TestFileDocumentConflict(t *testing.T) {
	view, core := openTestDocument(t, "a.docx", testDocumentWord(t, "One", "Two"))
	rows := expectRows(t, view, "text One", "text Two")
	view.EditRow(rows[0].Id, 0, 3, "Mine")
	core.other = func([]byte) []byte { return testDocumentWord(t, "Theirs", "Two") }
	view.Save("")
	conflict := core.wait(t, view, "the conflict", func(now *FileEditorView) bool { return !now.Busy && now.Conflict != nil })
	if conflict.Conflict.CanResolve || conflict.Conflict.Changes.Len() == 0 {
		t.Fatalf("the conflict is %s", sidecarTestJson(t, conflict.Conflict))
	}
	expectRows(t, view, "text Mine", "text Two")
	view.Save("resolve")
	if view.GetView().Conflict == nil {
		t.Fatal("a document was joined by hand")
	}
	view.Save("theirs")
	core.wait(t, view, "their file", func(now *FileEditorView) bool { return !now.Busy && now.Conflict == nil })
	expectRows(t, view, "text Theirs", "text Two")
}

func TestFileDocumentElsewhere(t *testing.T) {
	folder := t.TempDir()
	keep := filepath.Join(folder, "keep")
	left := filepath.Join(folder, fileElsewherePrefix+"left")
	for _, one := range []string{keep, left} {
		if err := os.Mkdir(one, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	view, core := openTestDocument(t, "a.docx", testDocumentWord(t, "One", "Two"))
	if view.GetView().Document.CanOpenElsewhere {
		t.Fatal("a copy has no place")
	}
	view.SetElsewhereFolder(folder)
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("a folder that isn't a copy's is gone")
	}
	if _, err := os.Stat(left); err == nil {
		t.Fatal("the copy of an earlier run is still there")
	}
	view.OpenElsewhere()
	out := core.wait(t, view, "the copy", func(now *FileEditorView) bool { return !now.Busy && now.Document.ElsewhereId == FileElsewhereOut }).Document
	if filepath.Base(out.ElsewherePath) != "a.docx" {
		t.Fatalf("the copy is at %q", out.ElsewherePath)
	}
	// another view of this process leaves it alone
	view.SetElsewhereFolder(folder)
	view.BringBack()
	if now := view.GetView(); now.Dirty || now.Document.ElsewhereId != FileElsewhereOut {
		t.Fatal("a copy that nobody changed came back")
	}
	if err := os.WriteFile(out.ElsewherePath, []byte("half a fi"), 0o600); err != nil {
		t.Fatal(err)
	}
	view.BringBack()
	if now := view.GetView(); now.Dirty || now.Document.RefusedId != "value" {
		t.Fatalf("half a file came back: %s", sidecarTestJson(t, now.Document))
	}
	// changed here in one place and there in another
	rows := expectRows(t, view, "text One", "text Two")
	view.EditRow(rows[1].Id, 3, 3, " here")
	if err := os.WriteFile(out.ElsewherePath, testDocumentWord(t, "One there", "Two"), 0o600); err != nil {
		t.Fatal(err)
	}
	view.BringBack()
	expectRows(t, view, "text One there", "text Two here")
	if now := view.GetView(); !now.Dirty || !now.CanSave || now.Document.ElsewhereId != FileElsewhereBack {
		t.Fatalf("what came back is %s", sidecarTestJson(t, now))
	}
	view.History(false)
	expectRows(t, view, "text One", "text Two here")
	view.History(true)
	expectRows(t, view, "text One there", "text Two here")
	view.Save("")
	core.wait(t, view, "the saved file", func(now *FileEditorView) bool {
		return !now.Busy && !now.Dirty && now.Document.ElsewhereId == FileElsewhereOut
	})
	view.Back(false)
	core.wait(t, view, "no file", func(now *FileEditorView) bool { return !now.Busy && now.Closed })
	if _, err := os.Stat(out.ElsewherePath); err == nil {
		t.Fatal("the copy stays after the file is closed")
	}
}

// A file that no app of ours changes goes to another app and comes back whole.
func TestFileDocumentOther(t *testing.T) {
	view, core := openTestDocument(t, "a.pptx", testZip(t, "ppt/presentation.xml", "<a/>"))
	now := view.GetView()
	if now.Document.KindId != FileDocumentOther || now.Document.ShowsId != FileDocumentShowsFacts || now.Editable || now.Document.ByteCount == 0 || !strings.HasSuffix(now.Document.MediaType, "presentation") {
		t.Fatalf("it is %s", sidecarTestJson(t, now))
	}
	view.SetElsewhereFolder(t.TempDir())
	view.OpenElsewhere()
	out := core.wait(t, view, "the copy", func(now *FileEditorView) bool { return !now.Busy && now.Document.ElsewherePath != "" }).Document
	changed := testZip(t, "ppt/presentation.xml", "<b/>")
	if err := os.WriteFile(out.ElsewherePath, changed, 0o600); err != nil {
		t.Fatal(err)
	}
	view.BringBack()
	if now := view.GetView(); !now.CanSave || !now.CanUndo || now.Document.ElsewhereId != FileElsewhereBack {
		t.Fatalf("what came back is %s", sidecarTestJson(t, now))
	}
	view.Save("")
	core.wait(t, view, "the saved file", func(now *FileEditorView) bool { return !now.Busy && !now.Dirty })
	if !bytes.Equal(core.content, changed) {
		t.Fatal("another file was saved")
	}
}

func TestFileElsewhereNames(t *testing.T) {
	for name, want := range map[string]string{"a.docx": "a.docx", "../x/a:b?.txt": ".._x_a_b_.txt", "CON.txt": "_CON.txt", "com1.pdf": "_com1.pdf", "a. .txt": "a.txt", ".txt": "file.txt", "a\u202etxt.exe": "a_txt.exe", "nul.tar.gz": "_nul.tar.gz", "a.pdf. ": "a.pdf"} {
		if got := fileElsewhereName(name); got != want {
			t.Errorf("%q is written as %q, should be %q", name, got, want)
		}
	}
	// what a system runs isn't handed to it, however its name is written
	for name, runs := range map[string]bool{"a.exe": true, "a.EXE. ": true, "a.pdf.js": true, "x\u202efdp.lnk": true, "a.desktop": true, "a.sh": true,
		"a.docx": false, "exe": false, "notes.md": false, "a.zip": false, "a.html": false} {
		if isFileElsewhereRun(name) != runs {
			t.Errorf("%q runs: %t", name, !runs)
		}
	}
	if got := fileElsewhereName(strings.Repeat("é", 200) + ".xlsx"); len(got) > 120 || !strings.HasSuffix(got, "é.xlsx") {
		t.Errorf("a long name is %q", got)
	}
}

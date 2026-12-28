//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_document_held.go -- the open file as the controller holds it where it is more than plain text. Markdown and tables
// are the editor's text, read as a page or a grid; the others are their own file, with the steps that a draft keeps.

import (
	"errors"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/urnetwork/sidecar/filedoc"
)

// One state of a file that isn't text: open for changes, and the whole file as another app left it.
type fileViewWhole struct {
	// nil for one that can only be looked at
	file filedoc.File
	// nil for the version that the editor opened
	outside []byte
}

// Guarded by the controller's lock, but for the worker's making of a new one.
type fileViewDocument struct {
	kind   filedoc.Kind
	name   string
	limits *filedoc.Limits

	// one of them for a text, and whether it is shown as it is written
	markdown *filedoc.Markdown
	table    *filedoc.Table
	isSource bool
	// the text can't be shown in its own form, since it is too long for that
	isPlain bool

	// the version that the steps start from, of a file that isn't text
	base []byte
	now  fileViewWhole
	// what undo and redo go back and forward to over a file that came from another app
	before, after []fileViewWhole
	// a draft's steps on a picture that the app hasn't opened
	waitingSteps []byte
	readOnlyId   string
	refusedId    string
	// the system can't open the picture either
	isUnopened bool

	rows fileViewRowIds
	// rises when rows, cells, marks or fields change, and when GetFile is another
	revision     int64
	fileRevision int64
	// the edit of the text that the page or grid was read at
	readEpoch uint64

	place         fileViewPlace
	focus         fileViewPlace
	focusRevision int64

	sheetId, row, column int
	// the column where Tab started, for Return; -1 for none
	tabColumn int

	// what the app paints for a field of a form, and which field
	words      *filedoc.PdfWords
	wordsField string

	found         []*FileFound
	foundAt       int
	foundQuery    string
	foundOf       int64
	foundRevision int64

	// made once for each change
	view *FileDocument
}

// A row by its id, a cell of a table in it, and a piece of its text in UTF-16.
type fileViewPlace struct {
	rowId       int64
	row, column int
	start, end  int
}

// Rows keep their ids and never go back in their revisions while the file under them is read anew.
type fileViewRowIds struct {
	// what is added to the file's own
	id, revision int64
	// the rows that stayed the same as a saved file was opened again, by the file's id and by the shown one
	shown map[int64]int64
	held  map[int64]int64
}

func (self *fileViewRowIds) shownOf(id int64) int64 {
	if shown, ok := self.shown[id]; ok {
		return shown
	}
	return self.id + id
}

func (self *fileViewRowIds) heldOf(id int64) int64 {
	if held, ok := self.held[id]; ok {
		return held
	}
	if id <= self.id {
		// a row of a file that isn't open now
		return -1
	}
	return id - self.id
}

// The controller's own numbers for the rows of the file that is opened after now. Two numbers of one file are never so
// far apart, and a page reads them as whole numbers up to 2^53.
func (self *fileViewRowIds) next(file filedoc.File) {
	self.id += 1 << 32
	if file != nil {
		self.revision += file.Revision() + 1
	}
	self.shown, self.held = nil, nil
}

// The opened file as a document, nil for plain text. It reads the whole file, so the worker does it.
func newFileViewDocument(file *fileViewRevision) *fileViewDocument {
	name := path.Base(file.Path)
	kind := filedoc.Kind(file.Kind)
	if kind == "" {
		kind = filedoc.KindOf(name, []byte(file.Text))
	}
	document := &fileViewDocument{kind: kind, name: name, limits: filedoc.DefaultLimits(), tabColumn: -1, foundAt: -1, place: fileViewPlace{rowId: -1, row: -1}, revision: 1, fileRevision: 1}
	var err error
	switch kind {
	case filedoc.KindText:
		return nil
	case filedoc.KindMarkdown:
		document.markdown, err = filedoc.NewMarkdown(file.Text, document.limits)
		document.isPlain = err != nil
	case filedoc.KindTable:
		document.table, err = filedoc.NewTable(name, file.Text, document.limits)
		document.isPlain = err != nil
	default:
		document.base = file.Content
		if document.base == nil {
			// the core gave no bytes, and says why in ReadOnly
			document.base = []byte{}
		}
		if file.Edited != nil {
			document.now = fileViewWhole{file: document.open(file.Edited), outside: file.Edited}
			break
		}
		document.now.file = document.open(document.base)
		document.replay(file.Steps)
	}
	return document
}

// Opens a file that isn't text, nil for one that can't be changed here, whose reason it keeps.
func (self *fileViewDocument) open(content []byte) filedoc.File {
	self.readOnlyId = ""
	if self.kind == filedoc.KindOther || len(content) == 0 {
		if filedoc.HasPassword(self.name, content) {
			self.readOnlyId = filedoc.ReadOnlyPassword
		}
		return nil
	}
	file, err := filedoc.Open(self.name, content, self.limits)
	if err != nil {
		self.readOnlyId = filedoc.ReadOnlyId(err)
		return nil
	}
	return file
}

// Makes a draft's steps again.
func (self *fileViewDocument) replay(steps []byte) {
	if len(steps) == 0 || self.now.file == nil {
		return
	}
	if picture, ok := self.now.file.(*filedoc.Picture); ok && picture.NeedsOpening() {
		self.waitingSteps = steps
		return
	}
	if filedoc.Replay(self.now.file, steps, self.limits) != nil {
		// steps on another file than this one: all of them or none
		self.now.file = self.open(self.base)
		self.refusedId = filedoc.RefusedGone
	}
}

func (self *fileViewDocument) isText() bool { return self.kind.IsText() }

// Whether the app shows the text itself.
func (self *fileViewDocument) showsText() bool {
	return self.isText() && (self.isSource || self.isPlain)
}

func (self *fileViewDocument) page() filedoc.Page {
	if self.markdown != nil {
		return self.markdown
	}
	if word, ok := self.now.file.(*filedoc.WordDocument); ok {
		return word
	}
	return nil
}

func (self *fileViewDocument) workbook() *filedoc.Workbook {
	workbook, _ := self.now.file.(*filedoc.Workbook)
	return workbook
}

func (self *fileViewDocument) picture() *filedoc.Picture {
	picture, _ := self.now.file.(*filedoc.Picture)
	return picture
}

func (self *fileViewDocument) pdf() *filedoc.PdfDocument {
	pdf, _ := self.now.file.(*filedoc.PdfDocument)
	return pdf
}

// Something that the app draws is another.
func (self *fileViewDocument) changed() {
	self.revision += 1
	self.view = nil
}

// Why the person's act did nothing. What the app shows of it isn't in the file, so all rows are given again.
func (self *fileViewDocument) refuse(err error) {
	self.refusedId = filedoc.RefusedId(err)
	if self.refusedId == "" {
		self.refusedId = filedoc.RefusedKept
	}
	self.retake()
}

func (self *fileViewDocument) retake() {
	self.rows.revision += 1
	self.changed()
}

// Another state of the file is the one that stands: a file from another app, or back over it.
func (self *fileViewDocument) take(whole fileViewWhole, readOnlyId string) {
	self.rows.next(self.now.file)
	self.now, self.readOnlyId = whole, readOnlyId
	self.words, self.waitingSteps = nil, nil
	self.place.rowId = -1
	self.fileRevision += 1
	self.changed()
}

// Puts the content that another app left in the place of the file, for undo to take back.
func (self *fileViewDocument) bring(content []byte) {
	before := self.now
	file := self.open(content)
	readOnlyId := self.readOnlyId
	if before.file != nil {
		before.file.DropRedo()
	}
	self.before, self.after = append(self.before, before), nil
	self.take(fileViewWhole{file: file, outside: content}, readOnlyId)
}

func (self *fileViewDocument) canUndo() bool {
	return self.now.file != nil && self.now.file.CanUndo() || len(self.before) > 0
}

func (self *fileViewDocument) canRedo() bool {
	return self.now.file != nil && self.now.file.CanRedo() || len(self.after) > 0
}

// Undo and redo of a file that isn't text.
func (self *fileViewDocument) history(forward bool) bool {
	file := self.now.file
	if forward && file != nil && file.CanRedo() && file.Redo() || !forward && file != nil && file.CanUndo() && file.Undo() {
		self.words = nil
		if self.pdf() != nil {
			self.fileRevision += 1
		}
		self.changed()
		return true
	}
	from, to := &self.before, &self.after
	if forward {
		from, to = to, from
	}
	if len(*from) == 0 {
		return false
	}
	last := len(*from) - 1
	whole := (*from)[last]
	(*from)[last] = fileViewWhole{}
	*from = (*from)[:last]
	*to = append(*to, self.now)
	readOnlyId := ""
	if whole.file == nil && self.kind != filedoc.KindOther {
		content := whole.outside
		if content == nil {
			content = self.base
		}
		self.open(content)
		readOnlyId = self.readOnlyId
	}
	self.take(whole, readOnlyId)
	return true
}

// What a saved or merged version keeps of the one before it on the screen: the place, the rows that are the same, and
// how it is shown.
func (self *fileViewDocument) follow(before *fileViewDocument) {
	if before == nil || before.kind != self.kind {
		return
	}
	self.isSource = before.isSource
	self.revision, self.fileRevision = before.revision+1, before.fileRevision+1
	self.sheetId, self.row, self.column = before.sheetId, before.row, before.column
	self.focusRevision, self.foundRevision = before.focusRevision, before.foundRevision
	self.rows.id, self.rows.revision = before.rows.id, before.rows.revision
	if old, picture := before.picture(), self.picture(); old != nil && picture != nil && picture.NeedsOpening() && !old.NeedsOpening() && string(before.base) == string(self.base) {
		// the same picture, which the app opened before
		_ = picture.SetOpened(old.Shown())
	}
	if self.markdown != nil && before.markdown != nil {
		// it finds the rows that are the same by itself
		text := self.markdown
		self.markdown = before.markdown
		if err := self.markdown.Read(text.Text()); err != nil {
			self.markdown = text
			self.rows.next(nil)
			self.rows.revision += before.markdown.Revision() + 1
		}
		self.place, self.focus = before.place, before.focus
		return
	}
	if self.table != nil {
		return
	}
	self.rows.next(before.now.file)
	old, now := before.page(), self.page()
	if old == nil || now == nil || len(old.Rows()) != len(now.Rows()) {
		return
	}
	self.rows.shown, self.rows.held = map[int64]int64{}, map[int64]int64{}
	for i, row := range now.Rows() {
		if one := old.Rows()[i]; one.Kind == row.Kind && one.Text == row.Text {
			shown := before.rows.shownOf(one.Id)
			self.rows.shown[row.Id], self.rows.held[shown] = shown, row.Id
		}
	}
	self.place, self.focus = before.place, before.focus
}

// One change that a person's save or draft hands to the core.
type fileViewChange struct {
	text string
	// of a file that isn't text
	isDocument bool
	steps      []byte
	content    []byte
	// a new file beside the open one, for a picture that can't be written under its name
	name string
}

// What stands now, for a draft or Save.
func (self *fileViewEditor) change() *fileViewUnsaved {
	document := self.document
	if document == nil || document.isText() {
		return &fileViewUnsaved{change: fileViewChange{text: self.buffer.text()}}
	}
	unsaved := &fileViewUnsaved{change: fileViewChange{isDocument: true}, name: document.name, limits: document.limits, base: document.base}
	if picture := document.picture(); picture != nil && picture.SavesAs(document.name) != document.name {
		unsaved.savesAs, unsaved.shown = picture.SavesAs(document.name), picture.Shown()
	}
	steps := document.waitingSteps
	if steps == nil {
		steps = []byte("[]")
		if document.now.file != nil {
			steps = document.now.file.Steps()
		}
	}
	unsaved.change.steps = steps
	unsaved.outside = document.now.outside
	unsaved.isOpen, unsaved.hasSteps = document.now.file != nil, document.now.file != nil && document.now.file.IsChanged()
	return unsaved
}

// It holds nothing that the screen goes on with, so the worker may take its time to make the file of it.
type fileViewUnsaved struct {
	change   fileViewChange
	name     string
	limits   *filedoc.Limits
	base     []byte
	outside  []byte
	hasSteps bool
	// it is open for changes here, and not only looked at
	isOpen  bool
	savesAs string
	shown   []byte
}

// The file with what isn't saved, on a copy of its own.
func (self *fileViewUnsaved) whole() ([]byte, error) {
	content := self.base
	if self.outside != nil {
		content = self.outside
	}
	if !self.hasSteps {
		return content, nil
	}
	return filedoc.NewTools(self.limits).Apply(self.name, content, self.change.steps)
}

// The change of a draft. A file from another app goes whole.
func (self *fileViewUnsaved) draft() (*fileViewChange, error) {
	change := self.change
	if !change.isDocument || self.outside == nil && self.isOpen {
		return &change, nil
	}
	content, err := self.whole()
	change.steps, change.content = nil, content
	return &change, err
}

// The change of Save, and the choice that makes a new file of an edited picture.
func (self *fileViewUnsaved) save(choice string) (*fileViewChange, string, error) {
	if self.savesAs == "" || self.outside != nil || choice != "" || !self.change.isDocument {
		change, err := self.draft()
		return change, choice, err
	}
	file, err := filedoc.Open(self.name, self.base, self.limits)
	if err != nil {
		return nil, "", err
	}
	picture, ok := file.(*filedoc.Picture)
	if !ok {
		return nil, "", errors.New("not a picture")
	}
	if picture.NeedsOpening() {
		if err := picture.SetOpened(self.shown); err != nil {
			return nil, "", err
		}
	}
	if err := filedoc.Replay(picture, self.change.steps, self.limits); err != nil {
		return nil, "", err
	}
	content, err := picture.Content()
	if err != nil {
		return nil, "", err
	}
	return &fileViewChange{isDocument: true, content: content, name: self.savesAs}, "beside", nil
}

// Takes the file's bytes out of the answer, which a snapshot shows.
func (self *fileViewRevision) openDocument() {
	if self == nil {
		return
	}
	if self.State != "conflict" {
		self.document = newFileViewDocument(self)
	}
	self.Content, self.Steps, self.Edited = nil, nil, nil
}

// Compares a conflict of files that aren't text as the lines that agents read, nil where they have none.
func (self *fileViewRevision) compareDocument(unsaved *fileViewUnsaved) {
	if self == nil || self.State != "conflict" || !unsaved.change.isDocument {
		return
	}
	const most = 4 * 1024 * 1024
	tools := filedoc.NewTools(unsaved.limits)
	mine, err := unsaved.whole()
	if err != nil || len(mine) > most || len(self.Content) > most {
		return
	}
	mineText, hasMine, err := tools.Text(unsaved.name, mine)
	if err != nil || !hasMine {
		return
	}
	if theirs, ok, err := tools.Text(path.Base(self.Path), self.Content); err == nil && ok {
		self.changes = newSidecarLineDiff(sidecarShownText(mineText), sidecarShownText(theirs))
	}
}

// The text of a file from another app as the editor has texts: without its first mark, and with the line ends of before.
func fileViewTextOf(content []byte, before string) (string, bool) {
	text := strings.TrimPrefix(string(content), "\ufeff")
	if !utf8.ValidString(text) || strings.Contains(text, "\x00") {
		return "", false
	}
	if !strings.Contains(before, "\r") {
		text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	}
	return text, true
}

// Reads the text anew where something else than an act on the page changed it.
func (self *fileViewEditor) syncDocument() {
	document := self.document
	if document == nil || !document.isText() || document.readEpoch == self.editEpoch {
		return
	}
	document.readEpoch = self.editEpoch
	text := self.buffer.text()
	var err error
	switch {
	case document.markdown != nil:
		err = document.markdown.Read(text)
	case document.table != nil:
		err = document.table.Read(text)
	case document.kind == filedoc.KindMarkdown:
		document.markdown, err = filedoc.NewMarkdown(text, document.limits)
	default:
		document.table, err = filedoc.NewTable(document.name, text, document.limits)
	}
	document.isPlain = err != nil
	document.changed()
}

// Whether an act on the document may change it now.
func (self *fileViewEditor) canEditDocument() bool {
	return self.document != nil && self.isWritable() && (self.document.isText() || self.document.readOnlyId == "" && self.document.kind != filedoc.KindOther)
}

// Whether the version may be saved over, whatever stands on the screen.
func (self *fileViewEditor) isWritable() bool {
	return self.Revision != nil && self.Revision.ReadOnly == "" && self.Conflict == nil
}

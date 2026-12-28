//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_document_shown.go -- what the app reads of an open document: its rows, cells, marks and fields, counted in UTF-16.

import (
	"bytes"
	"mime"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/urnetwork/sidecar/filedoc"
)

// What one call gives, whatever it asks for.
const (
	fileRowsMost    = 2000
	fileColumnsMost = 500
)

// The rows and columns of a sheet that are drawn beyond what is filled, and the least of them.
const (
	fileGridRowsMore      = 30
	fileGridRowsLeast     = 60
	fileGridColumnsMore   = 6
	fileGridColumnsLeast  = 16
	fileGridRowsHighest   = 1048576
	fileGridColumnsWidest = 16384
)

// The most matches that Find counts in a document.
const fileFoundMost = 10000

// Places in a text in UTF-16, by the bytes before them.
type fileUnits struct {
	// nil for a text where the two are the same
	units []int
}

func newFileUnits(text string) *fileUnits {
	isPlain := true
	for i := range len(text) {
		isPlain = isPlain && text[i] < utf8.RuneSelf
	}
	if isPlain {
		return &fileUnits{}
	}
	units := make([]int, len(text)+1)
	unit := 0
	for i, r := range text {
		units[i] = unit
		unit += 1
		if r >= 0x10000 {
			unit += 1
		}
	}
	units[len(text)] = unit
	for i := 1; i < len(text); i += 1 {
		if units[i] == 0 {
			// inside of a letter
			units[i] = units[i-1]
		}
	}
	return &fileUnits{units: units}
}

func (self *fileUnits) of(offset int) int {
	if self.units == nil {
		return offset
	}
	return self.units[max(0, min(offset, len(self.units)-1))]
}

// The byte offset of a place in UTF-16, false for one outside of the text or inside of a letter.
func fileOffsetOf(text string, unit int) (int, bool) {
	at := 0
	for i, r := range text {
		if at >= unit {
			return i, at == unit
		}
		at += 1
		if r >= 0x10000 {
			at += 1
		}
	}
	return len(text), at == unit
}

func fileMarksShown(text string, marks []filedoc.Mark) *FileMarkList {
	list := NewFileMarkList()
	if len(marks) == 0 {
		return list
	}
	units := newFileUnits(text)
	for _, one := range marks {
		mark := &FileMark{KindId: one.Kind, Start: units.of(one.Start), End: units.of(one.End)}
		switch one.Kind {
		case filedoc.MarkLink:
			mark.Target = fileLinkShown(one.Target)
		case filedoc.MarkPicture:
			mark.Target = one.Target
		}
		list.Add(mark)
	}
	return list
}

// An address that a person can be shown as it is, "" for one that would look like another.
func fileLinkShown(target string) string {
	if target = filedoc.LinkTarget(target); sidecarShownText(target) != target {
		return ""
	}
	return target
}

func (self *fileViewDocument) rowShown(row *filedoc.PageRow, canEdit bool) *FilePageRow {
	shown := &FilePageRow{
		Id: self.rows.shownOf(row.Id), Revision: self.rows.revision + row.Revision, KindId: row.Kind, Level: row.Level, Indent: row.Indent, Quote: row.Quote,
		Label: row.Label, IsChecked: row.IsChecked, Text: row.Text, Marks: fileMarksShown(row.Text, row.Marks), AlignId: row.Align, Language: row.Language,
		Cells: NewFilePageCellList(), RowCount: len(row.Cells), PictureKey: row.Picture, Target: fileLinkShown(row.Target), Words: sidecarShownText(row.Words),
		Width: row.Width, Height: row.Height, KeptId: row.KeptId, CanEdit: canEdit && row.CanEdit,
	}
	for i, line := range row.Cells {
		shown.ColumnCount = max(shown.ColumnCount, len(line))
		for j, cell := range line {
			shown.Cells.Add(&FilePageCell{Row: i, Column: j, Text: cell.Text, ColumnCount: cell.ColumnCount, Marks: fileMarksShown(cell.Text, cell.Marks), CanEdit: canEdit && cell.CanEdit})
		}
	}
	return shown
}

func (self *fileViewDocument) pageRow(rowId int64) (*filedoc.PageRow, int) {
	page := self.page()
	if page == nil {
		return nil, -1
	}
	held := self.rows.heldOf(rowId)
	for i, row := range page.Rows() {
		if row.Id == held {
			return row, i
		}
	}
	return nil, -1
}

// The text at a place, false where there is none.
func (self fileViewPlace) textOf(row *filedoc.PageRow) (string, []filedoc.Mark, bool) {
	if self.row < 0 {
		return row.Text, row.Marks, true
	}
	if self.row >= len(row.Cells) || self.column < 0 || self.column >= len(row.Cells[self.row]) {
		return "", nil, false
	}
	cell := row.Cells[self.row][self.column]
	return cell.Text, cell.Marks, true
}

// A step at a place, without what it does there.
func (self *fileViewDocument) stepAt(place fileViewPlace) (*filedoc.Step, error) {
	row, _ := self.pageRow(place.rowId)
	if row == nil {
		return nil, &filedoc.Refused{Id: filedoc.RefusedGone}
	}
	text, _, ok := place.textOf(row)
	if !ok {
		return nil, &filedoc.Refused{Id: filedoc.RefusedGone}
	}
	start, startFits := fileOffsetOf(text, place.start)
	end, endFits := fileOffsetOf(text, place.end)
	if !startFits || !endFits || end < start {
		// the app wrote on a text that isn't the row's any more
		return nil, &filedoc.Refused{Id: filedoc.RefusedGone}
	}
	step := &filedoc.Step{Id: row.Id, Start: start, End: end}
	if place.row >= 0 {
		step.Cell, step.Row, step.Column = true, place.row, place.column
	}
	return step, nil
}

// The two places of a selection over rows. One in a row that isn't text is before it or after it.
func (self *fileViewDocument) stepOver(startRowId int64, start int, endRowId int64, end int) (*filedoc.Step, error) {
	step := &filedoc.Step{}
	for _, one := range []struct {
		rowId int64
		unit  int
		id    *int64
		at    *int
	}{{startRowId, start, &step.Id, &step.Start}, {endRowId, end, &step.To, &step.End}} {
		row, _ := self.pageRow(one.rowId)
		if row == nil {
			return nil, &filedoc.Refused{Id: filedoc.RefusedGone}
		}
		*one.id, *one.at = row.Id, one.unit
		switch row.Kind {
		case filedoc.RowText, filedoc.RowHeading, filedoc.RowBullet, filedoc.RowNumber, filedoc.RowCheck:
			offset, fits := fileOffsetOf(row.Text, one.unit)
			if !fits {
				return nil, &filedoc.Refused{Id: filedoc.RefusedGone}
			}
			*one.at = offset
		}
	}
	return step, nil
}

// The rows, cells and pictures that the app asks for are of the file as it stands now.
func (self *FileEditorViewController) document() *fileViewDocument {
	if self.closed || !self.started || self.ctx.Err() != nil || self.editor.document == nil {
		return nil
	}
	self.editor.syncDocument()
	return self.editor.document
}

// The rows of the page from from on, no more than count. A row's Text and Marks are what the person sees.
func (self *FileEditorViewController) GetPageRows(from int, count int) *FilePageRowList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	list := NewFilePageRowList()
	document := self.document()
	if document == nil || document.page() == nil {
		return list
	}
	rows := document.page().Rows()
	from = max(from, 0)
	for _, row := range rows[min(from, len(rows)):min(from+max(min(count, fileRowsMost), 0), len(rows))] {
		list.Add(document.rowShown(row, self.editor.canEditDocument()))
	}
	return list
}

// The cells of the grid from one on, no more than count rows and columnCount columns. Empty ones aren't in it.
func (self *FileEditorViewController) GetGridRows(from int, count int, fromColumn int, columnCount int) *FileGridRowList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	list := NewFileGridRowList()
	document := self.document()
	if document == nil {
		return list
	}
	from, count, fromColumn, columnCount = max(from, 0), max(min(count, fileRowsMost), 0), max(fromColumn, 0), max(min(columnCount, fileColumnsMost), 0)
	rows := []filedoc.GridRow{}
	if document.table != nil {
		rows = document.table.Rows(from, count, fromColumn, columnCount)
	} else if workbook := document.workbook(); workbook != nil {
		rows = workbook.Rows(document.sheet(), from, count, fromColumn, columnCount)
	}
	for _, row := range rows {
		shown := &FileGridRow{Row: row.Row, IsHidden: row.IsHidden, Cells: NewFileGridCellList()}
		for _, cell := range row.Cells {
			shown.Cells.Add(&FileGridCell{
				Column: cell.Column, Text: cell.Text, AlignId: cell.Align, IsBold: cell.IsBold, IsItalic: cell.IsItalic, HasFormula: cell.HasFormula,
				IsError: cell.IsError, IsOld: cell.IsOld, RowCount: cell.RowCount, ColumnCount: cell.ColumnCount,
			})
		}
		list.Add(shown)
	}
	return list
}

// A picture in a page by its key, nil for none.
func (self *FileEditorViewController) GetPicture(key string) []byte {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil || key == "" {
		return nil
	}
	word, ok := document.page().(*filedoc.WordDocument)
	if !ok {
		return nil
	}
	content, err := word.PagePicture(key)
	if err != nil {
		return nil
	}
	return content
}

// What the platform draws: the picture without the person's changes, or the PDF file with them. nil for other files.
func (self *FileEditorViewController) GetFile() []byte {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil {
		return nil
	}
	return document.drawn()
}

func (self *fileViewDocument) drawn() []byte {
	if picture := self.picture(); picture != nil {
		return picture.Shown()
	}
	if self.kind != filedoc.KindPdf {
		return nil
	}
	if pdf := self.pdf(); pdf != nil {
		if content, err := pdf.Content(); err == nil {
			return content
		}
	}
	return self.content()
}

// The file that the steps are made on.
func (self *fileViewDocument) content() []byte {
	if self.now.outside != nil {
		return self.now.outside
	}
	return self.base
}

// The sheet that is chosen, the first where it is gone.
func (self *fileViewDocument) sheet() int {
	workbook := self.workbook()
	if workbook == nil {
		return 0
	}
	sheets := workbook.Sheets()
	if !slices.ContainsFunc(sheets, func(one filedoc.SheetName) bool { return one.Id == self.sheetId }) {
		self.sheetId, self.row, self.column, self.tabColumn = 0, 0, 0, -1
		if len(sheets) > 0 {
			self.sheetId = sheets[0].Id
		}
	}
	return self.sheetId
}

// What the open file is and what can be done with it, nil for plain text.
func (self *fileViewEditor) documentView() *FileDocument {
	self.syncDocument()
	document := self.document
	if document == nil {
		return nil
	}
	if document.view == nil {
		document.view = document.shown()
	}
	view := *document.view
	canEdit := self.canEditDocument() && !self.Busy
	view.RefusedId = document.refusedId
	if view.Grid != nil && !canEdit {
		grid := *view.Grid
		grid.CanChangeRows, grid.CanChangeColumns, grid.CanChangeSheets = false, false, false
		view.Grid = &grid
	}
	return &view
}

// How the file is drawn. A picture or a PDF file that nothing here can open has its facts alone.
func (self *fileViewDocument) showsId() string {
	switch {
	case self.showsText():
		return FileDocumentShowsText
	case self.markdown != nil:
		return FileDocumentShowsPage
	case self.table != nil:
		return FileDocumentShowsGrid
	case self.kind == filedoc.KindPdf && self.readOnlyId != filedoc.ReadOnlyPassword && self.readOnlyId != filedoc.ReadOnlyDamaged && len(self.content()) > 0:
		return FileDocumentShowsPdf
	case self.now.file == nil:
		return FileDocumentShowsFacts
	case self.kind == filedoc.KindWord:
		return FileDocumentShowsPage
	case self.kind == filedoc.KindWorkbook:
		return FileDocumentShowsGrid
	case self.kind == filedoc.KindPicture:
		return FileDocumentShowsPicture
	}
	return FileDocumentShowsFacts
}

func (self *fileViewDocument) shown() *FileDocument {
	view := &FileDocument{
		KindId: string(self.kind), ShowsId: self.showsId(), Revision: self.revision, ReadOnlyId: self.readOnlyId, KeptIds: NewStringList(),
		CanShowSource: self.isText() && !self.isPlain, ByteCount: int64(len(self.content())), MediaType: fileMediaType(self.name),
	}
	if self.isUnopened {
		view.ReadOnlyId = filedoc.ReadOnlyPicture
	}
	if self.now.file != nil {
		view.KeptIds.addAll(self.now.file.KeptIds()...)
	}
	switch view.ShowsId {
	case FileDocumentShowsPage:
		view.Page = self.pageShown()
	case FileDocumentShowsGrid:
		view.Grid = self.gridShown()
	case FileDocumentShowsPicture:
		view.Picture = self.pictureShown()
	case FileDocumentShowsPdf:
		view.Pdf = self.pdfShown()
	}
	if 0 <= self.foundAt && self.foundAt < len(self.found) {
		found := *self.found[self.foundAt]
		found.Revision = self.foundRevision
		if view.Page != nil {
			_, found.RowIndex = self.pageRow(found.RowId)
		}
		view.Found = &found
	}
	return view
}

func isFileListKind(kind string) bool {
	return kind == filedoc.RowBullet || kind == filedoc.RowNumber || kind == filedoc.RowCheck
}

func (self *fileViewDocument) pageShown() *FilePage {
	page := self.page()
	rows := page.Rows()
	shown := &FilePage{RowCount: len(rows), FocusRow: -1, SelectedRow: -1, StyleIds: NewStringList(), CanUnderline: self.kind == filedoc.KindWord, FocusRevision: self.focusRevision}
	if row, at := self.pageRow(self.focus.rowId); row != nil {
		shown.FocusRowId, shown.FocusRow, shown.FocusAt = self.focus.rowId, at, self.focus.start
	}
	row, at := self.pageRow(self.place.rowId)
	if row == nil {
		return shown
	}
	text, marks, ok := self.place.textOf(row)
	if !ok {
		return shown
	}
	shown.SelectedRowId, shown.SelectedRow, shown.SelectedKindId, shown.SelectedLevel = self.place.rowId, at, row.Kind, row.Level
	if isFileListKind(row.Kind) {
		shown.CanOutdent = row.Indent > 0
		shown.CanIndent = at > 0 && isFileListKind(rows[at-1].Kind) && rows[at-1].Indent >= row.Indent
	}
	step, err := self.stepAt(self.place)
	if err != nil {
		// the row is another than the person's cursor was in
		units := fileCursor(text)
		place := self.place
		place.start, place.end = min(place.start, units), min(place.end, units)
		if step, err = self.stepAt(place); err != nil {
			return shown
		}
	}
	if styled, ok := page.(interface {
		Styles(step *filedoc.Step) []string
	}); ok {
		shown.StyleIds.addAll(styled.Styles(step)...)
	}
	for _, one := range marks {
		if one.Kind == filedoc.MarkLink && one.Start <= step.Start && step.End <= one.End {
			shown.SelectedLink = fileLinkShown(one.Target)
		}
	}
	return shown
}

func (self *fileViewDocument) gridShown() *FileGrid {
	shown := &FileGrid{Sheets: NewFileSheetList(), Columns: NewFileColumnList(), CanChangeRows: true, CanChangeColumns: true}
	columns := []filedoc.GridColumn{}
	sheetId := self.sheet()
	workbook := self.workbook()
	if workbook != nil {
		for _, one := range workbook.Sheets() {
			shown.Sheets.Add(&FileSheet{Id: one.Id, Name: sidecarShownText(one.Name)})
		}
		shown.SheetId, shown.CanChangeSheets = sheetId, workbook.CanChangeSheets()
		shown.FilledRowCount, shown.FilledColumnCount = workbook.Size(sheetId)
		shown.FrozenRowCount, shown.FrozenColumnCount = workbook.Frozen(sheetId)
		shown.Input, shown.Result = workbook.Input(sheetId, self.row, self.column)
		shown.OldCount = workbook.OldCount()
	} else {
		shown.FilledRowCount, shown.FilledColumnCount = self.table.Size()
		shown.Input = self.table.Input(self.row, self.column)
	}
	shown.RowCount = min(max(shown.FilledRowCount, self.row+1)+fileGridRowsMore, fileGridRowsHighest)
	shown.ColumnCount = min(max(shown.FilledColumnCount, self.column+1)+fileGridColumnsMore, fileGridColumnsWidest)
	shown.RowCount, shown.ColumnCount = max(shown.RowCount, fileGridRowsLeast), max(shown.ColumnCount, fileGridColumnsLeast)
	if workbook != nil {
		columns = workbook.Columns(sheetId, shown.ColumnCount)
	} else {
		columns = self.table.Columns()
	}
	for i := range shown.ColumnCount {
		column := &FileColumn{Name: filedoc.ColumnName(i), Width: fileColumnWidth}
		if i < len(columns) {
			column.Width, column.IsHidden = columns[i].Width, columns[i].IsHidden
		}
		shown.Columns.Add(column)
	}
	shown.Row, shown.Column, shown.Cell = self.row, self.column, filedoc.CellName(self.row, self.column)
	return shown
}

// How wide a column is, in letters, that says nothing of it.
const fileColumnWidth = 9.0

// What to draw with, and how wide in hundredths of a picture's longer side and in points of a PDF file's page.
var fileDrawColors = []string{"#E5484D", "#F5C518", "#2E9E5B", "#2F6FEB", "#111111", "#FFFFFF"}
var filePictureWidths = []int{5, 10, 20}
var filePdfWidths = []int{1, 2, 4}

func fileColorsShown() *StringList {
	list := NewStringList()
	list.addAll(fileDrawColors...)
	return list
}

func (self *fileViewDocument) pictureShown() *FilePicture {
	picture := self.picture()
	view := picture.View()
	fullWidth, fullHeight := picture.FullSize()
	shown := &FilePicture{
		FormatId: picture.Format(), HasLocation: picture.HasLocation(), NeedsOpening: picture.NeedsOpening() && !self.isUnopened, FileRevision: self.fileRevision,
		FullWidth: fullWidth, FullHeight: fullHeight, Marks: NewFilePictureMarkList(), Colors: fileColorsShown(), Widths: NewIntList(),
	}
	if name := picture.SavesAs(self.name); name != self.name {
		shown.SavesAs = sidecarShownText(name)
	}
	for _, one := range filePictureWidths {
		shown.Widths.Add(max(one*max(fullWidth, fullHeight)/1000, one/5))
	}
	if view == nil {
		return shown
	}
	shown.Width, shown.Height, shown.TurnCount, shown.Left, shown.Top = view.Width, view.Height, view.TurnCount, view.Left, view.Top
	for _, one := range view.Marks {
		mark := &FilePictureMark{KindId: one.Kind, Color: one.Color, Width: one.Width, Points: NewIntList()}
		mark.Points.addAll(one.Points...)
		shown.Marks.Add(mark)
	}
	return shown
}

func (self *fileViewDocument) pdfShown() *FilePdf {
	shown := &FilePdf{Pages: NewFilePdfPageList(), Fields: NewFilePdfFieldList(), Added: NewFilePdfAddedList(), FileRevision: self.fileRevision, Colors: fileColorsShown(), Widths: NewIntList()}
	shown.Widths.addAll(filePdfWidths...)
	pdf := self.pdf()
	if pdf == nil {
		return shown
	}
	for _, one := range pdf.Pages() {
		shown.Pages.Add(&FilePdfPage{Width: one.Width, Height: one.Height})
	}
	for _, one := range pdf.Fields() {
		field := &FilePdfField{
			Name: one.Name, Label: sidecarShownText(one.Label), KindId: one.Kind, Page: one.Page, Left: one.Left, Top: one.Top, Right: one.Right, Bottom: one.Bottom,
			Value: one.Value, OnValue: one.OnValue, Options: NewStringList(), IsLong: one.IsLong, IsSecret: one.IsSecret, IsRequired: one.IsRequired,
			MaxLength: one.MaxLength, CanEdit: one.CanEdit, CanTypeAny: one.CanTypeAny,
		}
		field.Options.addAll(one.Options...)
		shown.Fields.Add(field)
	}
	for _, one := range pdf.Added() {
		shown.Added.Add(&FilePdfAdded{Id: one.Id, IsNote: one.IsNote, Text: one.Text, Page: one.Page, Left: one.Left, Top: one.Top, Right: one.Right, Bottom: one.Bottom})
	}
	if words := self.words; words != nil {
		shown.Words = &FileWords{Text: words.Text, IsLong: words.IsLong, Width: words.Width, Height: words.Height, Size: words.Size}
	}
	return shown
}

// The kind of file as systems name it.
func fileMediaType(name string) string {
	extension := strings.ToLower(path.Ext(name))
	switch extension {
	case ".md", ".markdown", ".mdown":
		return "text/markdown"
	case ".csv":
		return "text/csv"
	case ".tsv", ".tab":
		return "text/tab-separated-values"
	case ".xlsx":
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case ".xlsm":
		return "application/vnd.ms-excel.sheet.macroEnabled.12"
	case ".docx":
		return "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	case ".docm":
		return "application/vnd.ms-word.document.macroEnabled.12"
	case ".pptx":
		return "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	case ".doc":
		return "application/msword"
	case ".xls":
		return "application/vnd.ms-excel"
	case ".ppt":
		return "application/vnd.ms-powerpoint"
	case ".odt":
		return "application/vnd.oasis.opendocument.text"
	case ".ods":
		return "application/vnd.oasis.opendocument.spreadsheet"
	case ".heic", ".heif":
		return "image/heic"
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	}
	if held, _, _ := strings.Cut(mime.TypeByExtension(extension), ";"); held != "" {
		return held
	}
	return "application/octet-stream"
}

// Finds query in what is drawn, from where the person is, and goes to the next match with advance. The number of matches.
func (self *fileViewDocument) find(query string, advance bool) int {
	self.view = nil
	if query == "" {
		self.found, self.foundAt, self.foundQuery = nil, -1, ""
		return 0
	}
	if query != self.foundQuery || self.foundOf != self.revision || self.found == nil {
		before := -1
		if !advance && 0 <= self.foundAt && self.foundAt < len(self.found) {
			before = self.foundAt
		}
		from := self.foundFrom(before)
		self.found, self.foundQuery, self.foundOf = self.matches(query), query, self.revision
		self.foundAt = max(slices.IndexFunc(self.found, func(one *FileFound) bool { return !from.isAfter(one) }), 0)
	} else if advance {
		self.foundAt += 1
	}
	if len(self.found) == 0 {
		self.foundAt = -1
		return 0
	}
	self.foundAt %= len(self.found)
	self.foundRevision += 1
	if one := self.found[self.foundAt]; self.page() == nil && one.Page < 0 {
		// the cell that is found is the chosen one
		self.sheetId, self.row, self.column, self.tabColumn = int(one.RowId), one.Row, one.Column, -1
	}
	return len(self.found)
}

// A place that matches stand after or before, in the order of the page or of the sheets.
type fileFoundFrom struct{ sheet, row, column, start int }

func (self *fileFoundFrom) isAfter(one *FileFound) bool {
	return slices.Compare([]int{self.sheet, self.row, self.column, self.start}, []int{one.RowIndex, one.Row, one.Column, one.Start}) > 0
}

// The match at before, or where the person is.
func (self *fileViewDocument) foundFrom(before int) *fileFoundFrom {
	if before >= 0 {
		one := self.found[before]
		return &fileFoundFrom{sheet: one.RowIndex, row: one.Row, column: one.Column, start: one.Start}
	}
	if self.page() != nil {
		_, at := self.pageRow(self.place.rowId)
		return &fileFoundFrom{sheet: at, row: self.place.row, column: self.place.column, start: self.place.start}
	}
	if workbook := self.workbook(); workbook != nil {
		sheetId := self.sheet()
		at := slices.IndexFunc(workbook.Sheets(), func(one filedoc.SheetName) bool { return one.Id == sheetId })
		return &fileFoundFrom{sheet: at, row: self.row, column: self.column}
	}
	return &fileFoundFrom{row: self.row, column: self.column}
}

// RowIndex is the page's row or the place of the sheet, and RowId of a grid its sheet, until they are shown.
func (self *fileViewDocument) matches(query string) []*FileFound {
	found := []*FileFound{}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(query))
	if err != nil {
		return found
	}
	add := func(text string, one FileFound) {
		if len(found) >= fileFoundMost || !pattern.MatchString(text) {
			return
		}
		units := newFileUnits(text)
		for _, match := range pattern.FindAllStringIndex(text, fileFoundMost-len(found)) {
			held := one
			held.Start, held.End = units.of(match[0]), units.of(match[1])
			found = append(found, &held)
		}
	}
	if page := self.page(); page != nil {
		for i, row := range page.Rows() {
			rowId := self.rows.shownOf(row.Id)
			add(row.Text, FileFound{RowId: rowId, RowIndex: i, Row: -1, Column: -1, Page: -1})
			for j, line := range row.Cells {
				for k, cell := range line {
					add(cell.Text, FileFound{RowId: rowId, RowIndex: i, Row: j, Column: k, Page: -1})
				}
			}
		}
		return found
	}
	if workbook := self.workbook(); workbook != nil {
		places := map[int]int{}
		for i, one := range workbook.Sheets() {
			places[one.Id] = i
		}
		for _, one := range workbook.Search(query, fileFoundMost) {
			found = append(found, &FileFound{RowId: int64(one.Sheet), RowIndex: places[one.Sheet], Row: one.Row, Column: one.Column, Page: -1})
		}
		return found
	}
	if self.table != nil {
		rows, columns := self.table.Size()
		for from := 0; from < rows && len(found) < fileFoundMost; from += fileRowsMost {
			for _, row := range self.table.Rows(from, fileRowsMost, 0, columns) {
				for _, cell := range row.Cells {
					if pattern.MatchString(cell.Text) && len(found) < fileFoundMost {
						found = append(found, &FileFound{Row: row.Row, Column: cell.Column, Page: -1})
					}
				}
			}
		}
		return found
	}
	if pdf := self.pdf(); pdf != nil {
		for i, one := range pdf.Fields() {
			if text := one.Label + "\n" + one.Value; !one.IsSecret && pattern.MatchString(text) {
				found = append(found, &FileFound{RowIndex: i, Row: -1, Column: -1, Page: one.Page})
			}
		}
	}
	return found
}

// Whether two versions of a file are the same.
func isSameFile(one []byte, two []byte) bool {
	return len(one) == len(two) && bytes.Equal(one, two)
}

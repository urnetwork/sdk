//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_document_actions.go -- what a person does in an open document. Each act runs at once and does the whole thing or
// nothing, and then RefusedId says why. A draft keeps it like typing in a text.

import (
	"math"
	"strconv"
	"strings"

	"github.com/urnetwork/sidecar/filedoc"
)

var errFileGone = &filedoc.Refused{Id: filedoc.RefusedGone}
var errFileValue = &filedoc.Refused{Id: filedoc.RefusedValue}

// Runs one act on the document. What can't be changed now, since a save is on its way or the file can only be read,
// gives the app its rows again.
func (self *FileEditorViewController) act(run func(editor *fileViewEditor, document *fileViewDocument) error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil {
		return
	}
	document.refusedId = ""
	if !self.ready() || !self.editor.canEditDocument() {
		document.retake()
		self.publish()
		return
	}
	first := !self.editor.Dirty
	if err := run(&self.editor, document); err != nil {
		document.refuse(err)
	}
	self.publish()
	if first && self.editor.Dirty {
		self.checkpoint()
	}
}

// What the person looks at and not what stands in the file: the row they are in, the sheet, the cell. It goes on while a
// save is on its way.
func (self *FileEditorViewController) choose(run func(document *fileViewDocument)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil {
		return
	}
	run(document)
	document.view = nil
	self.publish()
}

// Makes one step on the text or on the file.
func (self *fileViewEditor) do(step *filedoc.Step) error {
	document := self.document
	if document.isText() {
		var edit *filedoc.TextEdit
		var err error
		switch {
		case document.showsText():
			return errFileGone
		case document.markdown != nil:
			edit, err = document.markdown.Do(step)
		default:
			edit, err = document.table.Do(step)
		}
		if err != nil {
			return err
		}
		if edit != nil && (edit.Start < edit.End || edit.Text != "") {
			if self.Revision.EditByteCount < len(self.buffer.text())-(edit.End-edit.Start)+len(edit.Text) {
				// the page has it already, so it is read from the text again
				document.readEpoch -= 1
				self.syncDocument()
				return &filedoc.Refused{Id: filedoc.RefusedTooLarge}
			}
			self.replace(edit.Start, edit.End, edit.Text)
			// the text isn't what a person typed in it
			self.textRevision += 1
			document.readEpoch = self.editEpoch
		}
		document.moved()
		document.changed()
		return nil
	}
	file := document.now.file
	if file == nil {
		return &filedoc.Refused{Id: filedoc.RefusedKept}
	}
	before := file.Revision()
	if err := file.Do(step); err != nil {
		return err
	}
	if file.Revision() != before {
		document.after = nil
		if document.pdf() != nil {
			document.fileRevision += 1
		}
		self.changed()
	}
	document.moved()
	document.changed()
	return nil
}

// Where the person writes on after an act that made or joined rows.
func (self *fileViewDocument) moved() {
	page := self.page()
	if page == nil {
		return
	}
	id, at := page.Focus()
	if id == 0 {
		return
	}
	for _, row := range page.Rows() {
		if row.Id != id {
			continue
		}
		self.focus = fileViewPlace{rowId: self.rows.shownOf(id), row: -1, start: fileCursor(row.Text[:min(at, len(row.Text))])}
		self.focusRevision += 1
		return
	}
}

// Shows a Markdown text or a table as it is written, or as a page or grid again.
func (self *FileEditorViewController) ShowSource(on bool) {
	self.choose(func(document *fileViewDocument) {
		if document.isText() && !document.isPlain && document.isSource != on {
			document.isSource = on
			document.found, document.foundAt, document.foundQuery = nil, -1, ""
			self.editor.Query, self.editor.Matches = "", 0
			document.changed()
		}
	})
}

// What the person typed in a row: text in place of start to end. A line feed in it makes a new row.
func (self *FileEditorViewController) EditRow(rowId int64, start int, end int, text string) {
	self.editAt(fileViewPlace{rowId: rowId, row: -1, start: start, end: end}, text)
}

// The same in a cell of a table in the page.
func (self *FileEditorViewController) EditTableCell(rowId int64, row int, column int, start int, end int, text string) {
	if row < 0 || column < 0 {
		return
	}
	self.editAt(fileViewPlace{rowId: rowId, row: row, column: column, start: start, end: end}, text)
}

func (self *FileEditorViewController) editAt(place fileViewPlace, text string) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		step, err := document.stepAt(place)
		if err != nil {
			return err
		}
		if step.Start == step.End && text == "" {
			return nil
		}
		step.Op, step.Text = filedoc.OpText, text
		if err := editor.do(step); err != nil {
			return err
		}
		if !strings.Contains(text, "\n") {
			place.start += fileCursor(text)
			place.end = place.start
			document.place = place
		}
		return nil
	})
}

// Puts text in place of a selection that goes over rows, in either order: "" for Cut and Delete, a typed letter, or what
// is pasted, whose line feeds make rows. The rest of the last row joins the first. A row that isn't text is in the
// selection as a whole, with 0 before it and 1 after it. It is one act of Undo.
func (self *FileEditorViewController) EditRows(startRowId int64, start int, endRowId int64, end int, text string) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		step, err := document.stepOver(startRowId, start, endRowId, end)
		if err != nil {
			return err
		}
		step.Op, step.Text = filedoc.OpReplace, text
		return editor.do(step)
	})
}

// The text of such a selection for the clipboard.
func (self *FileEditorViewController) CopyRows(startRowId int64, start int, endRowId int64, end int) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil || document.page() == nil {
		return ""
	}
	step, err := document.stepOver(startRowId, start, endRowId, end)
	if err != nil {
		return ""
	}
	return filedoc.CopyRows(document.page().Rows(), step)
}

// Backspace at the start of a row: it joins the one before it, or stops being an item of a list.
func (self *FileEditorViewController) JoinRow(rowId int64) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpJoin})
}

// Runs a step on a whole row.
func (self *FileEditorViewController) actOnRow(rowId int64, step *filedoc.Step) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		row, _ := document.pageRow(rowId)
		if row == nil {
			return errFileGone
		}
		step.Id = row.Id
		return editor.do(step)
	})
}

// Where the person's cursor or selection is, in a row or in a cell of a table in it, row -1 for none.
func (self *FileEditorViewController) SelectRow(rowId int64, row int, column int, start int, end int) {
	self.choose(func(document *fileViewDocument) {
		document.place = fileViewPlace{rowId: rowId, row: max(row, -1), column: column, start: start, end: end}
	})
}

// Switches a style on or off for what SelectRow named, or for the next letter where nothing is selected. kindId is one of
// the first FileMark values.
func (self *FileEditorViewController) StyleSelection(kindId string, on bool) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		step, err := document.stepAt(document.place)
		if err != nil {
			return err
		}
		step.Op, step.Kind, step.On = filedoc.OpStyle, kindId, on
		return editor.do(step)
	})
}

// Has the selection lead to address, "" for nowhere. In a link with nothing selected it is the whole link's.
func (self *FileEditorViewController) LinkSelection(address string) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		step, err := document.stepAt(document.place)
		if err != nil {
			return err
		}
		if step.Start == step.End {
			row, _ := document.pageRow(document.place.rowId)
			_, marks, _ := document.place.textOf(row)
			for _, one := range marks {
				if one.Kind == filedoc.MarkLink && one.Start <= step.Start && step.Start <= one.End {
					step.Start, step.End = one.Start, one.End
					break
				}
			}
			if step.Start == step.End {
				return errFileValue
			}
		}
		step.Op, step.Text = filedoc.OpLink, strings.TrimSpace(address)
		return editor.do(step)
	})
}

// Makes the row another kind: text, heading (level 1 to 6), bullet, number, check, code.
func (self *FileEditorViewController) SetRowKind(rowId int64, kindId string, level int) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpKind, Kind: kindId, Level: level})
}

func (self *FileEditorViewController) IndentRow(rowId int64, deeper bool) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpIndent, On: deeper})
}

func (self *FileEditorViewController) CheckRow(rowId int64, on bool) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpCheck, On: on})
}

// Adds a row after one, 0 for before the first: any kind of SetRowKind, table or line.
func (self *FileEditorViewController) AddRow(afterRowId int64, kindId string, level int) {
	if afterRowId != 0 {
		self.actOnRow(afterRowId, &filedoc.Step{Op: filedoc.OpAddRow, Kind: kindId, Level: level})
		return
	}
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		if document.page() == nil {
			return errFileGone
		}
		return editor.do(&filedoc.Step{Op: filedoc.OpAddRow, Kind: kindId, Level: level})
	})
}

func (self *FileEditorViewController) RemoveRow(rowId int64) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpRemoveRow})
}

// Puts a row into a table of the page before row, or after the last for as many as it has. Without add it takes row out.
func (self *FileEditorViewController) ChangeTableRow(rowId int64, row int, add bool) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpTableRow, Cell: true, Row: row, On: add})
}

// The same for a column.
func (self *FileEditorViewController) ChangeTableColumn(rowId int64, column int, add bool) {
	self.actOnRow(rowId, &filedoc.Step{Op: filedoc.OpTableColumn, Cell: true, Column: column, On: add})
}

// Runs a step on the chosen sheet, or on the table.
func (self *FileEditorViewController) actOnSheet(step *filedoc.Step) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		return editor.doOnSheet(step)
	})
}

func (self *fileViewEditor) doOnSheet(step *filedoc.Step) error {
	if self.document.table == nil && self.document.workbook() == nil {
		return errFileGone
	}
	step.Sheet = self.document.sheet()
	return self.do(step)
}

func (self *FileEditorViewController) ChooseSheet(id int) {
	self.choose(func(document *fileViewDocument) {
		if document.workbook() == nil || document.sheet() == id {
			return
		}
		document.sheetId, document.row, document.column, document.tabColumn = id, 0, 0, -1
		document.changed()
	})
}

// The cell that is chosen: one that another stands over chooses that.
func (self *FileEditorViewController) ChooseCell(row int, column int) {
	self.choose(func(document *fileViewDocument) {
		document.tabColumn = -1
		document.goTo(row, column)
	})
}

func (self *fileViewDocument) goTo(row int, column int) {
	row, column = max(0, min(row, fileGridRowsHighest-1)), max(0, min(column, fileGridColumnsWidest-1))
	if workbook := self.workbook(); workbook != nil {
		row, column = workbook.Drawn(self.sheet(), row, column)
	}
	self.row, self.column = row, column
}

// Goes on from the chosen cell by a FileMove value. Return goes to the column where Tab began.
func (self *FileEditorViewController) MoveCell(directionId string) {
	self.choose(func(document *fileViewDocument) {
		workbook := document.workbook()
		if workbook == nil && document.table == nil {
			return
		}
		sheetId := document.sheet()
		rows, columns := 1, 1
		if workbook != nil {
			rows, columns = workbook.Span(sheetId, document.row, document.column)
		}
		row, column := document.row, document.column
		down, right := 0, 0
		tabColumn := document.tabColumn
		switch directionId {
		case FileMoveUp:
			row, down, tabColumn = row-1, -1, -1
		case FileMoveDown:
			row, down, tabColumn = row+rows, 1, -1
		case FileMoveLeft, FileMoveBack:
			column, right = column-1, -1
			if directionId == FileMoveLeft {
				tabColumn = -1
			}
		case FileMoveRight:
			column, right, tabColumn = column+columns, 1, -1
		case FileMoveNext:
			if tabColumn < 0 {
				tabColumn = document.column
			}
			column, right = column+columns, 1
		case FileMoveBelow:
			if tabColumn >= 0 {
				column = tabColumn
			}
			row, down, tabColumn = row+rows, 1, -1
		default:
			return
		}
		// past what is hidden, and nowhere where all that is left is
		for workbook != nil && row >= 0 && column >= 0 && row < fileGridRowsHighest && column < fileGridColumnsWidest {
			isHidden := workbook.IsHidden(sheetId, row, column)
			if directionId == FileMoveBelow && down > 0 && isHidden && workbook.IsHidden(sheetId, 0, column) && document.row != 0 {
				// the column where Tab began was hidden since
				isHidden = false
			}
			if !isHidden {
				break
			}
			row, column = row+down, column+right
		}
		if row < 0 || column < 0 || row >= fileGridRowsHighest || column >= fileGridColumnsWidest {
			return
		}
		document.goTo(row, column)
		document.tabColumn = tabColumn
	})
}

// What the person typed in a cell: a number, a date, words, or a formula with its =.
func (self *FileEditorViewController) SetCell(row int, column int, text string) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		input := ""
		if workbook := document.workbook(); workbook != nil {
			row, column = workbook.Drawn(document.sheet(), row, column)
			input, _ = workbook.Input(document.sheet(), row, column)
		} else if document.table != nil {
			input = document.table.Input(row, column)
		}
		if input == text {
			return nil
		}
		return editor.doOnSheet(&filedoc.Step{Op: filedoc.OpCell, Row: row, Column: column, Text: text})
	})
}

// Text of a clipboard from a cell on: lines of cells apart by tabs.
func (self *FileEditorViewController) PasteCells(row int, column int, text string) {
	if text != "" {
		self.actOnSheet(&filedoc.Step{Op: filedoc.OpCells, Row: row, Column: column, Text: strings.ReplaceAll(text, "\r\n", "\n")})
	}
}

func (self *FileEditorViewController) CopyCells(row int, column int, rows int, columns int) string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil || row < 0 || column < 0 || rows <= 0 || columns <= 0 {
		return ""
	}
	rows, columns = min(rows, fileGridRowsHighest), min(columns, fileGridColumnsWidest)
	if document.table != nil {
		return document.table.Copy(row, column, rows, columns)
	}
	if workbook := document.workbook(); workbook != nil {
		return workbook.Copy(document.sheet(), row, column, rows, columns)
	}
	return ""
}

func (self *FileEditorViewController) ClearCells(row int, column int, rows int, columns int) {
	self.actOnSheet(&filedoc.Step{Op: filedoc.OpClear, Row: row, Column: column, Rows: rows, Columns: columns})
}

// Puts count rows in before row, or takes them out from row on.
func (self *FileEditorViewController) ChangeRows(row int, count int, add bool) {
	self.actOnSheet(&filedoc.Step{Op: filedoc.OpRows, Row: row, Rows: count, On: add})
}

func (self *FileEditorViewController) ChangeColumns(column int, count int, add bool) {
	self.actOnSheet(&filedoc.Step{Op: filedoc.OpColumns, Column: column, Columns: count, On: add})
}

// Adds a sheet after the last and chooses it. "" names it by itself.
func (self *FileEditorViewController) AddSheet(name string) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		workbook := document.workbook()
		if workbook == nil {
			return errFileGone
		}
		name = strings.TrimSpace(name)
		if name == "" {
			name = fileSheetName(workbook.Sheets())
		}
		before := map[int]bool{}
		for _, one := range workbook.Sheets() {
			before[one.Id] = true
		}
		if err := editor.do(&filedoc.Step{Op: filedoc.OpAddSheet, Text: name}); err != nil {
			return err
		}
		for _, one := range workbook.Sheets() {
			if !before[one.Id] {
				document.sheetId, document.row, document.column, document.tabColumn = one.Id, 0, 0, -1
			}
		}
		return nil
	})
}

// "Sheet3" for a workbook with two.
func fileSheetName(sheets []filedoc.SheetName) string {
	taken := map[string]bool{}
	for _, one := range sheets {
		taken[strings.ToLower(one.Name)] = true
	}
	for i := len(sheets) + 1; ; i += 1 {
		if name := "Sheet" + strconv.Itoa(i); !taken[strings.ToLower(name)] {
			return name
		}
	}
}

func (self *FileEditorViewController) RenameSheet(id int, name string) {
	self.actOnBook(&filedoc.Step{Op: filedoc.OpRenameSheet, Sheet: id, Text: strings.TrimSpace(name)})
}

func (self *FileEditorViewController) RemoveSheet(id int) {
	self.actOnBook(&filedoc.Step{Op: filedoc.OpRemoveSheet, Sheet: id})
}

func (self *FileEditorViewController) actOnBook(step *filedoc.Step) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		if document.workbook() == nil {
			return errFileGone
		}
		return editor.do(step)
	})
}

// Runs a step on the picture that is open.
func (self *FileEditorViewController) actOnPicture(step *filedoc.Step) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		if document.picture() == nil {
			return errFileGone
		}
		return editor.do(step)
	})
}

func (self *FileEditorViewController) TurnPicture(right bool) {
	self.actOnPicture(&filedoc.Step{Op: filedoc.OpTurn, On: right})
}

// Cuts the picture to a part of it, in its pixels as it is shown.
func (self *FileEditorViewController) CropPicture(left int, top int, right int, bottom int) {
	self.actOnPicture(&filedoc.Step{Op: filedoc.OpCrop, Points: []int{left, top, right, bottom}})
}

// Draws on the picture: kindId is pen, highlight, arrow or box, points "12,30 14,31" in its pixels.
func (self *FileEditorViewController) MarkPicture(kindId string, color string, width int, points string) {
	places, ok := filePoints(points, 1, false)
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		if document.picture() == nil {
			return errFileGone
		}
		if !ok || kindId == FilePictureBlur {
			return errFileValue
		}
		if (kindId == FilePictureArrow || kindId == FilePictureBox) && len(places) > 4 {
			// they have a first place and a last one
			places = append(places[:2:2], places[len(places)-2:]...)
		}
		return editor.do(&filedoc.Step{Op: filedoc.OpMark, Kind: kindId, Color: color, Width: width, Points: places})
	})
}

// Makes a part of the picture unreadable. Saving takes what was there out of the file.
func (self *FileEditorViewController) BlurPicture(left int, top int, right int, bottom int) {
	self.actOnPicture(&filedoc.Step{Op: filedoc.OpBlur, Points: []int{left, top, right, bottom}})
}

// The picture that the system's own reader made of a file that isn't read here, as a PNG file. Empty where it can't.
func (self *FileEditorViewController) PutPicture(content []byte) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	document := self.document()
	if document == nil {
		return
	}
	picture := document.picture()
	if picture == nil || !picture.NeedsOpening() {
		return
	}
	if err := picture.SetOpened(content); err != nil {
		document.isUnopened = true
	} else {
		document.isUnopened = false
		document.fileRevision += 1
		steps := document.waitingSteps
		document.waitingSteps = nil
		document.replay(steps)
	}
	document.changed()
	self.publish()
}

// Fills a field of a form in, "" for nothing in it. A check box and a button get their OnValue. Letters that the form's
// own can't write have the app paint them (FilePdf.Words).
func (self *FileEditorViewController) FillField(name string, text string) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		pdf := document.pdf()
		if pdf == nil {
			return errFileGone
		}
		document.words, document.wordsField, document.view = nil, "", nil
		if words := pdf.WordsFor(name, text); words != nil {
			document.words, document.wordsField = words, name
			document.changed()
			return nil
		}
		for _, one := range pdf.Fields() {
			if one.Name == name && one.Value == text && (one.Kind == FilePdfFieldText || one.Kind == FilePdfFieldChoice) {
				return nil
			}
		}
		return editor.do(&filedoc.Step{Op: filedoc.OpField, Name: name, Text: text})
	})
}

// The words that the app painted for the field, as a PNG file. Empty where it couldn't.
func (self *FileEditorViewController) PutWords(content []byte) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		words, name := document.words, document.wordsField
		if words == nil {
			return nil
		}
		document.words, document.wordsField, document.view = nil, "", nil
		if len(content) == 0 {
			return &filedoc.Refused{Id: filedoc.RefusedLetters}
		}
		return editor.do(&filedoc.Step{Op: filedoc.OpField, Name: name, Text: words.Text, Drawn: content})
	})
}

// Puts a note on a page, in points from its top left.
func (self *FileEditorViewController) AddNote(page int, left float64, top float64, text string) {
	self.actOnPdf(&filedoc.Step{Op: filedoc.OpNote, Page: page, Points: []int{fileHundredths(left), fileHundredths(top)}, Text: text})
}

// Puts a drawing on a page: strokes in points of the page, "12.5,30 14,31;40,30 41,33".
func (self *FileEditorViewController) AddDrawing(page int, color string, width float64, points string) {
	places, ok := filePoints(points, 100, true)
	if !ok {
		self.act(func(editor *fileViewEditor, document *fileViewDocument) error { return errFileValue })
		return
	}
	self.actOnPdf(&filedoc.Step{Op: filedoc.OpDraw, Page: page, Color: color, Width: fileHundredths(width), Points: places})
}

// Takes a note or a drawing off that isn't saved.
func (self *FileEditorViewController) RemoveAdded(id int64) {
	self.actOnPdf(&filedoc.Step{Op: filedoc.OpRemove, Id: id})
}

func (self *FileEditorViewController) actOnPdf(step *filedoc.Step) {
	self.act(func(editor *fileViewEditor, document *fileViewDocument) error {
		if document.pdf() == nil {
			return errFileGone
		}
		return editor.do(step)
	})
}

func fileHundredths(value float64) int {
	if math.IsNaN(value) || math.Abs(value) > 1e6 {
		return -1 << 30
	}
	return int(math.Round(value * 100))
}

// The places of "12,30 14,31" times scale, one after the other. A ";" ends a stroke, which is -1, -1 between two.
func filePoints(text string, scale float64, hasStrokes bool) ([]int, bool) {
	places := []int{}
	if len(text) > 4*1024*1024 {
		return nil, false
	}
	for i, stroke := range strings.Split(text, ";") {
		if i > 0 && !hasStrokes {
			return nil, false
		}
		pairs := strings.Fields(stroke)
		if len(pairs) == 0 {
			continue
		}
		if len(places) > 0 {
			places = append(places, -1, -1)
		}
		for _, pair := range pairs {
			across, down, ok := strings.Cut(pair, ",")
			if !ok {
				return nil, false
			}
			for _, one := range []string{across, down} {
				value, err := strconv.ParseFloat(one, 64)
				if err != nil || math.IsNaN(value) || math.Abs(value) > 1e6 {
					return nil, false
				}
				places = append(places, int(math.Round(value*scale)))
			}
			if last := places[len(places)-2:]; hasStrokes && last[0] == -1 && last[1] == -1 {
				// a place at the edge, and no end of a stroke
				last[0], last[1] = 0, 0
			}
		}
	}
	return places, len(places) > 0
}

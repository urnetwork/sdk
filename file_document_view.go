//go:build !ios_extension && (!js || sidecar_page)

package sdk

// file_document_view.go -- a file on the file screen (DESIGN-UI T43 to T46) that is more than plain text: Markdown, a
// table, a workbook, a document, a picture, a PDF file. The app draws rows, cells and marks, and gives back what the
// person did. What a file is, what may be done to it and what it says after is decided here and in sidecar/filedoc.
//
//   - Every place in a text is counted in UTF-16.
//   - All words of a file are untrusted. An address in it is opened only by the person's own tap.
//   - A row, a cell and a picture are read by their own calls (GetPageRows, GetGridRows, GetPicture), so a large file
//     never crosses whole. They and the actions may take a tenth of a second for a large file: call them off the main
//     thread, one after the other.

// What a file is (FileDocument.KindId). Keep these untyped so gomobile exports them on every app platform.
const (
	FileDocumentMarkdown = "markdown"
	// CSV and TSV
	FileDocumentTable = "table"
	// XLSX
	FileDocumentWorkbook = "workbook"
	// DOCX
	FileDocumentWord    = "word"
	FileDocumentPicture = "picture"
	FileDocumentPdf     = "pdf"
	// it has a card with its facts, and Open in another app
	FileDocumentOther = "other"
)

// How the file is drawn now (FileDocument.ShowsId).
const (
	// the text itself, as any text file: GetText and EditRange
	FileDocumentShowsText    = "text"
	FileDocumentShowsPage    = "page"
	FileDocumentShowsGrid    = "grid"
	FileDocumentShowsPicture = "picture"
	FileDocumentShowsPdf     = "pdf"
	FileDocumentShowsFacts   = "facts"
)

// What a row of a page is (FilePageRow.KindId).
const (
	FileRowText    = "text"
	FileRowHeading = "heading"
	FileRowBullet  = "bullet"
	FileRowNumber  = "number"
	FileRowCheck   = "check"
	FileRowCode    = "code"
	FileRowTable   = "table"
	FileRowPicture = "picture"
	FileRowLine    = "line"
	// a part that is shown as it is written
	FileRowSource = "source"
	// a part that isn't shown, KeptId says what
	FileRowKept = "kept"
)

// What a mark says (FileMark.KindId). Those up to FileMarkCode are styles, for StyleRow.
const (
	FileMarkBold      = "bold"
	FileMarkItalic    = "italic"
	FileMarkStrike    = "strike"
	FileMarkUnderline = "underline"
	FileMarkCode      = "code"
	FileMarkLink      = "link"
	// one letter, U+FFFC, that stands for a picture or for what isn't shown
	FileMarkPicture = "picture"
	FileMarkKept    = "kept"
)

// What is drawn on a picture (FilePictureMark.KindId).
const (
	FilePicturePen       = "pen"
	FilePictureHighlight = "highlight"
	FilePictureArrow     = "arrow"
	FilePictureBox       = "box"
	FilePictureBlur      = "blur"
)

// A field of a form (FilePdfField.KindId).
const (
	FilePdfFieldText   = "text"
	FilePdfFieldCheck  = "check"
	FilePdfFieldRadio  = "radio"
	FilePdfFieldChoice = "choice"
)

// Where MoveCell goes. Hidden rows, cells that another stands over and the sheet's edges are seen to.
const (
	FileMoveUp    = "up"
	FileMoveDown  = "down"
	FileMoveLeft  = "left"
	FileMoveRight = "right"
	// Tab, Shift+Tab and Return
	FileMoveNext  = "next"
	FileMoveBack  = "back"
	FileMoveBelow = "below"
)

// Where a copy in another app is (FileDocument.ElsewhereId), "" for none.
const (
	// it is open there, and what is saved there comes back here
	FileElsewhereOut = "out"
	// it came back changed, and isn't saved yet
	FileElsewhereBack = "back"
)

// A piece of a text, from Start up to End.
type FileMark struct {
	KindId string `json:"kind_id"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	// where a link leads, "" where it isn't followed; a picture's Key for GetPicture, "" for none
	Target string `json:"target"`
}

type FileMarkList struct {
	exportedList[*FileMark]
}

func NewFileMarkList() *FileMarkList {
	return &FileMarkList{exportedList: *newExportedList[*FileMark]()}
}

type FilePageCell struct {
	Row    int    `json:"row"`
	Column int    `json:"column"`
	Text   string `json:"text"`
	// a cell that stands over several columns; 0 for one that isn't drawn, since another stands over it
	ColumnCount int           `json:"column_count"`
	Marks       *FileMarkList `json:"marks"`
	CanEdit     bool          `json:"can_edit"`
}

type FilePageCellList struct {
	exportedList[*FilePageCell]
}

func NewFilePageCellList() *FilePageCellList {
	return &FilePageCellList{exportedList: *newExportedList[*FilePageCell]()}
}

// A row of a page, from top to bottom. Immutable.
type FilePageRow struct {
	// the same while the row stands
	Id int64 `json:"id"`
	// rises when anything in the row is another than before. Text that equals what the person's field holds is their own
	Revision int64  `json:"revision"`
	KindId   string `json:"kind_id"`
	// a heading's, 1 to 6
	Level int `json:"level"`
	// how deep in lists and in quotes
	Indent int `json:"indent"`
	Quote  int `json:"quote"`
	// a numbered item's number, "3."
	Label     string        `json:"label"`
	IsChecked bool          `json:"is_checked"`
	Text      string        `json:"text"`
	Marks     *FileMarkList `json:"marks"`
	// "", center or right
	AlignId string `json:"align_id"`
	// a code block's language
	Language string `json:"language"`
	// a table's, row by row
	Cells       *FilePageCellList `json:"cells"`
	RowCount    int               `json:"row_count"`
	ColumnCount int               `json:"column_count"`
	// for GetPicture, "" for a picture that isn't in the file: then Target is its address, which nothing loads by itself.
	// Its words, and its size as it is shown, 0 when not known
	PictureKey string `json:"picture_key"`
	Target     string `json:"target"`
	Words      string `json:"words"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	// a FileKept value
	KeptId  string `json:"kept_id"`
	CanEdit bool   `json:"can_edit"`
}

type FilePageRowList struct {
	exportedList[*FilePageRow]
}

func NewFilePageRowList() *FilePageRowList {
	return &FilePageRowList{exportedList: *newExportedList[*FilePageRow]()}
}

// A page, without its rows.
type FilePage struct {
	RowCount int `json:"row_count"`
	// where the person writes on after an action that made or joined rows: the row's id, and where it stands from 0. The
	// app goes there when FocusRevision rose
	FocusRowId    int64 `json:"focus_row_id"`
	FocusRow      int   `json:"focus_row"`
	FocusAt       int   `json:"focus_at"`
	FocusRevision int64 `json:"focus_revision"`
	// what stands where the person is (SelectRow): the row and its place from 0, -1 for none, FileMark styles and link, and a heading's level
	SelectedRowId  int64       `json:"selected_row_id"`
	SelectedRow    int         `json:"selected_row"`
	SelectedKindId string      `json:"selected_kind_id"`
	SelectedLevel  int         `json:"selected_level"`
	StyleIds       *StringList `json:"style_ids"`
	SelectedLink   string      `json:"selected_link"`
	// the styles that this kind of file has
	CanUnderline bool `json:"can_underline"`
	// the selected row can be set deeper into its list, or less deep
	CanIndent  bool `json:"can_indent"`
	CanOutdent bool `json:"can_outdent"`
}

type FileSheet struct {
	Id   int    `json:"id"`
	Name string `json:"name"`
}

type FileSheetList struct {
	exportedList[*FileSheet]
}

func NewFileSheetList() *FileSheetList {
	return &FileSheetList{exportedList: *newExportedList[*FileSheet]()}
}

type FileColumn struct {
	// "A"
	Name string `json:"name"`
	// how wide it is in letters
	Width    float64 `json:"width"`
	IsHidden bool    `json:"is_hidden"`
}

type FileColumnList struct {
	exportedList[*FileColumn]
}

func NewFileColumnList() *FileColumnList {
	return &FileColumnList{exportedList: *newExportedList[*FileColumn]()}
}

type FileGridCell struct {
	Column int `json:"column"`
	// as it is shown: a number and a date in the cell's own form
	Text string `json:"text"`
	// "", center or right
	AlignId    string `json:"align_id"`
	IsBold     bool   `json:"is_bold"`
	IsItalic   bool   `json:"is_italic"`
	HasFormula bool   `json:"has_formula"`
	// a result such as #DIV/0!
	IsError bool `json:"is_error"`
	// a result that can't be worked out here, from before the person's change
	IsOld bool `json:"is_old"`
	// a cell that stands over others; both 0 for one that isn't drawn, since another stands over it
	RowCount    int `json:"row_count"`
	ColumnCount int `json:"column_count"`
}

type FileGridCellList struct {
	exportedList[*FileGridCell]
}

func NewFileGridCellList() *FileGridCellList {
	return &FileGridCellList{exportedList: *newExportedList[*FileGridCell]()}
}

type FileGridRow struct {
	// from 0; its name is one more
	Row      int               `json:"row"`
	IsHidden bool              `json:"is_hidden"`
	Cells    *FileGridCellList `json:"cells"`
}

type FileGridRowList struct {
	exportedList[*FileGridRow]
}

func NewFileGridRowList() *FileGridRowList {
	return &FileGridRowList{exportedList: *newExportedList[*FileGridRow]()}
}

// A table or a workbook's sheet, without its cells.
type FileGrid struct {
	// empty for a table, which has one
	Sheets  *FileSheetList `json:"sheets"`
	SheetId int            `json:"sheet_id"`
	// how much is drawn: what is filled, and some empty rows and columns to write in
	RowCount    int `json:"row_count"`
	ColumnCount int `json:"column_count"`
	// what is filled
	FilledRowCount    int `json:"filled_row_count"`
	FilledColumnCount int `json:"filled_column_count"`
	// rows and columns that stay in sight
	FrozenRowCount    int             `json:"frozen_row_count"`
	FrozenColumnCount int             `json:"frozen_column_count"`
	Columns           *FileColumnList `json:"columns"`
	// the chosen cell, its name "B3", and what stands in it as it was typed: a formula with its =
	Row    int    `json:"row"`
	Column int    `json:"column"`
	Cell   string `json:"cell"`
	Input  string `json:"input"`
	// what the formula gives, "" where Input is no formula
	Result string `json:"result"`
	// how many results are from before the person's change, since they can't be worked out here
	OldCount int `json:"old_count"`
	// rows and columns can be put in and taken out at the chosen cell
	CanChangeRows    bool `json:"can_change_rows"`
	CanChangeColumns bool `json:"can_change_columns"`
	CanChangeSheets  bool `json:"can_change_sheets"`
}

// What the person put on a picture, in the pixels of the picture as it is shown.
type FilePictureMark struct {
	KindId string `json:"kind_id"`
	// "#RRGGBB", and how wide the line is in pixels
	Color string `json:"color"`
	Width int    `json:"width"`
	// across and down, one after the other. Of a box and a blurred part: two corners
	Points *IntList `json:"points"`
}

type FilePictureMarkList struct {
	exportedList[*FilePictureMark]
}

func NewFilePictureMarkList() *FilePictureMarkList {
	return &FilePictureMarkList{exportedList: *newExportedList[*FilePictureMark]()}
}

// The app draws the file's own picture (GetFile) upright, turned to the right TurnCount times, moved left by Left and up
// by Top, and cut to Width and Height. The marks go over it.
type FilePicture struct {
	// png, jpeg, webp or heic
	FormatId  string `json:"format_id"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	TurnCount int    `json:"turn_count"`
	Left      int    `json:"left"`
	Top       int    `json:"top"`
	// the upright picture before any change
	FullWidth  int                  `json:"full_width"`
	FullHeight int                  `json:"full_height"`
	Marks      *FilePictureMarkList `json:"marks"`
	// the file says where the picture was taken. It isn't in what is shared
	HasLocation bool `json:"has_location"`
	// Save makes a new file of this name beside it, since this kind can't be written. "" for the file itself
	SavesAs string `json:"saves_as"`
	// the shared code can't read this kind (HEIC): the app opens GetFile with the system's own reader and gives a PNG
	// file of it to PutPicture, or nothing where the system can't either. Nothing is drawn until then
	NeedsOpening bool `json:"needs_opening"`
	// rises when GetFile is another picture than before: a save, a merge, PutPicture
	FileRevision int64 `json:"file_revision"`
	// what to offer for marks: "#RRGGBB", and widths in pixels for this picture
	Colors *StringList `json:"colors"`
	Widths *IntList    `json:"widths"`
}

type FilePdfField struct {
	// for FillField
	Name string `json:"name"`
	// what the form calls it to a person, "" where it doesn't say
	Label  string `json:"label"`
	KindId string `json:"kind_id"`
	// from 0, and the place on the page in points from its top left, as the page is shown
	Page   int     `json:"page"`
	Left   float64 `json:"left"`
	Top    float64 `json:"top"`
	Right  float64 `json:"right"`
	Bottom float64 `json:"bottom"`
	// what stands in it. Of a check box and of one button of a radio group: OnValue when it is on
	Value      string      `json:"value"`
	OnValue    string      `json:"on_value"`
	Options    *StringList `json:"options"`
	IsLong     bool        `json:"is_long"`
	IsSecret   bool        `json:"is_secret"`
	IsRequired bool        `json:"is_required"`
	MaxLength  int         `json:"max_length"`
	CanEdit    bool        `json:"can_edit"`
	CanTypeAny bool        `json:"can_type_any"`
}

type FilePdfFieldList struct {
	exportedList[*FilePdfField]
}

func NewFilePdfFieldList() *FilePdfFieldList {
	return &FilePdfFieldList{exportedList: *newExportedList[*FilePdfField]()}
}

type FilePdfPage struct {
	// in points, as it is shown
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type FilePdfPageList struct {
	exportedList[*FilePdfPage]
}

func NewFilePdfPageList() *FilePdfPageList {
	return &FilePdfPageList{exportedList: *newExportedList[*FilePdfPage]()}
}

// A note or a drawing that the person put on a page and that isn't saved yet.
type FilePdfAdded struct {
	// for RemoveAdded
	Id     int64   `json:"id"`
	IsNote bool    `json:"is_note"`
	Text   string  `json:"text"`
	Page   int     `json:"page"`
	Left   float64 `json:"left"`
	Top    float64 `json:"top"`
	Right  float64 `json:"right"`
	Bottom float64 `json:"bottom"`
}

type FilePdfAddedList struct {
	exportedList[*FilePdfAdded]
}

func NewFilePdfAddedList() *FilePdfAddedList {
	return &FilePdfAddedList{exportedList: *newExportedList[*FilePdfAdded]()}
}

// Words that no standard font of a PDF file has. The app paints them black on nothing with its own fonts, from the top
// left, in a picture of Width by Height pixels, the letters Size pixels high.
type FileWords struct {
	Text   string `json:"text"`
	IsLong bool   `json:"is_long"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Size   int    `json:"size"`
}

// The platform draws the pages of GetFile, which has the person's changes in it: read it again when FileRevision rose.
type FilePdf struct {
	// what the form's own letters can't write, for the app to paint: a PNG file for PutWords. nil for nothing
	Words        *FileWords        `json:"words"`
	Pages        *FilePdfPageList  `json:"pages"`
	Fields       *FilePdfFieldList `json:"fields"`
	Added        *FilePdfAddedList `json:"added"`
	FileRevision int64             `json:"file_revision"`
	// what to offer for a drawing: "#RRGGBB", and widths in points
	Colors *StringList `json:"colors"`
	Widths *IntList    `json:"widths"`
}

// Where Find stands, for a file that isn't drawn as text. MatchCount is the view's.
type FileFound struct {
	// of a page: the row's id, and where it stands from 0; a cell of a table in it, or of a grid, -1 for none
	RowId    int64 `json:"row_id"`
	RowIndex int   `json:"row_index"`
	Row      int   `json:"row"`
	Column   int   `json:"column"`
	Start    int   `json:"start"`
	End      int   `json:"end"`
	// of a PDF file, -1 for none
	Page int `json:"page"`
	// rises with each step to a match
	Revision int64 `json:"revision"`
}

// The open file where it is more than plain text (FileEditorView.Document). Immutable.
type FileDocument struct {
	KindId  string `json:"kind_id"`
	ShowsId string `json:"shows_id"`
	// the file can be shown as text and in its own form: ShowSource
	CanShowSource bool `json:"can_show_source"`
	// rises when rows, cells, marks or fields are others than before
	Revision int64 `json:"revision"`
	// the one that ShowsId names; the others are nil
	Page    *FilePage    `json:"page"`
	Grid    *FileGrid    `json:"grid"`
	Picture *FilePicture `json:"picture"`
	Pdf     *FilePdf     `json:"pdf"`
	// why it can only be read: too_large, password, signed, damaged, form, picture; "" when it can be changed or for a
	// reason of FileEditorFile.ReadOnly
	ReadOnlyId string `json:"read_only_id"`
	// what stays in the file and isn't shown: charts, pivots, macros, comments, changes, conditional, validation,
	// drawings, headers, notes, fields, scripts, other
	KeptIds *StringList `json:"kept_ids"`
	// why the last action did nothing: kept, shape, value, too_large, name, letters, gone; "" for none
	RefusedId string `json:"refused_id"`
	// nil while nothing is looked for or found
	Found *FileFound `json:"found"`
	// the file's size
	ByteCount int64 `json:"byte_count"`
	// OpenElsewhere is offered; what became of it
	CanOpenElsewhere bool   `json:"can_open_elsewhere"`
	ElsewhereId      string `json:"elsewhere_id"`
	// the copy that another app opens, in the folder that the app gave to SetElsewhereFolder, for this app to hand over
	// once: "" for none, and a folder of its own each time
	ElsewherePath string `json:"elsewhere_path"`
	// the kind of file as systems name it, "application/pdf"
	MediaType string `json:"media_type"`
}

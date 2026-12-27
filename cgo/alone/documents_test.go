//go:build sidecar_alone

package alone

// documents_test.go -- a file that is more than text, as its person changes it in the app's page, grid and form.

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"slices"
	"strings"
	"testing"
)

// Waits for what the file's page, grid, picture or form shows.
func (self *editor) AwaitDocument(what string, is func(document Snapshot) bool) (shown Snapshot) {
	self.bot.app.t.Helper()
	self.await(what, func(file Snapshot, text string) bool {
		document, ok := file.at("document").(map[string]any)
		shown = document
		return ok && !file.Bool("busy") && is(shown)
	})
	return shown
}

// Presses what changes the document, and stops where the app says no.
func (self *editor) Act(method string, args ...any) {
	self.bot.app.t.Helper()
	self.page.Act(method, args...)
	if shown := self.AwaitDocument("the end of "+method, func(Snapshot) bool { return true }); shown.Text("refused_id") != "" {
		self.bot.app.t.Fatalf("%s doesn't %s in %s: %s", self.bot.app.Name, method, self.path, shown)
	}
}

// What a method of the page answers. ur.io's reads its lists as text.
func (self *editor) read(method string, pageMethod string, args ...any) []Snapshot {
	self.bot.app.t.Helper()
	list := []Snapshot{}
	if self.bot.app.Name == "browser" {
		text := ""
		self.page.Read(pageMethod, &text, args...)
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			self.bot.app.t.Fatalf("%s: %v", pageMethod, err)
		}
		return list
	}
	self.page.Read(method, &list, args...)
	return list
}

func (self *editor) Rows() []Snapshot { return self.read("GetPageRows", "ReadPageRows", 0, 100) }

// The row of the page with that text.
func (self *editor) Row(text string) (id int64) {
	self.bot.app.t.Helper()
	rows := self.Rows()
	for _, row := range rows {
		if row.Text("text") == text {
			return int64(row.Number("id"))
		}
	}
	self.bot.app.t.Fatalf("%s's page of %s has no row %q: %v", self.bot.app.Name, self.path, text, rows)
	return 0
}

// The text that a cell shows, "" for an empty one.
func (self *editor) Cell(row int, column int) string {
	self.bot.app.t.Helper()
	for _, line := range self.read("GetGridRows", "ReadGridRows", row, 1, column, 1) {
		for _, cell := range line.List("cells") {
			return cell.Text("text")
		}
	}
	return ""
}

// An office file whose bytes are all letters of ASCII, so that an agent's write can make one: its parts are stored as they
// are, and spaces after a part bring its sums there.
func plainPackage(t *testing.T, parts ...string) string {
	t.Helper()
	isPlain := func(value uint32) bool { return value&0x80808080 == 0 }
	out, directory := strings.Builder{}, strings.Builder{}
	count := 0
	put := func(name string, content string) {
		sum := uint32(0)
		held := ""
		for i := 0; ; i += 1 {
			if i == 1<<16 {
				t.Fatalf("%s has no plain form", name)
			}
			held = content + strings.Repeat(" ", i%128) + strings.NewReplacer("0", " ", "1", "\n").Replace(fmt.Sprintf("%b", i))
			sum = crc32.ChecksumIEEE([]byte(held))
			if isPlain(sum) && isPlain(uint32(len(held))) && isPlain(uint32(out.Len()+30+len(name)+len(held))) {
				break
			}
		}
		at := out.Len()
		common := binary.LittleEndian.AppendUint32([]byte{20, 0, 0, 0, 0, 0, 0, 0, 33, 0}, sum)
		common = binary.LittleEndian.AppendUint32(common, uint32(len(held)))
		common = binary.LittleEndian.AppendUint32(common, uint32(len(held)))
		common = append(common, byte(len(name)), 0, 0, 0)
		out.WriteString("PK\x03\x04" + string(common) + name + held)
		directory.WriteString("PK\x01\x02\x14\x00" + string(common) + strings.Repeat("\x00", 10) + string(binary.LittleEndian.AppendUint32(nil, uint32(at))) + name)
		count += 1
	}
	for i := 0; i < len(parts); i += 2 {
		put(parts[i], parts[i+1])
	}
	for i := 1; !isPlain(uint32(directory.Len())); i += 1 {
		put(fmt.Sprintf("docProps/%s.xml", strings.Repeat("a", 16)+strings.Repeat("b", i)), "<a/>")
	}
	start := out.Len()
	end := append([]byte{0, 0, 0, 0, byte(count), 0, byte(count), 0}, binary.LittleEndian.AppendUint32(nil, uint32(directory.Len()))...)
	end = append(binary.LittleEndian.AppendUint32(end, uint32(start)), 0, 0)
	made := out.String() + directory.String() + "PK\x05\x06" + string(end)
	if strings.ContainsFunc(made, func(one rune) bool { return one >= 0x80 }) {
		t.Fatal("the package isn't plain")
	}
	return made
}

const packageRelations = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`

func packageTypes(overrides string) string {
	return `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/>` + overrides + `</Types>`
}

// A workbook with what two things cost, and their sum.
func plainWorkbook(t *testing.T) string {
	const main = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	return plainPackage(t,
		"[Content_Types].xml", packageTypes(`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`),
		"_rels/.rels", packageRelations+`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"xl/workbook.xml", `<workbook xmlns="`+main+`" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Trip" sheetId="1" r:id="rId1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels", packageRelations+`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml", `<worksheet xmlns="`+main+`"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Train</t></is></c><c r="B1"><v>200</v></c></row><row r="2"><c r="A2" t="inlineStr"><is><t>Boots</t></is></c><c r="B2"><v>80</v></c></row><row r="3"><c r="B3"><f>SUM(B1:B2)</f><v>280</v></c></row></sheetData></worksheet>`)
}

func plainDocument(t *testing.T, paragraphs ...string) string {
	body := strings.Builder{}
	for _, text := range paragraphs {
		body.WriteString(`<w:p><w:r><w:t xml:space="preserve">` + text + `</w:t></w:r></w:p>`)
	}
	return plainPackage(t,
		"[Content_Types].xml", packageTypes(`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`),
		"_rels/.rels", packageRelations+`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml", `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`+body.String()+`<w:sectPr/></w:body></w:document>`)
}

// A PDF file of one page that asks for a name.
func plainForm() string {
	objects := []string{
		"<</Type/Catalog/Pages 2 0 R/AcroForm<</Fields[4 0 R]/DA(/Helv 0 Tf 0 g)/DR<</Font<</Helv 5 0 R>>>>>>>>",
		"<</Type/Pages/Kids[3 0 R]/Count 1>>",
		"<</Type/Page/Parent 2 0 R/MediaBox[0 0 200 300]/Annots[4 0 R]>>",
		"<</Type/Annot/Subtype/Widget/FT/Tx/T(guest)/TU(Your name)/Rect[20 200 180 220]/P 3 0 R/DA(/Helv 10 Tf 0 g)>>",
		"<</Type/Font/Subtype/Type1/BaseFont/Helvetica>>",
	}
	out := strings.Builder{}
	out.WriteString("%PDF-1.7\n")
	places := []int{}
	for i, one := range objects {
		places = append(places, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, one)
	}
	start := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, one := range places {
		fmt.Fprintf(&out, "%010d 00000 n \n", one)
	}
	fmt.Fprintf(&out, "trailer\n<</Size %d/Root 1 0 R>>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, start)
	return out.String()
}

// The agent makes the files, name after name with what is in it, and its person sees that it did.
func (self *bot) MakesFiles(files ...string) {
	self.app.t.Helper()
	calls, names := []call{}, []string{}
	for i := 0; i < len(files); i += 2 {
		calls, names = append(calls, write(files[i], files[i+1])...), append(names, files[i])
	}
	done := "These are there: " + strings.Join(names, ", ")
	self.Script(turn{After: "say", Calls: calls}, turn{After: "result", Text: done})
	self.Say("Make " + strings.Join(names, " and ") + ".")
	self.AwaitReply(done)
	self.AwaitIdle()
}

// The agent reads the file and finds every one of has in it.
func (self *bot) FindsIn(path string, has ...string) {
	self.app.t.Helper()
	done := path + " is as you say."
	self.Script(turn{After: "say", Has: "Read " + path, Calls: readFile(path)}, turn{After: "result", Text: done})
	self.Say("Read " + path)
	self.AwaitReply(done)
	self.AwaitIdle()
	asks := self.AwaitScriptEnd().Asks
	last := asks[len(asks)-1].Text
	if missing := slices.DeleteFunc(slices.Clone(has), func(one string) bool { return strings.Contains(last, one) }); len(missing) > 0 {
		self.app.t.Fatalf("%s's agent doesn't find %q in %s, which is %q", self.app.Name, missing, path, last)
	}
}

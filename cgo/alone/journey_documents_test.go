//go:build sidecar_alone

package alone

// journey_documents_test.go -- a person changes files that are more than text in the app itself: a Markdown page, a
// workbook, a document and a form. Their agent changes the same files with the same package, and each sees what the other
// did (DESIGN-UI T43 to T45, decision 1593).

import "testing"

// T44: a page is written on as a page, and the file stays the text that it is: only what the person changed is another.
// In ur, whose terminal draws no page, they type in the text.
func TestJourneyWritesOnAPage(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		const before = "# Trip\n\n* [ ] book the train\n* [ ] find the boots\n\nWe go on *Monday*.\n"
		bot.MakesFiles("trip.md", before)
		file := bot.OpenFile("trip.md")
		if app.ur != nil {
			file.AwaitText("We go on *Monday*.")
			file.Type("Our ")
			file.Save("saved")
			file.Close()
			bot.FindsIn("trip.md", "Our # Trip", "We go on *Monday*.")
			return
		}
		file.AwaitDocument("the page of trip.md", func(document Snapshot) bool {
			return document.Text("shows_id") == "page" && document.Number("page.row_count") == 4
		})
		file.Act("CheckRow", file.Row("book the train"), true)
		title := file.Row("Trip")
		file.Act("EditRow", title, 4, 4, " to the lake")
		// over the end of a row: one act, and one step back
		file.Act("EditRows", file.Row("find the boots"), 4, file.Row("We go on Monday."), 9, "")
		file.Row("findMonday.")
		file.page.Act("History", false)
		file.Act("EditRow", file.Row("find the boots"), 9, 14, "map")
		file.AwaitText("# Trip to the lake\n\n* [x] book the train\n* [ ] find the map\n\nWe go on *Monday*.\n")
		file.Save("saved")
		file.Close()
		bot.FindsIn("trip.md", "# Trip to the lake", "* [x] book the train", "* [ ] find the map", "We go on *Monday*.")
	})
}

// T44: a number is changed in a workbook and the sum follows. The agent sees both, and changes a cell in its turn. In ur
// the agent makes the change that the person asks for, and `ur open` shows the workbook's lines.
func TestJourneyChangesAWorkbook(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.MakesFiles("costs.xlsx", plainWorkbook(t))
		if app.ur == nil {
			file := bot.OpenFile("costs.xlsx")
			file.AwaitDocument("the grid of costs.xlsx", func(document Snapshot) bool {
				return document.Text("shows_id") == "grid" && len(document.List("grid.sheets")) == 1
			})
			file.Act("SetCell", 1, 1, "120")
			if sum := file.Cell(2, 1); sum != "320" {
				t.Fatalf("%s's sum is %q", app.Name, sum)
			}
			file.Save("saved")
			file.Close()
			bot.FindsIn("costs.xlsx", "# Trip", "Boots\t120", "→ 320")
		}
		old := "Train\t200"
		bot.Script(
			turn{After: "say", Has: "The train is 150", Calls: []call{{Name: "edit", Arguments: map[string]any{"path": "costs.xlsx",
				"edits": []any{map[string]any{"oldText": old, "newText": "Train\t150"}}}}}},
			turn{After: "result", Text: "The train costs 150 now."},
		)
		bot.Say("The train is 150.")
		bot.AwaitReply("The train costs 150 now.")
		bot.AwaitIdle()
		file := bot.OpenFile("costs.xlsx")
		if app.ur != nil {
			file.AwaitText("Train")
			file.Close()
			bot.FindsIn("costs.xlsx", "Train\t150", "→ 230")
			return
		}
		file.AwaitDocument("the workbook after the agent", func(document Snapshot) bool { return document.Text("shows_id") == "grid" })
		if train, sum := file.Cell(0, 1), file.Cell(2, 1); train != "150" || sum != "270" {
			t.Fatalf("%s shows %q and the sum %q", app.Name, train, sum)
		}
		file.Close()
	})
}

// T44: a word in a document and a field of a form. In ur the agent changes
// both for its person.
func TestJourneyWritesInADocumentAndAForm(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		bot := app.StartBot()
		bot.MakesFiles("letter.docx", plainDocument(t, "Dear Kim", "We come on Monday."), "guest.pdf", plainForm())
		if app.ur != nil {
			edit := func(path string, oldText string, newText string) call {
				return call{Name: "edit", Arguments: map[string]any{"path": path, "edits": []any{map[string]any{"oldText": oldText, "newText": newText}}}}
			}
			bot.Script(turn{After: "say", Has: "Sunday", Calls: []call{edit("letter.docx", "Monday", "Sunday"), edit("guest.pdf", "guest (Your name): ", "guest (Your name): Sam")}},
				turn{After: "result", Text: "Both are changed."})
			bot.Say("Write Sunday, and my name is Sam.")
			bot.AwaitReply("Both are changed.")
			bot.AwaitIdle()
		} else {
			letter := bot.OpenFile("letter.docx")
			letter.AwaitDocument("the letter", func(document Snapshot) bool { return document.Number("page.row_count") == 2 })
			letter.Act("EditRow", letter.Row("We come on Monday."), 11, 17, "Sunday")
			letter.Save("saved")
			letter.Close()
			form := bot.OpenFile("guest.pdf")
			shown := form.AwaitDocument("the form", func(document Snapshot) bool { return len(document.List("pdf.fields")) == 1 })
			if label := shown.List("pdf.fields")[0].Text("label"); label != "Your name" {
				t.Fatalf("%s asks for %q", app.Name, label)
			}
			form.Act("FillField", "guest", "Sam")
			form.Save("saved")
			form.Close()
		}
		bot.FindsIn("letter.docx", "Dear Kim", "We come on Sunday.")
		bot.FindsIn("guest.pdf", "Your name", "Sam")
	})
}

//go:build sidecar_alone

package alone

// journey_feedback_test.go -- the feedback form, which is also the way to support while there is no conversation (DESIGN-UI.md
// S2, "At launch device logs go through the feedback form"), and what of it arrives at our server.
//
// ur has no form: its words and its log go with `ur support send` (DESIGN-COMPUTE.md 28.6), and without support it writes
// its log to a file for the person to send (`ur support export`).

import (
	"os"
	"path/filepath"
	"testing"
)

func TestJourneySendsFeedback(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) { journeyFeedback(t, app, false) })
}

func TestJourneySendsFeedbackWithLogs(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) { journeyFeedback(t, app, true) })
}

func journeyFeedback(t *testing.T, app *App, logs bool) {
	t.Parallel()
	app.SignUp()
	words := "The list of categories stays empty " + app.NetworkId
	if app.Name == "ur" {
		app.SetUp()
		app.readSupportNotice(nil)
		args := []string{"support", "send", words}
		if logs {
			args = append(args, "--logs")
		}
		app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, args...)
		app.world.awaitSupport(t, words, func(entries []supportEntry) bool {
			return len(entries) == 1 && (0 < entries[0].fileByteCount()) == logs
		})
		return
	}
	sent := app.sendFeedback(words, 4, logs)
	if logs && sent.Logs != "uploaded" {
		t.Errorf("%s uploads no logs: %q", app.Name, sent.Logs)
	}
	rows := app.world.feedback(t, app.NetworkId)
	if len(rows) != 1 || rows[0].Id != sent.Id || rows[0].Text != words || rows[0].Stars != 4 || (0 < rows[0].LogByteCount) != logs {
		t.Fatalf("our server has %+v of %s's feedback %+v", rows, app.Name, sent)
	}
}

// Support's own form, for somebody whose Sidecar doesn't start: nothing goes before Send, and what went is the text on the
// screen with the line that the page shows under it.
func TestJourneyWritesWithTheSupportForm(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		words := "Burner doesn't open here " + app.NetworkId
		if app.Name == "ur" {
			app.SetUp()
			path := filepath.Join(app.directory, "log.zip")
			app.Ur("support", "export", "--out="+path)
			if file, err := os.Stat(path); err != nil || file.Size() == 0 {
				t.Fatalf("ur writes no log for support: %v", err)
			}
			return
		}
		page := app.Open("SidecarSupportForm", "1.2.3")
		page.Act("SetDraft", words)
		shown := page.Await("Send", func(page Snapshot) bool { return page.Bool("can_send") })
		if rows := app.world.feedback(t, app.NetworkId); len(rows) != 0 {
			t.Fatalf("%s sent %+v before Send", app.Name, rows)
		}
		page.Act("Send")
		page.Await("the message to be sent", func(page Snapshot) bool { return page.Text("state_id") == "sent" })
		page.Close()
		rows := app.world.feedback(t, app.NetworkId)
		if len(rows) != 1 || rows[0].Text != words+"\n\n"+shown.Text("attached") {
			t.Fatalf("our server has %+v, and %s showed %q", rows, app.Name, shown.Text("attached"))
		}
	})
}

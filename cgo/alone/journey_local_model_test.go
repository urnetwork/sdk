//go:build sidecar_alone

package alone

// journey_local_model_test.go -- a model on the device itself.

import (
	"testing"
)

// T4, T68 and MODEL-1, MODEL-2: a person without a plan downloads a model and talks with it on their own device. Nobody else is
// asked, the model is there after a restart, and it goes when they say so. ur.io says that a browser runs none.
func TestJourneyUsesAModelOnThisDevice(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.SetUpWithCode()
		app.AwaitOnline()
		if app.kind == "browser" {
			picker := app.openLocalModels()
			defer picker.Close()
			page := picker.Await("why a browser has no model of its own", func(page Snapshot) bool {
				return page.Text("read.state") == "content" && page.Text("local_none_id") != ""
			})
			if id := page.Text("local_none_id"); id != "unsupported" {
				t.Fatalf("%s says %q of models on this device: %s", app.Name, id, page)
			}
			for _, row := range page.List("rows") {
				if row.Bool("local") {
					t.Fatalf("%s offers a model on the device: %s", app.Name, row)
				}
			}
			return
		}
		app.DownloadLocalModel()
		bot := app.NewBot(localModel)
		question, answer := app.localQuestion(0)
		bot.Say(question)
		bot.AwaitReply(answer)
		bot.AwaitIdle()

		bot.Close()
		app.Restart()
		app.AwaitOnline()
		bot.Reopen()
		question, answer = app.localQuestion(1)
		bot.Say(question)
		bot.AwaitReply(answer)
		bot.AwaitIdle()
		if heard := bot.Heard(); len(heard.Asks)+len(heard.Beside) != 0 {
			t.Fatalf("%s told somebody else what was said to the model on this device: %+v", app.Name, heard)
		}
		bot.Close()
		app.RemoveLocalModel()
	})
}

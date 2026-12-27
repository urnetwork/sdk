//go:build sidecar_alone

package alone

// journey_tuning_test.go -- a model is tuned on the person's own balance (DESIGN-THIRD-PASS.md entry 4): the estimate and the
// no, the start, Stop, Go on, and the app's end in the middle of it. What the model says is written down
// (world_tuning_test.go).
//
// Nothing here ends with better settings, so Use these settings and Go back are no part of it: the model would have to
// solve the release's tasks, and more cheaply with one of the settings than with the others.

import (
	"strings"
	"testing"
	"time"
)

func TestJourneyTunesAModel(t *testing.T) {
	t.Parallel()
	forEachApp(t, func(t *testing.T, app *App) {
		t.Parallel()
		app.SignUp()
		app.Pay(Pro)
		app.SetUp()
		app.world.credit(t, app.NetworkId, 50*usd)
		app.AcceptTiers()
		app.world.scriptTuning(t, 40)
		if app.Name == "ur" {
			journeyTuneWithUr(t, app)
			return
		}
		list := app.openToRead("Tuning")
		model := ""
		rows := list.Await("the model among those that can be tuned", func(list Snapshot) bool {
			for _, row := range list.List("rows") {
				if strings.Contains(row.Text("name")+" "+row.Text("full_name"), privateModel) {
					model = row.Text("key")
				}
			}
			return model != ""
		})
		list.Close()
		if !rows.Bool("runs_here") {
			t.Fatalf("%s runs no tuning, and its person has no other device: %s", app.Name, rows)
		}
		open := func() *View {
			if app.Name == "browser" {
				// the page names the device too, "" for its own
				return app.openToRead("ModelTuning", "", model)
			}
			return app.openToRead("ModelTuning", model)
		}
		page := open()
		start := func() Snapshot {
			page.Await("Start", func(page Snapshot) bool { return page.Bool("can_open_start") })
			page.Act("OpenStart")
			return page.Await("the estimate", func(page Snapshot) bool { return page.Bool("start.can_start") })
		}
		if shown := start(); !shown.Bool("start.charged") || shown.Number("start.most_nano_usd") <= 0 || shown.Text("start.limit_text") == "" {
			t.Fatalf("%s doesn't say what the tuning costs at most: %s", app.Name, shown)
		}
		page.Act("CloseStart")
		if shown := page.Await("no form", func(page Snapshot) bool { return page.Text("start.limit_text") == "" }); shown.Text("state") != "ready" || shown.Text("tuning_id") != "" {
			t.Fatalf("%s started a tuning without a yes: %s", app.Name, shown)
		}
		page.Act("Begin", start().Text("start.limit_text"))
		running := page.Await("the first run", func(page Snapshot) bool { return page.Text("state") == "running" && 0 < page.Number("progress.runs") })
		id := running.Text("tuning_id")
		page.Act("StopTuning", id)
		paused := page.Await("the pause", func(page Snapshot) bool { return page.Text("state") == "paused" })
		if paused.Text("pause_id") != "stopped" || paused.Number("progress.used") <= 0 {
			t.Fatalf("%s paused with %s", app.Name, paused)
		}
		page.Close()
		app.Restart()
		app.AwaitOnline()
		page = open()
		page.Await("the same pause", func(page Snapshot) bool {
			return page.Text("state") == "paused" && page.Text("tuning_id") == id && page.Number("progress.runs") == paused.Number("progress.runs")
		})
		page.Act("GoOn", id, "")
		page.Await("more runs", func(page Snapshot) bool {
			return page.Text("state") == "running" && paused.Number("progress.runs") < page.Number("progress.runs")
		})
		app.Crash()
		app.AwaitOnline()
		page = open()
		after := page.Await("the tuning after the crash", func(page Snapshot) bool {
			return page.Text("tuning_id") == id && page.Text("state") == "paused" && page.Bool("can_go_on")
		})
		if after.Text("pause_id") != "restarted" || after.Number("progress.runs") <= paused.Number("progress.runs") {
			t.Fatalf("%s lost what the tuning had: %s", app.Name, after)
		}
		page.Close()
	})
}

func journeyTuneWithUr(t *testing.T, app *App) {
	// a line of the list begins with the name that the other commands take
	shown, model := app.Ur("tune", "models"), ""
	for _, line := range strings.Split(shown, "\n") {
		if name, _, _ := strings.Cut(line, "  "); strings.Contains(name, privateModel) {
			model = name
		}
	}
	if model == "" || strings.Contains(shown, model+"  can't be tuned") {
		t.Fatalf("ur can't tune the model: %s", shown)
	}
	app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "n"}}, "tune", model)
	if shown := app.Ur("tune", "status"); !strings.Contains(shown, "No tunings on this computer.") {
		t.Fatalf("ur started a tuning on a no: %s", shown)
	}
	app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "tune", model)
	id := ""
	await := func(what string, is func(shown string) bool) {
		t.Helper()
		shown := ""
		for end := time.Now().Add(waitTimeout); time.Now().Before(end); time.Sleep(time.Second) {
			if shown = app.Ur("tune", "status"); is(shown) {
				return
			}
		}
		t.Fatalf("ur waited for %s: %s", what, shown)
	}
	await("the first run", func(shown string) bool {
		for _, line := range strings.Split(shown, "\n") {
			if first, rest, found := strings.Cut(line, "  "); found && strings.Contains(rest, privateModel) {
				id = first
			}
		}
		return strings.Contains(shown, "Running.") && !strings.Contains(shown, "Running. 0 runs done")
	})
	app.Ur("tune", "stop", id)
	await("the pause", func(shown string) bool { return strings.Contains(shown, "Go on with ur tune go "+id) })
	app.Restart()
	app.AwaitOnline()
	await("the same pause", func(shown string) bool { return strings.Contains(shown, "Go on with ur tune go "+id) })
	app.UrAnswering([]typed{{prompt: "[y/N] ", answer: "y"}}, "tune", "go", id)
	await("more runs", func(shown string) bool { return strings.Contains(shown, "Running.") })
	app.Crash()
	app.AwaitOnline()
	await("the pause after the crash", func(shown string) bool { return strings.Contains(shown, "Go on with ur tune go "+id) })
}

//go:build !ios_extension && !js

package sdk

// sidecar_page_vectors_test.go -- a windowed list's answers to a holder, step by step, for the holders that are not Go:
// ur.io's page lays them over what it holds (mmm's ur.io/react, tests/sidecar/app-snapshot.test.mjs, whose copy of the
// file is this one). Beside it, what ur.io's page gets of the two controllers that its Account and sidebar draw, for the
// tests and the captures of that page. -update-app-goldens writes the files again after a change of the answers.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/urnetwork/connect"
)

// One read of a holder: GetSnapshotSince(From)'s answer, and the rows and texts the list then holds.
type sidecarPageVector struct {
	Step   string            `json:"step"`
	From   int64             `json:"from"`
	Answer json.RawMessage   `json:"answer"`
	Rows   json.RawMessage   `json:"rows"`
	Texts  map[string]string `json:"texts"`
}

func TestSidecarPageListVectors(t *testing.T) {
	vectors := []sidecarPageVector{}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newSidecarCountingTestSource(12)
		view := newSidecarTestListView(t, ownerCtx, source, sidecarTestListSettings(6, 3), false)
		// the test is the one holder, which a controller keeps its edits for, and reads once after each step
		view.app.since = func(version int64) *sidecarTestListSnapshot {
			return &sidecarTestListSnapshot{Version: max(version, 1)}
		}
		view.app.apply = nil
		view.app.keepNone = true
		var held int64
		read := func(step string, from int64) {
			answer := view.snapshotSince(from)
			held = answer.Version
			texts := map[string]string{}
			rows := &sidecarTestRowList{}
			state, _, _ := view.since(0)
			for _, row := range state.window.rows {
				rows.Add(row)
				if text := row.text.from(0); text != "" {
					texts[row.Key] = text
				}
			}
			vectors = append(vectors, sidecarPageVector{Step: step, From: from, Answer: json.RawMessage(sidecarTestJson(t, answer)),
				Rows: json.RawMessage(sidecarTestJson(t, rows)), Texts: texts})
		}
		do := func(step string, action func()) {
			view.act(action)
			read(step, held)
		}
		read("before the first read", 0)
		view.Start()
		sidecarViewSettle()
		read("open", held)
		do("one page older", view.list.loadOlder)
		do("older, past the limit", view.list.loadOlder)
		do("newer again", view.list.loadNewer)
		do("to the newest", view.list.openNewest)
		do("a row grows", func() { view.list.appendText("row-00000011", 4, " and more, é世") })
		do("and again", func() { view.list.appendText("row-00000011", 4+len(" and more, é世"), " 界") })
		do("a text is replaced", func() { view.list.setText("row-00000011", "other") })
		do("a row changes, one goes, one comes", func() {
			row := *view.list.row("row-00000010")
			row.Value = 1000
			view.list.put(&row, &sidecarTestRow{Key: "row-00000012", Place: 12, Value: 12, text: sidecarTextOf("new")})
			view.list.remove("row-00000009")
		})
		read("everything again", 0)
		view.Close()
	})
	checkAppGolden(t, "a windowed list", filepath.Join("testdata", "app", "views", "list_steps.json"), sidecarTestJson(t, vectors))
}

// The shell and Account's rows on ur.io/app, whose sdk attaches no Sidecar.
func TestSidecarPageShellVectors(t *testing.T) {
	vectors := map[string]json.RawMessage{}
	testShell(t, 1, func(t *testing.T, vc *SidecarShellViewController, source *testShellSource) {
		vc.Start()
		source.answer(t, false, nil)
		vectors["shell_closed"] = json.RawMessage(sidecarTestJson(t, vc.GetSnapshot()))
		vc.RefreshAvailability()
		source.answer(t, true, nil)
		vectors["shell_open"] = json.RawMessage(sidecarTestJson(t, vc.GetSnapshot()))
	})
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := newTestAccountRowsSource()
		hold := make(chan struct{})
		source.set(func() { source.hold, source.placed = hold, 173 })
		view := newSidecarAccountRowsViewController(ownerCtx, SidecarAccountAppWeb, source, &testAccountRowsMember{}, defaultSidecarAccountRowsSettings())
		read := func(name string) {
			sidecarViewSettle()
			vectors[name] = json.RawMessage(sidecarTestJson(t, view.GetSnapshot()))
		}
		view.Start()
		read("account_loading")
		close(hold)
		read("account")
		connect.AssertEqual(t, view.GetSnapshot().Rows.Get(1).Count, int64(173))
		view.SetBeta(true)
		read("account_beta")
		view.Close()
	})
	checkAppGolden(t, "the shell and Account's rows", filepath.Join("testdata", "app", "views", "web_shell.json"), sidecarTestJson(t, vectors))
}

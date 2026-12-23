//go:build !ios_extension && !js

package sdk

// sidecar_page_vectors_test.go -- a windowed list's answers to a holder, step by step, for the holders that are not Go:
// ur.io's page lays them over what it holds (mmm's ur.io/react, tests/sidecar/app-snapshot.test.mjs, whose copy of the
// file is this one). -update-app-goldens writes the file again after a change of the list's answers.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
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

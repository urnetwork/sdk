//go:build !ios_extension && !js

package sdk

// sidecar_session_thread_vectors_test.go -- a thread's answers to a holder, step by step, for the apps that are not Go to
// replay: ur.io's page lays them over what it holds (web tests, whose copy of the file is this one). The run is made up.
// -update-app-goldens writes the file again after a change of the answers.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestSidecarThreadVectors(t *testing.T) {
	vectors := []sidecarPageVector{}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		thread := newSidecarTestThread(t)
		thread.before(sidecarTestThreadRunId, 30)
		settings, listSettings := defaultSidecarThreadSettings(), defaultSidecarThreadListSettings()
		settings.RecordNodeCount = 6
		listSettings.RowLimit, listSettings.PageRowCount = 16, 8
		view := newSidecarSessionThreadViewController(ownerCtx, sidecarTestThreadSource{thread}, sidecarTestThreadAgentId, "",
			settings, defaultSidecarViewSettings(), listSettings, nil)
		var held int64
		// what the one holder has after each answer. Nothing changes between the two reads
		read := func(step string, from int64) {
			t.Helper()
			sidecarViewSettle()
			answer := view.GetSnapshotSince(from)
			held = answer.Version
			whole := view.GetSnapshotSince(0)
			texts := map[string]string{}
			for _, edit := range whole.Texts.getAll() {
				texts[edit.Key] = edit.Text
			}
			vectors = append(vectors, sidecarPageVector{Step: step, From: from, Answer: json.RawMessage(sidecarTestJson(t, answer)),
				Rows: json.RawMessage(sidecarTestJson(t, whole.Rows)), Texts: texts})
		}
		read("before it is started", 0)
		view.Start()
		read("open", held)
		thread.turn()
		thread.say("What does the log say?")
		thread.begin()
		thread.write("Let me ")
		read("an answer begins", held)
		thread.write("look, é世")
		read("it grows", held)
		thread.finish("Let me look, é世界.", "look")
		thread.emit(sidecarTestJsonObject{"type": "usage", "model": "model-a", "chargeNanoUsd": 1200, "runNanoUsd": 1200},
			sidecarTestJsonObject{"type": "tool_execution_start", "toolCallId": "look", "toolName": "read", "args": sidecarTestJsonObject{"path": "log.txt"}})
		read("it ends, and a call runs", held)
		thread.emit(sidecarTestJsonObject{"type": "tool_execution_update", "toolCallId": "look", "toolName": "read",
			"partialResult": sidecarTestJsonObject{"content": []sidecarTestJsonObject{sidecarTestTextBlock("line 1\n")}}})
		read("output comes", held)
		thread.emit(sidecarTestJsonObject{"type": "tool_execution_end", "toolCallId": "look", "toolName": "read",
			"result": sidecarTestJsonObject{"content": []sidecarTestJsonObject{sidecarTestTextBlock("line 1\nline 2\n")}}, "durationMs": 12})
		thread.result("look", "line 1\nline 2\n", 0)
		read("the call ends", held)
		thread.emit(sidecarTestJsonObject{"type": "approval_pending", "approvalId": "approval-1", "kind": "send", "text": "Send the log to support.", "evidence": []string{"device"}, "tainted": true})
		read("an approval waits", held)
		thread.emit(sidecarTestJsonObject{"type": "approval_resolved", "approvalId": "approval-1", "state": "approved"})
		read("it is approved", held)
		view.SetAtNewest(false)
		view.LoadOlder()
		read("older", held)
		view.LoadOlder()
		read("older, and the newest rows make room", held)
		thread.begin()
		thread.write("Sent.")
		read("text comes while it is not in sight", held)
		view.GoToNewest()
		read("to the newest", held)
		thread.finish("Sent.")
		thread.settle()
		read("the run stops", held)
		read("everything again", 0)
		view.Close()
	})
	checkAppGolden(t, "a session's thread", filepath.Join("testdata", "app", "views", "session_thread_steps.json"), sidecarTestJson(t, vectors))
}

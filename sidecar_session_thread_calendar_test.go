//go:build !ios_extension && !js

package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The row of a call as the harness tells it, with the core's own result.
func testThreadCalendarRow(t *testing.T, toolName string, isError bool, details any) *SidecarThreadToolView {
	t.Helper()
	data, err := json.Marshal(details)
	if err != nil {
		t.Fatal(err)
	}
	failed := "false"
	if isError {
		failed = "true"
	}
	live := foldSidecarThread(
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"`+toolName+`","args":{"events":[]}}`,
		`{"type":"tool_execution_end","toolCallId":"c1","toolName":"`+toolName+`","result":{"content":[],"details":`+string(data)+`},"isError":`+failed+`}`,
	)
	return sidecarThreadRowsOf(live, SidecarThreadTool)[0].Tool
}

// Where no linked calendar takes changes, the row says that nothing was added and what
// the agent proposed.
func TestSidecarThreadSaysWhatNoCalendarTook(t *testing.T) {
	for _, code := range []sidecar.CalendarErrorCode{sidecar.CalendarCodeNoLink, sidecar.CalendarCodeReadOnlyLink} {
		tool := testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, &sidecar.CalendarWriteResult{
			Kind: "calendar_write", Tool: sidecar.CalendarToolAdd,
			Events: []*sidecar.CalendarEventAnswer{
				{Index: 0, State: sidecar.CalendarStateFailed, Code: code},
				{Index: 1, State: sidecar.CalendarStateFailed, Code: code},
				{Index: 2, State: sidecar.CalendarStateFailed, Code: code},
			},
			// the second had a date that is none, and so is no proposal
			Proposals: []*sidecar.CalendarProposal{{Index: 0, Title: "Planning", Start: "2027-03-22T09:00:00Z"}, {Index: 2, Title: "Holiday", Start: "2027-04-01", AllDay: true}},
		})
		if tool.CalendarNotAdded == nil {
			t.Fatalf("%s: the row doesn't say that nothing was added", code)
		}
		connect.AssertEqual(t, 3, tool.CalendarNotAdded.Count)
		connect.AssertEqual(t, []string{"Planning", "Holiday"}, tool.CalendarNotAdded.Titles.getAll())
	}
}

// Every other call says nothing of it: one that added its events, one that waits or whose
// answer was lost, an older ur's, a failed one, and another tool's that has the same words.
func TestSidecarThreadSaysNotAddedOfNoOtherCall(t *testing.T) {
	result := func(state string, code sidecar.CalendarErrorCode) *sidecar.CalendarWriteResult {
		return &sidecar.CalendarWriteResult{
			Kind: "calendar_write", Tool: sidecar.CalendarToolAdd, Events: []*sidecar.CalendarEventAnswer{{State: state, Code: code}},
			Proposals: []*sidecar.CalendarProposal{{Title: "Planning"}},
		}
	}
	none := result(sidecar.CalendarStateFailed, sidecar.CalendarCodeNoLink)
	for name, tool := range map[string]*SidecarThreadToolView{
		"added":     testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, result(sidecar.CalendarStateAdded, "")),
		"pending":   testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, result(sidecar.CalendarStatePending, "")),
		"uncertain": testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, result(sidecar.CalendarStateUncertain, sidecar.CalendarCodeUncertain)),
		"other":     testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, result(sidecar.CalendarStateFailed, sidecar.CalendarCodeConflict)),
		"older":     testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, map[string]any{"kind": "calendar_write"}),
		"strange":   testThreadCalendarRow(t, sidecar.CalendarToolAdd, false, map[string]any{"kind": "calendar_write", "events": 3}),
		"failed":    testThreadCalendarRow(t, sidecar.CalendarToolAdd, true, none),
		"bash":      testThreadCalendarRow(t, "bash", false, none),
	} {
		if tool.CalendarNotAdded != nil {
			t.Errorf("%s: the row says that %d events weren't added", name, tool.CalendarNotAdded.Count)
		}
	}
}

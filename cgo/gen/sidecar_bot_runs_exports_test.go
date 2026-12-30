package main

import (
	"strings"
	"testing"
)

// The controllers of the Bot's runs, sessions and agents cross the C ABI as handles with every action, and their
// snapshots as json.
func TestSidecarBotRunsBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	exported, _ := testingCoverageReport(t)
	for name, methods := range map[string][]string{
		"SidecarSessionsViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince", "Retry", "LoadOlder",
			"LoadNewer", "SetAtNewest", "SetDays", "SetCurrentAgent", "SetDevice", "SetQuery", "Search", "Choose",
			"OpenRun", "OpenTaken", "ChooseModel", "ConfirmSwitch", "DismissSwitch", "SendToJoined", "LeaveJoined",
			"LoadOlderJoined", "LoadNewerJoined", "SetAtNewestJoined",
		},
		"SidecarHarnessesViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince", "Retry", "LoadOlder",
			"LoadNewer", "SetAtNewest", "Search", "ReviewKey", "DecideKey",
		},
		"SidecarRunDeadlineViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "SetAgent", "Retry", "Extend", "SetDue",
			"RemoveDue", "StopRun", "Review", "MoveStep", "MoveBack",
		},
		"SidecarRunQuestionsViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "SetAgent", "Retry", "Choose", "SetOther",
			"Send", "SendRecommended",
		},
		"SidecarRunRequestsViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "SetAgent", "Retry", "Choose", "Confirm",
			"SetText", "SendText", "Cancel", "ReadDisclosure", "Acknowledge", "SetAlwaysWait",
		},
		"SidecarSettingsToConfirmViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "Retry", "Choose", "Confirm",
		},
		"SidecarAgentsFeedViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince", "Retry", "LoadOlder",
			"LoadNewer", "SetAtNewest", "LoadMoreAgents", "LoadPreviousAgents", "SetAgentsAtStart", "SetShowAll",
			"SetHost", "SetQuery", "OpenItem", "CloseItem", "SetDraft", "ChooseMention", "MessageAgent", "Send",
			"DismissSendOutcome",
		},
		"SidecarAgentViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "Retry", "OpenThread", "CloseThread", "End", "SetSkillLibraryOn",
		},
		"SidecarLeftOpenViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince", "Retry", "LoadOlder",
			"LoadNewer", "SetAtNewest", "SetLooking", "Search", "OpenItem", "OpenProblem", "OpenWork", "Back",
			"Finish", "FinishRecommended", "Drop", "Restore", "FinishAll", "DropAll", "RetryReview",
			"LoadOlderOfReview", "LoadNewerOfReview", "SetAtNewestOfReview", "SearchReview", "SetPractice",
			"SetAlways", "SetClosePull", "SetAnswer", "Choose", "SetOther", "ReviewAnswer", "Confirm",
		},
		"SidecarAttachedRunsViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince", "Retry", "LoadOlder",
			"LoadNewer", "SetAtNewest", "Search", "OpenRun", "CloseRun", "Answer", "Steer", "SwitchTo", "StopRun",
			"Send", "CancelSend", "SearchSessions", "ChooseSession", "Resend",
		},
		"SidecarAgentInstructionsViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince", "Retry", "SetDraft", "RestoreDraft",
			"DiscardDraft", "Save",
		},
		"SidecarAgentApprovalsViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "SetAgent", "Retry", "Decide",
		},
		"SidecarBotRunViewController": {
			"Start", "Stop", "Close", "AddListener", "GetSnapshot", "SetForeground", "Retry", "SetAgent", "SetTask", "SetFallback",
			"SetSingleAttempt", "SetDraft", "Send", "Queue", "DismissNotice", "StopTurn", "RunCommand", "ScreenOpened", "ChooseModel",
			"ChooseLocalModel", "ConfirmModel", "CancelModel", "OpenCompact", "CloseCompact", "Compact", "FirstPassTold",
		},
	} {
		g.emitType(testingPreferenceType(t, g, name))
		opener := "Open" + strings.TrimPrefix(name, "Sidecar")
		if testingPreferenceExport(t, g, "Sidecar", opener).sig.result.kind != kindHandle {
			t.Errorf("%s returned data in place of a handle", opener)
		}
		if testingPreferenceExport(t, g, name, "GetSnapshot").sig.result.kind != kindJson {
			t.Errorf("%s.GetSnapshot returned a handle in place of data", name)
		}
		for _, method := range append(methods, "GetSnapshot") {
			if _, ok := exported[name+"."+method]; !ok {
				t.Errorf("%s.%s absent from generated bindings", name, method)
			}
		}
		if _, ok := exported["Sidecar."+opener]; !ok {
			t.Errorf("Sidecar.%s absent from generated bindings", opener)
		}
	}
}

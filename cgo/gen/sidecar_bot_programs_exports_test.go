// The controllers of the Bot's programs cross the C ABI as handles with every
// action a screen has, and their snapshots as json.
package main

import "testing"

// One controller: what opens it, and what a screen calls beside the calls every
// controller has.
type botProgramsBinding struct {
	name    string
	openers []string
	actions []string
}

var botProgramsBindings = []*botProgramsBinding{
	{
		name:    "SidecarProgramsViewController",
		openers: []string{"OpenProgramsViewController"},
		actions: []string{
			"GetSnapshotSince", "SetSearch", "SetFilter", "LoadOlder", "LoadNewer", "SetAtNewest", "SetFavorite",
			"StopProgram", "Refresh",
		},
	},
	{
		name:    "SidecarProgramViewController",
		openers: []string{"OpenProgramViewController"},
		actions: []string{
			"GetSnapshotSince", "LoadOlderRuns", "LoadNewerRuns", "SetAtNewestRun", "SetFavorite", "StopProgram",
			"Unschedule", "Revoke", "SetParallelAttempts", "CloseSheet", "OpenRun", "SetInput", "SetDueAtMillis",
			"StartRun", "ReviewTrust", "ReviewRefine", "Confirm", "Refresh",
		},
	},
	{
		name:    "SidecarPlanViewController",
		openers: []string{"OpenProgramPlanViewController", "OpenRunPlanViewController"},
		actions: []string{
			"GetSnapshotSince", "LoadEarlier", "OpenStep", "CloseStep", "SetItemsState", "SetItemsSearch", "LoadNextItems",
			"LoadPreviousItems", "RefreshItems", "SetItemsAtStart", "Refresh",
		},
	},
	{
		name:    "SidecarProgramScheduleViewController",
		openers: []string{"OpenProgramScheduleViewController"},
		actions: []string{
			"SetDefaultZone", "SetZone", "SetEvery", "SetTime", "SetDay", "SetDate", "SetHours", "SetHasDue", "SetDueTime",
			"SetDueMinutes", "SetRunner", "SetCatchUpMinutes", "SetPauseMinutes", "AddReach", "RemoveReach",
			"SetAllowsFinish", "AddFinish", "RemoveFinish", "SetRunBudget", "SetMonthBudget", "Review", "SetCheapest",
			"Accept", "Act", "Back", "Refresh",
		},
	},
	{
		name:    "SidecarProgramArchiveViewController",
		openers: []string{"OpenProgramExportViewController", "OpenProgramShareViewController"},
		actions: []string{
			"SetForGoal", "SetGoal", "SetAllowHistory", "ReviewEditor", "AcceptEditor", "Propose", "EditProposal",
			"AcceptPlan", "AcceptProposal", "DiscardProposal", "SetCitation", "SetHistory", "SetBinary", "Review", "Export",
			"Share", "Back", "Refresh",
		},
	},
	{
		name:    "SidecarProgramImportViewController",
		openers: []string{"OpenProgramImportViewController"},
		actions: []string{"Review", "SetModel", "Add"},
	},
	{
		name:    "SidecarTemplatesViewController",
		openers: []string{"OpenTemplatesViewController", "OpenTemplateUpdateViewController", "OpenTemplateDraftsViewController"},
		actions: []string{
			"Choose", "SetRepository", "SetEvery", "SetTime", "SetDay", "SetHours", "SetZone", "SetDraftModel",
			"SetReviewer", "Review", "OpenFile", "CloseFile", "Accept", "Install", "Back", "Refresh",
		},
	},
	{
		name:    "SidecarTemplateResultsViewController",
		openers: []string{"OpenTemplateChecksViewController", "OpenTemplateReportViewController"},
		actions: []string{"Mark", "Resume", "Refresh"},
	},
	{
		name:    "SidecarSkillsViewController",
		openers: []string{"OpenSkillsViewController"},
		actions: []string{"SetSearch", "CopyLibrarySkill", "Refresh"},
	},
	{
		name: "SidecarSkillGetViewController",
		openers: []string{
			"OpenSkillGetViewController", "OpenSkillLinkViewController", "OpenSkillCopyViewController",
			"OpenSkillFileViewController",
		},
		actions: []string{"SetLink", "SetField", "SetItem", "Review", "Accept", "Get", "Back", "Refresh"},
	},
	{
		name:    "SidecarSkillImportViewController",
		openers: []string{"OpenSkillImportViewController"},
		actions: []string{
			"Ask", "CloseAct", "SetLimit", "Review", "OpenFile", "CloseFile", "Accept", "Confirm", "Talk", "CloseTalk",
			"Refresh",
		},
	},
	{
		name:    "SidecarSkillLibraryViewController",
		openers: []string{"OpenSkillLibraryViewController"},
		actions: []string{
			"GetSnapshotSince", "SetLibraryOn", "DeleteLibrary", "BringLibraryBack", "UpdateLibrary", "RemoveOwnSkill", "SetReportOn", "ClearError", "Refresh",
		},
	},
	{
		name: "SidecarReviewerViewController",
		openers: []string{
			"OpenReviewerViewController", "OpenAgentReviewerViewController", "OpenProgramReviewerViewController",
			"OpenTemplateReviewerViewController",
		},
		actions: []string{"Choose", "Accept", "Save", "Back", "Refresh"},
	},
	{
		name:    "SidecarMentorViewController",
		openers: []string{"OpenMentorViewController", "OpenAgentMentorViewController"},
		actions: []string{"Choose", "Accept", "Save", "Back", "Refresh"},
	},
	{
		name:    "SidecarDeliveriesViewController",
		openers: []string{"OpenDeliveriesViewController"},
		actions: []string{"Send", "Refuse", "Refresh"},
	},
}

func TestSidecarBotProgramsBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	exported, _ := testingCoverageReport(t)
	for _, binding := range botProgramsBindings {
		g.emitType(testingPreferenceType(t, g, binding.name))
		for _, opener := range binding.openers {
			if testingPreferenceExport(t, g, "Sidecar", opener).sig.result.kind != kindHandle {
				t.Errorf("%s returned data in place of a handle", opener)
			}
			if _, ok := exported["Sidecar."+opener]; !ok {
				t.Errorf("Sidecar.%s absent from generated bindings", opener)
			}
		}
		if testingPreferenceExport(t, g, binding.name, "GetSnapshot").sig.result.kind != kindJson {
			t.Errorf("%s.GetSnapshot returned a handle in place of data", binding.name)
		}
		for _, method := range append([]string{"Start", "Stop", "Close", "AddListener", "GetSnapshot"}, binding.actions...) {
			if _, ok := exported[binding.name+"."+method]; !ok {
				t.Errorf("%s.%s absent from generated bindings", binding.name, method)
			}
		}
	}
}

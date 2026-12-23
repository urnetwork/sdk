// The controllers of the models, the providers and what is paid cross the C ABI as handles, and their snapshots as json.
package main

import "testing"

// Each controller is a handle with every action, and its snapshot is data with
// the version to ask from.
func TestSidecarComputeAndModelBindings(t *testing.T) {
	controllers := map[string][]string{
		"ComputePlans": {
			"OpenEnclave", "SetEnclaveName", "SetEnclaveShape", "ChooseSeller", "SetReserve", "ChooseEnclave",
			"SearchSellers", "MoreSellers", "SavedState", "RestoreState", "SetMember", "DisclosureShown", "GetSnapshot",
			"GetSnapshotSince", "AddListener", "SetBuild", "SetGuest", "SetProStore", "SetProRenewal", "Open", "OpenRequest", "Choose",
			"SetCredits", "SetMethod", "Dismiss", "Refresh", "Proceed", "StoreProduct", "StoreSubscription",
			"ReportPurchase", "TakeHandoff", "HandoffDone", "SetSuggestion", "AdvanceSuggestion",
		},
		"Compute": {
			"AddListener", "SetBuild", "Refresh", "SetWindow", "SetActivityShown", "LoadOlder", "LoadNewer", "SetAtNewest",
			"Redeem", "ClearNotices", "AcceptTerms", "SetReserve", "GetSnapshot", "GetSnapshotSince",
		},
		"ModelPicker": {
			"GetSnapshot", "GetSnapshotSince", "AddListener", "Refresh", "SetTask", "SetShowAll", "SetQuery", "LoadOlder",
			"ToggleDetail", "OpenCombination", "CloseCombination", "ClearError", "Pick", "ConfirmPick", "CancelPick",
			"SetTeeOnly", "SetAnySeller", "SetAlternate", "Download", "Remove",
		},
		"ModelSettings": {
			"GetSnapshot", "GetSnapshotSince", "AddListener", "Refresh", "ClearError", "SetDefault", "SetTeeOnly",
			"SetCacheLonger", "SetResidencyRule", "SetResidencyPlace", "CancelResidency", "SaveResidency", "GetPlaces",
			"EditAllowed", "CancelAllowed", "SetAllowed", "SetAllowedQuery", "LoadMoreAllowed", "SaveAllowed", "AllowEvery",
			"OpenReset", "CancelReset", "ConfirmReset", "OpenExits", "CloseExits", "ChooseExit",
		},
		"ModelProviders": {
			"GetSnapshot", "GetSnapshotSince", "AddListener", "Refresh", "OpenProvider", "CloseProvider", "LoadOlder",
			"LoadNewer", "SetAtNewest", "Ask", "CancelAnswer", "ClearError", "Answer", "OpenNotice",
		},
		"PersonalPlans": {
			"GetSnapshot", "GetSnapshotSince", "AddListener", "Refresh", "ClearError", "Connect", "Replace", "Disconnect",
			"SetLimitWait", "SetAllowed", "Proceed", "Cancel", "CloseMachines", "SetMachineQuery", "LoadMoreMachines",
			"AskMachine", "SendCode",
		},
		"AgentSettings": {
			"GetSnapshot", "GetSnapshotSince", "AddListener", "Refresh", "ClearError", "SetHedge", "SetWhenBusy",
			"SetDefaultMinutes", "SetProposalCapMinutes", "SetNotifyFirstPass", "SetDigest", "Undo", "AskRevoke",
			"AskRemoveFolder", "AddFolder", "CancelReview", "Confirm", "SetFolderQuery", "LoadMoreFolders",
			"LoadMoreApprovals",
		},
	}
	g := testingPreferenceGenerator(t)
	g.emitType(testingPreferenceType(t, g, "Sidecar"))
	exported, _ := testingCoverageReport(t)
	for name, actions := range controllers {
		opener, controller := "Open"+name+"ViewController", "Sidecar"+name+"ViewController"
		g.emitType(testingPreferenceType(t, g, controller))
		if testingPreferenceExport(t, g, "Sidecar", opener).sig.result.kind != kindHandle {
			t.Errorf("%s returned data in place of a handle", opener)
		}
		if testingPreferenceExport(t, g, controller, "GetSnapshotSince").sig.result.kind != kindJson {
			t.Errorf("%s.GetSnapshotSince returned a handle in place of data", controller)
		}
		bound := []string{"Sidecar." + opener}
		for _, action := range append([]string{"Start", "Stop", "Close"}, actions...) {
			bound = append(bound, controller+"."+action)
		}
		for _, export := range bound {
			if _, ok := exported[export]; !ok {
				t.Errorf("%s absent from generated bindings", export)
			}
		}
	}
}

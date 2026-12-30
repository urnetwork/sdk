// The native privacy controllers expose actions and opaque handles through the C bindings.
package main

import "testing"

// The app owns two opaque handles. Verify both their generated shape and
// the checked-in C ABI for all private actions.
func TestSidecarRedactionsBindings(t *testing.T) {
	g := testingPreferenceGenerator(t)
	for _, name := range []string{"Sidecar", "SidecarRedactions", "SidecarPrivacyViewController", "SidecarRecordEraseViewController", "SidecarSecretSaveViewController"} {
		g.emitType(testingPreferenceType(t, g, name))
	}
	for _, method := range []string{"Redactions", "OpenPrivacyViewController", "OpenRecordEraseViewController", "OpenSecretSaveViewController"} {
		if testingPreferenceExport(t, g, "Sidecar", method).sig.result.kind != kindHandle {
			t.Errorf("%s returned data in place of a handle", method)
		}
	}
	exported, _ := testingCoverageReport(t)
	for _, name := range []string{
		"Sidecar.OpenHumanInputViewController", "NewSidecarPrivateInputs",
		"SidecarHumanInputViewController.GetSnapshot", "SidecarHumanInputViewController.Submit", "SidecarHumanInputViewController.Decline",
		"SidecarPrivateInputs.Add", "SidecarPrivateInputs.Close",
		"Sidecar.Redactions", "Sidecar.OpenPrivacyViewController", "Sidecar.OpenRunPrivacyViewController",
		"PresenceCreationFromWebAuthn", "PresenceRegistrationOriginAllowed",
		"Sidecar.RegisterPresenceKey", "Sidecar.RegisteredPresenceKeyIds",
		"SidecarRedactions.List", "SidecarRedactions.Preview", "SidecarRedactions.Redact",
		"SidecarRedactions.Decide", "SidecarRedactions.Drop", "SidecarRedactions.SavedSecrets", "SidecarRedactions.EraseSavedSecret",
		"SidecarPrivacyViewController.Start", "SidecarPrivacyViewController.Stop", "SidecarPrivacyViewController.Close",
		"SidecarPrivacyViewController.AddListener", "SidecarPrivacyViewController.GetSnapshot", "SidecarPrivacyViewController.Refresh",
		"SidecarPrivacyViewController.Decide", "SidecarPrivacyViewController.Erase", "SidecarPrivacyViewController.Preview",
		"SidecarPrivacyViewController.ConfirmPreview",
		"Sidecar.OpenRecordEraseViewController",
		"SidecarRecordEraseViewController.Start", "SidecarRecordEraseViewController.Stop", "SidecarRecordEraseViewController.Close",
		"SidecarRecordEraseViewController.AddListener", "SidecarRecordEraseViewController.GetSnapshot", "SidecarRecordEraseViewController.Refresh",
		"SidecarRecordEraseViewController.SetQuery", "SidecarRecordEraseViewController.SearchAgain", "SidecarRecordEraseViewController.Choose",
		"SidecarRecordEraseViewController.OpenSession", "SidecarRecordEraseViewController.OpenMessage", "SidecarRecordEraseViewController.OpenTeamEntry",
		"SidecarRecordEraseViewController.ChooseScope", "SidecarRecordEraseViewController.SetHelpers", "SidecarRecordEraseViewController.TakeSession",
		"SidecarRecordEraseViewController.TakeTeam", "SidecarRecordEraseViewController.Erase", "SidecarRecordEraseViewController.Retry",
		"SidecarRecordEraseViewController.Back",
		"Sidecar.OpenSecretSaveViewController",
		"SidecarSecretSaveViewController.Start", "SidecarSecretSaveViewController.Stop", "SidecarSecretSaveViewController.Close",
		"SidecarSecretSaveViewController.AddListener", "SidecarSecretSaveViewController.GetSnapshot", "SidecarSecretSaveViewController.Refresh",
		"SidecarSecretSaveViewController.Choose", "SidecarSecretSaveViewController.SetName", "SidecarSecretSaveViewController.Save",
	} {
		if _, ok := exported[name]; !ok {
			t.Errorf("%s absent from generated bindings", name)
		}
	}
}

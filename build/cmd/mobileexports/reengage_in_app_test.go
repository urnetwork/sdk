package main

import (
	"go/types"
	"testing"
)

// Keeps the in-app re-engagement rules (reengage_in_app.go) on the android and
// ios views, the apple packet tunnel's ios_extension slice included: the apps
// open a ReengageInApp on their network space (or, on apple, a dir the app and
// the tunnel share) and event queue, schedule its LocalNotificationPlan, and
// show ReengageWelcomeBack, so every method and every field they read must be
// one gobind binds.
func TestMobileReengageInAppIsBound(t *testing.T) {
	for _, view := range []struct {
		goos string
		tags string
	}{
		{goos: "android", tags: "sdk_mobile_bind"},
		{goos: "ios", tags: "sdk_mobile_bind"},
		// the apple packet tunnel records connections into the shared dir
		// (NewReengageInAppInDir) and schedules the plan itself
		{goos: "ios", tags: "sdk_mobile_bind,ios_extension"},
	} {
		loaded := testingLoadMobileView(t, view.goos, view.tags)
		scope := loaded.Types.Scope()

		requireBoundSignature := func(name string, signature *types.Signature) {
			for index := 0; index < signature.Params().Len(); index++ {
				if !testingGobindBindsType(loaded.Types, signature.Params().At(index).Type()) {
					t.Errorf("%s %s: %s takes %s, which gobind does not bind", view.goos, view.tags, name, signature.Params().At(index).Type())
				}
			}
			if 1 < signature.Results().Len() {
				t.Errorf("%s %s: %s returns more than one value", view.goos, view.tags, name)
			}
			for index := 0; index < signature.Results().Len(); index++ {
				if !testingGobindBindsType(loaded.Types, signature.Results().At(index).Type()) {
					t.Errorf("%s %s: %s returns %s, which gobind does not bind", view.goos, view.tags, name, signature.Results().At(index).Type())
				}
			}
		}

		for _, name := range []string{"NewReengageInApp", "NewReengageInAppInDir", "ReengageReasons", "ReengageReminderKeys"} {
			function, ok := scope.Lookup(name).(*types.Func)
			if !ok {
				t.Fatalf("%s %s: missing %s", view.goos, view.tags, name)
			}
			requireBoundSignature(name, function.Type().(*types.Signature))
		}

		reengageObject := scope.Lookup("ReengageInApp")
		if reengageObject == nil {
			t.Fatalf("%s %s: missing ReengageInApp", view.goos, view.tags)
		}
		methodSet := types.NewMethodSet(types.NewPointer(reengageObject.Type()))
		for _, name := range []string{
			"RecordConnected", "GetReminderPlan", "TakeDueReminder", "RecordReminderOpened",
			"GetRemindersEnabled", "SetRemindersEnabled", "SetPlan", "SetDeviceRegion", "GetQuietDays",
			"GetWelcomeBack", "WelcomeBackShown", "WelcomeBackConnect", "WelcomeBackDismissed", "SubmitStopReason",
			"ShouldOfferAutoConnect", "AutoConnectOfferShown", "AutoConnectOfferAccepted", "AutoConnectOfferDismissed",
			"Reset",
		} {
			selection := methodSet.Lookup(loaded.Types, name)
			if selection == nil {
				t.Errorf("%s %s: ReengageInApp lost %s", view.goos, view.tags, name)
				continue
			}
			requireBoundSignature("ReengageInApp."+name, selection.Obj().Type().(*types.Signature))
		}

		for _, name := range []string{"LocalNotification", "LocalNotificationPlan", "ReengageWelcomeBack", "ReengageHighlight"} {
			object := scope.Lookup(name)
			if object == nil {
				t.Fatalf("%s %s: missing %s", view.goos, view.tags, name)
			}
			structType, ok := object.Type().Underlying().(*types.Struct)
			if !ok {
				t.Fatalf("%s %s: %s is not a struct", view.goos, view.tags, name)
			}
			for index := 0; index < structType.NumFields(); index++ {
				field := structType.Field(index)
				if !field.Exported() {
					continue
				}
				if !testingGobindBindsType(loaded.Types, field.Type()) {
					t.Errorf("%s %s: %s.%s is %s, which gobind does not bind", view.goos, view.tags, name, field.Name(), field.Type())
				}
			}
		}

		balanceObject := scope.Lookup("SubscriptionBalanceResult")
		balance := balanceObject.Type().Underlying().(*types.Struct)
		found := false
		for index := 0; index < balance.NumFields(); index++ {
			if balance.Field(index).Name() == "ReengageHighlights" {
				found = testingGobindBindsType(loaded.Types, balance.Field(index).Type())
			}
		}
		if !found {
			t.Errorf("%s %s: the plan response's ReengageHighlights is missing or unbound", view.goos, view.tags)
		}
	}
}

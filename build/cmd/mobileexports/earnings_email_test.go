package main

import (
	"go/types"
	"testing"
)

// Keeps the account Settings earnings email row (earnings_email.go and the
// account preferences view controller) on the android and ios views: the
// apps draw the row from EarningsEmailView and its listener and call
// UpdateEarningsEmail, so every function, method and field they read must be
// one gobind binds.
func TestMobileEarningsEmailIsBound(t *testing.T) {
	for _, view := range []struct {
		goos string
		tags string
		// the view controller is not built into the apple packet tunnel
		viewController bool
	}{
		{goos: "android", tags: "sdk_mobile_bind", viewController: true},
		{goos: "ios", tags: "sdk_mobile_bind", viewController: true},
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

		for _, name := range []string{"NewEarningsEmailView", "EarningsEmailSetResultError"} {
			function, ok := scope.Lookup(name).(*types.Func)
			if !ok {
				t.Fatalf("%s %s: missing %s", view.goos, view.tags, name)
			}
			requireBoundSignature(name, function.Type().(*types.Signature))
		}
		for _, name := range []string{
			"EarningsEmailView", "EpochEarningsEmailResult", "EpochEarningsEmailSetArgs",
			"EpochEarningsEmailSetResult", "EpochEarningsEmailSetError",
		} {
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
				if field.Exported() && !testingGobindBindsType(loaded.Types, field.Type()) {
					t.Errorf("%s %s: %s.%s is %s, which gobind does not bind", view.goos, view.tags, name, field.Name(), field.Type())
				}
			}
		}
		for _, name := range []string{"EarningsEmailErrorNoEmailLogin", "EarningsEmailErrorFailed"} {
			if _, ok := scope.Lookup(name).(*types.Const); !ok {
				t.Errorf("%s %s: missing the constant %s", view.goos, view.tags, name)
			}
		}

		if view.viewController {
			object := scope.Lookup("AccountPreferencesViewController")
			if object == nil {
				t.Fatalf("%s %s: missing AccountPreferencesViewController", view.goos, view.tags)
			}
			methodSet := types.NewMethodSet(types.NewPointer(object.Type()))
			for _, name := range []string{
				"GetEarningsEmailView", "GetEarningsEmailError", "UpdateEarningsEmail", "AddEarningsEmailViewListener", "Refresh",
			} {
				selection := methodSet.Lookup(loaded.Types, name)
				if selection == nil {
					t.Errorf("%s %s: AccountPreferencesViewController lost %s", view.goos, view.tags, name)
					continue
				}
				requireBoundSignature("AccountPreferencesViewController."+name, selection.Obj().Type().(*types.Signature))
			}
			// the desktop apps open the controller on the api, connected or not
			apiObject := scope.Lookup("Api")
			if apiObject == nil {
				t.Fatalf("%s %s: missing Api", view.goos, view.tags)
			}
			if selection := types.NewMethodSet(types.NewPointer(apiObject.Type())).Lookup(loaded.Types, "OpenAccountPreferencesViewController"); selection == nil {
				t.Errorf("%s %s: Api lost OpenAccountPreferencesViewController", view.goos, view.tags)
			} else {
				requireBoundSignature("Api.OpenAccountPreferencesViewController", selection.Obj().Type().(*types.Signature))
			}
			listener, ok := scope.Lookup("EarningsEmailViewListener").Type().Underlying().(*types.Interface)
			if !ok {
				t.Fatalf("%s %s: EarningsEmailViewListener is not an interface", view.goos, view.tags)
			}
			for index := 0; index < listener.NumMethods(); index++ {
				method := listener.Method(index)
				requireBoundSignature("EarningsEmailViewListener."+method.Name(), method.Type().(*types.Signature))
			}
		}
	}
}

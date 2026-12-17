package main

import (
	"go/types"
	"testing"
)

// Keeps the product-updates email opt-in (product_updates_email.go, the
// account preferences view controller, ReengageInApp's prompt) on the android
// and ios views: the apps build the Settings row from ProductUpdatesView, send
// NewProductUpdatesSetArgs, and ask ReengageInApp for the one-time prompt, so
// every function, method and field they read must be one gobind binds.
func TestMobileProductUpdatesEmailIsBound(t *testing.T) {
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
		requireMethods := func(typeName string, names ...string) {
			object := scope.Lookup(typeName)
			if object == nil {
				t.Fatalf("%s %s: missing %s", view.goos, view.tags, typeName)
			}
			methodSet := types.NewMethodSet(types.NewPointer(object.Type()))
			for _, name := range names {
				selection := methodSet.Lookup(loaded.Types, name)
				if selection == nil {
					t.Errorf("%s %s: %s lost %s", view.goos, view.tags, typeName, name)
					continue
				}
				requireBoundSignature(typeName+"."+name, selection.Obj().Type().(*types.Signature))
			}
		}
		requireBoundFields := func(names ...string) {
			for _, name := range names {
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
		}

		for _, name := range []string{
			"NewProductUpdatesView", "NewProductUpdatesSetArgs", "ProductUpdatesEmailProblem",
			"NormalizeProductUpdatesEmail", "ProductUpdatesSetResultError",
		} {
			function, ok := scope.Lookup(name).(*types.Func)
			if !ok {
				t.Fatalf("%s %s: missing %s", view.goos, view.tags, name)
			}
			requireBoundSignature(name, function.Type().(*types.Signature))
		}
		requireBoundFields(
			"ProductUpdatesView", "ProductUpdatesEmailState", "ProductUpdatesConsent",
			"AccountPreferencesGetResult", "AccountPreferencesSetArgs", "AccountPreferencesSetResult", "AccountPreferencesSetError",
		)
		requireMethods(
			"ReengageInApp",
			"ProductUpdatesPromptDue", "ShouldShowProductUpdatesPrompt", "ProductUpdatesPromptShown",
			"ProductUpdatesPromptOpened", "ProductUpdatesPromptDismissed",
		)
		if view.viewController {
			requireMethods(
				"AccountPreferencesViewController",
				"SetConsentContext", "GetProductUpdatesView", "GetProductUpdatesError", "UpdateProductUpdates",
				"AddProductUpdatesViewListener", "Refresh", "UpdateAllowProductUpdates", "GetAllowProductUpdates",
			)
			listener, ok := scope.Lookup("ProductUpdatesViewListener").Type().Underlying().(*types.Interface)
			if !ok {
				t.Fatalf("%s %s: ProductUpdatesViewListener is not an interface", view.goos, view.tags)
			}
			for index := 0; index < listener.NumMethods(); index++ {
				method := listener.Method(index)
				requireBoundSignature("ProductUpdatesViewListener."+method.Name(), method.Type().(*types.Signature))
			}
		}
	}
}

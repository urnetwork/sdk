package main

import (
	"go/types"
	"testing"
)

// Keeps the widgets' unpaid data provided line on every mobile view
// (widget_unpaid_data_provided.go): the android writer and the apple packet
// tunnel's writer, which links the ios_extension slice, read the provider
// status through Api.GetProviderStatus and hand the answer to
// WidgetUnpaidDataProvidedForProviderStatus. A tag that left either out of the
// extension slice would break the tunnel's build, not this package's.
func TestMobileWidgetUnpaidDataProvidedIsBound(t *testing.T) {
	for _, view := range []struct {
		goos string
		tags string
	}{
		{goos: "android", tags: "sdk_mobile_bind"},
		{goos: "ios", tags: "sdk_mobile_bind"},
		{goos: "ios", tags: "sdk_mobile_bind,ios_extension"},
	} {
		loaded := testingLoadMobileView(t, view.goos, view.tags)
		scope := loaded.Types.Scope()

		function, ok := scope.Lookup("WidgetUnpaidDataProvidedForProviderStatus").(*types.Func)
		if !ok {
			t.Fatalf("%s %s: missing WidgetUnpaidDataProvidedForProviderStatus", view.goos, view.tags)
		}
		signature := function.Type().(*types.Signature)
		if signature.Params().Len() != 1 || signature.Results().Len() != 1 {
			t.Fatalf("%s %s: the line takes the answer and returns the line", view.goos, view.tags)
		}
		for _, boundType := range []types.Type{signature.Params().At(0).Type(), signature.Results().At(0).Type()} {
			if !testingGobindBindsType(loaded.Types, boundType) {
				t.Fatalf("%s %s: gobind does not bind %s", view.goos, view.tags, boundType)
			}
		}

		lineObject := scope.Lookup("WidgetUnpaidDataProvided")
		if lineObject == nil {
			t.Fatalf("%s %s: missing WidgetUnpaidDataProvided", view.goos, view.tags)
		}
		line, ok := lineObject.Type().Underlying().(*types.Struct)
		if !ok {
			t.Fatalf("%s %s: the line is not a struct", view.goos, view.tags)
		}
		fieldNames := map[string]bool{}
		for index := 0; index < line.NumFields(); index++ {
			field := line.Field(index)
			// the basic type itself, never an alias of it (type_alias_test.go)
			if !types.Identical(field.Type(), types.Typ[types.Int64]) {
				t.Errorf("%s %s: field %s is %s, want int64", view.goos, view.tags, field.Name(), field.Type())
			}
			fieldNames[field.Name()] = true
		}
		if len(fieldNames) != 2 || !fieldNames["Epoch"] || !fieldNames["UnpaidByteCount"] {
			t.Errorf("%s %s: fields %v, want Epoch and UnpaidByteCount", view.goos, view.tags, fieldNames)
		}

		api := scope.Lookup("Api").Type()
		read := types.NewMethodSet(types.NewPointer(api)).Lookup(loaded.Types, "GetProviderStatus")
		if read == nil {
			t.Fatalf("%s %s: the mobile Api lost GetProviderStatus", view.goos, view.tags)
		}
		readSignature := read.Obj().Type().(*types.Signature)
		if readSignature.Params().Len() != 1 || !testingGobindBindsType(loaded.Types, readSignature.Params().At(0).Type()) {
			t.Fatalf("%s %s: GetProviderStatus does not take a bound callback", view.goos, view.tags)
		}
	}
}

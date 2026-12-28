package main

import (
	"go/types"
	"slices"
	"testing"
)

// Account settings reviews are available in the full apps' gomobile bindings.
// The packet tunnel and the untagged SDK loaded by the C producer keep their existing surface.
func TestMobileSidecarSettingsReviewViews(t *testing.T) {
	type signature struct {
		name    string
		params  []string
		results []string
	}
	contracts := []struct {
		owner   string
		methods []signature
	}{
		{"Sidecar", []signature{
			{"ReviewAutoApprovalSettings", []string{"*Api", "string", "string", "string", "string"}, []string{"*SidecarAutoApprovalSettingsReview", "error"}},
			{"SetAutoApprovalSettingsIfCurrent", []string{"*SidecarAutoApprovalSettingsReview"}, []string{"error"}},
			{"OpenNetworkDisclosureReview", []string{"*Api", "string", "string", "int64", "string"}, []string{"*SidecarNetworkDisclosureReview", "error"}},
			{"GetPendingForMemberWithApi", []string{"*Api", "string", "string"}, []string{"*SidecarPendingApprovalsReview", "error"}},
			{"OpenPersonalDisclosureReview", []string{"*Api", "string", "string", "int64", "string"}, []string{"*SidecarPersonalDisclosureReview", "error"}},
		}},
		{"SidecarAutoApprovalSettingsReview", []signature{
			{"GetSettingsJson", nil, []string{"string"}},
		}},
		{"SidecarNetworkDisclosureReview", []signature{
			{"Disclosures", nil, []string{"string", "error"}},
			{"AckShown", []string{"string", "int64", "int64", "string"}, []string{"error"}},
		}},
		{"SidecarPendingApprovalsReview", []signature{
			{"Json", nil, []string{"string", "error"}},
		}},
		{"SidecarPersonalDisclosureReview", []signature{
			{"Disclosures", nil, []string{"string", "error"}},
			{"OpenShown", []string{"string", "int64", "int64", "string"}, []string{"error"}},
			{"AckShown", []string{"string", "int64", "int64", "string"}, []string{"error"}},
		}},
	}
	typeNames := func(fields *types.Tuple) []string {
		names := make([]string, fields.Len())
		for index := range names {
			names[index] = types.TypeString(fields.At(index).Type(), func(*types.Package) string { return "" })
		}
		return names
	}
	for _, view := range []struct {
		name    string
		goos    string
		tags    string
		sidecar bool
		reviews bool
	}{
		{name: "Android app", goos: "android", tags: "sdk_mobile_bind", sidecar: true, reviews: true},
		{name: "Apple app", goos: "ios", tags: "sdk_mobile_bind", sidecar: true, reviews: true},
		{name: "Apple extension", goos: "ios", tags: "sdk_mobile_bind,ios_extension"},
		{name: "untagged Go and C producer", goos: "darwin", sidecar: true, reviews: true},
	} {
		t.Run(view.name, func(t *testing.T) {
			pkg := testingLoadMobileView(t, view.goos, view.tags)
			for _, contract := range contracts {
				object := pkg.Types.Scope().Lookup(contract.owner)
				wantOwner := view.reviews
				if contract.owner == "Sidecar" {
					wantOwner = view.sidecar
				}
				if (object != nil) != wantOwner {
					t.Errorf("type %s exists = %t, want %t", contract.owner, object != nil, wantOwner)
					continue
				}
				if object == nil {
					continue
				}
				methods := types.NewMethodSet(types.NewPointer(object.Type()))
				for _, method := range contract.methods {
					selection := methods.Lookup(nil, method.name)
					if (selection != nil) != view.reviews {
						t.Errorf("%s.%s exists = %t, want %t", contract.owner, method.name, selection != nil, view.reviews)
						continue
					}
					if selection == nil {
						continue
					}
					actual := selection.Obj().Type().(*types.Signature)
					if actual.Variadic() || !slices.Equal(typeNames(actual.Params()), method.params) ||
						!slices.Equal(typeNames(actual.Results()), method.results) {
						t.Errorf("%s.%s has unexpected signature %s", contract.owner, method.name, actual)
					}
				}
			}
		})
	}
}

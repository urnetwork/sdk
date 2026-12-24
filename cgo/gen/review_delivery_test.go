// Generate the actual ABI. A JSON object can navigate to an eligible
// delivery but cannot retain the SDK's private decision evidence.
package main

import (
	"go/types"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The sdk's item never crosses with its evidence: a C app decides through the handle that holds it, and the method that
// takes the item is left out on purpose.
func TestDeliveryEvidenceStaysInTheSdk(t *testing.T) {
	g := testingPreferenceGenerator(t)
	approvals := testingPreferenceType(t, g, "SidecarApprovals")
	if types.NewMethodSet(types.NewPointer(approvals.Type())).Lookup(nil, "DecideDelivery") == nil {
		t.Fatal("native decision method missing")
	}
	t.Chdir(t.TempDir())
	if err := g.run(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"exports_gen.go", "exports_gen_unix.go", "callbacks.c", "callbacks.h", filepath.Join("include", "urnetwork_sdk.h"), filepath.Join("include", "urnetwork_sdk.hpp"), filepath.Join("include", "urnetwork_sdk.def")} {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		output := string(raw)
		for _, forbidden := range []string{"DecideDelivery", "decideDelivery", "urnet_sidecar_approvals_decide_delivery", "review_binding", "ReviewBinding"} {
			if strings.Contains(output, forbidden) {
				t.Errorf("private decision exposed in %s as %s", name, forbidden)
			}
		}
		if name == "exports_gen.go" || name == filepath.Join("include", "urnetwork_sdk.h") || name == filepath.Join("include", "urnetwork_sdk.def") {
			for _, existing := range []string{"urnet_sidecar_approvals_decide", "urnet_sidecar_approvals_decide_request",
				"urnet_sidecar_approvals_review_delivery", "urnet_sidecar_delivery_decision_get_item", "urnet_sidecar_delivery_decision_decide"} {
				if filepath.Ext(name) == ".def" {
					existing += "\n"
				} else {
					existing += "("
				}
				if !strings.Contains(output, existing) {
					t.Errorf("approval wrapper missing from %s: %s", name, existing)
				}
			}
		}
	}
	raw, err := os.ReadFile("coverage_report.txt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "SidecarApprovals.DecideDelivery: skipped: private approval evidence stays on the issued SDK item; use urnet_sidecar_approvals_review_delivery\n") {
		t.Fatal("coverage must explain why the private method has no public JSON wrapper")
	}
}

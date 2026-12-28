// Every view controller of the sidecar's screens crosses the C ABI with its calls.
package main

import (
	"go/types"
	"strings"
	"testing"
)

// One that behavioralTypes does not name is taken for data: its calls are lost,
// and nothing says so. One that skipTypes leaves out is reported with its reason.
func TestSidecarViewControllersCrossAsHandles(t *testing.T) {
	g := testingPreferenceGenerator(t)
	controllers := 0
	for _, name := range g.scope.Names() {
		object, ok := g.scope.Lookup(name).(*types.TypeName)
		if !ok || !strings.HasPrefix(name, "Sidecar") || !strings.HasSuffix(name, "ViewController") {
			continue
		}
		if _, ok := object.Type().Underlying().(*types.Struct); !ok {
			continue
		}
		if _, skipped := skipTypes[name]; skipped {
			continue
		}
		controllers += 1
		if !behavioralTypes[name] {
			t.Errorf("%s is not in behavioralTypes", name)
		}
	}
	if controllers == 0 {
		t.Fatal("no controller was found")
	}
}

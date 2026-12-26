//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"slices"
	"strings"
	"testing"
)

// The packages a store's engines are.
var storageEnginesBoundaryPackages = []string{
	"github.com/urnetwork/sidecar/storageengines",
	"github.com/urnetwork/sidecar/evsservice",
	"github.com/urnetwork/sidecar/evsservice/dropverify",
	"github.com/urnetwork/sidecar/gkmservice",
}

// Each gomobile and C library build links a store's engines where it is an app's with a core of its own or holds ur's daemon,
// and nowhere else: the network extension runs in a memory budget no store fits. A Mac's app has a core of its own since it
// works without ur (owner decisions 1218 and 1423); before them its store was ur daemon's.
func TestOnlyTheAppBuildsLinkTheStorageEngines(t *testing.T) {
	apps := 0
	for _, leg := range messagingBoundaryLegs {
		isGomobile, isCgo := strings.HasPrefix(leg.name, "gomobile "), strings.HasPrefix(leg.name, "cgo ")
		if !isGomobile && !isCgo {
			continue
		}
		wanted := isGomobile && !strings.Contains(leg.name, "extension")
		if wanted {
			apps++
		}
		wanted = wanted || slices.Contains(sidecarDaemonLegNames, leg.name)
		// what ships, without what its tests import
		leg.test = false
		packages, _ := messagingBoundaryLegPackages(t, ".", leg)
		for _, engine := range storageEnginesBoundaryPackages {
			if linked := slices.Contains(packages, engine); linked != wanted {
				t.Errorf("%s links %s %t, want %t", leg.name, engine, linked, wanted)
			}
		}
	}
	if apps < 3 {
		t.Fatalf("%d apps' builds were checked, not a phone's, an iPhone's and a Mac's", apps)
	}
}

// ur.io keeps a person's store in a program of its own (js/cmd/sidecarstorewasm), which only a browser with a store in it
// loads. The page's own program links no engine, and the store's links no sdk.
func TestOnlyTheStoresProgramOfThePageLinksTheStorageEngines(t *testing.T) {
	const storeMainPath = "github.com/urnetwork/sdk/js/cmd/sidecarstorewasm"
	for mainPath, wanted := range map[string]bool{sidecarWasmMainPath: false, storeMainPath: true} {
		leg := messagingBoundaryLeg{
			name: mainPath, moduleDirectory: "js", environment: []string{"GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0"},
			tags: "sidecar_page", patterns: []string{mainPath},
		}
		packages, findings := messagingBoundaryLegPackages(t, ".", leg)
		if !slices.Contains(packages, mainPath) {
			t.Fatalf("CONTROL FAILED: %d packages without the program itself", len(packages))
		}
		for _, engine := range storageEnginesBoundaryPackages {
			if linked := slices.Contains(packages, engine); linked != wanted {
				t.Errorf("%s links %s %t, want %t", mainPath, engine, linked, wanted)
			}
		}
		if wanted {
			findings = append(findings, sidecarWasmClosureFindings(leg.name, mainPath, packages)...)
		}
		for _, finding := range findings {
			t.Errorf("%s", finding)
		}
	}
}

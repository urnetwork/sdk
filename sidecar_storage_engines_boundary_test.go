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

// Each gomobile and C library build links a store's engines where it is a phone's app, and nowhere else: the network
// extension runs in a memory budget no store fits, and a desktop's store is ur daemon's.
func TestOnlyThePhoneAppBuildsLinkTheStorageEngines(t *testing.T) {
	phones := 0
	for _, leg := range messagingBoundaryLegs {
		isGomobile, isCgo := strings.HasPrefix(leg.name, "gomobile "), strings.HasPrefix(leg.name, "cgo ")
		if !isGomobile && !isCgo {
			continue
		}
		wanted := isGomobile && !strings.Contains(leg.name, "extension") && !strings.Contains(leg.name, "macos")
		if wanted {
			phones++
		}
		// what ships, without what its tests import
		leg.test = false
		packages, _ := messagingBoundaryLegPackages(t, ".", leg)
		for _, engine := range storageEnginesBoundaryPackages {
			if linked := slices.Contains(packages, engine); linked != wanted {
				t.Errorf("%s links %s %t, want %t", leg.name, engine, linked, wanted)
			}
		}
	}
	if phones == 0 {
		t.Fatal("no phone's build was checked")
	}
}

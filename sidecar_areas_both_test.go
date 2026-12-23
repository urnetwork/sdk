//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension

package sdk

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
)

// The areas an attached app shows are the ones the daemon's core gates.
func TestSidecarAreasAlikeOnBothBackends(t *testing.T) {
	local := newTestEnrolledSidecar(t)
	remote, _ := newTestDaemonPair(t, local.Core(), []*sidecar.DaemonMethod{sidecar.DaemonAreasMethod()})
	view := testSidecarAreasOf(t, remote)
	if len(view.Areas) == 0 || !reflect.DeepEqual(view, local.Core().Areas()) {
		t.Fatalf("the daemon's areas %+v", view)
	}
}

// ur daemon serves the method this package calls.
func TestSidecarAreasMethodMatchesUr(t *testing.T) {
	source, err := os.ReadFile(filepath.Join("..", "sidecar", "cli", "cmd_areas.go"))
	if err != nil {
		t.Fatal(err)
	}
	if sidecarControlMethodAreas != sidecar.DaemonMethodAreas || !strings.Contains(string(source), "sidecar.DaemonAreasMethod()") {
		t.Fatalf("the sdk calls %q, the daemon serves %q", sidecarControlMethodAreas, sidecar.DaemonMethodAreas)
	}
}

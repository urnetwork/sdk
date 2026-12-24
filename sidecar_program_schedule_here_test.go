//go:build !ios_extension && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/connect"
)

// The device in hand is one that a schedule can run on while its own sidecar hosts
// schedules, as a desktop app's may, or while the app is attached to a daemon. A
// phone's sidecar is open here too and hosts none.
func TestProgramSchedulesRunHereWhereTheyAreHosted(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	connect.AssertEqual(t, false, local.runsProgramSchedules())

	component := &testSidecarComponent{name: "program-schedules", closed: make(chan struct{})}
	remove, err := local.Core().AddComponent(component)
	if err != nil {
		t.Fatal(err)
	}
	connect.AssertEqual(t, true, local.runsProgramSchedules())
	remove()
	connect.AssertEqual(t, false, local.runsProgramSchedules())

	connect.AssertEqual(t, true, (&Sidecar{remote: &testInstallDaemon{}}).runsProgramSchedules())
	connect.AssertEqual(t, false, (&Sidecar{}).runsProgramSchedules())
}

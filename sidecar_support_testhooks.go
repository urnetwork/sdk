//go:build sidecar_testhooks && !android && !ios && !sdk_mobile_bind && !ios_extension && !sidecar_http && !js

// The private service test reads the conversation through the app's production wrapper.
package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// The fixture owns its enrolled core and closes it after the conversation read.
func NewSidecarSupportForTest(t testing.TB, core *sidecar.Sidecar) *SidecarSupport {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarSupportForTest runs only in a test binary")
	}
	app := &Sidecar{ctx: t.Context(), local: core}
	return app.Support()
}

// The cloud setup wizard an app shows over a core the test runs itself, as the phones do. The caller owns the core, which
// outlives the test's use of the accessor.
func NewSidecarCloudSetupForTest(t testing.TB, core *sidecar.Sidecar) *SidecarCloudSetup {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarCloudSetupForTest runs only in a test binary")
	}
	app := &Sidecar{ctx: t.Context(), local: core}
	setup := app.CloudSetup()
	t.Cleanup(setup.close)
	return setup
}

// Counts the days an app's compute view shows by clock, for a hosted test that moves its ledger ahead of the machine's
// time. The app has no compute listener yet.
func SetSidecarComputeClockForTest(t testing.TB, compute *SidecarCompute, clock sidecar.Clock) {
	t.Helper()
	if !testing.Testing() {
		panic("SetSidecarComputeClockForTest runs only in a test binary")
	}
	compute.stateLock.Lock()
	defer compute.stateLock.Unlock()
	if compute.watch != nil {
		t.Fatal("the app watches its compute already")
	}
	compute.clock = clock
}

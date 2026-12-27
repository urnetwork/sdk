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
	return NewSidecarOverCoreForTest(t, core).CloudSetup()
}

// An app over a core the test runs itself, for a hosted test of what a phone's app shows and does beside its approvals:
// its accessors, and the browser its test sets. The caller owns the core, which outlives the test's use of the app.
func NewSidecarOverCoreForTest(t testing.TB, core *sidecar.Sidecar) *Sidecar {
	t.Helper()
	if !testing.Testing() {
		panic("NewSidecarOverCoreForTest runs only in a test binary")
	}
	app := &Sidecar{ctx: t.Context(), local: core}
	t.Cleanup(app.CloudSetup().close)
	return app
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

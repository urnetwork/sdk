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

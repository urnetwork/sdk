//go:build sidecar_testhooks && !ios_extension && js && sidecar_page

// The page Worker's tests give its controllers a Harness: the core of a network that is not
// enrolled starts no agent.
package sdk

import (
	"testing"

	"github.com/urnetwork/sidecar"
)

// SetHarnessForTest has the controllers of ur.io's page read harness and not the core's own.
func (self *Sidecar) SetHarnessForTest(t testing.TB, harness *sidecar.Harness) {
	t.Helper()
	if !testing.Testing() {
		panic("SetHarnessForTest runs only in a test binary")
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.harness = harness
}

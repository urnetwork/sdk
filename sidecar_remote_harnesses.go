//go:build !ios_extension && !js

// The native controller for the member's remote harnesses (DESIGN-COMPUTE §7.10 and §15.3, CSURF-M14-01).
// Its operations report ErrSidecarComputeNotBuilt until HARN-M14-09 supplies discovery and attach.

package sdk

// The member's remote harnesses. Safe for concurrent use.
type SidecarRemoteHarnesses struct {
	args *sidecarComputeArgs
}

// Changes to the list or a harness's state, as JSON.
type SidecarRemoteHarnessesListener interface {
	OnChange(changeJson string)
}

// Builds the wrapper under the owning Sidecar's state lock.
func newSidecarRemoteHarnesses(args *sidecarComputeArgs) *SidecarRemoteHarnesses {
	return &SidecarRemoteHarnesses{args: args}
}

// The remote harness list as JSON, once discovery is available.
func (self *SidecarRemoteHarnesses) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return "", ErrSidecarComputeNotBuilt
	})
}

// While discovery is unavailable, returns an inert subscription without retaining the listener.
func (self *SidecarRemoteHarnesses) AddListener(listener SidecarRemoteHarnessesListener) Sub {
	sub, _ := traceWithReturn(func() Sub {
		return newSub(func() {})
	})
	return sub
}

// Attaches to a remote session once the controller is available.
func (self *SidecarRemoteHarnesses) Attach(harness string, sessionId string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		return "", ErrSidecarComputeNotBuilt
	})
}

// Opens the management link once the controller is available.
func (self *SidecarRemoteHarnesses) Manage(harness string) error {
	return traceWithError(func() error {
		return ErrSidecarComputeNotBuilt
	})
}

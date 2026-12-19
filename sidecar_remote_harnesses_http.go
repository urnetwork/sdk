//go:build !ios_extension && !js && sidecar_http

// The HTTP-only leg owns no local harness controller.
package sdk

// Not built: answers ErrSidecarComputeNotBuilt. A native app reads its member's list with ListForMember.
func (self *SidecarRemoteHarnesses) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return "", ErrSidecarComputeNotBuilt
	})
}

// Change notifications are not built: returns an inert subscription without retaining the listener. A screen reads
// ListForMember again when it shows.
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

// An HTTP-only caller has no enrolled device observations to publish.
func (self *SidecarRemoteHarnesses) AddListenerForMember(expectedMemberId string, listener SidecarRemoteHarnessesListener) Sub {
	sub, _ := traceWithReturn(func() Sub { return newSub(func() {}) })
	return sub
}

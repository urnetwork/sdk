//go:build !ios_extension && !sidecar_page

package sdk

// The connect screen's half of the start gate (connect_start_gate.go). The
// gate is the network space's, shared by every controller of the space's
// devices and by the surfaces that have none, so a latch set while one
// controller showed the connection holds for the next one, the tray's and the
// tile's. A controller shows the gate's state in its snapshot, answers
// AdmitConnect through it, and reports whether providers are attached to its
// connection, which ends the gate's latch. The report follows every change of
// the connection, before the device call that changes the destination (and
// clears the contract status) runs, so a stale "attached" never ends a latch
// the disconnect left standing.
//
// Everything here is guarded by the controller's stateLock, and every call into
// the gate is made with it released.

// Asks the space's start gate whether `gesture` (a ConnectGesture* value) may
// start a connection: ADMITTED or BLOCKED at once, or WAITING while a stale
// balance is read, and then `callback` answers once (ConnectStartGate). A
// blocked gesture changes nothing: the app shows the upgrade prompt and leaves
// the current connection as it is. Disconnect is always admitted. A
// controller of a device with no network space admits every gesture.
func (self *ConnectViewController) AdmitConnect(gesture string, callback ConnectAdmissionCallback) string {
	if self.startGate == nil {
		return ConnectAdmissionAdmitted
	}
	return self.startGate.AdmitConnect(gesture, callback)
}

// The start gate of the device's network space, nil for a device without one.
func connectStartGateOf(device Device) *ConnectStartGate {
	networkSpace := device.GetNetworkSpace()
	if networkSpace == nil {
		return nil
	}
	return networkSpace.GetConnectStartGate()
}

func (self *ConnectViewController) listenToStartGate() {
	self.startGate = connectStartGateOf(self.device)
	if self.startGate == nil {
		return
	}
	self.startGateSub = self.startGate.addObserver(self)
	// a change the observer heard first has a newer count, and stays
	state, version := self.startGate.stateAndVersion()
	self.startGateChanged(state, version)
}

func (self *ConnectViewController) stopListeningToStartGate() {
	if self.startGate == nil {
		return
	}
	self.startGateDetached.Store(true)
	self.startGateSub.Close()
	self.startGate.removeReporter(self)
}

// connectStartGateObserver
func (self *ConnectViewController) startGateChanged(state connectStartGateState, version uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if version < self.startGateStateVersion {
		return
	}
	self.startGateStateVersion = version
	self.startGateState = state
	self.updateSnapshotWithLock()
}

// Tells the gate whether providers are attached to this controller's
// connection: connected, with the window at its minimum and providers active.
func (self *ConnectViewController) reportStartGate() {
	if self.startGate == nil {
		return
	}
	var providersConnected bool
	var version uint64
	closed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			closed = true
			return
		}
		self.startGateReportVersion += 1
		version = self.startGateReportVersion
		providersConnected = self.connected &&
			self.connectionStatus == Connected &&
			0 < self.activeProviderCount
	}()
	if closed {
		return
	}
	self.startGate.reportProvidersConnected(self, providersConnected, version)
}

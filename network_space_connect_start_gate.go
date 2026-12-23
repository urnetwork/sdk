//go:build !ios_extension && !sidecar_page

package sdk

import (
	"sync"
)

// The network space's start gate (connect_start_gate.go), made with the first
// ask for it and closed with the space.
type networkSpaceConnectStartGate struct {
	stateLock sync.Mutex
	closed    bool
	gate      *ConnectStartGate
}

// The start gate of this space's sign-ins: one for every surface that
// connects, across every device the space makes (connect_start_gate.go). A
// remote device on windows and linux is made again with each session of the
// service, so only the space outlives a disconnect there. Making it reads
// nothing from the network. After the space closed the gate is closed too, and
// admits every gesture.
func (self *NetworkSpace) GetConnectStartGate() *ConnectStartGate {
	gate, closeGate := self.connectStartGate.getOrMake(func() *ConnectStartGate {
		return newConnectStartGateForNetworkSpace(self)
	})
	if closeGate {
		gate.close()
	}
	return gate
}

// The gate, made once. The second result: the space closed before the gate was
// made, so the caller closes it.
func (self *networkSpaceConnectStartGate) getOrMake(makeGate func() *ConnectStartGate) (*ConnectStartGate, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.gate != nil {
		return self.gate, false
	}
	self.gate = makeGate()
	return self.gate, self.closed
}

func (self *networkSpaceConnectStartGate) close() {
	var gate *ConnectStartGate
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.closed = true
		gate = self.gate
	}()
	if gate != nil {
		gate.close()
	}
}

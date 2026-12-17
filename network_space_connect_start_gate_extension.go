//go:build ios_extension

package sdk

// The packet-tunnel extension starts no connection on a gesture, so its spaces
// carry no start gate (connect_start_gate.go).
type networkSpaceConnectStartGate struct{}

func (self *networkSpaceConnectStartGate) close() {}

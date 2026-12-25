//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_bridge_enclave.go -- New enclave and Stop, as a part of the Bridge
// controller. The core decides both: it checks every condition as the person taps
// and once more after their approval. Nothing here does either on a condition of
// its own.

// Makes one more enclave on what stands beside the button, once the person
// confirmed it on this device, or opens the form where the core says so. version is
// that of the SidecarBridgeNewEnclave that was shown: on another one nothing is made.
func (self *SidecarBridgeViewController) MakeEnclave(version int64) {
}

// Takes back a tap that waits: for the page of the privacy tiers, or for an answer.
func (self *SidecarBridgeViewController) CancelEnclave() {
}

// Asks whether to stop the enclave of id, as it was shown at version.
func (self *SidecarBridgeViewController) StopEnclave(id string, version int64) {
}

// Stops the enclave that was asked about.
func (self *SidecarBridgeViewController) ConfirmStopEnclave(id string) {
}

// Closes that question, or a stop that failed.
func (self *SidecarBridgeViewController) CancelStopEnclave(id string) {
}

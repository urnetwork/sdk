//go:build android

// Android-only gomobile surface for the iOS surrogate's peak memory profile
// (the debug app's connect storm): the memory brake's state and history, and
// a goroutine profile aggregated by stack. Like WriteGoroutineStacks it is
// not in the c abi or the iOS libraries.
package sdk

// MemoryBrakeJson returns the device's memory brake as one JSON object: its
// state (released, engaged or restoring; off without a brake), thresholds,
// the transfer root's total now and in full, how often it engaged, took a
// restore step and released, and its last 64 transitions, oldest first, each
// with its time, footprint sample and root total. A device whose settings
// leave the brake off reports enabled false.
func (self *DeviceLocal) MemoryBrakeJson() string {
	return self.memoryBrakeJson()
}

// MemoryBrakeState returns the brake's state now, one atomic read: released,
// engaged, restoring, or off for a device without a brake.
func (self *DeviceLocal) MemoryBrakeState() string {
	return self.memoryBrake.stateName()
}

// WriteGoroutineProfile writes the goroutine profile aggregated by stack
// (runtime/pprof debug=1: a count per distinct stack, deepest frame first,
// the goroutine's start function last) to a private file the caller names in
// its private diagnostics directory, replacing any file there.
func WriteGoroutineProfile(path string) error {
	return writeGoroutineProfile(path)
}

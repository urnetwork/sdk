//go:build !sdk_mobile_bind && !sidecar_page

// What only tests call. The apps' interfaces are made with sdk_mobile_bind and
// so do without it: a comment can't keep an exported function out of them.
package sdk

// SetPhoneRuntimeForTesting is test only. It has this process run as on a phone
// on any host, and returns the previous setting. A test that runs a phone in a
// process of its own calls it there before SetMemoryLimit and before its first
// device: the device then limits the apps' packets it lets out at once and
// samples its memory, and the process collects after a quiet time and keeps as
// few packet buffers as a phone. It does not change the Go collector's percentage
// (gcPercentForPlatform), which is set when the process starts, nor choose the
// packet tunnel's memory policy (applyIosDeviceLocalSettings). Off by default. A
// device already built keeps what it was built with, and the collection goes on
// once SetMemoryLimit has started it.
func SetPhoneRuntimeForTesting(enabled bool) bool {
	return phoneRuntimeTestingEnabled.Swap(enabled)
}

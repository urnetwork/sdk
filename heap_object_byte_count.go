//go:build !sidecar_page

package sdk

import (
	"github.com/urnetwork/connect"
)

// The bytes the Go heap gives an object of byteCount bytes, 0 for none, for
// owners that count what they hold in the device's memory
// (DeviceLocal.MemoryUsed). Connect holds the size classes
// (connect.HeapObjectByteCount), which its own counts read too.
func heapObjectByteCount(byteCount int) int64 {
	return connect.HeapObjectByteCount(byteCount)
}

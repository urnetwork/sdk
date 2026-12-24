//go:build !sidecar_page

// The Go runtime's soft memory limit. An app sets it for its own device (SetMemoryLimit), and it covers the whole process.
// While a desktop app runs ur's daemon in its process it is lifted, as ur daemon runs with none: at the app's 64 MiB the
// daemon's own heap would keep the collector running without a pause and hold its streams at their smallest windows
// (sidecar's streamMemoryPressure). The app's packet pools, connect's budget and each device's target stay as they are.

package sdk

import (
	"math"
	"runtime/debug"
	"sync"
)

var goMemoryLimit struct {
	stateLock sync.Mutex
	// how many hold it lifted: a daemon that ends and the next one may overlap
	liftCount int
	// what holds once it is put back
	limitByteCount int64
}

// Sets the limit now, or for when it is put back. Negative changes nothing, as debug.SetMemoryLimit has it.
func setGoMemoryLimit(limitByteCount int64) {
	goMemoryLimit.stateLock.Lock()
	defer goMemoryLimit.stateLock.Unlock()
	if limitByteCount < 0 {
		return
	}
	if 0 < goMemoryLimit.liftCount {
		goMemoryLimit.limitByteCount = limitByteCount
		return
	}
	debug.SetMemoryLimit(limitByteCount)
}

// Lifts the limit until putBack, which counts once.
func liftGoMemoryLimit() (putBack func()) {
	goMemoryLimit.stateLock.Lock()
	defer goMemoryLimit.stateLock.Unlock()
	if goMemoryLimit.liftCount == 0 {
		goMemoryLimit.limitByteCount = debug.SetMemoryLimit(math.MaxInt64)
	}
	goMemoryLimit.liftCount++
	return sync.OnceFunc(func() {
		goMemoryLimit.stateLock.Lock()
		defer goMemoryLimit.stateLock.Unlock()
		goMemoryLimit.liftCount--
		if goMemoryLimit.liftCount == 0 {
			debug.SetMemoryLimit(goMemoryLimit.limitByteCount)
		}
	})
}

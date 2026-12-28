package sdk

import (
	"math"
	"runtime/debug"
	"testing"
)

// The app's limit counts before and after ur's daemon runs in its process, whichever call comes first, and never while
// it runs.
func TestTheGoMemoryLimitIsLiftedWhileTheDaemonRuns(t *testing.T) {
	before := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(before)
	const appLimit, laterLimit = int64(64 << 20), int64(96 << 20)
	want := func(step string, limitByteCount int64) {
		t.Helper()
		if got := debug.SetMemoryLimit(-1); got != limitByteCount {
			t.Errorf("%s: the limit is %d, want %d", step, got, limitByteCount)
		}
	}
	setGoMemoryLimit(appLimit)
	want("the app's", appLimit)
	putBack := liftGoMemoryLimit()
	defer putBack()
	want("while the daemon runs", math.MaxInt64)
	setGoMemoryLimit(laterLimit)
	setGoMemoryLimit(-1)
	want("the app's own call meanwhile", math.MaxInt64)
	putBackNext := liftGoMemoryLimit()
	defer putBackNext()
	putBack()
	putBack()
	want("the first has ended and the next runs", math.MaxInt64)
	putBackNext()
	want("once the last has ended", laterLimit)
}

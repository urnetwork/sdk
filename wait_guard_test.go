package sdk

import (
	"fmt"
	"math"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

// How long the tests here wait, in real time, before they fail. A wait is on
// the event itself, so its length proves nothing: it only ends a wait that
// would never end. A length that is ample on an idle machine is too short on a
// busy one, so a run beside other work sets SIDECAR_TEST_TIME_FACTOR and every
// length below is multiplied by it, as the sidecar module's tests do
// (sidecar/sidecartest/timefactor.go; the owner's QD-1673). A wait whose length
// is what a test proves, or whose end is the pass, is not scaled.

// sidecartest.TimeFactorVariable. These tests do not import sidecartest, whose
// modules the sdk does not require; TestTimeFactorIsSidecartestsOwn holds the
// two to one another.
const testingTimeFactorVariable = "SIDECAR_TEST_TIME_FACTOR"

// 1 for an empty text, else a number from 1 to 100, as sidecartest reads it.
func testingParseTimeFactor(text string) (float64, error) {
	if text == "" {
		return 1, nil
	}
	factor, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(factor) || factor < 1 || 100 < factor {
		return 0, fmt.Errorf("%s is %q: want a number from 1 to 100", testingTimeFactorVariable, text)
	}
	return factor, nil
}

// Read once, by syscall, which go test's cache does not track: a pass holds at
// any factor, so a change of load throws no cached pass away.
var testingTimeFactor = sync.OnceValue(func() float64 {
	text, _ := syscall.Getenv(testingTimeFactorVariable)
	factor, err := testingParseTimeFactor(text)
	if err != nil {
		panic(err)
	}
	return factor
})

// The bound of a wait, lengthened by this process's factor. A bound that is not
// positive stays as it is.
func testingScaled(bound time.Duration) time.Duration {
	factor := testingTimeFactor()
	if bound <= 0 || factor == 1 {
		return bound
	}
	scaled := float64(bound) * factor
	if math.MaxInt64 <= scaled {
		return math.MaxInt64
	}
	return time.Duration(scaled)
}

// How long a test's wait on an event is given before it fails. The wait is on
// the event itself, not on how soon it comes, so a loaded machine that
// delivers it late still passes; the guard only ends a wait that would never
// end, and the caller's failure names what it waited for. That is budget,
// scaled, or nine tenths of the time the test binary has left when that is
// sooner, so the failure is reported before the binary's own timeout panics.
func testingWaitGuard(t *testing.T, budget time.Duration) time.Duration {
	t.Helper()
	budget = testingScaled(budget)
	if deadline, ok := t.Deadline(); ok {
		if left := time.Until(deadline) * 9 / 10; left < budget {
			return left
		}
	}
	return budget
}

//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The sdk's tests read the time factor under sidecartest's variable and up to
// sidecartest's most, so one setting lengthens the waits of both modules.
func TestTimeFactorIsSidecartestsOwn(t *testing.T) {
	declarations := testSidecarDeclarations(t, filepath.Join("..", "sidecar", "sidecartest", "timefactor.go"))
	if variable := declarations["TimeFactorVariable"]; !strings.Contains(variable, strconv.Quote(testingTimeFactorVariable)) {
		t.Errorf("sidecartest reads %s, and the sdk %s", variable, testingTimeFactorVariable)
	}
	if settings := declarations["DefaultTimeFactorSettings"]; !strings.Contains(settings, "MaxFactor: 100,") {
		t.Errorf("sidecartest's most is not the sdk's 100: %s", settings)
	}
}

// Unset and empty mean 1, a factor only lengthens a wait, and a mistake in one
// is refused by name.
func TestTimeFactorParse(t *testing.T) {
	for text, want := range map[string]float64{"": 1, "1": 1, "1.0": 1, "2.5": 2.5, "8": 8, "100": 100} {
		if factor, err := testingParseTimeFactor(text); err != nil || factor != want {
			t.Errorf("%q reads as %v, %v, want %v", text, factor, err, want)
		}
	}
	for _, text := range []string{"0", "0.99", "-3", "NaN", "Inf", "100.5", "1e9", "three", "3x", " 3", "3s"} {
		if factor, err := testingParseTimeFactor(text); err == nil || factor != 0 || !strings.Contains(err.Error(), testingTimeFactorVariable) {
			t.Errorf("%q reads as %v, %v", text, factor, err)
		}
	}
}

// Set in the environment of the process the test below starts.
const testingTimeFactorChildVariable = "SDK_TIME_FACTOR_CHILD"

// A process's waits are as its environment says: testingScaled's, a wait
// guard's, and the bound of a named wait. A process reads its factor once, so
// each case is a process of its own.
func TestTimeFactorScalesAProcessesWaits(t *testing.T) {
	if os.Getenv(testingTimeFactorChildVariable) != "" {
		fmt.Printf("waits %s %s %s %s %s\n", testingScaled(10*time.Second), testingScaled(0), testingScaled(math.MaxInt64),
			testingWaitGuard(t, time.Second), renewalTestStepLimit)
		return
	}
	for _, c := range []struct {
		// none leaves the variable unset
		environment []string
		want        string
	}{
		{environment: nil, want: "waits 10s 0s " + time.Duration(math.MaxInt64).String() + " 1s 15s\n"},
		{environment: []string{testingTimeFactorVariable + "="}, want: "waits 10s 0s " + time.Duration(math.MaxInt64).String() + " 1s 15s\n"},
		{environment: []string{testingTimeFactorVariable + "=3"}, want: "waits 30s 0s " + time.Duration(math.MaxInt64).String() + " 3s 45s\n"},
		{environment: []string{testingTimeFactorVariable + "=2.5"}, want: "waits 25s 0s " + time.Duration(math.MaxInt64).String() + " 2.5s 37.5s\n"},
	} {
		output, err := testingTimeFactorChild(t, c.environment...)
		if err != nil || !strings.Contains(output, c.want) {
			t.Errorf("want %q, and the process ended with %v:\n%s", c.want, err, output)
		}
	}
	if output, err := testingTimeFactorChild(t, testingTimeFactorVariable+"=0.5"); err == nil || strings.Contains(output, "waits ") ||
		!strings.Contains(output, testingTimeFactorVariable+" is ") {
		t.Errorf("a factor below 1 let the process end with %v:\n%s", err, output)
	}
}

// Runs the test binary again for t alone, with this process's environment less
// the factor's variable, plus extra, and answers what it printed.
func testingTimeFactorChild(t *testing.T, extra ...string) (string, error) {
	t.Helper()
	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.count=1", "-test.v=true")
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, testingTimeFactorVariable+"=") {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, testingTimeFactorChildVariable+"=1")
	command.Env = append(command.Env, extra...)
	output, err := command.CombinedOutput()
	return string(output), err
}

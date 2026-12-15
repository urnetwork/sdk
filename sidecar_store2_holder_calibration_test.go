//go:build linux && !android && !ios_extension && !sdk_mobile_bind && !sidecar_http

package sdk

// The synthetic holder needs the SDK and the hosted EVS engine in one process.
// Server owns the fixture so the SDK test binary never links server-only packages.
// Keep the Linux selector here and require the paired test to run and pass once.
import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestStore2SyntheticHolderRouteKeepsSignedHistoryAcrossRestart(t *testing.T) {
	const module = "github.com/urnetwork/sdk"
	const fixture = "github.com/urnetwork/server/sidecare2e/store2"
	goServer := func(args ...string) *exec.Cmd {
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir = filepath.Join("..", "server")
		cmd.Env = append(os.Environ(), "GOWORK=off")
		return cmd
	}
	resolved, err := goServer("list", "-mod=readonly", "-m", "-f", "{{.Dir}}", module).Output()
	if err != nil {
		t.Fatalf("resolve the SDK tested by Server: %v", err)
	}
	theirs, err := os.Stat(strings.TrimSpace(string(resolved)))
	if err != nil {
		t.Fatal(err)
	}
	ours, err := os.Stat(".")
	if err != nil || !os.SameFile(ours, theirs) {
		t.Fatalf("Server must use this SDK checkout, resolved %q: %v", resolved, err)
	}

	args := []string{"test", "-mod=readonly", "-count=1", "-json", "-timeout=0", "-tags=sidecar_testhooks"}
	if raceEnabled {
		args = append(args, "-race")
	}
	args = append(args, "-run", "^"+regexp.QuoteMeta(t.Name())+"$", fixture)
	output, err := goServer(args...).CombinedOutput()
	if err != nil {
		t.Fatalf("offline holder calibration: %v\n%s", err, output)
	}
	runs, passes := 0, 0
	for line := range bytes.Lines(output) {
		var event struct{ Action, Package, Test string }
		if json.Unmarshal(line, &event) != nil || event.Package != fixture || event.Test != t.Name() {
			continue
		}
		switch event.Action {
		case "run":
			runs++
		case "pass":
			passes++
		case "skip", "fail":
			t.Fatalf("holder calibration ended with %s\n%s", event.Action, output)
		}
	}
	if runs != 1 || passes != 1 {
		t.Fatalf("holder calibration had %d runs and %d passes, want one of each\n%s", runs, passes, output)
	}
}

//go:build sidecar_alone

package alone

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// While an app's journey waits for its turn, no program of it runs, and none starts for its end. The first step starts one, and the
// journey's end ends it.
func TestAnAppStartsAtTheFirstStepInIt(t *testing.T) {
	control := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) { io.WriteString(writer, "0") }))
	defer control.Close()
	t.Setenv(programsEnv, "/bin")
	// cat gives each request back, which reads as its answer
	kind, world := appKind{name: "ios", app: "ios", program: "cat"}, &World{ControlUrl: control.URL}

	unused := kind.on(t, world, "")
	unused.end()
	if unused.running != nil {
		t.Fatal("an app that no journey used has started")
	}

	app := kind.on(t, world, "")
	for range 2 {
		if _, err := app.process().send(&request{Op: "step"}); err != nil {
			t.Fatal(err)
		}
	}
	first := app.running
	if first.lastId != 2 {
		t.Errorf("two steps went to more than one program, the last of which had %d", first.lastId)
	}
	app.end()
	if !first.hasEnded() {
		t.Error("the app runs on after its journey")
	}
}

func TestTheServersLogIsShownFromItsFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	for _, each := range []struct{ text, end string }{
		{strings.Repeat("a line\n", 9000) + "panic: a query timed out\n\ngoroutine 7 [running]:\n", "panic: a query timed out\n\ngoroutine 7 [running]:\n"},
		{"it stops\n", "it stops\n"},
	} {
		if err := os.WriteFile(path, []byte(each.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if end := serverLogEnd(path); end != each.end {
			t.Errorf("shows %q, not %q", end, each.end)
		}
	}
}

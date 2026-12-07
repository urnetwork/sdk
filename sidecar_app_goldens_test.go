//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/urnetwork/sidecar"
)

var updateAppGoldens = flag.Bool("update-app-goldens", false, "rewrite app golden JSON from SDK answers")

func TestAppSupportStateGolden(t *testing.T) {
	const file = "testdata/app/support/state-release-off.json"
	world := newTestSidecarWorld(t)
	local := world.openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Support.ServiceEnabled = false
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
	state, err := local.Support().State()
	if err != nil {
		t.Fatalf("read Support state with the release gate off: %v", err)
	}
	answer, err := (&Sidecar{}).Support().State()
	if answer != "" || !errors.Is(err, errSidecarSupportNoCore) {
		t.Fatalf("Support state without a backend answered %q and %v", answer, err)
	}
	checkAppGolden(t, "Support state", file, state)
}

func checkAppGolden(t *testing.T, name string, file string, answer string) {
	t.Helper()
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, []byte(answer), "", "  "); err != nil {
		t.Fatalf("decode the %s answer: %v", name, err)
	}
	formatted.WriteByte('\n')
	if *updateAppGoldens {
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, formatted.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(formatted.Bytes(), want) {
		t.Errorf("%s differs from %s\ngot\n%s\nwant\n%s", name, file, formatted.Bytes(), want)
	}
}

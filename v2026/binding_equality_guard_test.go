package sdk_test

// binding_equality_guard_test.go -- no value the apps keep is one their
// binding's equals cannot tell from the one before (CODESTYLE, SDK).
//
// The equals a binding generates compares the exported fields alone (gomobile's
// Java equals, bindingEqual), so a list, which has none, and a type with no
// exported field equal any other of their type, and a value that holds one is
// blind to it (internal/bindingscan). Android's Compose state (mutableStateOf
// with its default policy) and Kotlin's state flows keep the value they hold
// when the next one is equal to it, so they keep drawing the value before
// (owner's phone, 2026-12-08: the Advanced panel's speed check and chips).
//
// The scan of the Android app's own state runs in android's build.sh and the
// nightly (tools/androidstatescan), with its allowlist in the android repo, so
// an android change fails android's build and never the sdk's suite (owner,
// 2026-12-21). Here the sdk keeps the scan's fixture test.
//
// package sdk_test: package sdk imports none of its own subpackages (CODESTYLE,
// package layering).

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sdk/v2026/internal/bindingscan"
)

// Every snapshot with a list carries its Version, which increases on every
// change (CODESTYLE, SDK). Without it a change of a list alone is the snapshot
// before through the binding's equals.
func TestEverySnapshotWithAListCarriesItsVersion(t *testing.T) {
	types, err := bindingscan.ReadTypes(".")
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, name := range types.Names() {
		if strings.HasSuffix(name, "Snapshot") {
			names = append(names, name)
		}
	}
	if len(names) < 10 {
		t.Fatalf("read only %d snapshot types; the scan is broken", len(names))
	}
	withLists := 0
	for _, name := range names {
		path := types.ListPath(name)
		if path == "" {
			continue
		}
		withLists += 1
		if !types.Versioned(name) {
			t.Errorf("%s holds a list (%s) and has no Version", name, path)
		}
	}
	t.Logf("%d snapshot types, %d with a list", len(names), withLists)
}

// The scan finds what a fixture plants: an sdk list and a snapshot without its
// version in state, directly and through a data class, and passes a holder
// with a policy of its own and a snapshot with its version.
func TestTheAndroidStateScanFindsWhatAFixturePlants(t *testing.T) {
	sourceRoot := t.TempDir()
	directory := filepath.Join(sourceRoot, "main", "java", "fixture")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `package fixture

import com.bringyour.sdk.AdvancedSpeedRowList
import com.bringyour.sdk.AdvancedSettingsSnapshot
import com.bringyour.sdk.ConnectGrid

data class Rows(val rows: AdvancedSpeedRowList?, val count: Int)

class Holder {
    val listed = MutableStateFlow<AdvancedSpeedRowList?>(null)
    var wrapped by mutableStateOf(Rows(null, 0))
    var grid by mutableStateOf<ConnectGrid?>(null, referentialEqualityPolicy())
    var snapshot by mutableStateOf<AdvancedSettingsSnapshot?>(null)
    // var commented by mutableStateOf<AdvancedSpeedRowList?>(null)
}
`
	if err := os.WriteFile(filepath.Join(directory, "Holder.kt"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	types, err := bindingscan.ReadTypes(".")
	if err != nil {
		t.Fatal(err)
	}
	findings, err := bindingscan.AndroidBlindState(types, sourceRoot)
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{}
	for _, finding := range findings {
		keys = append(keys, finding.Key)
	}
	slices.Sort(keys)
	want := []string{
		"main/java/fixture/Holder.kt|AdvancedSpeedRowList?",
		"main/java/fixture/Holder.kt|Rows",
	}
	if !slices.Equal(keys, want) {
		t.Fatalf("findings %v, want %v", findings, want)
	}
}

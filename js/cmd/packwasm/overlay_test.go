package main

import (
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// One overlay for all tests, so that Go builds its library with it once. TestMain removes it.
var (
	testOverlayDirectory string
	sharedTestOverlay    = sync.OnceValues(func() (*goOverlay, error) {
		return newGoOverlay(testOverlayDirectory, "")
	})
)

func TestMain(m *testing.M) {
	directory, err := os.MkdirTemp("", "packwasm-test-")
	if err != nil {
		panic(err)
	}
	testOverlayDirectory = directory
	exitCode := m.Run()
	os.RemoveAll(directory)
	os.Exit(exitCode)
}

func testOverlay(t *testing.T) *goOverlay {
	t.Helper()
	overlay, err := sharedTestOverlay()
	if err != nil {
		t.Fatal(err)
	}
	return overlay
}

// The sort that all types share makes every comparison of Go's own, in its order, and leaves the same order behind: with
// equal elements, and with compare functions that contradict themselves or panic.
func TestSharedSortSortsAsGoDoes(t *testing.T) {
	outputs := []string{}
	for _, shared := range []bool{false, true} {
		programPath := filepath.Join(t.TempDir(), "sorts")
		build := exec.Command(goCommand(), "build", "-o", programPath, "./testdata/sorts")
		if shared {
			build = testOverlay(t).command(nil, "build", "-o", programPath, "./testdata/sorts")
		}
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, output)
		}
		symbols, err := exec.Command(goCommand(), "tool", "nm", programPath).Output()
		if err != nil {
			t.Fatal(err)
		}
		if hasOwn, hasShared := strings.Contains(string(symbols), " "+unsharedSortPrefix), strings.Contains(string(symbols), " slices.pdqsort_func\n"); hasOwn == shared || hasShared != shared {
			t.Errorf("with the overlay %t the program has a sort for each type: %t, and the shared one: %t", shared, hasOwn, hasShared)
		}
		output, err := exec.Command(programPath).Output()
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, string(output))
	}
	wantSameLines(t, "with the overlay", outputs[1], outputs[0])
	// 16 counts, 8 patterns, 8 compare functions, sorted both ways
	if runCount := strings.Count(outputs[0], "\n"); runCount != 16*8*8*2 {
		t.Errorf("%d runs were compared", runCount)
	}
	if !strings.Contains(outputs[0], "the compare function stops") {
		t.Errorf("no compare function panicked")
	}
}

// Go's own tests of both packages pass with it.
func TestGoSortTestsPassWithTheOverlay(t *testing.T) {
	command := testOverlay(t).command(nil, "test", "-count=1", "-v", "-run", "Sort|Stab|Heap|BreakPatterns|Reverse|Search|Adversary", "slices", "sort")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	passed := regexp.MustCompile(`(?m)^--- PASS: (\w+)`).FindAllStringSubmatch(string(output), -1)
	names := []string{}
	for _, match := range passed {
		names = append(names, match[1])
	}
	if len(names) < 20 {
		t.Errorf("only %d of Go's tests ran: %v", len(names), names)
	}
}

// Another file of Go's makes no overlay.
func TestOverlayRefusesOtherSources(t *testing.T) {
	sourceDirectory := filepath.Join(testOverlay(t).goRoot, "src")
	copied := t.TempDir()
	sourceSums := maps.Clone(sortSourceSums)
	maps.Copy(sourceSums, functionSourceSums)
	for path := range sourceSums {
		data, err := os.ReadFile(filepath.Join(sourceDirectory, path))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(copied, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copied, path), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if files, err := sharedSortFiles(copied); err != nil || len(files) != 2 {
		t.Fatalf("Go's own files, copied, make %d files: %v", len(files), err)
	}
	if file, err := numberedFunctionFile(copied); err != nil || strings.Count(file, "findfuncByNumber(") != 2 {
		t.Fatalf("Go's own runtime file, copied, makes one that finds no function by its number: %v", err)
	}
	for path := range sourceSums {
		data, err := os.ReadFile(filepath.Join(copied, path))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(copied, path), append(data, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		_, sortErr := sharedSortFiles(copied)
		_, functionErr := numberedFunctionFile(copied)
		if err := errors.Join(sortErr, functionErr); err == nil || !strings.Contains(err.Error(), path+" isn't the file") || sortErr != nil && functionErr != nil {
			t.Errorf("%s with another byte: %v", path, err)
		}
		if err := os.WriteFile(filepath.Join(copied, path), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// The overlay of a caller, as the size gate's, goes into the same file, and Go's own files are only named in it.
func TestOverlayTakesAnotherIn(t *testing.T) {
	directory := t.TempDir()
	otherPath := filepath.Join(directory, "other.json")
	if err := os.WriteFile(otherPath, []byte(`{"Replace":{"/planted/file.go":"/planted/by.go"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	overlay, err := newGoOverlay(directory, otherPath)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(overlay.path)
	if err != nil {
		t.Fatal(err)
	}
	read := struct{ Replace map[string]string }{}
	if err := json.Unmarshal(data, &read); err != nil {
		t.Fatal(err)
	}
	slicesDirectory := filepath.Join(overlay.goRoot, "src", "slices")
	wanted := map[string]string{
		"/planted/file.go":                                           "/planted/by.go",
		filepath.Join(slicesDirectory, "sort.go"):                    filepath.Join(directory, "slices_sort.go"),
		filepath.Join(slicesDirectory, sharedSortFileName):           filepath.Join(directory, "slices_"+sharedSortFileName),
		filepath.Join(overlay.goRoot, "src", "runtime", "symtab.go"): filepath.Join(directory, "runtime_symtab.go"),
	}
	if !maps.Equal(read.Replace, wanted) {
		t.Errorf("the overlay replaces %v", read.Replace)
	}
	if source, err := os.ReadFile(filepath.Join(slicesDirectory, "sort.go")); err != nil || strings.Contains(string(source), "lessSwap") {
		t.Errorf("Go's own slices/sort.go was written to: %v", err)
	}
}

package main

// main_test.go -- the scan's verdicts and exit statuses, over a fixture sdk
// and a fixture app. The sdk's binding_equality_guard_test.go tests the scan
// itself against the sdk's own types.

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixtureSdkSource = `package sdk

type exportedList[T any] struct {
	values []T
}

type FixtureRowList struct {
	exportedList[string]
}

type FixtureSnapshot struct {
	Title string
	Rows  *FixtureRowList
}

type FixtureVersionedSnapshot struct {
	Version int64
	Rows    *FixtureRowList
}
`

const fixtureAppSource = `package fixture

import com.bringyour.sdk.FixtureRowList
import com.bringyour.sdk.FixtureSnapshot
import com.bringyour.sdk.FixtureVersionedSnapshot

class Holder {
    val rows = MutableStateFlow<FixtureRowList?>(null)
    var snapshot by mutableStateOf<FixtureSnapshot?>(null)
    var versioned by mutableStateOf<FixtureVersionedSnapshot?>(null)
    var own by mutableStateOf<FixtureRowList?>(null, referentialEqualityPolicy())
}
`

// The holders the fixture app keeps whose value's equals is blind.
const fixtureRowsKey = "main/java/fixture/Holder.kt|FixtureRowList?"
const fixtureSnapshotKey = "main/java/fixture/Holder.kt|FixtureSnapshot?"

// A fixture sdk, app source root and allowlist with the content, in a
// directory of the test's own.
type scanFixture struct {
	sdkDirectory  string
	sourceRoot    string
	allowlistPath string
}

func newScanFixture(t *testing.T, allowlist string) *scanFixture {
	directory := t.TempDir()
	fixture := &scanFixture{
		sdkDirectory:  filepath.Join(directory, "sdk"),
		sourceRoot:    filepath.Join(directory, "android", "app", "app", "src"),
		allowlistPath: filepath.Join(directory, "android", "binding-state-allowed.txt"),
	}
	write := func(path string, content string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(fixture.sdkDirectory, "go.mod"), "module github.com/urnetwork/sdk\n\ngo 1.27\n")
	write(filepath.Join(fixture.sdkDirectory, "fixture.go"), fixtureSdkSource)
	write(filepath.Join(fixture.sourceRoot, "main", "java", "fixture", "Holder.kt"), fixtureAppSource)
	// a test source set's holders do not ship, and are not scanned
	write(filepath.Join(fixture.sourceRoot, "test", "java", "fixture", "HolderTest.kt"), fixtureAppSource)
	write(fixture.allowlistPath, allowlist)
	return fixture
}

// The exit status of a scan of the fixture, with what it wrote.
func (self *scanFixture) run(t *testing.T) (int, string, string) {
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	status := run([]string{"-sdk", self.sdkDirectory, self.sourceRoot, self.allowlistPath}, &stdout, &stderr)
	t.Logf("status %d\nstdout:\n%s\nstderr:\n%s", status, stdout.String(), stderr.String())
	return status, stdout.String(), stderr.String()
}

// The lines that start with the prefix, without it, in order.
func linesWithPrefix(output string, prefix string) []string {
	lines := []string{}
	for _, line := range strings.Split(output, "\n") {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			lines = append(lines, rest)
		}
	}
	slices.Sort(lines)
	return lines
}

func TestAScanWithEveryHolderAllowedPasses(t *testing.T) {
	fixture := newScanFixture(t, `# the fixture's holders
`+fixtureRowsKey+`
    the rows never change alone
`+fixtureSnapshotKey+`
    the snapshot's rows never change alone,
	over two lines
`)
	status, stdout, stderr := fixture.run(t)
	if status != 0 {
		t.Fatalf("status %d, want 0", status)
	}
	if stderr != "" {
		t.Fatalf("stderr %q, want none", stderr)
	}
	if want := "androidstatescan: 2 holders found, 2 allowed, none other\n"; stdout != want {
		t.Fatalf("stdout %q, want %q", stdout, want)
	}
}

// A source root that is a link is scanned as the directory it names.
func TestAScanReadsASourceRootThatIsALink(t *testing.T) {
	fixture := newScanFixture(t, fixtureRowsKey+`
    the rows never change alone
`)
	link := filepath.Join(t.TempDir(), "src")
	if err := os.Symlink(fixture.sourceRoot, link); err != nil {
		t.Fatal(err)
	}
	fixture.sourceRoot = link
	status, _, stderr := fixture.run(t)
	if status != 1 {
		t.Fatalf("status %d, want 1", status)
	}
	want := []string{fixtureSnapshotKey + ": mutableStateOf, FixtureSnapshot.Rows FixtureRowList (a list)"}
	if got := linesWithPrefix(stderr, "not allowed: "); !slices.Equal(got, want) {
		t.Fatalf("not allowed %q, want %q", got, want)
	}
}

func TestAScanFailsOnAHolderTheAllowlistDoesNotName(t *testing.T) {
	fixture := newScanFixture(t, fixtureRowsKey+`
    the rows never change alone
`)
	status, stdout, stderr := fixture.run(t)
	if status != 1 {
		t.Fatalf("status %d, want 1", status)
	}
	if stdout != "" {
		t.Fatalf("stdout %q, want none", stdout)
	}
	want := []string{fixtureSnapshotKey + ": mutableStateOf, FixtureSnapshot.Rows FixtureRowList (a list)"}
	if got := linesWithPrefix(stderr, "not allowed: "); !slices.Equal(got, want) {
		t.Fatalf("not allowed %q, want %q", got, want)
	}
	if got := linesWithPrefix(stderr, "stale: "); len(got) != 0 {
		t.Fatalf("stale %q, want none", got)
	}
}

func TestAScanFailsOnAnAllowlistEntryNoHolderNeeds(t *testing.T) {
	fixture := newScanFixture(t, fixtureRowsKey+`
    the rows never change alone
`+fixtureSnapshotKey+`
    the snapshot's rows never change alone
main/java/fixture/Gone.kt|FixtureRowList
    a holder since deleted
main/java/fixture/Holder.kt|FixtureVersionedSnapshot?
    has its version, so it is not blind
`)
	status, stdout, stderr := fixture.run(t)
	if status != 1 {
		t.Fatalf("status %d, want 1", status)
	}
	if stdout != "" {
		t.Fatalf("stdout %q, want none", stdout)
	}
	want := []string{
		"main/java/fixture/Gone.kt|FixtureRowList",
		"main/java/fixture/Holder.kt|FixtureVersionedSnapshot?",
	}
	if got := linesWithPrefix(stderr, "stale: "); !slices.Equal(got, want) {
		t.Fatalf("stale %q, want %q", got, want)
	}
	if got := linesWithPrefix(stderr, "not allowed: "); len(got) != 0 {
		t.Fatalf("not allowed %q, want none", got)
	}
}

func TestAScanThatCannotReadItsInputsExitsTwo(t *testing.T) {
	allowlist := fixtureRowsKey + "\n    the rows never change alone\n" +
		fixtureSnapshotKey + "\n    the snapshot's rows never change alone\n"
	type scanCase struct {
		name string
		// changes the fixture, and gives the arguments; nil for the fixture's
		arrange func(fixture *scanFixture) []string
		// in what the scan writes to stderr
		message string
	}
	writeAllowlist := func(content string) func(fixture *scanFixture) []string {
		return func(fixture *scanFixture) []string {
			if err := os.WriteFile(fixture.allowlistPath, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
			return nil
		}
	}
	cases := []scanCase{
		{
			name: "one argument",
			arrange: func(fixture *scanFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, fixture.sourceRoot}
			},
			message: "usage: androidstatescan",
		},
		{
			name: "an unknown flag",
			arrange: func(fixture *scanFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, "-other", fixture.sourceRoot, fixture.allowlistPath}
			},
			message: "flag provided but not defined",
		},
		{
			name: "no source root",
			arrange: func(fixture *scanFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, filepath.Join(fixture.sourceRoot, "missing"), fixture.allowlistPath}
			},
			message: "no such file or directory",
		},
		{
			name: "a source root that is a file",
			arrange: func(fixture *scanFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, fixture.allowlistPath, fixture.allowlistPath}
			},
			message: "is not a directory",
		},
		{
			name: "a source root with no Kotlin the app ships",
			arrange: func(fixture *scanFixture) []string {
				if err := os.RemoveAll(filepath.Join(fixture.sourceRoot, "main")); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			message: "no Kotlin source the app ships",
		},
		{
			name: "no allowlist",
			arrange: func(fixture *scanFixture) []string {
				return []string{"-sdk", fixture.sdkDirectory, fixture.sourceRoot, fixture.allowlistPath + ".missing"}
			},
			message: "no such file or directory",
		},
		{
			name:    "an entry with no reason",
			arrange: writeAllowlist(fixtureRowsKey + "\n" + fixtureSnapshotKey + "\n    the snapshot's rows never change alone\n"),
			message: fixtureRowsKey + " has no reason",
		},
		{
			name:    "an entry listed twice",
			arrange: writeAllowlist(allowlist + fixtureRowsKey + "\n    again\n"),
			message: fixtureRowsKey + " is listed twice",
		},
		{
			name:    "a reason with no entry",
			arrange: writeAllowlist("    a reason\n" + allowlist),
			message: "a reason with no entry before it",
		},
		{
			name:    "an entry with no type",
			arrange: writeAllowlist(allowlist + "main/java/fixture/Holder.kt\n    a reason\n"),
			message: "an entry is \"<path>|<type>\"",
		},
		{
			name: "an sdk with no go.mod",
			arrange: func(fixture *scanFixture) []string {
				if err := os.Remove(filepath.Join(fixture.sdkDirectory, "go.mod")); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			message: "the sdk checkout",
		},
		{
			name: "a module that is not the sdk",
			arrange: func(fixture *scanFixture) []string {
				if err := os.WriteFile(filepath.Join(fixture.sdkDirectory, "go.mod"), []byte("module github.com/urnetwork/connect\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			message: "is not the sdk's root module",
		},
		{
			name: "an sdk source that does not parse",
			arrange: func(fixture *scanFixture) []string {
				if err := os.WriteFile(filepath.Join(fixture.sdkDirectory, "broken.go"), []byte("package sdk\n\ntype Broken struct {\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			message: "broken.go",
		},
	}
	for _, c := range cases {
		fixture := newScanFixture(t, allowlist)
		args := c.arrange(fixture)
		if args == nil {
			args = []string{"-sdk", fixture.sdkDirectory, fixture.sourceRoot, fixture.allowlistPath}
		}
		var stdout bytes.Buffer
		var stderr bytes.Buffer
		status := run(args, &stdout, &stderr)
		if status != 2 {
			t.Errorf("%s: status %d, want 2\nstderr:\n%s", c.name, status, stderr.String())
			continue
		}
		if !strings.Contains(stderr.String(), c.message) {
			t.Errorf("%s: stderr %q, want it to say %q", c.name, stderr.String(), c.message)
		}
		if stdout.String() != "" {
			t.Errorf("%s: stdout %q, want none", c.name, stdout.String())
		}
	}
}

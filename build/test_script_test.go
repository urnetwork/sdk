// Exercise the SDK suite launcher with real Go target selection and synthetic
// standard-library modules. The fixture gate and npm command own no resources.
package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Owns a complete disposable workspace so the launcher cannot run SDK tests.
type sdkTestScriptFixture struct {
	directory string
	env       []string
	tracePath string
}

// Installs the current launcher and records real Go test invocations and smoke
// execution. Child output stays captured, including intentional failures.
func newSdkTestScriptFixture(t *testing.T) *sdkTestScriptFixture {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the SDK suite launcher needs a POSIX host with zsh")
	}
	for _, tool := range []string{"zsh", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatal(err)
		}
	}
	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := os.ReadFile("../test.sh")
	if err != nil {
		t.Fatal(err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	workspace := filepath.Join(base, "workspace with spaces")
	fixture := &sdkTestScriptFixture{
		directory: filepath.Join(workspace, "sdk"),
		tracePath: filepath.Join(workspace, "trace"),
	}
	fixture.write(t, "test.sh", string(launcher), 0o700)
	fixture.write(t, "../tests/network-intensive-suite-lock.sh", `#!/bin/sh
if [ "$1" = --verify-held ]; then
  [ "$2" = run-all ] && [ "$URNETWORK_NETWORK_TEST_LOCK_HELD" = 1 ]
  exit $?
fi
[ "$1" = run-all ] && [ "$2" = run-all-sdk ] && [ "$3" = -- ] || exit 70
shift 3
export URNETWORK_NETWORK_TEST_LOCK_HELD=1
exec "$@"
`, 0o700)
	fixture.write(t, "../bin/go", `#!/bin/sh
if [ "$1" = test ]; then
  if [ "$PWD" = "$SDK_TEST_FIXTURE_ROOT" ]; then module=.; else module="${PWD#"$SDK_TEST_FIXTURE_ROOT"/}"; fi
  printf 'go-test:%s\n' "$module" >>"$SDK_TEST_FIXTURE_TRACE"
fi
exec "$SDK_TEST_FIXTURE_GO" "$@"
`, 0o700)
	fixture.write(t, "../bin/make", `#!/bin/sh
[ "$1" = check_generated ] && [ "$PWD" = "$SDK_TEST_FIXTURE_ROOT/js" ] || exit 71
printf 'make:js\n' >>"$SDK_TEST_FIXTURE_TRACE"
[ "$SDK_TEST_FIXTURE_JS_GENERATED_STALE" != 1 ] || exit 2
`, 0o700)
	fixture.write(t, "../bin/npm", `#!/bin/sh
package="${PWD#"$SDK_TEST_FIXTURE_ROOT"/}"
case "$1" in
  test) printf 'npm:%s\n' "$package" >>"$SDK_TEST_FIXTURE_TRACE" ;;
  ci) printf 'npm-ci:%s\n' "$package" >>"$SDK_TEST_FIXTURE_TRACE" ;;
  *) exit 71 ;;
esac
[ "$SDK_TEST_FIXTURE_NPM_FAILURE" != "$1:$package" ] || exit 3
`, 0o700)
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		// an outer GIT_DIR or GIT_INDEX_FILE must not redirect the fixture repository
		if strings.HasPrefix(name, "URNETWORK_NETWORK_TEST_") || strings.HasPrefix(name, "SDK_TEST_FIXTURE_") || strings.HasPrefix(name, "GIT_") {
			continue
		}
		switch name {
		case "PATH", "URNETWORK_ROOT", "GOWORK", "GOENV", "GOTOOLCHAIN":
			continue
		}
		fixture.env = append(fixture.env, entry)
	}
	fixture.env = append(fixture.env,
		"PATH="+filepath.Join(workspace, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"URNETWORK_ROOT="+workspace,
		"SDK_TEST_FIXTURE_ROOT="+fixture.directory,
		"SDK_TEST_FIXTURE_TRACE="+fixture.tracePath,
		"SDK_TEST_FIXTURE_GO="+goPath,
		"GOWORK=off", "GOENV=off", "GOTOOLCHAIN=local",
	)
	// The formatting gate checks the tracked Go files, so the sdk directory is a
	// repository of its own; a test tracks the files it wants checked. The trace
	// exists before any command so a suite stopped by the gate reads as empty.
	fixture.git(t, "init", "-q")
	fixture.write(t, "../trace", "", 0o600)
	fixture.module(t, ".")
	fixture.write(t, "fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "smoke_test.go", `// Makes the launcher's separate smoke phase observable even under a test filter.
package fixture

import (
	"os"
	"testing"
)

// Uses the exact test name selected by the public SDK launcher.
func TestSDKSmoke(t *testing.T) {
	traceFile, err := os.OpenFile(os.Getenv("SDK_TEST_FIXTURE_TRACE"), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer traceFile.Close()
	if _, err := traceFile.WriteString("smoke:.\n"); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("SDK_TEST_FIXTURE_SMOKE_FAILURE") == "1" {
		t.Fatal("synthetic smoke failure")
	}
}
`, 0o600)
	fixture.write(t, "js/package.json", "{}\n", 0o600)
	return fixture
}

// Writes only within the fixture workspace, including its sibling tool stubs.
func (self *sdkTestScriptFixture) write(t *testing.T, relative, data string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(self.directory, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

// Runs git in the fixture repository with the fixture environment.
func (self *sdkTestScriptFixture) git(t *testing.T, args ...string) {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", args...)
	command.Dir = self.directory
	command.Env = self.env
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, output)
	}
}

// Adds files to the fixture repository's index, which makes them tracked.
func (self *sdkTestScriptFixture) track(t *testing.T, relatives ...string) {
	t.Helper()
	self.git(t, append([]string{"add", "--"}, relatives...)...)
}

// Gives modules synthetic import paths that stay valid when directories contain spaces.
func (self *sdkTestScriptFixture) module(t *testing.T, relative string) {
	t.Helper()
	name := strings.ReplaceAll(relative, " ", "_")
	if name == "." {
		name = "root"
	}
	self.write(t, filepath.Join(relative, "go.mod"), "module sdk-fixture.example/"+name+"\n\ngo 1.26\n", 0o600)
}

// Returns a tiny test whose execution is observable without runtime services.
func sdkTestScriptSource(packageName, constraint string) string {
	if constraint != "" {
		constraint = "//go:build " + constraint + "\n\n"
	}
	return constraint + "package " + packageName + "\n\nimport \"testing\"\n\nfunc TestFixture(t *testing.T) {}\n"
}

// Runs and joins every fixture command; no nested failure output reaches the suite log.
func (self *sdkTestScriptFixture) run(t *testing.T, args ...string) (string, []string, error) {
	t.Helper()
	command := exec.CommandContext(t.Context(), "zsh", append([]string{"./test.sh"}, args...)...)
	command.Dir = self.directory
	command.Env = self.env
	output, err := command.CombinedOutput()
	trace, readErr := os.ReadFile(self.tracePath)
	if readErr != nil {
		t.Fatalf("reading fixture trace: %v; command: %v\n%s", readErr, err, output)
	}
	traceText := strings.TrimSpace(string(trace))
	if traceText == "" {
		return string(output), nil, err
	}
	return string(output), strings.Split(traceText, "\n"), err
}

// A wasm-only module must not abort host testing before packaging and npm.
// Renamed modules, race tags, external tests, filename targets, and nested
// module boundaries make admission depend on Go semantics rather than names.
func TestSdkTestScriptHostModuleDiscovery(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	for _, name := range []string{"build", "cgo", "js", "packaging", "raceonly", "renamed", "testonly", "untested", "zz-parent"} {
		fixture.module(t, name)
	}
	fixture.write(t, "build/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "cgo/gen/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "js/fixture_wasm_test.go", sdkTestScriptSource("fixture", "js"), 0o600)
	fixture.write(t, "packaging/fixture_test.go", sdkTestScriptSource("fixture_test", ""), 0o600)
	fixture.write(t, "raceonly/fixture_test.go", sdkTestScriptSource("fixture", "race"), 0o600)
	fixture.write(t, "renamed/fixture_wasm_test.go", sdkTestScriptSource("fixture", "js"), 0o600)
	fixture.write(t, "testonly/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "untested/fixture.go", "package fixture\n", 0o600)
	fixture.write(t, "untested/fixture_windows_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "zz-parent/fixture_wasm_test.go", sdkTestScriptSource("fixture", "js"), 0o600)
	fixture.module(t, "zz-parent/child")
	fixture.write(t, "zz-parent/child/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	if err != nil {
		t.Fatalf("host module discovery aborted: %v\n%s", err, output)
	}
	expected := []string{"go-test:.", "smoke:.", "go-test:.", "go-test:build", "go-test:cgo", "go-test:packaging", "go-test:raceonly", "go-test:testonly", "make:js", "npm:js"}
	if !slices.Equal(trace, expected) {
		t.Fatalf("module commands = %q, want %q", trace, expected)
	}
}

// Build constraints selected through either the CLI or GOFLAGS must govern
// both discovery and execution, including a js-named module with host tests.
func TestSdkTestScriptBuildTags(t *testing.T) {
	for _, options := range []struct {
		args     []string
		flags    string
		selected bool
	}{
		{args: []string{"-tags", "fixture_tag"}, selected: true},
		{args: []string{"-tags=fixture_tag"}, selected: true},
		{flags: "-tags=fixture_tag", selected: true},
		{args: []string{"-run", "-tags", "-tags", "fixture_tag"}, selected: true},
		{args: []string{"-list", "-tags", "-tags", "fixture_tag"}, selected: true},
		{args: []string{"-tags=other_fixture_tag"}, flags: "-tags=fixture_tag", selected: false},
	} {
		fixture := newSdkTestScriptFixture(t)
		fixture.module(t, "js")
		fixture.write(t, "js/fixture_test.go", sdkTestScriptSource("fixture", "fixture_tag"), 0o600)
		fixture.module(t, "space module")
		fixture.write(t, "space module/fixture_test.go", sdkTestScriptSource("fixture", "fixture_tag"), 0o600)
		if options.flags != "" {
			fixture.env = append(fixture.env, "GOFLAGS="+os.Getenv("GOFLAGS")+" "+options.flags)
		}
		args := append([]string{"-count=1", "-run", "^TestFixture$"}, options.args...)
		output, trace, err := fixture.run(t, args...)
		if err != nil {
			t.Fatalf("tags args=%q flags=%q: %v\n%s", options.args, options.flags, err, output)
		}
		expected := []string{"go-test:.", "smoke:.", "go-test:.", "make:js", "npm:js"}
		if options.selected {
			expected = []string{"go-test:.", "smoke:.", "go-test:.", "go-test:js", "go-test:space module", "make:js", "npm:js"}
		}
		if !slices.Equal(trace, expected) {
			t.Fatalf("tags args=%q flags=%q: commands=%q, want %q", options.args, options.flags, trace, expected)
		}
	}
}

// Empty-module admission must not turn real package-loading errors into skips.
func TestSdkTestScriptDiscoveryErrorStopsSuite(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.module(t, "broken")
	fixture.write(t, "broken/go.mod", "module\n", 0o600)
	fixture.write(t, "broken/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.module(t, "packaging")
	fixture.write(t, "packaging/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	output, trace, err := fixture.run(t, "-run", "^TestFixture$")
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "errors parsing go.mod") {
		t.Fatalf("malformed module result: %v\n%s", err, output)
	}
	if !slices.Equal(trace, []string{"go-test:.", "smoke:.", "go-test:."}) {
		t.Fatalf("discovery error continued the suite: %q", trace)
	}
}

// A committed js client or type file that no longer matches its sources stops
// the suite before the js package tests, with the check's own exit status.
func TestSdkTestScriptStaleJsGeneratedStopsBeforeNpm(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.env = append(fixture.env, "SDK_TEST_FIXTURE_JS_GENERATED_STALE=1")
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 2 {
		t.Fatalf("stale generated js result: %v\n%s", err, output)
	}
	if !slices.Equal(trace, []string{"go-test:.", "smoke:.", "go-test:.", "make:js"}) {
		t.Fatalf("stale generated js continued the suite: %q", trace)
	}
}

// The root's tests that only the sidecar_testhooks build has run in a build of
// their own, but for those that test-t4.sh names, which it runs itself.
func TestSdkTestScriptRunsTheTestsOfTheHooksBuildAlone(t *testing.T) {
	for _, named := range []bool{false, true} {
		fixture := newSdkTestScriptFixture(t)
		fixture.write(t, "hooked_test.go", "//go:build sidecar_testhooks\n\npackage fixture\n\nimport \"testing\"\n\nfunc TestHooked(t *testing.T) {}\n", 0o600)
		expected := []string{"go-test:.", "smoke:.", "go-test:.", "go-test:.", "make:js", "npm:js"}
		if named {
			fixture.write(t, "test-t4.sh", "go test -tags sidecar_testhooks -run '^TestHooked$' .\n", 0o700)
			expected = []string{"go-test:.", "smoke:.", "go-test:.", "make:js", "npm:js"}
		}
		output, trace, err := fixture.run(t, "-count=1", "-run", "^(TestFixture|TestHooked)$")
		if err != nil {
			t.Fatalf("named by test-t4.sh: %t: %v\n%s", named, err, output)
		}
		if ran := strings.Contains(output, "--- PASS: TestHooked"); ran == named || !slices.Equal(trace, expected) {
			t.Fatalf("named by test-t4.sh: %t: the hooked test ran: %t, commands %q, want %q", named, ran, trace, expected)
		}
	}
}

// Gives the fixture npm packages beside js, tracked like the repository's own.
func (self *sdkTestScriptFixture) npmPackages(t *testing.T) {
	t.Helper()
	self.write(t, "egress/npm/package.json", `{"scripts": {"test": "node --test"}}`, 0o600)
	self.write(t, "js/lag tool/package.json", `{"scripts": {"test": "node --test"}}`, 0o600)
	self.write(t, "js/lag tool/package-lock.json", "{}\n", 0o600)
	self.write(t, "js/ready/package.json", `{"scripts": {"test": "node --test"}}`, 0o600)
	self.write(t, "js/ready/package-lock.json", "{}\n", 0o600)
	self.write(t, "js/ready/node_modules/installed", "", 0o600)
	self.write(t, "js/untested/package.json", `{"scripts": {"build": "tsc"}}`, 0o600)
	self.track(t, "egress/npm/package.json", "js/package.json", "js/lag tool/package.json", "js/ready/package.json", "js/untested/package.json")
	self.write(t, "js/untracked/package.json", `{"scripts": {"test": "node --test"}}`, 0o600)
}

// Every tracked npm package with a test script runs, js itself first and once.
// Only a package whose locked dependencies are missing installs them.
func TestSdkTestScriptRunsTheOtherNpmPackages(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.npmPackages(t)
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	if err != nil {
		t.Fatalf("the npm packages aborted the suite: %v\n%s", err, output)
	}
	expected := []string{"go-test:.", "smoke:.", "go-test:.", "make:js", "npm:js", "npm:egress/npm", "npm-ci:js/lag tool", "npm:js/lag tool", "npm:js/ready"}
	if !slices.Equal(trace, expected) {
		t.Fatalf("npm package commands = %q, want %q", trace, expected)
	}
}

// A failed install or test of any npm package is the suite's own exit status.
func TestSdkTestScriptNpmPackageFailureStopsSuite(t *testing.T) {
	for _, failure := range []string{"test:egress/npm", "ci:js/lag tool", "test:js/lag tool"} {
		fixture := newSdkTestScriptFixture(t)
		fixture.npmPackages(t)
		fixture.env = append(fixture.env, "SDK_TEST_FIXTURE_NPM_FAILURE="+failure)
		output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) || exitError.ExitCode() != 3 {
			t.Fatalf("%s: result %v\n%s", failure, err, output)
		}
		if slices.Contains(trace, "npm:js/ready") {
			t.Fatalf("%s: the suite went on: %q", failure, trace)
		}
	}
}

// A failed host test remains terminal and is never retried or followed by npm.
func TestSdkTestScriptHostFailureStopsSuite(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.module(t, "build")
	fixture.write(t, "build/fixture_test.go", fmt.Sprintf("package fixture\nimport \"testing\"\nfunc TestFixture(t *testing.T) { t.Fatal(%q) }\n", "synthetic fixture failure"), 0o600)
	fixture.module(t, "packaging")
	fixture.write(t, "packaging/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "synthetic fixture failure") {
		t.Fatalf("host failure result: %v\n%s", err, output)
	}
	if !slices.Equal(trace, []string{"go-test:.", "smoke:.", "go-test:.", "go-test:build"}) {
		t.Fatalf("host failure retried or continued the suite: %q", trace)
	}
}

// A failed smoke must stop before the ordinary root tests, discovery, and npm.
func TestSdkTestScriptSmokeFailureStopsSuite(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.env = append(fixture.env, "SDK_TEST_FIXTURE_SMOKE_FAILURE=1")
	fixture.module(t, "build")
	fixture.write(t, "build/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "synthetic smoke failure") {
		t.Fatalf("smoke failure result: %v\n%s", err, output)
	}
	if !slices.Equal(trace, []string{"go-test:.", "smoke:."}) {
		t.Fatalf("smoke failure retried or continued the suite: %q", trace)
	}
}

// Passing the separate smoke must not hide a failure in the ordinary root tests.
func TestSdkTestScriptRootFailureStopsSuite(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.write(t, "fixture_test.go", fmt.Sprintf("package fixture\nimport \"testing\"\nfunc TestFixture(t *testing.T) { t.Fatal(%q) }\n", "synthetic root failure"), 0o600)
	fixture.module(t, "build")
	fixture.write(t, "build/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "synthetic root failure") {
		t.Fatalf("root failure result: %v\n%s", err, output)
	}
	if !slices.Equal(trace, []string{"go-test:.", "smoke:.", "go-test:."}) {
		t.Fatalf("root failure retried or continued the suite: %q", trace)
	}
}

// A directory without its own go.mod belongs to the root module. Its tests
// must execute, and a failure there must stop the suite before nested modules.
func TestSdkTestScriptRootSubpackages(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("failure=%t", fail), func(t *testing.T) {
			fixture := newSdkTestScriptFixture(t)
			fixture.write(t, "urmessage/fixture_test.go", fmt.Sprintf(`package urmessage

import "testing"

func TestFixture(t *testing.T) {
	t.Log("subpackage fixture executed")
	if %t {
		t.Fatal("synthetic subpackage failure")
	}
}
`, fail), 0o600)
			fixture.module(t, "build")
			fixture.write(t, "build/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
			output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
			if !strings.Contains(output, "subpackage fixture executed") {
				t.Fatalf("root subpackage tests were omitted: %v\n%s", err, output)
			}
			expected := []string{"go-test:.", "smoke:.", "go-test:."}
			if fail {
				var exitError *exec.ExitError
				if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "synthetic subpackage failure") {
					t.Fatalf("subpackage failure result: %v\n%s", err, output)
				}
			} else {
				if err != nil {
					t.Fatalf("passing subpackage stopped the suite: %v\n%s", err, output)
				}
				expected = append(expected, "go-test:build", "make:js", "npm:js")
			}
			if !slices.Equal(trace, expected) {
				t.Fatalf("subpackage commands = %q, want %q", trace, expected)
			}
		})
	}
}

// A nested module's sibling dependency is real. A checkout without it must not
// claim a passing SDK suite; an available checkout must actually be exercised.
// The fixture keeps the shape of cp3b and its message-server sibling, which
// moved to github.com/urnetwork/message with the rest of messaging.
func TestSdkTestScriptNestedModuleSiblingDependency(t *testing.T) {
	for _, available := range []bool{false, true} {
		t.Run(fmt.Sprintf("available=%t", available), func(t *testing.T) {
			fixture := newSdkTestScriptFixture(t)
			fixture.write(t, "cp3b/go.mod", `module sdk-fixture.example/cp3b

go 1.26

require github.com/urnetwork/message-server v0.0.0

replace github.com/urnetwork/message-server => ../../message-server
`, 0o600)
			fixture.write(t, "cp3b/fixture_test.go", `package cp3b

import (
	"testing"
	server "github.com/urnetwork/message-server"
)

func TestFixture(t *testing.T) { t.Log(server.Marker()) }
`, 0o600)
			if available {
				fixture.write(t, "../message-server/go.mod", "module github.com/urnetwork/message-server\n\ngo 1.26\n", 0o600)
				fixture.write(t, "../message-server/fixture.go", "package server\n\nfunc Marker() string { return \"server fixture executed\" }\n", 0o600)
			}
			output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
			expected := []string{"go-test:.", "smoke:.", "go-test:.", "go-test:cp3b"}
			if available {
				if err != nil || !strings.Contains(output, "server fixture executed") {
					t.Fatalf("available server dependency was not tested: %v\n%s", err, output)
				}
				expected = append(expected, "make:js", "npm:js")
			} else {
				var exitError *exec.ExitError
				if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "replacement directory ../../message-server does not exist") {
					t.Fatalf("missing server dependency did not fail closed: %v\n%s", err, output)
				}
			}
			if !slices.Equal(trace, expected) {
				t.Fatalf("server dependency commands = %q, want %q", trace, expected)
			}
		})
	}
}

// The formatting gate checks the tracked hand-written Go files before any test.
// A tracked generated file (its header names the generator) and an untracked
// file are not checked, even when gofmt would reformat them.
func TestSdkTestScriptGofmtGatePassesCleanTrackedFiles(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.module(t, "build")
	fixture.write(t, "build/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "generated_fixture.go", "// Code generated by a fixture generator. DO NOT EDIT.\n\npackage fixture\n\nfunc  generatedFixture() {}\n", 0o600)
	fixture.write(t, "untracked_fixture.go", "package fixture\n\nfunc  untrackedFixture() {}\n", 0o600)
	fixture.track(t, "fixture_test.go", "smoke_test.go", "build/fixture_test.go", "generated_fixture.go")
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	if err != nil {
		t.Fatalf("gofmt-clean tracked files stopped the suite: %v\n%s", err, output)
	}
	if !strings.Contains(output, "SDK gofmt gate: 3 tracked Go files are gofmt-clean, 1 generated skipped\n") {
		t.Fatalf("gofmt gate did not check exactly the 3 hand-written tracked files:\n%s", output)
	}
	expected := []string{"go-test:.", "smoke:.", "go-test:.", "go-test:build", "make:js", "npm:js"}
	if !slices.Equal(trace, expected) {
		t.Fatalf("gofmt gate commands = %q, want %q", trace, expected)
	}
}

// A tracked Go file that gofmt would reformat stops the suite before the smoke
// and names the file. The fixture is the over-indented struct literal that once
// left the sdk's transfer_diag.go unformatted.
func TestSdkTestScriptGofmtGateStopsSuite(t *testing.T) {
	fixture := newSdkTestScriptFixture(t)
	fixture.module(t, "build")
	fixture.write(t, "build/fixture_test.go", sdkTestScriptSource("fixture", ""), 0o600)
	fixture.write(t, "build/misformatted.go", `package fixture

type pair struct{ first, second int }

func pairOf() pair {
	return pair{
			first:  1,
			second: 2,
		}
}
`, 0o600)
	fixture.track(t, "fixture_test.go", "smoke_test.go", "build/fixture_test.go", "build/misformatted.go")
	output, trace, err := fixture.run(t, "-count=1", "-run", "^TestFixture$")
	var exitError *exec.ExitError
	if !errors.As(err, &exitError) || exitError.ExitCode() != 1 || !strings.Contains(output, "./build/misformatted.go") {
		t.Fatalf("misformatted tracked file result: %v\n%s", err, output)
	}
	if len(trace) != 0 {
		t.Fatalf("gofmt failure still ran suite commands: %q", trace)
	}
}

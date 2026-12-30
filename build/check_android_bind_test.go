// Runs make check_android_bind with stub tools, so the target's offline
// environment, its bind arguments, where it writes and what it hands
// mobileexports are observable without an NDK, a bind or a JDK. The real bind
// is the target itself, run by hand or by tip-check.
package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// A copy of the target's three files under a disposable sdk directory, with a
// stub gomobile, jar and go first on PATH. Each stub records its arguments, its
// environment and its directory in logs.
type androidBindCheckFixture struct {
	sdkDirectory string
	logs         string
	env          []string
}

// Copies the Makefile, the script and the declared exceptions from this
// directory, writes the stubs, and holds an environment whose module settings
// are a caller's that the target must override.
func newAndroidBindCheckFixture(t *testing.T) *androidBindCheckFixture {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the Android bind check runs on Darwin and Linux build hosts")
	}
	base := t.TempDir()
	fixture := &androidBindCheckFixture{
		sdkDirectory: filepath.Join(base, "sdk"),
		logs:         filepath.Join(base, "logs"),
	}
	buildDirectory := filepath.Join(fixture.sdkDirectory, "build")
	binDirectory := filepath.Join(base, "bin")
	for _, directory := range []string{buildDirectory, fixture.logs, binDirectory} {
		testingBuildNoError(t, os.MkdirAll(directory, 0o755))
	}
	for _, name := range []string{"Makefile", "check_android_bind.sh", "check_android_bind_exceptions.txt"} {
		contents, err := os.ReadFile(name)
		testingBuildNoError(t, err)
		info, err := os.Stat(name)
		testingBuildNoError(t, err)
		testingBuildNoError(t, os.WriteFile(filepath.Join(buildDirectory, name), contents, info.Mode().Perm()))
	}
	writeStub := func(name string, script string) {
		testingBuildNoError(t, os.WriteFile(filepath.Join(binDirectory, name), []byte(script), 0o755))
	}
	writeStub("gomobile", `#!/bin/sh
# gomobile bind ... -o <aar> ...: the AAR, and the sources JAR gomobile writes beside it.
printf '%s\n' "$@" >"$ANDROID_BIND_FIXTURE_LOGS/gomobile.args"
env >"$ANDROID_BIND_FIXTURE_LOGS/gomobile.env"
pwd -P >"$ANDROID_BIND_FIXTURE_LOGS/gomobile.pwd"
aar=
while [ "$#" -gt 0 ]; do
  if [ "$1" = -o ]; then aar="$2"; fi
  shift
done
[ -n "$aar" ] || exit 64
printf 'fixture aar\n' >"$aar"
[ -n "$ANDROID_BIND_FIXTURE_NO_SOURCES" ] || printf 'fixture sources\n' >"${aar%/*}/URnetworkSdk-sources.jar"
`)
	writeStub("jar", `#!/bin/sh
# jar xf ../URnetworkSdk-sources.jar, in the sources directory: one generated class.
[ "$#" -eq 2 ] && [ "$1" = xf ] && [ -s "$2" ] || exit 64
mkdir -p com/bringyour/sdk
printf 'public final class Sdk {}\n' >com/bringyour/sdk/Sdk.java
`)
	writeStub("go", `#!/bin/sh
# go list answers the DefaultGODEBUG the recipe reads; go run is the mobileexports check,
# which lists the sources it was handed and exits as the test asks.
case "$1" in
list)
  env >"$ANDROID_BIND_FIXTURE_LOGS/go-list.env"
  pwd -P >"$ANDROID_BIND_FIXTURE_LOGS/go-list.pwd"
  printf 'fixturedefault=1\n'
  ;;
run)
  printf '%s\n' "$@" >"$ANDROID_BIND_FIXTURE_LOGS/go-run.args"
  env >"$ANDROID_BIND_FIXTURE_LOGS/go-run.env"
  pwd -P >"$ANDROID_BIND_FIXTURE_LOGS/go-run.pwd"
  for sources; do :; done
  (cd "$sources" && find . -type f) >"$ANDROID_BIND_FIXTURE_LOGS/go-run.sources"
  exit "${ANDROID_BIND_FIXTURE_CHECK_STATUS:-0}"
  ;;
*)
  exit 64
  ;;
esac
`)
	environment := []string{}
	for _, item := range testingBuildEnvironmentWithoutAndroidLock() {
		name, _, _ := strings.Cut(item, "=")
		switch name {
		case "PATH", "GODEBUG", "MAKEFLAGS", "MAKELEVEL", "MFLAGS", "WARP_VERSION":
			continue
		}
		environment = append(environment, item)
	}
	fixture.env = append(environment,
		"PATH="+binDirectory+string(os.PathListSeparator)+os.Getenv("PATH"),
		"WARP_VERSION=test",
		"ANDROID_BIND_FIXTURE_LOGS="+fixture.logs,
		// a caller's module settings, which the target must override
		"GOPROXY=https://proxy.example",
		"GONOPROXY=example.com",
		"GOSUMDB=sum.example",
		"GOTOOLCHAIN=auto",
		"GOENV="+filepath.Join(base, "go.env"),
		"GOWORK="+filepath.Join(base, "go.work"),
		"GOFLAGS=-mod=mod",
	)
	return fixture
}

// Runs the target from outside the build module, as make -f does, so the
// recipe must find the module itself.
func (self *androidBindCheckFixture) check(t *testing.T, environment ...string) ([]byte, error) {
	t.Helper()
	makefile := filepath.Join(self.sdkDirectory, "build", "Makefile")
	command := exec.CommandContext(t.Context(), "make", "--no-print-directory", "-f", makefile, "check_android_bind")
	command.Dir = filepath.Dir(self.sdkDirectory)
	command.Env = append(slices.Clone(self.env), environment...)
	return command.CombinedOutput()
}

// The lines a stub recorded under name, or nil when it did not run.
func (self *androidBindCheckFixture) log(t *testing.T, name string) []string {
	t.Helper()
	contents, err := os.ReadFile(filepath.Join(self.logs, name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	testingBuildNoError(t, err)
	return strings.Split(strings.TrimSuffix(string(contents), "\n"), "\n")
}

// What the check left in ../temp, which must be nothing once it ends.
func (self *androidBindCheckFixture) leftInTemp(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(self.sdkDirectory, "temp"))
	testingBuildNoError(t, err)
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// The check binds android/arm64 at API 24 with build_android's flags, tags and
// packages, offline whatever module settings its caller holds, into a
// directory under ../temp that it removes, and hands mobileexports the sdk's
// sources, the declared exceptions and the extracted Java.
func TestAndroidBindCheckBindsOfflineWithTheReleaseFlags(t *testing.T) {
	fixture := newAndroidBindCheckFixture(t)
	output, err := fixture.check(t)
	if err != nil {
		t.Fatalf("make check_android_bind failed: %v\n%s", err, output)
	}

	gomobileArgs := fixture.log(t, "gomobile.args")
	outputPath := ""
	if len(gomobileArgs) > 4 {
		outputPath = gomobileArgs[4]
	}
	outputDirectory, found := strings.CutSuffix(outputPath, "/URnetworkSdk.aar")
	if !found || !strings.HasPrefix(outputDirectory, "../temp/android-bind-check.") {
		t.Fatalf("the bind wrote %q, want an AAR under ../temp: %q", outputPath, gomobileArgs)
	}
	wantGomobileArgs := []string{
		"bind", "-target", "android/arm64", "-o", outputPath,
		"-androidapi", "24", "-tags", "sdk_mobile_bind",
		"-javapkg", "com.bringyour", "-trimpath", "-gcflags", "-dwarf=false",
		"-ldflags", "-w -X github.com/urnetwork/sdk.Version=test -X=runtime.godebugDefault=fixturedefault=1,memprofilerate=0,adaptivestackstart=0 -compressdwarf=false -buildid= -checklinkname=0",
		"github.com/urnetwork/sdk", "github.com/urnetwork/sdk/hotspot",
	}
	if !slices.Equal(gomobileArgs, wantGomobileArgs) {
		t.Errorf("gomobile ran with\n%q\nwant\n%q", gomobileArgs, wantGomobileArgs)
	}
	wantRunArgs := []string{
		"run", "./cmd/mobileexports", "-check-noexport", "..",
		"-noexport-exceptions", "check_android_bind_exceptions.txt", outputDirectory + "/sources",
	}
	if runArgs := fixture.log(t, "go-run.args"); !slices.Equal(runArgs, wantRunArgs) {
		t.Errorf("mobileexports ran with\n%q\nwant\n%q", runArgs, wantRunArgs)
	}
	if sources := fixture.log(t, "go-run.sources"); !slices.Equal(sources, []string{"./com/bringyour/sdk/Sdk.java"}) {
		t.Errorf("mobileexports was handed %q, want the extracted Java", sources)
	}

	buildDirectory, err := filepath.EvalSymlinks(filepath.Join(fixture.sdkDirectory, "build"))
	testingBuildNoError(t, err)
	for _, tool := range []string{"go-list", "gomobile", "go-run"} {
		if directory := fixture.log(t, tool+".pwd"); !slices.Equal(directory, []string{buildDirectory}) {
			t.Errorf("%s ran in %q, want the build module %s", tool, directory, buildDirectory)
		}
		environment := fixture.log(t, tool+".env")
		for _, want := range []string{
			"GOPROXY=off", "GONOPROXY=none", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOENV=off", "GOWORK=off",
			"GOFLAGS=-mod=mod -mod=readonly", "GOEXPERIMENT=greenteagc",
		} {
			if !slices.Contains(environment, want) {
				t.Errorf("%s ran without %s", tool, want)
			}
		}
		if slices.ContainsFunc(environment, func(item string) bool { return strings.HasPrefix(item, "GODEBUG=") }) {
			t.Errorf("%s ran with a GODEBUG the recipe set", tool)
		}
	}
	if left := fixture.leftInTemp(t); len(left) != 0 {
		t.Errorf("the check left %q in ../temp", left)
	}
}

// A failing export check, or a bind with no sources JAR, fails the target, and
// either way the check leaves nothing in ../temp.
func TestAndroidBindCheckFailsClosed(t *testing.T) {
	for _, c := range []struct {
		name        string
		environment []string
		wantRun     bool
	}{
		{name: "the export check fails", environment: []string{"ANDROID_BIND_FIXTURE_CHECK_STATUS=1"}, wantRun: true},
		{name: "no sources JAR", environment: []string{"ANDROID_BIND_FIXTURE_NO_SOURCES=1"}, wantRun: false},
	} {
		fixture := newAndroidBindCheckFixture(t)
		output, err := fixture.check(t, c.environment...)
		var exitError *exec.ExitError
		if !errors.As(err, &exitError) {
			t.Errorf("%s: make returned %v, want a failure:\n%s", c.name, err, output)
		}
		if ran := fixture.log(t, "go-run.args") != nil; ran != c.wantRun {
			t.Errorf("%s: mobileexports ran %t, want %t", c.name, ran, c.wantRun)
		}
		if left := fixture.leftInTemp(t); len(left) != 0 {
			t.Errorf("%s: the check left %q in ../temp", c.name, left)
		}
	}
}

// The directory the check binds into is one the sdk's git ignores, so a run,
// or one cut short before its cleanup, leaves the worktree clean.
func TestAndroidBindCheckWritesWhereGitIgnores(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git to read the sdk's ignore rules with")
	}
	command := exec.CommandContext(t.Context(), "git", "-C", "..", "check-ignore", "--no-index", "-q",
		"temp/android-bind-check.fixture/URnetworkSdk.aar")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git does not ignore the check's output directory under the sdk's temp: %v\n%s", err, output)
	}
}

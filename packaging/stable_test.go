// SPDX-License-Identifier: MPL-2.0
package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestReleaseDownloadURLNamesTheNightlyTag(t *testing.T) {
	t.Setenv("SDK_PACKAGE_VERSION", "2026.11.22")
	t.Setenv("SDK_RELEASE_TAG", "")
	if got, want := releaseDownloadURL("a.gz"), "https://github.com/urnetwork/build/releases/download/v2026.11.22/a.gz"; got != want {
		t.Fatalf("default: %s, want %s", got, want)
	}
	// stable packages point at the nightly release that carries their assets
	t.Setenv("SDK_RELEASE_TAG", "v2026.11.22-1105365180")
	if got, want := releaseDownloadURL("a.gz"), "https://github.com/urnetwork/build/releases/download/v2026.11.22-1105365180/a.gz"; got != want {
		t.Fatalf("stable: %s, want %s", got, want)
	}
	t.Setenv("SDK_RELEASE_REPOSITORY", "urnetwork/sdk")
	if got, want := releaseDownloadURL("a.gz"), "https://github.com/urnetwork/sdk/releases/download/v2026.11.22-1105365180/a.gz"; got != want {
		t.Fatalf("sdk release: %s, want %s", got, want)
	}
}

func TestStableVersionPattern(t *testing.T) {
	for v, ok := range map[string]bool{"2026.11.22": true, "2026.11.22-1105365180": false, "2026.11": false, "": false} {
		if stableVersionPattern.MatchString(v) != ok {
			t.Errorf("%q: want %v", v, ok)
		}
	}
	if got := stableBundleName("python", "2026.11.22-1"); got != "URnetworkSdk-stable-python-2026.11.22-1.tar.gz" {
		t.Fatal(got)
	}
}

func TestTarGzDirRoundTrip(t *testing.T) {
	dir := t.TempDir()
	textFile(filepath.Join(dir, "manifest.json"), "{}\n")
	textFile(filepath.Join(dir, "artifacts", "x.whl"), "wheel")
	out := filepath.Join(t.TempDir(), "b.tar.gz")
	if err := tarGzDir(dir, out); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	var names []string
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, h.Name)
		if h.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(tr)
			files[h.Name] = string(b)
		}
	}
	sort.Strings(names)
	if len(names) != 3 || names[0] != "artifacts/" || files["artifacts/x.whl"] != "wheel" || files["manifest.json"] != "{}\n" {
		t.Fatalf("entries %v files %v", names, files)
	}
}

// The crate's build script downloads the runtime only from a release of these
// repositories, so it must know each one the packaging names.
func TestCrateBuildScriptKnowsTheReleaseRepositories(t *testing.T) {
	source := string(read(path("rust/build.rs")))
	match := regexp.MustCompile(`const RELEASE_REPOSITORIES: \[&str; \d+\] = \[([^\]]*)\];`).FindStringSubmatch(source)
	if match == nil {
		t.Fatal("rust/build.rs has no list of release repositories")
	}
	for _, repository := range []string{buildRepository, sdkRepository} {
		if !strings.Contains(match[1], `"`+repository+`"`) {
			t.Errorf("rust/build.rs refuses the releases of %s", repository)
		}
	}
}

// A source tree as a release leaves it when the stable phase starts: the root
// module in its version's directory, and the package sources beside the outputs
// of the builds before it. `make` stands for
// the language builds and reads its behavior from the files under fakes.
func stableFixture(t *testing.T) (fakes string) {
	t.Helper()
	sourceRoot := root
	root = t.TempDir()
	t.Cleanup(func() { root = sourceRoot })
	for _, name := range []string{
		"v2026/LICENSE", "v2026/NOTICE", "cgo/Makefile", "cgo/include/urnetwork_sdk.h", "packaging/main.go", "packaging/language.mk",
		"python/pyproject.toml", "python/src/urnetwork/__init__.py", "csharp/Sdk.cs", "ruby/lib/urnetwork.rb",
		"java/pom.xml", "rust/Cargo.toml", "swift/Makefile",
	} {
		textFile(path(name), name)
	}
	for _, name := range []string{
		"cgo/build/linux/amd64/libURnetworkSdk.so", "python/dist/old.whl", "rust/target/debug/x", "java/src/main/resources/native/x",
		"packaging/release/assets/URnetworkSdk-0.0.0-123-linux-amd64.gz", "build/apple/URnetworkSdk.xcframework.zip",
	} {
		textFile(path(name), "output")
	}
	framework := path("build/apple/URnetworkSdk.xcframework/macos-arm64_x86_64/URnetworkSdk.framework")
	mkdir(filepath.Join(framework, "Versions/A/Headers"))
	must(os.Symlink("Versions/Current/Headers", filepath.Join(framework, "Headers")))
	mkdir(path("packaging/.venv/bin"))
	must(os.Symlink("/usr/bin/python3", path("packaging/.venv/bin/python")))

	fakes = t.TempDir()
	toolScript(t, filepath.Join(fakes, "make"), `
language=$(basename "$PWD")
printf '%s %s\n' "$language" "$*" >> "`+fakes+`/calls"
if [ -f "`+fakes+`/fail-$language" ]; then
  [ "$1" = package ] && printf 'orphan' > "$SDK_C_RELEASE_ASSETS/orphan-$language.zip"
  exit 7
fi
[ "$1" = build_darwin ] && exit 0
if [ "$1" = check-package ] && [ -s "`+fakes+`/stand-$language" ]; then
  runs=$(cat "`+fakes+`/stand-$language")
  if [ "$runs" -gt 0 ]; then
    echo $((runs - 1)) > "`+fakes+`/stand-$language"
    sleep 3600 &
    echo $! >> "`+fakes+`/standing"
    wait
  fi
fi
mkdir -p dist/artifacts dist/project/target
printf '{"version":"%s"}' "$SDK_PACKAGE_VERSION" > dist/manifest.json
printf '{}' > dist/checked.json
printf 'package' > "dist/artifacts/$language.package"
printf 'compiler output' > dist/project/target/large
ln -sf large dist/project/target/link
[ "$language" = cgo ] && printf 'archive' | tee "$SDK_C_RELEASE_ASSETS/URnetworkSdk-C-$SDK_PACKAGE_VERSION-linux-amd64.zip" > "dist/artifacts/URnetworkSdk-C-$SDK_PACKAGE_VERSION-linux-amd64.zip"
[ "$language" = rust ] && printf 'runtime' > "$SDK_RUST_RELEASE_ASSETS/URnetworkSdk-$SDK_PACKAGE_VERSION-linux-amd64.gz"
exit 0
`)
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("SDK_PACKAGE_VERSION", "0.0.0-123")
	t.Setenv("SDK_STABLE_VERSION", "0.0.0")
	t.Setenv("SDK_RELEASE_TAG", "v0.0.0-123")
	return fakes
}

func stableResult(t *testing.T) map[string]string {
	t.Helper()
	var index stableIndex
	jsonRead(path("packaging/release/assets/URnetworkSdk-stable-0.0.0-123.json"), &index)
	if len(index.Languages) != len(stableLanguages) {
		t.Fatalf("index %v", index)
	}
	return index.Languages
}

// The stable phase runs after the platform builds, so its tree holds an Apple
// framework, whose macOS slice is made of links, and other build output.
func TestStableStagesEveryLanguageBesideBuildOutput(t *testing.T) {
	stableFixture(t)
	textFile(path("packaging/release/native.json"), "{}")
	if message := panicMessage(releaseStable); message != "" {
		t.Fatal(message)
	}
	for language, result := range stableResult(t) {
		if result != "ok" {
			t.Errorf("%s: %s", language, result)
		}
		bundle := tarFiles(path("packaging/release/assets", stableBundleName(language, "0.0.0-123")))
		count := 4
		if language == "cgo" || language == "rust" {
			count++
		}
		if len(bundle) != count || string(bundle["artifacts/"+language+".package"]) != "package" || bundle["manifest.json"] == nil || bundle["checked.json"] == nil {
			t.Errorf("%s bundle holds %d files", language, len(bundle))
		}
		var public struct {
			Assets []publicFile `json:"assets"`
		}
		must(json.Unmarshal(bundle["public.json"], &public))
		want := map[string]string{
			"cgo":  "https://github.com/urnetwork/sdk/releases/download/v0.0.0-123/URnetworkSdk-C-0.0.0-linux-amd64.zip artifacts/URnetworkSdk-C-0.0.0-linux-amd64.zip",
			"rust": "https://github.com/urnetwork/sdk/releases/download/v0.0.0-123/URnetworkSdk-0.0.0-linux-amd64.gz assets/URnetworkSdk-0.0.0-linux-amd64.gz",
			// the nightly's own release carries the framework
			"swift": "https://github.com/urnetwork/build/releases/download/v0.0.0-123/URnetworkSdk-0.0.0-123.xcframework.zip ",
		}[language]
		got := ""
		for _, asset := range public.Assets {
			got += asset.URL + " " + asset.File
			if asset.File != "" && fmt.Sprintf("%x", sha256.Sum256(bundle[asset.File])) != asset.SHA256 {
				t.Errorf("%s: %s differs from its sum", language, asset.File)
			}
		}
		if got != want {
			t.Errorf("%s downloads %q, want %q", language, got, want)
		}
	}
	// the nightly's release takes one asset for each language and the index
	want := map[string]bool{"URnetworkSdk-0.0.0-123-linux-amd64.gz": true, "URnetworkSdk-stable-0.0.0-123.json": true}
	for _, language := range stableLanguages {
		want[stableBundleName(language, "0.0.0-123")] = true
	}
	if got := dirFiles(path("packaging/release/assets")); !maps.Equal(got, want) {
		t.Errorf("release assets %v", got)
	}

	tree := filepath.Join(t.TempDir(), "sdk")
	stableTree(tree)
	for _, name := range []string{"python/src/urnetwork/__init__.py", "packaging/main.go", "cgo/include/urnetwork_sdk.h", "NOTICE"} {
		if !exists(filepath.Join(tree, name)) {
			t.Errorf("source %s is not in the tree", name)
		}
	}
	for _, name := range []string{"build", "cgo/build", "python/dist", "rust/target", "java/src/main/resources/native", "packaging/release", "packaging/.venv"} {
		if exists(filepath.Join(tree, name)) {
			t.Errorf("build output %s is in the tree", name)
		}
	}
}

func TestStableRecordsAFailedLanguageAndDropsItsAssets(t *testing.T) {
	fakes := stableFixture(t)
	textFile(path("packaging/release/native.json"), "{}")
	textFile(filepath.Join(fakes, "fail-cgo"), "")
	if message := panicMessage(releaseStable); message != "1 stable SDK package languages failed" {
		t.Fatal(message)
	}
	for language, result := range stableResult(t) {
		if ok := language != "cgo"; (result == "ok") != ok || exists(path("packaging/release/assets", stableBundleName(language, "0.0.0-123"))) != ok {
			t.Errorf("%s: %s", language, result)
		}
	}
	if exists(path("packaging/release/assets/orphan-cgo.zip")) {
		t.Error("an archive of the failed language is staged")
	}
	if !exists(path("packaging/release/assets/URnetworkSdk-0.0.0-123-linux-amd64.gz")) {
		t.Error("the nightly's own asset is gone")
	}
}

// A language whose tool stands still fails after a second try and the others go
// on. One that stands still once is packaged. Nothing that stood is left.
func TestStableEndsAToolThatStandsStill(t *testing.T) {
	fakes := stableFixture(t)
	textFile(path("packaging/release/native.json"), "{}")
	textFile(filepath.Join(fakes, "stand-csharp"), "2")
	textFile(filepath.Join(fakes, "stand-ruby"), "1")
	standing := func() []string {
		b, _ := os.ReadFile(filepath.Join(fakes, "standing"))
		return strings.Fields(string(b))
	}
	timer := packageStepTimer
	t.Cleanup(func() { packageStepTimer = timer })
	// the limit is over as soon as one more tool stands
	packageStepTimer = func() <-chan time.Time {
		over := make(chan time.Time, 1)
		before := len(standing())
		go func() {
			for t.Context().Err() == nil {
				if len(standing()) > before {
					over <- time.Now()
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
		}()
		return over
	}
	if message := panicMessage(releaseStable); message != "1 stable SDK package languages failed" {
		t.Fatal(message)
	}
	for language, result := range stableResult(t) {
		want := "ok"
		if language == "csharp" {
			want = "failed: make check-package stood still for 20m0s, twice"
		}
		if result != want {
			t.Errorf("%s: %s", language, result)
		}
	}
	calls := string(read(filepath.Join(fakes, "calls")))
	for language, runs := range map[string]int{"csharp": 2, "ruby": 2, "python": 1} {
		if got := strings.Count(calls, language+" check-package\n"); got != runs {
			t.Errorf("%s check-package ran %d times, want %d", language, got, runs)
		}
	}
	if got := len(standing()); got != 3 {
		t.Errorf("%d tools stood still, want 3", got)
	}
	for _, id := range standing() {
		for exec.Command("ps", "-p", id).Run() == nil {
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// Unusable native libraries fail the packages that carry them, each with the
// reason in the index the nightly publishes. The Swift package has its own.
func TestStableRecordsMissingNativeLibraries(t *testing.T) {
	fakes := stableFixture(t)
	t.Setenv("WINDOWS_BUILD_ARCHITECTURES", "amd64,arm64")
	jsonWrite(path("packaging/release/plan.json"), releasePlan{Version: "0.0.0-123"})
	writeZip(t, path("cgo/build/URnetworkSdkWindows.zip"), archiveEntry{name: `windows\amd64\URnetworkSdk.dll`, body: "dll"})
	if message := panicMessage(releaseStable); message != "6 stable SDK package languages failed" {
		t.Fatal(message)
	}
	for language, result := range stableResult(t) {
		want := "failed: native libraries: Windows SDK ZIP is missing windows/arm64/URnetworkSdk.dll"
		if language == "swift" {
			want = "ok"
		}
		if result != want {
			t.Errorf("%s: %s", language, result)
		}
	}
	if calls := string(read(filepath.Join(fakes, "calls"))); calls != "cgo build_darwin\nswift package\nswift check-package\n" {
		t.Errorf("builds %q", calls)
	}
}

// The library list outlives a release in the ignored release directory. The
// next release's libraries have other bytes, so its plan starts without one.
func TestReleasePlanDropsTheLibraryListOfAnEarlierRelease(t *testing.T) {
	isolateCredentials(t)
	stableFixture(t)
	textFile(path("packaging/release/native.json"), `{"abi":1,"version":"0.0.0-122"}`)
	releaseStage("plan")
	if exists(path("packaging/release/native.json")) {
		t.Fatal("the earlier release's library list survived")
	}
}

func TestStableBuildsSomeLanguagesAndKeepsTheOthersResults(t *testing.T) {
	fakes := stableFixture(t)
	textFile(path("packaging/release/native.json"), "{}")
	textFile(filepath.Join(fakes, "fail-ruby"), "")
	if message := panicMessage(releaseStable); message != "1 stable SDK package languages failed" {
		t.Fatal(message)
	}
	must(os.Remove(filepath.Join(fakes, "fail-ruby")))
	must(os.Remove(filepath.Join(fakes, "calls")))
	t.Setenv("SDK_STABLE_LANGUAGES", "ruby")
	if message := panicMessage(releaseStable); message != "" {
		t.Fatal(message)
	}
	for language, result := range stableResult(t) {
		if result != "ok" {
			t.Errorf("%s: %s", language, result)
		}
	}
	if calls := string(read(filepath.Join(fakes, "calls"))); calls != "ruby package\nruby check-package\n" {
		t.Errorf("builds %q", calls)
	}
	t.Setenv("SDK_STABLE_LANGUAGES", "ruby,perl")
	if message := panicMessage(releaseStable); message != "unknown stable SDK language: perl" {
		t.Error(message)
	}
}

// The folder a publisher reads instead of the release's assets: what built,
// with its sum, and the commit that built it.
func TestStableFolder(t *testing.T) {
	fakes := stableFixture(t)
	textFile(path("packaging/release/native.json"), "{}")
	textFile(filepath.Join(fakes, "fail-ruby"), "")
	panicMessage(releaseStable)
	textFile(filepath.Join(npmNameOut(), "artifacts/urnetwork-0.0.0-123.tgz"), "npm package")
	jsonWrite(filepath.Join(npmNameOut(), "manifest.json"), inventory{Version: "0.0.0-123", Artifacts: artifactsIn(filepath.Join(npmNameOut(), "artifacts"))})
	markChecked(npmNameOut())
	toolScript(t, filepath.Join(fakes, "git"), `[ "$1" = rev-parse ] && echo 0123456789abcdef; exit 0`)
	folder := filepath.Join(t.TempDir(), "folder")
	releaseFolder(folder)
	var index packageFolder
	jsonRead(filepath.Join(folder, packageFolderIndex), &index)
	if index.Nightly != "v0.0.0-123" || index.StableVersion != "0.0.0" || index.SourceRevision != "0123456789abcdef" || len(index.Bundles) != len(stableLanguages) {
		t.Fatalf("%+v", index)
	}
	if _, ok := index.Bundles["ruby"]; ok {
		t.Error("a failed language is in the folder")
	}
	for language, bundle := range index.Bundles {
		p := filepath.Join(folder, bundle.Name)
		if bundle.Name != stableBundleName(language, "0.0.0-123") || hash(p) != bundle.SHA256 || tarFiles(p)["manifest.json"] == nil {
			t.Errorf("%s: %+v", language, bundle)
		}
	}
	if string(tarFiles(filepath.Join(folder, "URnetworkSdk-stable-npm-0.0.0-123.tar.gz"))["artifacts/urnetwork-0.0.0-123.tgz"]) != "npm package" {
		t.Error("the npm package is not in its bundle")
	}
	toolScript(t, filepath.Join(fakes, "git"), `[ "$1" = status ] && echo " M packaging/main.go"; exit 0`)
	if message := panicMessage(func() { releaseFolder(folder) }); message != "the package sources have changes that no commit holds" {
		t.Error(message)
	}
}

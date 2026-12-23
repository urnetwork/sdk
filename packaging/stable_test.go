// SPDX-License-Identifier: MPL-2.0
package main

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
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

// A source tree as a release leaves it when the stable phase starts: the
// package sources beside the outputs of the builds before it. `make` stands for
// the language builds and reads its behavior from the files under fakes.
func stableFixture(t *testing.T) (fakes string) {
	t.Helper()
	sourceRoot := root
	root = t.TempDir()
	t.Cleanup(func() { root = sourceRoot })
	for _, name := range []string{
		"LICENSE", "NOTICE", "cgo/Makefile", "cgo/include/urnetwork_sdk.h", "packaging/main.go", "packaging/language.mk",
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
mkdir -p dist/artifacts dist/project/target
printf '{"version":"%s"}' "$SDK_PACKAGE_VERSION" > dist/manifest.json
printf '{}' > dist/checked.json
printf 'package' > "dist/artifacts/$language.package"
printf 'compiler output' > dist/project/target/large
ln -sf large dist/project/target/link
[ "$language" = cgo ] && printf 'archive' > "$SDK_C_RELEASE_ASSETS/URnetworkSdk-C-$SDK_PACKAGE_VERSION-linux-amd64.zip"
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
		if len(bundle) != 4 || string(bundle["artifacts/"+language+".package"]) != "package" || bundle["manifest.json"] == nil || bundle["checked.json"] == nil {
			t.Errorf("%s bundle holds %d files", language, len(bundle))
		}
		if hasArchive := strings.Contains(string(bundle["public.json"]), "URnetworkSdk-C-0.0.0-linux-amd64.zip"); hasArchive != (language == "cgo") {
			t.Errorf("%s public assets %s", language, bundle["public.json"])
		}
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
		t.Error("an archive of the failed language is still staged")
	}
	if !exists(path("packaging/release/assets/URnetworkSdk-0.0.0-123-linux-amd64.gz")) {
		t.Error("the nightly's own asset is gone")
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

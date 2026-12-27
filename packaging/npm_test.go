// SPDX-License-Identifier: MPL-2.0
package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A checkout whose npm packages are built, checked and ready to publish. `npm`
// stands for the registry: it records each upload and refuses the tarball named
// in the file refuse.
func npmFixture(t *testing.T) (fakes string) {
	t.Helper()
	isolateCredentials(t)
	sourceRoot := root
	root = t.TempDir()
	t.Cleanup(func() { root = sourceRoot })
	for out, names := range map[string][]string{
		path("js/release"): {"urnetwork-sdk-0.0.0-123.tgz", "urnetwork-sdk-js-0.0.0-123.tgz"},
		npmNameOut():       {"urnetwork-0.0.0-123.tgz"},
	} {
		for _, name := range names {
			textFile(filepath.Join(out, "artifacts", name), name)
		}
		jsonWrite(filepath.Join(out, "manifest.json"), inventory{Version: "0.0.0-123", Artifacts: artifactsIn(filepath.Join(out, "artifacts"))})
		markChecked(out)
	}
	fakes = t.TempDir()
	toolScript(t, filepath.Join(fakes, "npm"), `
name=$(basename "$2")
if [ "$name" = "$(cat "`+fakes+`/refuse" 2>/dev/null)" ]; then
  echo "npm notice $name" >&2
  echo "npm error code E403" >&2
  echo "npm error 403 Forbidden - PUT https://registry.npmjs.org/x - You may not perform that action" >&2
  echo "npm error A complete log of this run can be found in: /x.log" >&2
  exit 1
fi
echo "$name $*" >> "`+fakes+`/uploads"
`)
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("NPM_TOKEN", "test-only-token")
	return fakes
}

func npmUploads(fakes string) string {
	names := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(read(filepath.Join(fakes, "uploads")))), "\n") {
		name, _, _ := strings.Cut(line, " ")
		names = append(names, name)
	}
	return strings.Join(names, " ")
}

func TestNpmPublishesBothNames(t *testing.T) {
	fakes := npmFixture(t)
	publishNpmNames("0.0.0-123")
	if got := npmUploads(fakes); got != "urnetwork-sdk-0.0.0-123.tgz urnetwork-sdk-js-0.0.0-123.tgz urnetwork-0.0.0-123.tgz" {
		t.Fatal(got)
	}
	var result npmNameResult
	jsonRead(path("js/release/npm-name.json"), &result)
	if result != (npmNameResult{Name: "urnetwork", Version: "0.0.0-123"}) {
		t.Fatalf("%+v", result)
	}
}

// Projects depend on the first name, so a refused upload of the second leaves
// the release whole and says why.
func TestNpmSecondNameFailureIsAWarning(t *testing.T) {
	fakes := npmFixture(t)
	textFile(filepath.Join(fakes, "refuse"), "urnetwork-0.0.0-123.tgz")
	if message := panicMessage(func() { publishNpmNames("0.0.0-123") }); message != "" {
		t.Fatal(message)
	}
	if got := npmUploads(fakes); got != "urnetwork-sdk-0.0.0-123.tgz urnetwork-sdk-js-0.0.0-123.tgz" {
		t.Fatal(got)
	}
	var result npmNameResult
	jsonRead(path("js/release/npm-name.json"), &result)
	want := "npm publish urnetwork-0.0.0-123.tgz: exit status 1: code E403: 403 Forbidden - PUT https://registry.npmjs.org/x - You may not perform that action"
	if result.Failed != want {
		t.Fatalf("%q", result.Failed)
	}
}

// A second name that can't be packed or checked is a warning too, with its
// reason in the result.
func TestNpmSecondNameWithoutAPackageIsAWarning(t *testing.T) {
	fakes := npmFixture(t)
	t.Setenv("SDK_PACKAGE_VERSION", "0.0.0-123")
	jsonWrite(path("js/package.json"), map[string]string{"version": "0.0.0"})
	npmSecondName(func() { panic("npm pack: no space left") })
	if exists(npmNameOut()) {
		t.Fatal("a package that failed can still be published")
	}
	if message := panicMessage(func() { publishNpmNames("0.0.0-123") }); message != "" {
		t.Fatal(message)
	}
	if got := npmUploads(fakes); got != "urnetwork-sdk-0.0.0-123.tgz urnetwork-sdk-js-0.0.0-123.tgz" {
		t.Fatal(got)
	}
	var result npmNameResult
	jsonRead(npmNameResultFile(), &result)
	if result != (npmNameResult{Name: "urnetwork", Version: "0.0.0-123", Failed: "npm pack: no space left"}) {
		t.Fatalf("%+v", result)
	}
}

// npm's answer ends with npm: what it leaves running doesn't hold the release.
func TestNpmUploadDoesNotWaitForWhatNpmLeavesBehind(t *testing.T) {
	fakes := npmFixture(t)
	delay := npmWaitDelay
	npmWaitDelay = 100 * time.Millisecond
	t.Cleanup(func() { npmWaitDelay = delay })
	toolScript(t, filepath.Join(fakes, "npm"), "sleep 20 >/dev/null &\necho \"$2 $*\" >> \""+fakes+"/uploads\"\n")
	start := time.Now()
	npmUpload(fakes, nil, "x.tgz")
	if elapsed := time.Since(start); 10*time.Second < elapsed {
		t.Fatalf("the upload took %v", elapsed)
	}
}

func TestNpmAnswerReadsOldAndNewNpm(t *testing.T) {
	for _, prefix := range []string{"npm error ", "npm ERR! "} {
		if got := npmAnswer("npm notice x\n" + prefix + "code E403\n" + prefix + "403 Forbidden\n" + prefix + "A complete log\n"); got != ": code E403: 403 Forbidden" {
			t.Errorf("%s: %q", prefix, got)
		}
	}
}

func TestNpmFirstNameFailureStopsTheRelease(t *testing.T) {
	fakes := npmFixture(t)
	textFile(filepath.Join(fakes, "refuse"), "urnetwork-sdk-0.0.0-123.tgz")
	if message := panicMessage(func() { publishNpmNames("0.0.0-123") }); !strings.Contains(message, "code E403") {
		t.Fatal(message)
	}
	if exists(filepath.Join(fakes, "uploads")) || exists(path("js/release/npm-name.json")) {
		t.Fatal("the release went on without the first name")
	}
}

// The first name's files are what the release verifies on npm, all of them.
// The second name's stay apart, so its absence can't fail that check.
func TestNpmPackagesFromAPublishedPackage(t *testing.T) {
	fakes := npmFixture(t)
	for _, name := range []string{"README.md", "LICENSE", "NOTICE"} {
		textFile(path("js", name), "new "+name)
	}
	toolScript(t, filepath.Join(fakes, "npm"), `
while [ $# -gt 1 ]; do shift; done
COPYFILE_DISABLE=1 tar -czf "$1/urnetwork-0.0.0-123.tgz" ./*
printf '[{"filename":"urnetwork-0.0.0-123.tgz"}]'
`)
	published := filepath.Join(t.TempDir(), "urnetwork-sdk-0.0.0-123.tgz")
	writeTarGz(t, published,
		archiveEntry{name: "package/package.json", body: `{"name":"@urnetwork/sdk","version":"0.0.0-123","main":"./dist/index.js"}`},
		archiveEntry{name: "package/dist/index.js", body: "code"},
		archiveEntry{name: "package/README.md", body: "old"})
	packageNpmName(published)
	files := tarFiles(filepath.Join(npmNameOut(), "artifacts/urnetwork-0.0.0-123.tgz"))
	if len(files) != 5 || string(files["dist/index.js"]) != "code" || string(files["README.md"]) != "new README.md" || string(files["LICENSE"]) != "new LICENSE" ||
		!strings.Contains(string(files["package.json"]), `"name": "urnetwork"`) || !strings.Contains(string(files["package.json"]), `"version": "0.0.0-123"`) {
		t.Fatalf("%q", files)
	}
	if got := dirFiles(path("js/release/artifacts")); len(got) != 2 || got["urnetwork-0.0.0-123.tgz"] {
		t.Fatalf("the first name's artifacts are %v", got)
	}
}

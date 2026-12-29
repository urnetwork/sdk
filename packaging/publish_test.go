// SPDX-License-Identifier: MPL-2.0
package main

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func panicMessage(f func()) (message string) {
	defer func() {
		if value := recover(); value != nil {
			message = fmt.Sprint(value)
		}
	}()
	f()
	return
}
func isolateCredentials(t *testing.T) {
	t.Helper()
	for _, names := range registryCredentials {
		for _, name := range names {
			t.Setenv(name, "")
		}
	}
	t.Setenv("NPM_CONFIG_USERCONFIG", filepath.Join(t.TempDir(), "empty.npmrc"))
	old := root
	root = t.TempDir()
	t.Cleanup(func() { root = old })
}
func fixturePackage(t *testing.T, name string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "artifacts", name)
	textFile(p, "the checked artifact")
	jsonWrite(filepath.Join(dir, "manifest.json"), inventory{Version: "2026.9.14-123", Artifacts: artifactsIn(filepath.Dir(p))})
	markChecked(dir)
	return dir, p
}

// The Swift package and the vcpkg port are repositories of ours, empty before
// the first version. A Swift version that pushed only its tag left the page empty.
func TestRepositoryPackagesFillAnEmptyRepositoryAndFollowIt(t *testing.T) {
	isolateCredentials(t)
	remotes := t.TempDir()
	git := func(repo string, args ...string) string {
		return strings.TrimSpace(string(output(filepath.Join(remotes, repo), nil, "git", args...)))
	}
	config := filepath.Join(remotes, "gitconfig")
	textFile(config, fmt.Sprintf("[url %q]\n\tinsteadOf = https://github.com/\n", "file://"+remotes+"/"))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, repo := range []string{"urnetwork/sdk-swift.git", "urnetwork/vcpkg-registry.git"} {
		mkdir(filepath.Join(remotes, repo))
		git(repo, "init", "--quiet", "--bare", "--initial-branch=main")
	}
	for _, version := range []string{"2026.12.22", "2026.12.23"} {
		manifest := filepath.Join(t.TempDir(), "Package.swift")
		textFile(manifest, "// "+version)
		publishSwift([]string{manifest}, version)
		for _, ref := range []string{"main", version} {
			if got := git("urnetwork/sdk-swift.git", "show", ref+":Package.swift"); got != "// "+version {
				t.Errorf("sdk-swift %s after %s: %q", ref, version, got)
			}
		}
		recipes := t.TempDir()
		jsonWrite(filepath.Join(recipes, "vcpkg/vcpkg.json"), map[string]string{"version-semver": version})
		jsonWrite(filepath.Join(recipes, "vcpkg/native.json"), map[string]string{})
		recipesZip := filepath.Join(t.TempDir(), packageName+"-recipes.zip")
		zipTree(recipes, recipesZip)
		publishVcpkg([]string{recipesZip}, version)
		if index := git("urnetwork/vcpkg-registry.git", "show", "main:versions/u-/"+packageName+".json"); !strings.Contains(index, `"`+version+`"`) {
			t.Errorf("vcpkg-registry after %s: %s", version, index)
		}
		// the README names a commit that has the version
		readme := git("urnetwork/vcpkg-registry.git", "show", "main:README.md")
		_, baseline, _ := strings.Cut(readme, "\"baseline\": \"")
		baseline, _, _ = strings.Cut(baseline, "\"")
		if len(baseline) != 40 || !strings.Contains(readme, "has version "+version+".") ||
			!strings.Contains(git("urnetwork/vcpkg-registry.git", "show", baseline+":versions/baseline.json"), `"`+version+`"`) {
			t.Errorf("the README after %s names the baseline %q:\n%s", version, baseline, readme)
		}
	}
	if failure := panicMessage(func() { publishSwift([]string{config}, "2026.12.22") }); !strings.Contains(failure, "tag already exists") {
		t.Errorf("a second publication of the tag: %q", failure)
	}
}

// A port version repairs a version that is public: people who name an older
// commit of the registry keep the files they had, and the next SDK version
// doesn't take the repair along.
func TestVcpkgRevisionKeepsEveryVersionBeforeIt(t *testing.T) {
	isolateCredentials(t)
	remotes := t.TempDir()
	config := filepath.Join(remotes, "gitconfig")
	textFile(config, fmt.Sprintf("[url %q]\n\tinsteadOf = https://github.com/\n", "file://"+remotes+"/"))
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	registry := filepath.Join(remotes, "urnetwork/vcpkg-registry.git")
	mkdir(registry)
	git := func(args ...string) string { return string(output(registry, nil, "git", args...)) }
	git("init", "--quiet", "--bare", "--initial-branch=main")
	publish := func(version string) {
		recipes := t.TempDir()
		jsonWrite(filepath.Join(recipes, "vcpkg/vcpkg.json"), map[string]string{"name": packageName, "version-semver": version})
		jsonWrite(filepath.Join(recipes, "vcpkg/native.json"), map[string]string{})
		textFile(filepath.Join(recipes, "vcpkg/portfile.cmake"), "# the port of "+version+"\n")
		recipesZip := filepath.Join(t.TempDir(), packageName+"-recipes.zip")
		zipTree(recipes, recipesZip)
		publishVcpkg([]string{recipesZip}, version)
	}
	type entry struct {
		Version string `json:"version-semver"`
		Port    int    `json:"port-version"`
		Tree    string `json:"git-tree"`
	}
	index := func() []entry {
		var versions struct{ Versions []entry }
		must(json.Unmarshal([]byte(git("show", "main:versions/u-/"+packageName+".json")), &versions))
		return versions.Versions
	}
	const version = "2026.12.22"
	publish(version)
	first := index()
	if failure := panicMessage(func() { publishVcpkgRevision("2026.12.21") }); !strings.Contains(failure, "has version 2026.12.22, not 2026.12.21") {
		t.Errorf("a revision of another version: %q", failure)
	}
	const change = "# a repair\n"
	textFile(path("packaging/vcpkg-revisions", version+"-1.cmake"), change)
	publishVcpkgRevision(version)
	revised := index()
	if len(revised) != 2 || revised[0].Version != version || revised[0].Port != 1 || revised[1] != first[0] {
		t.Fatalf("the index after the revision: %+v, before it: %+v", revised, first)
	}
	for tree, want := range map[string]string{revised[1].Tree: "# the port of 2026.12.22\n", revised[0].Tree: "# the port of 2026.12.22\n" + change} {
		if got := git("show", tree+":portfile.cmake"); got != want {
			t.Errorf("the portfile of %s:\n%s", tree, got)
		}
	}
	// vcpkg refuses a port whose manifest and index disagree
	if manifest := git("show", revised[0].Tree+":vcpkg.json"); !strings.Contains(manifest, `"port-version": 1`) {
		t.Errorf("the manifest: %s", manifest)
	}
	_, baseline, _ := strings.Cut(git("show", "main:README.md"), "\"baseline\": \"")
	if named := git("show", baseline[:40]+":versions/baseline.json"); !strings.Contains(named, `"port-version": 1`) {
		t.Errorf("the README names a commit without the revision: %s", named)
	}
	if failure := panicMessage(func() { publishVcpkgRevision(version) }); !strings.Contains(failure, "there is no port version 2 of 2026.12.22") {
		t.Errorf("a second run: %q", failure)
	}
	publish("2026.12.23")
	next := index()
	if len(next) != 3 || next[0].Version != "2026.12.23" || next[0].Port != 0 || !slices.Equal(next[1:], revised) {
		t.Fatalf("the index after the next version: %+v", next)
	}
	if got := git("show", "main:ports/"+packageName+"/portfile.cmake"); got != "# the port of 2026.12.23\n" {
		t.Errorf("the next version took the repair along:\n%s", got)
	}
}

func TestEveryRegistrySkipsWithoutCredentialsBeforeReadingArtifacts(t *testing.T) {
	isolateCredentials(t)
	for _, registry := range registryOrder {
		t.Run(registry, func(t *testing.T) {
			if hasCredential(registry) {
				t.Fatal("unexpected publishing credential")
			}
			if failure := panicMessage(func() { publishRegistry(registry, "/missing-artifacts", "2026.9.14-123") }); failure != "" {
				t.Fatal(failure)
			}
		})
	}
}
func TestRegistryCredentialsIndependentAndMavenRequiresAll(t *testing.T) {
	isolateCredentials(t)
	t.Setenv("PYPI_TOKEN", "test-only-token")
	if !hasCredential("pypi") || hasCredential("nuget") {
		t.Fatal("registry credentials were mixed")
	}
	t.Setenv("MAVEN_CENTRAL_USERNAME", "user")
	t.Setenv("MAVEN_CENTRAL_PASSWORD", "password")
	if hasCredential("maven") {
		t.Fatal("Maven enabled without signing key")
	}
	t.Setenv("SDK_GPG_KEY_ID", "test-key")
	if !hasCredential("maven") {
		t.Fatal("complete Maven credentials ignored")
	}
}
func TestNpmLoginAndEnvironmentExpansion(t *testing.T) {
	isolateCredentials(t)
	file := os.Getenv("NPM_CONFIG_USERCONFIG")
	textFile(file, "//registry.npmjs.org/:_authToken=$"+"{NPM_TOKEN}\n")
	if hasCredential("npm") {
		t.Fatal("unset token placeholder treated as a credential")
	}
	textFile(file, "//registry.npmjs.org/:_authToken=test-only-token\n")
	if !hasCredential("npm") {
		t.Fatal("existing npm login ignored")
	}
	textFile(file, "//unrelated.example/:_authToken=test-only-token\n")
	if hasCredential("npm") {
		t.Fatal("credential for unrelated registry enabled npmjs publication")
	}
}

func TestNpmBuildAndPublishUseSourceVersionWithoutReleaseOverride(t *testing.T) {
	isolateCredentials(t)
	t.Setenv("SDK_PACKAGE_VERSION", "")
	t.Setenv("EXTERNAL_WARP_VERSION", "")
	textFile(path("js/package.json"), `{"version":"0.0.1-beta.7"}`)
	if npmPackageVersion() != "0.0.1-beta.7" {
		t.Fatal("npm did not retain the source package version")
	}
	t.Setenv("EXTERNAL_WARP_VERSION", "2026.9.14-123")
	if npmPackageVersion() != "2026.9.14-123" {
		t.Fatal("external release version ignored")
	}
	t.Setenv("SDK_PACKAGE_VERSION", "2026.9.14-124")
	if npmPackageVersion() != "2026.9.14-124" {
		t.Fatal("explicit SDK package version ignored")
	}
}
func TestPublicationRejectsChangedArtifactsManifestsAndVersions(t *testing.T) {
	dir, p := fixturePackage(t, "example.whl")
	_, files := verifiedFiles(dir, "2026.9.14-123", true)
	if len(files) != 1 {
		t.Fatal(files)
	}
	textFile(p, "tampered package")
	if panicMessage(func() { verifiedFiles(dir, "2026.9.14-123", true) }) == "" {
		t.Fatal("modified package was accepted")
	}
	textFile(p, "the checked artifact")
	if panicMessage(func() { verifiedFiles(dir, "2026.9.14-124", true) }) == "" {
		t.Fatal("wrong release was accepted")
	}
	textFile(filepath.Join(dir, "manifest.json"), string(read(filepath.Join(dir, "manifest.json")))+" ")
	if panicMessage(func() { verifiedFiles(dir, "2026.9.14-123", true) }) == "" {
		t.Fatal("changed manifest was accepted")
	}
}
func TestAuthenticatedHTTPRejectsErrorsAndRedirectsWithoutPrintingSecrets(t *testing.T) {
	for _, status := range []int{401, 500, 302} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if status == 302 {
					w.Header().Set("Location", "https://example.invalid")
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, r.Header.Get("Authorization"))
			}))
			defer server.Close()
			client := newRegistryClient()
			client.client.Transport = server.Client().Transport
			failure := panicMessage(func() {
				client.request(server.URL, "POST", nil, map[string]string{"Authorization": "do-not-print-this-test-secret"})
			})
			if failure == "" || strings.Contains(failure, "do-not-print") {
				t.Fatalf("unsafe error: %q", failure)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestNugetAndRubyUploadExactCheckedBytes(t *testing.T) {
	isolateCredentials(t)
	t.Setenv("NUGET_API_KEY", "nuget-test")
	t.Setenv("GEM_HOST_API_KEY", "ruby-test")
	dir, p := fixturePackage(t, "sdk.nupkg")
	_, artifacts := verifiedFiles(dir, "2026.9.14-123", true)
	requests := 0
	c := registryClient{&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		var body []byte
		if r.URL.Host == "www.nuget.org" {
			if r.Method != "PUT" || r.Header.Get("X-NuGet-ApiKey") != "nuget-test" {
				t.Fatal("incorrect NuGet authentication/method")
			}
			// nuget.org asks every client that pushes to name its protocol
			if r.Header.Get("X-NuGet-Protocol-Version") != "4.1.0" {
				t.Fatal("no NuGet protocol version")
			}
			_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil {
				t.Fatal(err)
			}
			reader := multipart.NewReader(r.Body, params["boundary"])
			part, err := reader.NextPart()
			if err != nil {
				t.Fatal(err)
			}
			if part.FormName() != "package" || part.FileName() != "sdk.nupkg" {
				t.Fatal("invalid NuGet multipart")
			}
			body, _ = io.ReadAll(part)
		} else {
			if r.URL.Host != "rubygems.org" || r.Method != "POST" || r.Header.Get("Authorization") != "ruby-test" {
				t.Fatal("incorrect RubyGems request")
			}
			body, _ = io.ReadAll(r.Body)
		}
		if !bytes.Equal(body, read(p)) {
			t.Fatal("upload differs from checked artifact")
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	})}}
	c.publishNuget(artifacts)
	gem := filepath.Join(dir, "sdk.gem")
	copyFile(p, gem)
	c.publishRuby([]string{gem})
	if requests != 2 {
		t.Fatal(requests)
	}
}

// Maven Central checks a deployment after the upload and says there what it
// refuses. That answer is the only place that names the reason.
func TestMavenCentralRefusalNamesItsReason(t *testing.T) {
	isolateCredentials(t)
	t.Setenv("MAVEN_CENTRAL_USERNAME", "maven-user-test")
	t.Setenv("MAVEN_CENTRAL_PASSWORD", "maven-password-test")
	t.Setenv("SDK_GPG_KEY_ID", "0123456789ABCDEF")
	bin := t.TempDir()
	toolScript(t, filepath.Join(bin, "gpg"), `
while [ "$1" != --output ]; do shift; done
printf 'signature\n' > "$2"
`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	dir, p := fixturePackage(t, "urnetwork-2026.9.14.jar")
	token := base64.StdEncoding.EncodeToString([]byte("maven-user-test:maven-password-test"))
	c := registryClient{&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "central.sonatype.com" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Fatal("incorrect Maven Central request")
		}
		answer := "deployment-1"
		if strings.HasSuffix(r.URL.Path, "/status") {
			answer = `{"deploymentId":"deployment-1","deploymentState":"FAILED","errors":{"pkg:maven/io.ur/urnetwork@2026.9.14":["Namespace 'io.ur' is not allowed","sent with ` + token + `"]}}`
		}
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(answer)), Header: make(http.Header)}, nil
	})}}
	failure := panicMessage(func() { c.publishMaven([]string{p}, "2026.9.14", dir) })
	if !strings.Contains(failure, "deployment-1") || !strings.Contains(failure, "Namespace 'io.ur' is not allowed") {
		t.Fatalf("the refusal does not say why: %q", failure)
	}
	if strings.Contains(failure, token) {
		t.Fatal("the refusal prints the credential")
	}
}

// A registry takes several files of a version one at a time. When an upload
// stops between them, the next run uploads the rest and leaves the others.
func TestPublishGoesOnAfterFilesThatAreAlreadyPublic(t *testing.T) {
	isolateCredentials(t)
	files := []string{"/a/one.gem", "/a/two.gem", "/a/three.gem"}
	t.Setenv("SDK_PUBLISH_SKIP", "")
	if got := withoutPublished(files); len(got) != 3 {
		t.Fatal(got)
	}
	t.Setenv("SDK_PUBLISH_SKIP", "one.gem,three.gem")
	if got := withoutPublished(files); len(got) != 1 || got[0] != "/a/two.gem" {
		t.Fatal(got)
	}
	for _, skip := range []string{"other.gem", "one.gem,two.gem,three.gem"} {
		t.Setenv("SDK_PUBLISH_SKIP", skip)
		if panicMessage(func() { withoutPublished(files) }) == "" {
			t.Fatalf("accepted %s", skip)
		}
	}
}
func TestRegistryWireMetadataIncludesBuildDependenciesAndRenames(t *testing.T) {
	dir := t.TempDir()
	textFile(filepath.Join(dir, "README.md"), "SDK")
	var crate cargoPackage
	must(json.Unmarshal([]byte(`{"name":"urnetwork","version":"1.2.3","readme":"README.md","features":{},"dependencies":[{"name":"ureq","req":"^3","source":"registry+https://github.com/rust-lang/crates.io-index","features":[],"uses_default_features":true,"kind":"build","rename":"http"}]}`), &crate))
	meta := crate.publishMetadata(dir)
	deps := meta["deps"].([]map[string]any)
	if deps[0]["kind"] != "build" || *deps[0]["explicit_name_in_toml"].(*string) != "http" {
		t.Fatal(deps)
	}
	b, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	payload := binary.LittleEndian.AppendUint32(nil, uint32(len(b)))
	payload = append(payload, b...)
	if int(binary.LittleEndian.Uint32(payload)) != len(b) {
		t.Fatal("invalid registry length prefix")
	}
}
func TestWheelFloorsAndVersionMapping(t *testing.T) {
	tests := []struct {
		entry library
		want  string
	}{
		{library{Platform: "darwin-arm64", MinimumOS: "13.5"}, "macosx_14_0_arm64"},
		{library{Platform: "darwin-amd64", MinimumOS: "13.0"}, "macosx_13_0_x86_64"},
		{library{Platform: "linux-amd64", MinimumOS: "glibc-2.35"}, "manylinux_2_35_x86_64"},
		{library{Platform: "windows-arm64", MinimumOS: "windows-10"}, "win_arm64"},
	}
	for _, test := range tests {
		if got := wheelPlatform(test.entry); got != test.want {
			t.Fatalf("got %s, want %s", got, test.want)
		}
	}
	if got := languageVersion("python", "2026.9.14-1046068620"); got != "2026.9.14.dev1046068620" {
		t.Fatal(got)
	}
	if got := languageVersion("python", "0.0.1-dev.0"); got != "0.0.1.dev0" {
		t.Fatal(got)
	}
	if got := languageVersion("ruby", "2026.9.14-12"); got != "2026.9.14.pre.12" {
		t.Fatal(got)
	}
	if panicMessage(func() { wheelPlatform(library{Platform: "linux-arm64", MinimumOS: "musl"}) }) == "" {
		t.Fatal("false glibc claim")
	}
}

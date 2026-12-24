// SPDX-License-Identifier: MPL-2.0
package main

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Stable SDK packages. A nightly publishes its registry packages (when the
// builder has credentials) under the nightly's prerelease version. A stable
// release needs the same packages under a release version, which plain
// `pip install`, `gem install`, `dotnet add package` and `cargo add` select.
//
// `release stable` builds and checks every native registry package again with
// SDK_STABLE_VERSION (the app's release version, e.g. 2026.11.22), in a copy of
// the package sources so the nightly's own dist directories are untouched, and
// writes what a publisher reads of each language's dist as one release asset:
//
//	URnetworkSdk-stable-<language>-<nightly version>.tar.gz
//
// Nothing is published here. factury/release downloads the asset, verifies it
// against GitHub's digest and runs `publish <registry> <dir>` on it when the
// nightly is released. The files the packages download (Rust runtimes, C
// archives) are in the bundle too, so the nightly's release gets one asset for
// each language and the index. Their URLs name a release of the sdk repository
// at the nightly's tag (SDK_RELEASE_TAG), which the publisher makes before an
// upload that references them: the nightly's own release takes no asset once it
// is published. public.json lists each URL, its sha256 and, unless the nightly
// itself carries the file, where in the bundle it is.
//
// SDK_STABLE_LANGUAGES limits a run to some languages, and the index keeps the
// results the others had.
//
// One language failing does not stop the others, and neither do missing native
// libraries stop the Swift package, which has its own. The exit status is 1 when
// any language failed. The stage's index asset records each one and its error,
// so the release that carries no bundle says why.

// stableLanguages are the package owners that a stable release publishes.
var stableLanguages = []string{"python", "csharp", "ruby", "java", "rust", "cgo", "swift"}

// The parts of a dist directory that `publish` and factury/release read. The
// staged project, unpacked runtimes and compiler output beside them stay out of
// the bundle.
var stableBundleFiles = []string{"manifest.json", "checked.json", "public.json", "artifacts", "assets"}

// The repositories whose releases carry what the packages download.
const (
	buildRepository = "urnetwork/build"
	sdkRepository   = "urnetwork/sdk"
)

var stableVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

func stableBundleName(language, nightly string) string {
	return "URnetworkSdk-stable-" + language + "-" + nightly + ".tar.gz"
}

func stableIndexName(nightly string) string {
	return "URnetworkSdk-stable-" + nightly + ".json"
}

// releaseTag is the GitHub release the package URLs point at.
func releaseTag() string {
	return env("SDK_RELEASE_TAG", "v"+packageVersion())
}

func releaseDownloadURL(name string) string {
	return "https://github.com/" + env("SDK_RELEASE_REPOSITORY", buildRepository) + "/releases/download/" + releaseTag() + "/" + name
}

// publicFile is a file a package downloads. File is its place in the bundle.
type publicFile struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	File   string `json:"file,omitempty"`
}

type stableIndex struct {
	StableVersion string            `json:"stable_version"`
	Nightly       string            `json:"nightly"`
	Languages     map[string]string `json:"languages"`
}

func releaseStable() {
	stable := os.Getenv("SDK_STABLE_VERSION")
	require(stableVersionPattern.MatchString(stable), "SDK_STABLE_VERSION must be a release version x.y.z")
	nightly := packageVersion()
	require(nightly != stable, "SDK_STABLE_VERSION must differ from the nightly version")
	tag := env("SDK_RELEASE_TAG", "v"+nightly)
	assets := path("packaging/release/assets")
	mkdir(assets)
	native := path("packaging/release/native.json")
	var nativeErr error
	if !exists(native) {
		nativeErr = attempt(func() { releaseNative() })
	}
	temp, cleanup := temporary("urnetwork-sdk-stable-")
	defer cleanup()
	tree := filepath.Join(temp, "sdk")
	stableTree(tree)

	xcName := "URnetworkSdk-" + nightly + ".xcframework.zip"
	environment := map[string]string{
		"SDK_PACKAGE_VERSION":    stable,
		"SDK_RELEASE_TAG":        tag,
		"SDK_RELEASE_REPOSITORY": sdkRepository,
		"SDK_NATIVE_MANIFEST":    native,
		"SDK_XCFRAMEWORK_ZIP":    path("build/apple/URnetworkSdk.xcframework.zip"),
		"SDK_XCFRAMEWORK_URL":    "https://github.com/" + buildRepository + "/releases/download/" + tag + "/" + xcName,
		"SDK_ANDROID_AAR":        path("build/android/URnetworkSdk.aar"),
		"SDK_ANDROID_SOURCES":    path("build/android/URnetworkSdk-sources.jar"),
	}
	indexPath := filepath.Join(assets, stableIndexName(nightly))
	index := stableIndex{StableVersion: stable, Nightly: nightly, Languages: map[string]string{}}
	languages := stableLanguages
	if some := os.Getenv("SDK_STABLE_LANGUAGES"); some != "" {
		languages = strings.Split(some, ",")
		for _, language := range languages {
			require(slices.Contains(stableLanguages, language), "unknown stable SDK language: %s", language)
		}
		var earlier stableIndex
		if exists(indexPath) {
			jsonRead(indexPath, &earlier)
		}
		if earlier.StableVersion == stable && earlier.Nightly == nightly {
			maps.Copy(index.Languages, earlier.Languages)
		}
	}
	failed := 0
	for _, language := range languages {
		err := nativeErr
		if err != nil {
			err = fmt.Errorf("native libraries: %w", err)
		}
		if err == nil || language == "swift" {
			err = attempt(func() { stageStableLanguage(tree, language, assets, tag, nightly, environment) })
		}
		if err != nil {
			failed++
			index.Languages[language] = "failed: " + err.Error()
			fmt.Printf("SDK stable %s %s: FAILED: %v\n", language, stable, err)
			continue
		}
		index.Languages[language] = "ok"
		fmt.Printf("SDK stable %s %s: staged %s\n", language, stable, stableBundleName(language, nightly))
	}
	jsonWrite(indexPath, index)
	require(failed == 0, "%d stable SDK package languages failed", failed)
}

// The panic a packaging step stopped with, as an error.
func attempt(step func()) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("%v", e)
		}
	}()
	step()
	return nil
}

// Copies the sources the package builds read. The libraries they package are
// named by absolute path in the environment, so no build output is copied: the
// Apple framework among it holds links, which copyTree refuses.
func stableTree(tree string) {
	for _, name := range []string{"LICENSE", "NOTICE"} {
		copyFile(legalPath(name), filepath.Join(tree, name))
	}
	copyFile(path("cgo/Makefile"), filepath.Join(tree, "cgo/Makefile"))
	copyTree(path("cgo/include"), filepath.Join(tree, "cgo/include"), nil)
	outputs := map[string]bool{}
	for _, name := range []string{".venv", "release", "build", "dist", "target", "obj", "bin", "native", "runtimes", "__pycache__"} {
		outputs[name] = true
	}
	copyTree(path("packaging"), filepath.Join(tree, "packaging"), outputs)
	for _, language := range stableLanguages {
		if language != "cgo" {
			copyTree(path(language), filepath.Join(tree, language), outputs)
		}
	}
}

// Builds one language in tree and writes its bundle to assets.
func stageStableLanguage(tree, language, assets, tag, nightly string, environment map[string]string) {
	downloads := filepath.Join(tree, "downloads", language)
	mkdir(downloads)
	environment = maps.Clone(environment)
	environment["SDK_RUST_RELEASE_ASSETS"] = downloads
	environment["SDK_C_RELEASE_ASSETS"] = downloads
	must(stableLanguage(filepath.Join(tree, language), language, environment))
	dist := filepath.Join(tree, language, "dist")
	// What the packages download, with the XCFramework the Swift package names,
	// must be public before the packages publish.
	public := []publicFile{}
	for name := range dirFiles(downloads) {
		digest := hash(filepath.Join(downloads, name))
		file := "artifacts/" + name
		if p := filepath.Join(dist, file); !exists(p) || hash(p) != digest {
			file = "assets/" + name
			copyFile(filepath.Join(downloads, name), filepath.Join(dist, file))
		}
		public = append(public, publicFile{URL: "https://github.com/" + sdkRepository + "/releases/download/" + tag + "/" + name, SHA256: digest, File: file})
	}
	if language == "swift" {
		public = append(public, publicFile{URL: environment["SDK_XCFRAMEWORK_URL"], SHA256: hash(environment["SDK_XCFRAMEWORK_ZIP"])})
	}
	sort.Slice(public, func(i, j int) bool { return public[i].URL < public[j].URL })
	jsonWrite(filepath.Join(dist, "public.json"), map[string]any{"version": environment["SDK_PACKAGE_VERSION"], "assets": public})
	must(tarGzDir(dist, filepath.Join(assets, stableBundleName(language, nightly)), stableBundleFiles...))
}

// stableLanguage builds and checks one language's packages.
func stableLanguage(dir, language string, environment map[string]string) error {
	steps := [][]string{{"package"}, {"check-package"}}
	if language == "java" {
		steps = [][]string{{"package"}, {"package-android"}, {"check-package"}}
	}
	for _, step := range steps {
		cmd := exec.Command("make", step...)
		cmd.Dir = dir
		cmd.Env = withEnv(environment)
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("make %s: %w", strings.Join(step, " "), err)
		}
	}
	if !exists(filepath.Join(dir, "dist", "checked.json")) {
		return fmt.Errorf("no checked package in %s/dist", language)
	}
	return nil
}

func dirFiles(dir string) map[string]bool {
	out := map[string]bool{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Type().IsRegular() {
			out[e.Name()] = true
		}
	}
	return out
}

// tarGzDir writes the named regular files and directories of dir, relative to
// dir, or all of them when none is named.
func tarGzDir(dir, out string, names ...string) error {
	f, err := os.Create(out + ".part")
	if err != nil {
		return err
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if len(names) != 0 && filepath.Dir(rel) == "." && !slices.Contains(names, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() && !info.IsDir() {
			return fmt.Errorf("unexpected file type in package: %s", rel)
		}
		h, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		if info.IsDir() {
			h.Name += "/"
		}
		h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(tw, in)
		return err
	})
	for _, c := range []io.Closer{tw, gz, f} {
		if cerr := c.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		os.Remove(out + ".part")
		return err
	}
	return os.Rename(out+".part", out)
}

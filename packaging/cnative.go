// SPDX-License-Identifier: MPL-2.0
package main

import (
	"crypto/sha512"
	"debug/elf"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

type cNativeAsset struct {
	Platform string `json:"platform"`
	URL      string `json:"url"`
	Archive  string `json:"archive"`
	SHA256   string `json:"sha256"`
	SHA512   string `json:"sha512"`
}
type cNativeIndex struct {
	Version string         `json:"version"`
	Assets  []cNativeAsset `json:"assets"`
}

// The folder of an archive that has the library a program loads.
func runtimeDirectory(system string) string {
	if system == "windows" {
		return "bin"
	}
	return "lib"
}

// The files with which CMake finds the library in an archive.
func writeCMakePackage(dir, system string) {
	config := `get_filename_component(_ur_prefix "${CMAKE_CURRENT_LIST_DIR}/../../.." ABSOLUTE)
if(NOT TARGET urnetwork::sdk)
  add_library(urnetwork::sdk SHARED IMPORTED)
  set_target_properties(urnetwork::sdk PROPERTIES
    IMPORTED_LOCATION "${_ur_prefix}/` + runtimeDirectory(system) + "/" + files[system] + `"
    INTERFACE_INCLUDE_DIRECTORIES "${_ur_prefix}/include")
`
	if system == "windows" {
		config += `  set_target_properties(urnetwork::sdk PROPERTIES IMPORTED_IMPLIB "${_ur_prefix}/lib/URnetworkSdk.lib")
`
	}
	if system == "linux" {
		config += `  set_target_properties(urnetwork::sdk PROPERTIES IMPORTED_SONAME "` + files[system] + `")
`
	}
	config += `  add_library(urnetwork::sdk-cpp INTERFACE IMPORTED)
  set_target_properties(urnetwork::sdk-cpp PROPERTIES INTERFACE_LINK_LIBRARIES urnetwork::sdk)
endif()
`
	textFile(filepath.Join(dir, "lib/cmake", packageName, packageName+"-config.cmake"), config)
	textFile(filepath.Join(dir, "lib/cmake", packageName, packageName+"-config-version.cmake"),
		fmt.Sprintf("set(PACKAGE_VERSION %q)\nif(PACKAGE_FIND_VERSION VERSION_EQUAL PACKAGE_VERSION)\n  set(PACKAGE_VERSION_EXACT TRUE)\n  set(PACKAGE_VERSION_COMPATIBLE TRUE)\nendif()\n", packageVersion()))
}

// A missing or path-dependent library name can tie every consumer to the
// directory on the packaging host. Check even a prebuilt manifest's library.
func checkLinuxSoname(path string) error {
	library, err := elf.Open(path)
	if err != nil {
		return err
	}
	defer library.Close()
	names, err := library.DynString(elf.DT_SONAME)
	if err != nil {
		return err
	}
	if len(names) != 1 || names[0] != files["linux"] {
		return fmt.Errorf("%s has shared library names %q, want %q", path, names, files["linux"])
	}
	return nil
}

// Stage the c libraries, headers and cmake targets for each platform.
func packageCNative() {
	out := packageOut("cgo")
	must(os.RemoveAll(out))
	artifacts := filepath.Join(out, "artifacts")
	mkdir(artifacts)
	native := loadNative()
	index := cNativeIndex{Version: packageVersion()}
	for _, lib := range native.Libraries {
		dir := filepath.Join(out, "runtime", lib.Platform)
		system, arch, ok := strings.Cut(lib.Platform, "-")
		require(ok && files[system] != "", "invalid C runtime platform")
		staged := filepath.Join(dir, runtimeDirectory(system), files[system])
		copyFile(lib.Path, staged)
		if system == "linux" {
			must(checkLinuxSoname(staged))
		}
		for _, name := range []string{"urnetwork_sdk.h", "urnetwork_sdk.hpp", "urnetwork_sdk.def"} {
			copyFile(path("cgo/include", name), filepath.Join(dir, "include", name))
		}
		// the copyright notice (NOTICE), then the license text (LICENSE)
		textFile(filepath.Join(dir, "share", packageName, "copyright"), string(read(legalPath("NOTICE")))+"\n"+string(read(legalPath("LICENSE"))))
		if system == "windows" {
			machine := map[string]string{"amd64": "i386:x86-64", "arm64": "arm64"}[arch]
			require(machine != "", "unsupported Windows machine")
			mkdir(filepath.Join(dir, "lib"))
			command(root, nil, "zig", "dlltool", "-m", machine, "-D", "URnetworkSdk.dll", "-d", path("cgo/include/urnetwork_sdk.def"), "-l", filepath.Join(dir, "lib/URnetworkSdk.lib"))
		}
		writeCMakePackage(dir, system)
		archive := "URnetworkSdk-C-" + packageVersion() + "-" + lib.Platform + ".zip"
		p := filepath.Join(artifacts, archive)
		zipTree(dir, p)
		index.Assets = append(index.Assets, cNativeAsset{Platform: lib.Platform, URL: releaseDownloadURL(archive),
			Archive: archive, SHA256: hash(p), SHA512: fmt.Sprintf("%x", sha512.Sum512(read(p)))})
		if dst := os.Getenv("SDK_C_RELEASE_ASSETS"); dst != "" {
			copyFile(p, filepath.Join(dst, archive))
		}
	}
	indexDir := filepath.Join(out, "recipes")
	jsonWrite(filepath.Join(indexDir, "vcpkg/native.json"), index)
	jsonWrite(filepath.Join(indexDir, "vcpkg/vcpkg.json"), map[string]any{"name": packageName, "version-semver": packageVersion(),
		"description": "URnetwork user-space networking SDK with C and C++ interfaces", "homepage": "https://ur.io", "license": "MPL-2.0", "supports": "(osx | linux | windows) & (x64 | arm64)",
		"dependencies": []string{"nlohmann-json"}})
	copyFile(path("packaging/portfile.cmake"), filepath.Join(indexDir, "vcpkg/portfile.cmake"))
	zipTree(indexDir, filepath.Join(artifacts, packageName+"-recipes.zip"))
	public := publicNative(native)
	jsonWrite(filepath.Join(out, "manifest.json"), inventory{Version: packageVersion(), Native: &public, Artifacts: artifactsIn(artifacts)})
}
func unpackCRecipes(artifacts []string, directory string) cNativeIndex {
	for _, file := range artifacts {
		if filepath.Base(file) != packageName+"-recipes.zip" {
			continue
		}
		for name, data := range zipFiles(file) {
			write(filepath.Join(directory, name), data)
		}
		var index cNativeIndex
		jsonRead(filepath.Join(directory, "vcpkg/native.json"), &index)
		return index
	}
	panic("missing checked C package recipes")
}
func checkCNative() {
	out := packageOut("cgo")
	_, artifacts := verifiedFiles(out, packageVersion(), false)
	temp, cleanup := temporary("urnetwork-c-package-check-")
	defer cleanup()
	index := unpackCRecipes(artifacts, filepath.Join(temp, "recipes"))
	require(index.Version == packageVersion(), "stale C recipes")
	host := runtime.GOOS + "-" + runtime.GOARCH
	tested := false
	for _, asset := range index.Assets {
		archive := filepath.Join(out, "artifacts", asset.Archive)
		require(hash(archive) == asset.SHA256 && fmt.Sprintf("%x", sha512.Sum512(read(archive))) == asset.SHA512, "C runtime archive hash mismatch")
		if asset.Platform != host {
			continue
		}
		prefix := filepath.Join(temp, "sdk")
		for name, data := range zipFiles(archive) {
			write(filepath.Join(prefix, name), data)
		}
		textFile(filepath.Join(temp, "CMakeLists.txt"), `cmake_minimum_required(VERSION 3.24)
project(consumer LANGUAGES C)
find_package(urnetwork CONFIG REQUIRED)
add_executable(consumer main.c)
target_link_libraries(consumer PRIVATE urnetwork::sdk)
`)
		textFile(filepath.Join(temp, "main.c"), `#include <urnetwork_sdk.h>
#include <stdio.h>
int main(void) { if (urnet_abi_version()!=2) return 1; char* v=urnet_version(); puts(v); urnet_free_string(v); return 0; }
`)
		cmake := requireCMakeTool()
		command(temp, nil, cmake, "-S", ".", "-B", "build", "-DCMAKE_PREFIX_PATH="+prefix)
		command(temp, nil, cmake, "--build", "build", "--config", "Release")
		executable := filepath.Join(temp, "build/consumer")
		if runtime.GOOS == "windows" {
			executable = filepath.Join(temp, "build/Release/consumer.exe")
			copyFile(filepath.Join(prefix, "bin/URnetworkSdk.dll"), filepath.Join(temp, "build/Release/URnetworkSdk.dll"))
		}
		command(temp, nil, executable)
		tested = true
	}
	require(tested, "no host runtime for C consumer check")
	markChecked(out)
}

// The page of the registry's repository.
//
//go:embed vcpkg-registry.md
var vcpkgReadme string

func publishVcpkg(artifacts []string, version string) {
	temp, cleanup := temporary("urnetwork-vcpkg-publish-")
	defer cleanup()
	recipes := filepath.Join(temp, "recipes")
	unpackCRecipes(artifacts, recipes)
	registry := cloneVcpkgRegistry(temp)
	for _, v := range registry.versions()["versions"] {
		require(v["version-semver"] != version, "vcpkg version already exists")
	}
	port := registry.path("ports", packageName)
	must(os.RemoveAll(port))
	copyTree(filepath.Join(recipes, "vcpkg"), port, nil)
	registry.publish(version, 0)
}

// publishVcpkgRevision repairs the port of a version that is public already. The
// version keeps its downloads and gets the next port-version. What changes is in
// vcpkg-revisions/<version>-<port-version>.cmake, which goes to the end of the
// public portfile. The next SDK version replaces the whole port, so the repair
// ends with the version it is for.
func publishVcpkgRevision(version string) {
	temp, cleanup := temporary("urnetwork-vcpkg-publish-")
	defer cleanup()
	registry := cloneVcpkgRegistry(temp)
	manifestPath := registry.path("ports", packageName, "vcpkg.json")
	var manifest map[string]any
	jsonRead(manifestPath, &manifest)
	require(manifest["version-semver"] == version, "the vcpkg registry's port has version %v, not %s", manifest["version-semver"], version)
	last, _ := manifest["port-version"].(float64)
	revision := int(last) + 1
	change := path("packaging/vcpkg-revisions", fmt.Sprintf("%s-%d.cmake", version, revision))
	require(exists(change), "there is no port version %d of %s to publish: %s is missing", revision, version, filepath.Base(change))
	manifest["port-version"] = revision
	jsonWrite(manifestPath, manifest)
	portfile := registry.path("ports", packageName, "portfile.cmake")
	textFile(portfile, string(read(portfile))+string(read(change)))
	registry.publish(version, revision)
}

// vcpkgRegistry is a clone of the registry's repository.
type vcpkgRegistry struct {
	work        string
	environment map[string]string
}

func cloneVcpkgRegistry(temp string) vcpkgRegistry {
	repo := env("SDK_VCPKG_REPOSITORY", "urnetwork/vcpkg-registry")
	require(repositoryName.MatchString(repo), "SDK_VCPKG_REPOSITORY must be owner/repo")
	self, err := os.Executable()
	must(err)
	r := vcpkgRegistry{filepath.Join(temp, "repo"), map[string]string{"GIT_ASKPASS": self, "SDK_GIT_ASKPASS": "1", "SDK_GIT_TOKEN_VARIABLE": "SDK_VCPKG_GIT_TOKEN", "GIT_TERMINAL_PROMPT": "0"}}
	command(temp, r.environment, "git", "clone", "--quiet", "https://github.com/"+repo+".git", r.work)
	return r
}
func (r vcpkgRegistry) path(parts ...string) string {
	return filepath.Join(append([]string{r.work}, parts...)...)
}
func (r vcpkgRegistry) versions() map[string][]map[string]any {
	versions := map[string][]map[string]any{"versions": {}}
	if p := r.path("versions/u-", packageName+".json"); exists(p) {
		jsonRead(p, &versions)
	}
	return versions
}
func (r vcpkgRegistry) commit(message string, files ...string) string {
	command(r.work, r.environment, "git", append([]string{"add", "--"}, files...)...)
	command(r.work, r.environment, "git", "-c", "user.name=URnetwork Release", "-c", "user.email=support@ur.io", "commit", "-m", message)
	return strings.TrimSpace(string(output(r.work, r.environment, "git", "rev-parse", "HEAD")))
}

// publish commits the port as it is in the clone now, adds it to the index and
// pushes. Every version before it stays in the index, with its own files.
func (r vcpkgRegistry) publish(version string, portVersion int) {
	name := version
	if portVersion > 0 {
		name = fmt.Sprintf("%s#%d", version, portVersion) // as vcpkg writes it
	}
	r.commit("SDK port "+name, "ports/"+packageName)
	tree := strings.TrimSpace(string(output(r.work, r.environment, "git", "rev-parse", "HEAD:ports/"+packageName)))
	versions := r.versions()
	versions["versions"] = append([]map[string]any{{"version-semver": version, "port-version": portVersion, "git-tree": tree}}, versions["versions"]...)
	versionsFile, baselineFile := "versions/u-/"+packageName+".json", "versions/baseline.json"
	jsonWrite(r.path(versionsFile), versions)
	baselines := map[string]map[string]any{"default": {}}
	if exists(r.path(baselineFile)) {
		jsonRead(r.path(baselineFile), &baselines)
	}
	if baselines["default"] == nil {
		baselines["default"] = map[string]any{}
	}
	baselines["default"][packageName] = map[string]any{"baseline": version, "port-version": portVersion}
	jsonWrite(r.path(baselineFile), baselines)
	// A user names the commit that has the version, so the README can only follow it.
	baseline := r.commit("Index SDK "+name, versionsFile, baselineFile)
	readme := vcpkgReadme
	for placeholder, value := range map[string]string{strings.Repeat("0", 40): baseline, "0.0.1-dev.0": version} {
		require(strings.Count(readme, placeholder) == 1, "the vcpkg registry's README does not show %s once", placeholder)
		readme = strings.Replace(readme, placeholder, value, 1)
	}
	textFile(r.path("README.md"), readme)
	r.commit("README of SDK "+name, "README.md")
	// Fast-forward only; concurrent releases cause a push failure, not an overwrite.
	command(r.work, r.environment, "git", "push", "origin", "HEAD")
}

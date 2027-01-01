// SPDX-License-Identifier: MPL-2.0
package main

import (
	"debug/elf"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What vcpkg's scripts/ports.cmake does with a portfile: it includes the file,
// then rewrites the search path in every library, unless the port says no.
const vcpkgPortRun = `cmake_minimum_required(VERSION 3.24)
set(${SYSTEM_VARIABLE} ON)
function(vcpkg_check_linkage)
endfunction()
function(vcpkg_download_distfile out)
  set(${out} archive PARENT_SCOPE)
endfunction()
function(vcpkg_extract_source_archive out)
  set(${out} "${ARCHIVE_DIR}" PARENT_SCOPE)
endfunction()
function(vcpkg_replace_string file from to)
  file(READ "${file}" before)
  string(REPLACE "${from}" "${to}" after "${before}")
  if(after STREQUAL before)
    message(FATAL_ERROR "vcpkg_replace_string made no changes")
  endif()
  file(WRITE "${file}" "${after}")
endfunction()
include("${CURRENT_PORT_DIR}/portfile.cmake")
if(VCPKG_FIXUP_ELF_RPATH OR (VCPKG_TARGET_IS_LINUX AND NOT DEFINED VCPKG_FIXUP_ELF_RPATH)
    OR VCPKG_FIXUP_MACHO_RPATH OR (VCPKG_TARGET_IS_OSX AND NOT DEFINED VCPKG_FIXUP_MACHO_RPATH))
  file(GLOB_RECURSE libraries "${CURRENT_PACKAGES_DIR}/*.dylib" "${CURRENT_PACKAGES_DIR}/*.so")
  foreach(library IN LISTS libraries)
    file(APPEND "${library}" "a new search path")
  endforeach()
endif()
`

// The files vcpkg has after it ran our portfile on the archive of one system,
// with what a later port version of the same release adds to it.
func installVcpkgPort(t *testing.T, system, archive string, revisions ...string) string {
	t.Helper()
	temp := t.TempDir()
	port, installed := filepath.Join(temp, "port"), filepath.Join(temp, "installed")
	portfile := string(read("portfile.cmake"))
	for _, name := range revisions {
		portfile += string(read(filepath.Join("vcpkg-revisions", name+".cmake")))
	}
	textFile(filepath.Join(port, "portfile.cmake"), portfile)
	jsonWrite(filepath.Join(port, "native.json"), cNativeIndex{Assets: []cNativeAsset{{Platform: system + "-arm64", URL: "url", Archive: "archive", SHA512: "sum"}}})
	run := filepath.Join(temp, "run.cmake")
	textFile(run, vcpkgPortRun)
	variable := map[string]string{"darwin": "VCPKG_TARGET_IS_OSX", "linux": "VCPKG_TARGET_IS_LINUX", "windows": "VCPKG_TARGET_IS_WINDOWS"}[system]
	command(temp, nil, "cmake", "-DSYSTEM_VARIABLE="+variable, "-DVCPKG_TARGET_ARCHITECTURE=arm64", "-DPORT="+packageName,
		"-DARCHIVE_DIR="+archive, "-DCURRENT_PORT_DIR="+port, "-DCURRENT_PACKAGES_DIR="+installed, "-P", run)
	return installed
}

// cmake and zig, which the tests of the C package need. The release's build
// machine has no cmake: the tests don't run there, and the release program runs
// them before it publishes the vcpkg port. zig builds the library itself, so it
// is never missing without a fault.
func requireCMake(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("zig"); err != nil {
		t.Fatalf("this test needs zig: %v", err)
	}
	if _, err := exec.LookPath("cmake"); err != nil {
		t.Skip("not run, no cmake")
	}
}

// A signed library that is changed while it is installed can't be loaded on
// macOS, so the port installs the bytes of the release. CMake finds them in the
// archive and, from the folder vcpkg wants, in the port.
func TestVcpkgPortInstallsTheReleasedLibrary(t *testing.T) {
	requireCMake(t)
	for _, system := range []string{"darwin", "linux", "windows"} {
		t.Run(system, func(t *testing.T) {
			archive := t.TempDir()
			library := filepath.Join(runtimeDirectory(system), files[system])
			textFile(filepath.Join(archive, library), "the signed library")
			textFile(filepath.Join(archive, "lib/URnetworkSdk.lib"), "the import library")
			textFile(filepath.Join(archive, "include/urnetwork_sdk.h"), "the header")
			textFile(filepath.Join(archive, "share", packageName, "copyright"), "the license")
			writeCMakePackage(archive, system)
			installed := installVcpkgPort(t, system, archive)

			for _, prefix := range []string{installed, filepath.Join(installed, "debug")} {
				if hash(filepath.Join(prefix, library)) != hash(filepath.Join(archive, library)) {
					t.Errorf("%s is not the released library", filepath.Join(prefix, library))
				}
				if exists(filepath.Join(prefix, "lib/cmake")) {
					t.Errorf("%s has CMake files outside share/%s", prefix, packageName)
				}
			}
			for _, prefix := range []string{archive, installed} {
				project := t.TempDir()
				textFile(filepath.Join(project, "CMakeLists.txt"), `cmake_minimum_required(VERSION 3.24)
project(consumer NONE)
set_property(GLOBAL PROPERTY TARGET_SUPPORTS_SHARED_LIBS TRUE)
find_package(urnetwork CONFIG REQUIRED PATHS "${PREFIX}" NO_DEFAULT_PATH)
get_target_property(library urnetwork::sdk IMPORTED_LOCATION)
get_target_property(include urnetwork::sdk INTERFACE_INCLUDE_DIRECTORIES)
file(WRITE "${CMAKE_BINARY_DIR}/found" "${library}\n${include}\n")
`)
				command(project, nil, "cmake", "-S", ".", "-B", "build", "-DPREFIX="+prefix)
				found := strings.TrimSpace(string(read(filepath.Join(project, "build/found"))))
				resolved, err := filepath.EvalSymlinks(prefix)
				must(err)
				if want := filepath.Join(prefix, library) + "\n" + filepath.Join(prefix, "include"); found != want && found != strings.ReplaceAll(want, prefix, resolved) {
					t.Errorf("CMake found\n%s\nwant\n%s", found, want)
				}
			}
		})
	}
}

// A program that is linked through our CMake files must start on another
// machine too. Link both installation routes with the release library name.
func TestLinuxProgramAsksForTheLibraryByName(t *testing.T) {
	requireCMake(t)
	t.Setenv("ZIG_GLOBAL_CACHE_DIR", t.TempDir())
	t.Setenv("ZIG_LOCAL_CACHE_DIR", t.TempDir())
	const target = "aarch64-linux-gnu.2.35"
	archive := t.TempDir()
	textFile(filepath.Join(archive, "include/urnetwork_sdk.h"), "int urnet_abi_version(void);\n")
	textFile(filepath.Join(archive, "share", packageName, "copyright"), "the license")
	source := filepath.Join(t.TempDir(), "library.c")
	textFile(source, "int urnet_abi_version(void) { return 2; }\n")
	mkdir(filepath.Join(archive, "lib"))
	library := filepath.Join(archive, "lib", files["linux"])
	for _, name := range []string{"", library, files["linux"]} {
		args := []string{"cc", "-target", target, "-shared", "-fPIC", "-o", library, source}
		if name != "" {
			args = append(args, "-Wl,-soname,"+name)
		}
		command(archive, nil, "zig", args...)
		err := checkLinuxSoname(library)
		if name == files["linux"] && err != nil {
			t.Fatal(err)
		}
		if name != files["linux"] && err == nil {
			t.Fatalf("accepted shared library name %q", name)
		}
	}
	writeCMakePackage(archive, "linux")
	for name, prefix := range map[string]string{"archive": archive, "vcpkg": installVcpkgPort(t, "linux", archive)} {
		t.Logf("linking the %s consumer", name)
		project := t.TempDir()
		textFile(filepath.Join(project, "CMakeLists.txt"), `cmake_minimum_required(VERSION 3.24)
project(consumer LANGUAGES C)
find_package(urnetwork CONFIG REQUIRED PATHS "${PREFIX}" NO_DEFAULT_PATH)
add_executable(consumer main.c)
target_link_libraries(consumer PRIVATE urnetwork::sdk)
`)
		textFile(filepath.Join(project, "main.c"), "#include <urnetwork_sdk.h>\nint main(void) { return urnet_abi_version(); }\n")
		command(project, nil, "cmake", "-S", ".", "-B", "build", "-DPREFIX="+prefix, "-DCMAKE_SYSTEM_NAME=Linux", "-DCMAKE_SYSTEM_PROCESSOR=aarch64",
			"-DCMAKE_FIND_ROOT_PATH_MODE_PACKAGE=NEVER", "-DCMAKE_C_COMPILER=zig", "-DCMAKE_C_COMPILER_ARG1=cc -target "+target)
		command(project, nil, "cmake", "--build", "build")
		program, err := elf.Open(filepath.Join(project, "build/consumer"))
		must(err)
		defer program.Close()
		needed, err := program.ImportedLibraries()
		must(err)
		if !slices.Contains(needed, files["linux"]) {
			t.Errorf("the program asks for %q, want %s by its name", needed, files["linux"])
		}
	}
}

// The C++ headers of 2026.12.22 and 2026.12.24 have four fields that GCC 12
// refuses. Port version 1 repairs exactly those, and refuses a header where it
// doesn't find them: a replacement that changes nothing would go unnoticed.
func TestVcpkgRevisionRepairsTheHeader(t *testing.T) {
	requireCMake(t)
	const fields = "\tstd::optional<BlockOverride> BlockOverride;\n\tstd::optional<RouteOverride> RouteOverride;\n"
	const repaired = "\tstd::optional<urnet::BlockOverride> BlockOverride;\n\tstd::optional<urnet::RouteOverride> RouteOverride;\n"
	header := func(first, second string) string {
		return "struct BlockAction {\n" + first + "\tint64_t list[2]{};\n};\nstruct BlockActionOverride {\n" + second + "};\n"
	}
	install := func(revision, text string) string {
		archive := t.TempDir()
		textFile(filepath.Join(archive, "include/urnetwork_sdk.hpp"), text)
		textFile(filepath.Join(archive, "lib", files["darwin"]), "a signed library")
		writeCMakePackage(archive, "darwin")
		textFile(filepath.Join(archive, "share", packageName, "copyright"), "the license")
		return string(read(filepath.Join(installVcpkgPort(t, "darwin", archive, revision), "include/urnetwork_sdk.hpp")))
	}
	for _, revision := range []string{"2026.12.22-1", "2026.12.24-1"} {
		if got := install(revision, header(fields, fields)); got != header(repaired, repaired) {
			t.Errorf("%s: the installed header:\n%s", revision, got)
		}
		for name, text := range map[string]string{
			"already repaired": header(repaired, repaired),
			"one struct left":  header(repaired, fields),
			"a third struct":   header(fields+fields, fields),
		} {
			if failure := panicMessage(func() { install(revision, text) }); failure == "" {
				t.Errorf("%s, %s: the port installs", revision, name)
			}
		}
	}
}

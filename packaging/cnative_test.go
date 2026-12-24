// SPDX-License-Identifier: MPL-2.0
package main

import (
	"os/exec"
	"path/filepath"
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

// A signed library that is changed while it is installed can't be loaded on
// macOS, so the port installs the bytes of the release. CMake finds them in the
// archive and, from the folder vcpkg wants, in the port.
func TestVcpkgPortInstallsTheReleasedLibrary(t *testing.T) {
	if _, err := exec.LookPath("cmake"); err != nil {
		t.Skip("cmake required")
	}
	for system, variable := range map[string]string{"darwin": "VCPKG_TARGET_IS_OSX", "linux": "VCPKG_TARGET_IS_LINUX", "windows": "VCPKG_TARGET_IS_WINDOWS"} {
		t.Run(system, func(t *testing.T) {
			temp := t.TempDir()
			archive, port, installed := filepath.Join(temp, "archive"), filepath.Join(temp, "port"), filepath.Join(temp, "installed")
			library := filepath.Join(runtimeDirectory(system), files[system])
			textFile(filepath.Join(archive, library), "the signed library")
			textFile(filepath.Join(archive, "lib/URnetworkSdk.lib"), "the import library")
			textFile(filepath.Join(archive, "include/urnetwork_sdk.h"), "the header")
			textFile(filepath.Join(archive, "share", packageName, "copyright"), "the license")
			writeCMakePackage(archive, system)
			copyFile("portfile.cmake", filepath.Join(port, "portfile.cmake"))
			jsonWrite(filepath.Join(port, "native.json"), cNativeIndex{Assets: []cNativeAsset{{Platform: system + "-arm64", URL: "url", Archive: "archive", SHA512: "sum"}}})
			run := filepath.Join(temp, "run.cmake")
			textFile(run, vcpkgPortRun)
			command(temp, nil, "cmake", "-DSYSTEM_VARIABLE="+variable, "-DVCPKG_TARGET_ARCHITECTURE=arm64", "-DPORT="+packageName,
				"-DARCHIVE_DIR="+archive, "-DCURRENT_PORT_DIR="+port, "-DCURRENT_PACKAGES_DIR="+installed, "-P", run)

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

// SPDX-License-Identifier: MPL-2.0
package main

import (
	"crypto/sha512"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func toolScript(t *testing.T, executable, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("tool fixtures use POSIX shell scripts")
	}
	must(os.MkdirAll(filepath.Dir(executable), 0755))
	must(os.WriteFile(executable, []byte("#!/bin/sh\n"+body), 0755))
}

func toolQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func fakeDotnet(t *testing.T, version, runtimeVersion, arch string) (string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "dotnet with spaces")
	install := filepath.Join(dir, "libexec")
	executable := filepath.Join(dir, "bin", "dotnet")
	runtimes := "Microsoft.NETCore.App " + runtimeVersion + " [" + filepath.Join(install, "shared", "Microsoft.NETCore.App") + "]"
	toolScript(t, executable, fmt.Sprintf(`case "$1" in
  --version) printf '%%s\n' %s ;;
  --list-runtimes) printf '%%s\n' %s ;;
  --info) printf 'Host:\n  Architecture: %%s\n' %s ;;
  *) exit 94 ;;
esac
`, toolQuote(version), toolQuote(runtimes), toolQuote(arch)))
	return executable, install
}

func TestDotnetRequiresSDKRuntimeAndMatchingArchitecture(t *testing.T) {
	otherArch := "x64"
	if dotnetArch() == "x64" {
		otherArch = "arm64"
	}
	for _, test := range []struct {
		name, version, runtime, arch, failure string
	}{
		{"ready", "8.0.425", "8.0.31", dotnetArch(), ""},
		{"other SDK", "9.0.100", "8.0.31", dotnetArch(), ".NET 8 SDK required"},
		{"preview SDK", "8.0.100-preview.1", "8.0.31", dotnetArch(), ".NET 8 SDK required"},
		{"runtime absent", "8.0.425", "9.0.0", dotnetArch(), "8.0 runtime required"},
		{"preview runtime", "8.0.425", "8.0.0-preview.1", dotnetArch(), "8.0 runtime required"},
		{"wrong architecture", "8.0.425", "8.0.31", otherArch, "host architecture must be"},
		{"unknown architecture", "8.0.425", "8.0.31", "", "host architecture must be"},
	} {
		t.Run(test.name, func(t *testing.T) {
			executable, _ := fakeDotnet(t, test.version, test.runtime, test.arch)
			_, err := inspectDotnet(executable)
			if test.failure == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), test.failure) {
				t.Fatalf("got %v, want %q", err, test.failure)
			}
		})
	}
}

func TestDotnetLauncherUsesReportedRuntimeRoot(t *testing.T) {
	executable, install := fakeDotnet(t, "8.0.131", "8.0.31", dotnetArch())
	d, err := inspectDotnet(executable)
	if err != nil {
		t.Fatal(err)
	}
	e := d.environment(map[string]string{"NUGET_PACKAGES": "/isolated-cache", "DOTNET_ROOT": "/wrong"})
	if e["DOTNET_ROOT"] != install || e["DOTNET_ROOT_"+strings.ToUpper(dotnetArch())] != install || e["NUGET_PACKAGES"] != "/isolated-cache" {
		t.Fatalf("incorrect consumer environment: %v", e)
	}
}

func TestDotnetFallsBackFromIncompatibleInstallation(t *testing.T) {
	wrong, _ := fakeDotnet(t, "10.0.100", "10.0.0", dotnetArch())
	working, _ := fakeDotnet(t, "8.0.425", "8.0.31", dotnetArch())
	d, err := findDotnet([]string{filepath.Join(t.TempDir(), "missing"), wrong, working})
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(working)
	if err != nil || d.executable != want {
		t.Fatalf("selected %s, want %s: %v", d.executable, want, err)
	}
}

func TestDotnetCheckIsReadOnlyAndExplicitSelectionIsRespected(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-dotnet")
	t.Setenv("SDK_DOTNET", missing)
	if candidates := dotnetCandidates(); !slices.Equal(candidates, []string{missing}) {
		t.Fatalf("explicit SDK_DOTNET was overridden: %v", candidates)
	}
	for _, run := range []func(){func() { checkTools("csharp") }, func() { initTools("csharp") }} {
		failure := panicMessage(run)
		if !strings.Contains(failure, "init") || !strings.Contains(failure, missing) {
			t.Fatalf("missing setup guidance: %s", failure)
		}
		if exists(missing) {
			t.Fatal("invalid explicit tool selection triggered an installation")
		}
	}
}

func TestDotnetInitReusesWorkingSDK(t *testing.T) {
	executable, _ := fakeDotnet(t, "8.0.425", "8.0.31", dotnetArch())
	t.Setenv("SDK_DOTNET", executable)
	// A working installation needs no Homebrew or PATH modification.
	t.Setenv("PATH", t.TempDir())
	initTools("csharp")
	checkTools("csharp")
}

func TestDotnetFindsKegOnlyHomebrewSDK(t *testing.T) {
	bin := t.TempDir()
	prefix := filepath.Join(t.TempDir(), "homebrew with spaces", "opt", "dotnet@8")
	toolScript(t, filepath.Join(bin, "brew"), "[ \"$1\" = --prefix ] && [ \"$2\" = dotnet@8 ] || exit 95\nprintf '%s\\n' "+toolQuote(prefix)+"\n")
	t.Setenv("PATH", bin)
	t.Setenv("SDK_DOTNET", "")
	expected := filepath.Join(prefix, "libexec", "dotnet")
	if candidates := dotnetCandidates(); !slices.Contains(candidates, expected) {
		t.Fatalf("Homebrew SDK missing from candidates: %v", candidates)
	}
}

// The release host's only CMake is one the Android SDK manager installed,
// outside PATH. The C package's last check needs one, so without this it failed
// there after everything was built.
func TestCPackageCheckTakesTheAndroidSdksCMake(t *testing.T) {
	version := packageVersion()
	out := t.TempDir()
	t.Setenv("SDK_PACKAGE_OUT", out)
	host := runtime.GOOS + "-" + runtime.GOARCH
	artifacts := filepath.Join(out, "artifacts")
	mkdir(artifacts)
	archive := writeZip(t, filepath.Join(artifacts, "runtime.zip"), archiveEntry{name: "include/urnetwork_sdk.h", body: "the header"})
	index := filepath.Join(t.TempDir(), "native.json")
	jsonWrite(index, cNativeIndex{Version: version, Assets: []cNativeAsset{{Platform: host, Archive: filepath.Base(archive),
		SHA256: hash(archive), SHA512: fmt.Sprintf("%x", sha512.Sum512(read(archive)))}}})
	writeZip(t, filepath.Join(artifacts, packageName+"-recipes.zip"), archiveEntry{name: "vcpkg/native.json", body: string(read(index))})
	jsonWrite(filepath.Join(out, "manifest.json"), inventory{Version: version, Artifacts: artifactsIn(artifacts)})

	android, log := t.TempDir(), filepath.Join(t.TempDir(), "commands")
	for _, installed := range []string{"3.9.6", "3.22.1", "3.30.5", "3.31.6", "preview"} {
		toolScript(t, filepath.Join(android, "cmake", installed, "bin/cmake"), fmt.Sprintf(`
printf '%%s %%s\n' %s "$1" >> %s
/bin/mkdir -p build
printf '#!/bin/sh\n' > build/consumer
/bin/chmod 755 build/consumer
`, toolQuote(installed), toolQuote(log)))
	}
	t.Setenv("ANDROID_HOME", android)
	t.Setenv("PATH", t.TempDir())
	checkCNative()
	if got, want := string(read(log)), "3.31.6 -S\n3.31.6 --build\n"; got != want {
		t.Fatalf("CMake runs %q, want %q", got, want)
	}
	verifiedFiles(out, version, true)
}

func TestCMakeOnPathComesFirstAndAnOldOneIsRefused(t *testing.T) {
	android, bin := t.TempDir(), t.TempDir()
	t.Setenv("ANDROID_HOME", android)
	t.Setenv("PATH", bin)
	for _, installed := range []string{"3.9.6", "3.22.1"} {
		toolScript(t, filepath.Join(android, "cmake", installed, "bin/cmake"), "")
	}
	if failure := panicMessage(func() { requireCMakeTool() }); !strings.Contains(failure, "needs CMake 3.24 or newer") {
		t.Fatalf("an old CMake did not fail with the reason: %q", failure)
	}
	toolScript(t, filepath.Join(android, "cmake/4.1.2/bin/cmake"), "")
	onPath := filepath.Join(bin, "cmake")
	toolScript(t, onPath, "")
	if got := requireCMakeTool(); got != onPath {
		t.Fatalf("CMake %q, want the one on PATH", got)
	}
}

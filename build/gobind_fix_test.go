package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAndroidBuildBindsWithTheFixedGobind runs the real build_android recipe
// with a gomobile that records the gobind it would run and fails. It must be
// cmd/gobind, which fixes what the installed gobind writes: without it a Java
// exception a callback throws ends the process in the next callback (Play
// Android vitals, 60 days to 2026-12-03: aborts in go_seq_from_refnum).
func TestAndroidBuildBindsWithTheFixedGobind(t *testing.T) {
	tempDir := t.TempDir()
	binDir := filepath.Join(tempDir, "bin")
	ndkDir := filepath.Join(tempDir, "ndk")
	testingBuildNoError(t, os.Mkdir(binDir, 0o755))
	testingBuildNoError(t, os.Mkdir(ndkDir, 0o755))
	testingBuildNoError(t, os.WriteFile(filepath.Join(ndkDir, "llvm-objcopy"), []byte("#!/bin/sh\nexit 0\n"), 0o755))
	testingBuildNoError(t, os.WriteFile(filepath.Join(binDir, "gobind"), []byte("#!/bin/sh\necho the installed gobind\n"), 0o755))
	testingBuildNoError(t, os.WriteFile(filepath.Join(binDir, "gomobile"), []byte(`#!/bin/sh
command -v gobind >"$GOBIND_PATH"
go version -m "$(command -v gobind)" >"$GOBIND_BUILD" 2>&1
exit 23
`), 0o755))
	makefilePath, err := filepath.Abs("Makefile")
	testingBuildNoError(t, err)
	gobindPath := filepath.Join(tempDir, "gobind-path")
	gobindBuild := filepath.Join(tempDir, "gobind-build")
	command := exec.Command("make", "-f", makefilePath, "build_android")
	command.Dir = tempDir
	command.Env = append(testingBuildEnvironmentWithoutAndroidLock(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"ANDROID_NDK_HOME="+ndkDir,
		"GOBIND_PATH="+gobindPath,
		"GOBIND_BUILD="+gobindBuild,
		"WARP_VERSION=test",
	)
	output, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("build unexpectedly succeeded with a failing gomobile:\n%s", output)
	}
	pathBytes, err := os.ReadFile(gobindPath)
	if err != nil {
		t.Fatalf("gomobile did not run: %v\n%s", err, output)
	}
	buildBytes, err := os.ReadFile(gobindBuild)
	testingBuildNoError(t, err)
	if !strings.Contains(string(buildBytes), "github.com/urnetwork/sdk/v2026/build/cmd/gobind\n") {
		t.Fatalf("gomobile would bind with %s, want sdk/build/cmd/gobind:\n%s", strings.TrimSpace(string(pathBytes)), buildBytes)
	}
}

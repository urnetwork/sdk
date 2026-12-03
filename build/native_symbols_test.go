package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAndroidBuildKeepsTheLibrarySymbolTable runs the real build_android recipe
// with a gomobile that records its arguments and fails, and checks the link
// flags: the android library keeps its ELF symbol table. The app's bundle
// carries that table as the native debug symbols Play symbolizes native
// crashes with (the app's ndk debugSymbolLevel SYMBOL_TABLE), and the app's
// packaging strips it from the installed library. With -s the bundle carried
// no Go symbols, and the native aborts in libgojni.so (Play Android vitals, 28
// days to 12-01) had no symbolized frames.
func TestAndroidBuildKeepsTheLibrarySymbolTable(t *testing.T) {
	tempDir := t.TempDir()
	binDir := filepath.Join(tempDir, "bin")
	ndkDir := filepath.Join(tempDir, "ndk")
	testingBuildNoError(t, os.Mkdir(binDir, 0o755))
	testingBuildNoError(t, os.Mkdir(ndkDir, 0o755))
	testingBuildNoError(t, os.WriteFile(
		filepath.Join(ndkDir, "llvm-objcopy"),
		[]byte("#!/bin/sh\nexit 0\n"),
		0o755,
	))
	// one argument per line, then a failure: the recipe stops before it
	// edits or publishes anything (TestAndroidBuildStopsAfterGomobileFailure)
	testingBuildNoError(t, os.WriteFile(
		filepath.Join(binDir, "gomobile"),
		[]byte("#!/bin/sh\nfor argument in \"$@\"; do printf '%s\\n' \"$argument\"; done >\"$GOMOBILE_ARGUMENTS\"\nexit 23\n"),
		0o755,
	))
	makefilePath, err := filepath.Abs("Makefile")
	testingBuildNoError(t, err)
	argumentsPath := filepath.Join(tempDir, "gomobile-arguments")
	command := exec.Command("make", "-f", makefilePath, "build_android")
	command.Dir = tempDir
	command.Env = append(testingBuildEnvironmentWithoutAndroidLock(),
		"PATH="+binDir+":"+os.Getenv("PATH"),
		"ANDROID_NDK_HOME="+ndkDir,
		"GOMOBILE_ARGUMENTS="+argumentsPath,
		"WARP_VERSION=test",
	)
	if output, err := command.CombinedOutput(); err == nil {
		t.Fatalf("build unexpectedly succeeded with a failing gomobile:\n%s", output)
	}

	argumentsBytes, err := os.ReadFile(argumentsPath)
	testingBuildNoError(t, err)
	arguments := strings.Split(strings.TrimSuffix(string(argumentsBytes), "\n"), "\n")
	if len(arguments) < 2 || arguments[0] != "bind" {
		t.Fatalf("gomobile was not run as a bind: %q", arguments)
	}
	ldflags := ""
	ldflagsCount := 0
	for i, argument := range arguments {
		if argument == "-ldflags" && i+1 < len(arguments) {
			ldflags = arguments[i+1]
			ldflagsCount += 1
		}
	}
	if ldflagsCount != 1 {
		t.Fatalf("gomobile bind got %d -ldflags arguments, want 1: %q", ldflagsCount, arguments)
	}
	keepsDwarfOut := false
	for _, flag := range strings.Fields(ldflags) {
		switch flag {
		case "-s":
			t.Fatalf("the android library's link strips its symbol table (-ldflags %q): the app's bundle carries no Go symbols to symbolize native crashes with", ldflags)
		case "-w":
			keepsDwarfOut = true
		}
	}
	// the symbol table only: DWARF stays out of the library, as before
	if !keepsDwarfOut {
		t.Fatalf("the android library's link keeps DWARF (-ldflags %q), want -w", ldflags)
	}
}

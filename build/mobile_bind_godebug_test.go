// Checks the environment the mobile bind recipes give the Go tools they run.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A GODEBUG that a recipe exports reaches every Go program the recipe runs:
// go, gomobile, gobind, checksec and the mobileexports check. Go removes
// settings over time, and from go 1.27 a program exits at startup when the
// environment sets a removed setting to its old value. The gotypesalias=0
// these recipes exported is one, so under go 1.27 both builds stopped at their
// first Go program. make -n prints both recipes without running them; a stub
// go answers the go list that make runs while it reads the Makefile.
func TestMobileBindRecipesExportNoGodebug(t *testing.T) {
	makefile, err := filepath.Abs("Makefile")
	testingBuildNoError(t, err)
	stubDirectory := t.TempDir()
	testingBuildNoError(t, os.WriteFile(filepath.Join(stubDirectory, "go"), []byte("#!/bin/sh\n"), 0o755))
	command := exec.CommandContext(t.Context(), "make", "-n", "-f", makefile, "_build_android", "build_apple")
	command.Dir = t.TempDir()
	command.Env = append(
		testingBuildEnvironmentWithoutAndroidLock(),
		"PATH="+stubDirectory+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n failed: %v\n%s", err, output)
	}
	if !strings.Contains(string(output), "gomobile bind") {
		t.Fatalf("make -n printed no gomobile bind:\n%s", output)
	}
	godebugAssignment := regexp.MustCompile(`(^|[^A-Za-z0-9_])GODEBUG=`)
	for _, line := range strings.Split(string(output), "\n") {
		// recipe comments reach the shell as comment lines
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		if godebugAssignment.MatchString(line) {
			t.Errorf("a mobile bind recipe sets GODEBUG for the tools it runs: %s", strings.TrimSpace(line))
		}
	}
}

// Every mobile bind links adaptivestackstart=0 beside the profile rate (owner
// 2026-12-17), so each goroutine starts at the minimum stack. The Android app's
// MOBILE_RUNTIME_GODEBUG_EXTRA=adaptivestackstart=0 (its ios-memory-audit-v5)
// changes nothing, and any other value stops the build before a recipe runs.
func TestMobileRuntimeGodebugExtraIsReviewed(t *testing.T) {
	makefile, err := filepath.Abs("Makefile")
	testingBuildNoError(t, err)
	stubDirectory := t.TempDir()
	testingBuildNoError(t, os.WriteFile(filepath.Join(stubDirectory, "go"), []byte("#!/bin/sh\n"), 0o755))
	recipes := func(extra string) (string, error) {
		arguments := []string{"-n", "-f", makefile, "_build_android"}
		if extra != "" {
			arguments = append(arguments, "MOBILE_RUNTIME_GODEBUG_EXTRA="+extra)
		}
		command := exec.CommandContext(t.Context(), "make", arguments...)
		command.Dir = t.TempDir()
		command.Env = append(
			testingBuildEnvironmentWithoutAndroidLock(),
			"PATH="+stubDirectory+string(os.PathListSeparator)+os.Getenv("PATH"),
		)
		output, err := command.CombinedOutput()
		return string(output), err
	}
	linked := regexp.MustCompile(`-X=runtime\.godebugDefault=([^ "]*)`)
	linkedDefault := func(output string) string {
		match := linked.FindStringSubmatch(output)
		if match == nil {
			t.Fatalf("the android bind links no runtime default:\n%s", output)
		}
		return match[1]
	}

	output, err := recipes("")
	if err != nil {
		t.Fatalf("make -n failed: %v\n%s", err, output)
	}
	if got := linkedDefault(output); got != "memprofilerate=0,adaptivestackstart=0" {
		t.Fatalf("without an extra the android bind links %q, want memprofilerate=0,adaptivestackstart=0", got)
	}
	output, err = recipes("adaptivestackstart=0")
	if err != nil {
		t.Fatalf("make -n failed: %v\n%s", err, output)
	}
	if got := linkedDefault(output); got != "memprofilerate=0,adaptivestackstart=0" {
		t.Fatalf("with adaptivestackstart=0 the android bind links %q", got)
	}
	for _, extra := range []string{"gctrace=1", "adaptivestackstart=1", "adaptivestackstart=0,gctrace=1"} {
		output, err := recipes(extra)
		if err == nil || !strings.Contains(output, "may only be adaptivestackstart=0") {
			t.Errorf("an unreviewed runtime setting %q was not refused: %v\n%s", extra, err, output)
		}
	}
}

// Both Apple binds, the app's and the packet tunnel extension's, link
// adaptivestackstart=0 beside the profile rate (owner 2026-12-17): the
// extension is the process iOS kills at 50 MB.
func TestAppleBindsLinkTheMinimumStackStart(t *testing.T) {
	makefile, err := filepath.Abs("Makefile")
	testingBuildNoError(t, err)
	stubDirectory := t.TempDir()
	testingBuildNoError(t, os.WriteFile(filepath.Join(stubDirectory, "go"), []byte("#!/bin/sh\n"), 0o755))
	command := exec.CommandContext(t.Context(), "make", "-n", "-f", makefile, "build_apple")
	command.Dir = t.TempDir()
	command.Env = append(
		testingBuildEnvironmentWithoutAndroidLock(),
		"PATH="+stubDirectory+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("make -n build_apple failed: %v\n%s", err, output)
	}
	linked := regexp.MustCompile(`-X=runtime\.godebugDefault=([^ "]*)`)
	matches := linked.FindAllStringSubmatch(string(output), -1)
	if len(matches) != 2 {
		t.Fatalf("build_apple links %d runtime defaults, want one for each of its 2 binds:\n%s", len(matches), output)
	}
	for _, match := range matches {
		if match[1] != "memprofilerate=0,adaptivestackstart=0" {
			t.Errorf("an Apple bind links %q, want memprofilerate=0,adaptivestackstart=0", match[1])
		}
	}
}

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// In C++ a class may not use a name and then give it another meaning. With
// `std::optional<BlockOverride> BlockOverride;` GCC 12 refuses the whole header.
// Clang accepts it, so the wrapper of 2026.12.22 went out like that.

// hiddenTypes names every field of the wrapper's structs that has the name of a
// type its struct uses, and counts the fields it saw.
func hiddenTypes(header string) (hidden []string, count int) {
	field := regexp.MustCompile(`(?m)^\t(\S.*) (\w+)(?:\{\})?;$`)
	name := regexp.MustCompile(`(?:::)?\b[A-Za-z_]\w*`)
	for _, class := range regexp.MustCompile(`(?ms)^struct (\w+) \{\n(.*?)^\};$`).FindAllStringSubmatch(header, -1) {
		fields := field.FindAllStringSubmatch(class[2], -1)
		var used []string
		for _, f := range fields {
			used = append(used, name.FindAllString(f[1], -1)...)
		}
		for _, f := range fields {
			count++
			if slices.Contains(used, f[2]) {
				hidden = append(hidden, class[1]+"."+f[2])
			}
		}
	}
	return hidden, count
}

func TestCppFieldsLeaveTheirStructsTypeNamesAlone(t *testing.T) {
	const sample = "struct A {\n\tstd::optional<B> B;\n\tC other{};\n\tint64_t C{};\n\tstd::optional<urnet::D> D;\n};\n"
	if hidden, count := hiddenTypes(sample); count != 4 || !slices.Equal(hidden, []string{"A.B", "A.C"}) {
		t.Fatalf("the check itself is wrong: %q of %d fields", hidden, count)
	}
	header, err := os.ReadFile(cppHeader(t))
	if err != nil {
		t.Fatal(err)
	}
	hidden, count := hiddenTypes(string(header))
	if count < 1000 {
		t.Fatalf("saw only %d fields", count)
	}
	for _, name := range hidden {
		t.Errorf("%s has the name of a type that its struct uses: GCC 12 refuses the header", name)
	}
}

func cppHeader(t *testing.T) string {
	return filepath.Join(filepath.Dir(testingGenDir(t)), "include", "urnetwork_sdk.hpp")
}

// Compile the wrapper with every GCC of this machine. Not every GCC reports the
// fault above, so each has to refuse a small sample of it first. Without one
// that does, the test counts as not run.
func TestCppHeaderCompilesWithGCC(t *testing.T) {
	include := ""
	for _, dir := range []string{os.Getenv("NLOHMANN_INCLUDE"), "/opt/homebrew/include", "/usr/local/include", "/usr/include"} {
		if _, err := os.Stat(filepath.Join(dir, "nlohmann/json.hpp")); dir != "" && err == nil {
			include = dir
			break
		}
	}
	if include == "" {
		t.Skip("NOT RUN: nlohmann/json.hpp is not on this machine")
	}
	// only this library's headers, not all others of its folder
	work := t.TempDir()
	if err := os.Symlink(filepath.Join(include, "nlohmann"), filepath.Join(work, "nlohmann")); err != nil {
		t.Skipf("NOT RUN: %v", err)
	}
	write := func(name, source string) string {
		file := filepath.Join(work, name)
		if err := os.WriteFile(file, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
		return file
	}
	sample := write("sample.cpp", "struct T {};\nstruct S { T T; };\n")
	program := write("program.cpp", "#include <urnetwork_sdk.hpp>\nbool blocks(const urnet::BlockAction& a) { return a.BlockOverride.has_value() && a.RouteOverride.has_value(); }\n")
	proved := false
	for _, compiler := range gccs(t) {
		compile := func(file string) ([]byte, error) {
			return exec.Command(compiler, "-std=c++17", "-fsyntax-only", "-I", filepath.Dir(cppHeader(t)), "-I", work, file).CombinedOutput()
		}
		if output, err := compile(program); err != nil {
			t.Errorf("%s: %v\n%s", compiler, err, output)
		}
		output, err := compile(sample)
		var refused *exec.ExitError
		if errors.As(err, &refused) && strings.Contains(string(output), "changes meaning") {
			proved = true
			t.Logf("%s compiles the header and refuses the sample", compiler)
		} else {
			t.Logf("%s compiles the header, and doesn't report the sample's fault", compiler)
		}
	}
	if !proved && !t.Failed() {
		t.Skip("NOT RUN: no GCC on this machine reports a field that hides a type")
	}
}

// gccs are the real GCCs in PATH. On macOS g++ is a name of Apple's clang.
func gccs(t *testing.T) []string {
	var found []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		files, _ := filepath.Glob(filepath.Join(dir, "*g++*"))
		for _, file := range files {
			if !regexp.MustCompile(`^(\w+-\w+-\w+(-\w+)?-)?g\+\+(-[0-9.]+)?$`).MatchString(filepath.Base(file)) {
				continue
			}
			version, err := exec.Command(file, "--version").Output()
			if err == nil && strings.Contains(string(version), "Free Software Foundation") && !slices.Contains(found, file) {
				found = append(found, file)
			}
		}
	}
	return found
}

package main

// Each test builds a small program from modules written into a directory of
// its own: a module at a path without a major version and the same module at
// /v2026, as a release build resolves a missed import next to a rewritten one.
// The module paths are example.com ones: the check is about any module.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A program that links one module under two paths fails the check.
func TestOneModuleUnderTwoPathsFails(t *testing.T) {
	dir := buildProgram(t, []string{"example.com/glog", "example.com/glog/v2026"})
	err := checkDirs([]string{dir})
	if err == nil {
		t.Fatal("a program linking example.com/glog and example.com/glog/v2026 passed")
	}
	if !strings.Contains(err.Error(), "example.com/glog is linked under 2 paths (example.com/glog, example.com/glog/v2026)") {
		t.Fatalf("the failure does not name the module and its paths: %v", err)
	}
}

// A program that links each module once passes.
func TestEachModuleOncePasses(t *testing.T) {
	dir := buildProgram(t, []string{"example.com/glog/v2026"})
	if err := checkDirs([]string{dir}); err != nil {
		t.Fatalf("a program linking each module once failed: %v", err)
	}
}

// A program that links the wasm runtime fails, at its path today and at a later major version's; another module of its
// owner passes.
func TestAWasmRuntimeFails(t *testing.T) {
	for _, module := range []string{"github.com/tetratelabs/wazero", "github.com/tetratelabs/wazero/v2026"} {
		dir := buildProgram(t, []string{"example.com/glog", module})
		err := checkDirs([]string{dir})
		if err == nil || !strings.Contains(err.Error(), module+" is linked") {
			t.Errorf("a program linking %s answered %v", module, err)
		}
	}
	dir := buildProgram(t, []string{"github.com/tetratelabs/other"})
	if err := checkDirs([]string{dir}); err != nil {
		t.Errorf("a program linking another module failed: %v", err)
	}
}

// A directory without a Go binary fails: the check looked in the wrong place.
func TestNoGoBinaryFails(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "libother.so"), []byte("not a Go binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkDirs([]string{dir}); err == nil || !strings.Contains(err.Error(), "no Go binary") {
		t.Fatalf("a directory without a Go binary answered %v", err)
	}
}

// The module a path names, by its major version element.
func TestPathWithoutMajorVersion(t *testing.T) {
	cases := []struct {
		path   string
		module string
	}{
		{"example.com/glog", "example.com/glog"},
		{"example.com/glog/v2026", "example.com/glog"},
		{"example.com/glog/v2", "example.com/glog"},
		{"example.com/glog/v1", "example.com/glog/v1"},
		{"example.com/glog/v0", "example.com/glog/v0"},
		{"example.com/glog/v02", "example.com/glog/v02"},
		{"example.com/glog/vx", "example.com/glog/vx"},
		{"gopkg.in/yaml.v3", "gopkg.in/yaml.v3"},
	}
	for _, c := range cases {
		if got := pathWithoutMajorVersion(c.path); got != c.module {
			t.Errorf("pathWithoutMajorVersion(%q) = %q, want %q", c.path, got, c.module)
		}
	}
}

// Builds a program that imports each of modules (each a module of its own,
// replaced by a directory) into a directory of its own, and returns it.
func buildProgram(t *testing.T, modules []string) string {
	t.Helper()
	root := t.TempDir()
	goMod := "module example.com/program\n\ngo 1.24\n\n"
	imports := ""
	uses := ""
	for i, module := range modules {
		dir := filepath.Join(root, "module"+string(rune('a'+i)))
		version := "v0.0.0"
		if strings.HasSuffix(module, "/v2026") {
			version = "v2026.0.0"
		}
		writeFile(t, filepath.Join(dir, "go.mod"), "module "+module+"\n\ngo 1.24\n")
		writeFile(t, filepath.Join(dir, "glog.go"), "package glog\n\nfunc Errorf(format string, args ...any) {}\n")
		goMod += "require " + module + " " + version + "\nreplace " + module + " => " + dir + "\n"
		name := "glog" + string(rune('a'+i))
		imports += "\t" + name + " \"" + module + "\"\n"
		uses += "\t" + name + ".Errorf(\"called\")\n"
	}
	writeFile(t, filepath.Join(root, "program", "go.mod"), goMod)
	writeFile(t, filepath.Join(root, "program", "main.go"), "package main\n\nimport (\n"+imports+")\n\nfunc main() {\n"+uses+"}\n")
	out := t.TempDir()
	command := exec.Command("go", "build", "-o", filepath.Join(out, "program"), ".")
	command.Dir = filepath.Join(root, "program")
	command.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("build the program: %v\n%s", err, output)
	}
	return out
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

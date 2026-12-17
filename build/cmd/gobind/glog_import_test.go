package main

// The binding's callback log imports the glog the bound packages link, under
// the release's module layout as well as the sibling one. Each test writes the
// modules of a release build into a directory of its own: a glog at the path
// without a major version and one at /v2026, both registering the log_dir flag
// as the real glog does, and the bound package. Their paths are built from
// glogModulePath, so no file here holds a whole quoted urnetwork path for the
// release's rewrite of Go sources to change.

import (
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const releaseGlogImportPath = glogModulePath + "/v2026"

// Under the release layout the binding's callback log imports the glog the
// sdk links, /v2026, so the binding links one glog. Before, the callback log
// imported the glog at the path without a major version, a second module next
// to the sdk's: the library panicked as it loaded ("flag redefined: log_dir"),
// every android build from 2026.12.5.
func TestReleaseBindingLogsToTheGlogTheBoundPackagesLink(t *testing.T) {
	bound := writeReleaseModules(t, []string{releaseGlogImportPath})
	outDir, output, err := runFixedGobind(t, bound)
	if err != nil {
		t.Fatalf("the binding of a package that links one glog failed: %v\n%s", err, output)
	}
	callbackImports := goFileImports(t, filepath.Join(outDir, "src", "gobind", "callback_exception_android.go"))
	if !callbackImports[releaseGlogImportPath] || 1 != countGlogs(callbackImports) {
		t.Fatalf("the binding's callback log imports %v, want only %s", keys(callbackImports), releaseGlogImportPath)
	}
	// the binding as it links: the generated package's imports and the bound
	// package's dependencies
	linked := goFileImportsIn(t, filepath.Join(outDir, "src", "gobind"))
	for _, path := range boundDependencies(t, bound) {
		linked[path] = true
	}
	if count := countGlogs(linked); count != 1 {
		t.Fatalf("the binding links %d glogs (%v), want 1", count, glogsIn(linked))
	}
}

// Bound packages that link two glogs fail the build instead of making a
// library that panics as it loads.
func TestBindingOfPackagesThatLinkTwoGlogsFailsTheBuild(t *testing.T) {
	bound := writeReleaseModules(t, []string{glogModulePath, releaseGlogImportPath})
	_, output, err := runFixedGobind(t, bound)
	if err == nil {
		t.Fatalf("the binding of a package that links two glogs succeeded:\n%s", output)
	}
	if !strings.Contains(output, "2 glogs") || !strings.Contains(output, "flag redefined: log_dir") {
		t.Fatalf("the refusal does not say why:\n%s", output)
	}
}

// The glog of the import paths, by layout.
func TestGlogPaths(t *testing.T) {
	cases := []struct {
		path string
		glog bool
	}{
		{glogModulePath, true},
		{glogModulePath + "/v2026", true},
		{glogModulePath + "/v2", true},
		{glogModulePath + "/v", false},
		{glogModulePath + "/v2026/internal", false},
		{glogModulePath + "/vx", false},
		{glogModulePath + "s", false},
		{"github.com/golang/glog", false},
	}
	for _, c := range cases {
		if got := isGlogPath(c.path); got != c.glog {
			t.Errorf("isGlogPath(%q) = %v, want %v", c.path, got, c.glog)
		}
	}
}

// Writes the glog modules and a bound package that imports glogImportPaths,
// and returns the bound package's directory, a module of its own.
func writeReleaseModules(t *testing.T, glogImportPaths []string) string {
	t.Helper()
	root := t.TempDir()
	glogSource := `// A glog's registration of its flags, as the real one's init makes it.
package glog

import "flag"

var logDir = flag.String("log_dir", "", "where the logs go")

func Errorf(format string, args ...any) {}
`
	writeFile(t, filepath.Join(root, "glog", "go.mod"), "module "+glogModulePath+"\n\ngo 1.24\n")
	writeFile(t, filepath.Join(root, "glog", "glog.go"), glogSource)
	writeFile(t, filepath.Join(root, "glogv2026", "go.mod"), "module "+releaseGlogImportPath+"\n\ngo 1.24\n")
	writeFile(t, filepath.Join(root, "glogv2026", "glog.go"), glogSource)

	goMod := "module example.com/bound\n\ngo 1.24\n\n"
	for _, path := range glogImportPaths {
		// a module at /vN takes a vN version
		version := "v0.0.0"
		if path == releaseGlogImportPath {
			version = "v2026.0.0"
		}
		goMod += "require " + path + " " + version + "\n"
	}
	// gobind binds with golang.org/x/mobile/bind from the bound module: the
	// sdk build's, from the module cache (GOPROXY=off), with its sums
	mobileVersion := buildModuleVersion(t, "golang.org/x/mobile")
	goMod += "require golang.org/x/mobile " + mobileVersion + "\n"
	goSum, err := os.ReadFile(filepath.Join(testBuildDir(t), "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "bound", "go.sum"), string(goSum))
	goMod += "\nreplace " + glogModulePath + " => ../glog\n"
	goMod += "\nreplace " + releaseGlogImportPath + " => ../glogv2026\n"
	writeFile(t, filepath.Join(root, "bound", "go.mod"), goMod)

	imports := ""
	uses := ""
	for i, path := range glogImportPaths {
		name := "glog" + strconv.Itoa(i)
		imports += "\t" + name + " " + strconv.Quote(path) + "\n"
		uses += "\t" + name + ".Errorf(\"called\")\n"
	}
	writeFile(t, filepath.Join(root, "bound", "bound.go"), `// The bound package of a release build: its callback, and its glog.
package bound

import (
`+imports+`)

// Called by Go, implemented in Java.
type Callback interface {
	Result()
}

// Calls the callback.
func Call(callback Callback) {
`+uses+`	callback.Result()
}
`)
	return filepath.Join(root, "bound")
}

// The version of module in the sdk's build module.
func buildModuleVersion(t *testing.T, module string) string {
	t.Helper()
	command := exec.Command("go", "list", "-m", "-f", "{{.Version}}", module)
	command.Dir = testBuildDir(t)
	command.Env = append(os.Environ(), "GOWORK=off")
	output, err := command.Output()
	if err != nil {
		t.Fatalf("the build module's %s: %v", module, err)
	}
	return strings.TrimSpace(string(output))
}

// Runs this program as gomobile runs gobind for an android binding of the
// package in dir, and returns the binding's directory, the output and the error.
func runFixedGobind(t *testing.T, dir string) (string, string, error) {
	t.Helper()
	outDir := t.TempDir()
	bin := buildTestGobind(t)
	command := exec.Command(filepath.Join(bin, "fixed", "gobind"), "-lang=go,java", "-outdir="+outDir, "-tags=sdk_mobile_bind", "example.com/bound")
	command.Dir = dir
	command.Env = append(testGobindEnv(bin, "android"), "GOFLAGS=-mod=mod", "GOPROXY=off")
	output, err := command.CombinedOutput()
	return outDir, string(output), err
}

// The import paths of the bound package's dependencies, as gobind's build lists them.
func boundDependencies(t *testing.T, dir string) []string {
	t.Helper()
	command := exec.Command("go", "list", "-deps", "-tags=sdk_mobile_bind", "-f", "{{.ImportPath}}", "example.com/bound")
	command.Dir = dir
	command.Env = append(os.Environ(), "GOWORK=off", "GOOS=android", "CGO_ENABLED=1", "GOFLAGS=-mod=mod", "GOPROXY=off")
	output, err := command.Output()
	if err != nil {
		t.Fatalf("list the bound package: %v", err)
	}
	return strings.Fields(string(output))
}

// The imports of every Go file in dir.
func goFileImportsIn(t *testing.T, dir string) map[string]bool {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	imports := map[string]bool{}
	for _, path := range paths {
		for importPath := range goFileImports(t, path) {
			imports[importPath] = true
		}
	}
	return imports
}

// The imports of the Go file at path.
func goFileImports(t *testing.T, path string) map[string]bool {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	imports := map[string]bool{}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		imports[importPath] = true
	}
	return imports
}

func countGlogs(paths map[string]bool) int {
	return len(glogsIn(paths))
}

func glogsIn(paths map[string]bool) []string {
	glogs := []string{}
	for path := range paths {
		if isGlogPath(path) {
			glogs = append(glogs, path)
		}
	}
	return glogs
}

func keys(set map[string]bool) []string {
	out := []string{}
	for key := range set {
		out = append(out, key)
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

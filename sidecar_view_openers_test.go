//go:build !ios_extension && !js

package sdk

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The product files of this package that a Sidecar's screens are built from, parsed.
func testSidecarSources(t *testing.T) (*token.FileSet, map[string]*ast.File) {
	t.Helper()
	fileSet := token.NewFileSet()
	packages, err := parser.ParseDir(fileSet, ".", func(info fs.FileInfo) bool {
		return strings.HasPrefix(info.Name(), "sidecar") && !strings.HasSuffix(info.Name(), "_test.go")
	}, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*ast.File{}
	for _, parsed := range packages {
		for name, file := range parsed.Files {
			files[name] = file
		}
	}
	if len(files) == 0 {
		t.Skip("the package's sources are not here")
	}
	return fileSet, files
}

var (
	testOpenerPattern = regexp.MustCompile(`^newSidecar\w*ViewController$`)
	// a Sidecar's own ctx, as its method or its support's has it. What tells of a failure is in it (sidecarViewFailureKey)
	testOwnerCtxPattern = regexp.MustCompile(`^(self\.ctx|self\.Support\(\)\.ctx\(\)|source\.support\.ctx\(\))$`)
	// openers with no Sidecar behind them, which have no storage to tell of
	testOpenersWithoutASidecar = map[string]string{
		"sidecar_shell_keep_js.go": "the extension's shell keep ends with the Api",
	}
)

// Every screen is opened with its Sidecar's ctx, so that a read or a save of it that fails can say that the storage is
// moving. A new opener that takes another ctx fails here.
func TestEveryScreenIsOpenedWithItsSidecarsContext(t *testing.T) {
	fileSet, files := testSidecarSources(t)
	openers := 0
	for name, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			called, ok := call.Fun.(*ast.Ident)
			if !ok || !testOpenerPattern.MatchString(called.Name) || testOpenersWithoutASidecar[name] != "" {
				return true
			}
			text := &strings.Builder{}
			if err := printer.Fprint(text, fileSet, call.Args[0]); err != nil {
				t.Fatal(err)
			}
			openers += 1
			if !testOwnerCtxPattern.MatchString(text.String()) {
				t.Errorf("%s: %s is opened with %s, not with its Sidecar's ctx", fileSet.Position(call.Pos()), called.Name, text)
			}
			return true
		})
	}
	if openers < 50 {
		t.Errorf("%d openers found", openers)
	}
}

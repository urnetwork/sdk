// Isolate the actual catalog reader and generic list operations. A second
// SDK file cannot supply a helper or decode an entry on the reader's behalf.
package sdk

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Keep only the mobile list used by the license API. The other mobile
// collections intentionally reference unrelated SDK types.
func licenseListDeclaration(decl ast.Decl) bool {
	switch d := decl.(type) {
	case *ast.GenDecl:
		if d.Tok == token.IMPORT {
			return true
		}
		if d.Tok == token.TYPE && len(d.Specs) == 1 {
			return d.Specs[0].(*ast.TypeSpec).Name.Name == "exportedList"
		}
	case *ast.FuncDecl:
		if d.Recv == nil {
			return d.Name.Name == "newExportedList"
		}
		for node := range ast.Preorder(d.Recv) {
			if id, ok := node.(*ast.Ident); ok && id.Name == "exportedList" {
				return true
			}
		}
	}
	return false
}

// Resolve all calls inside this unit, including function values and methods.
// Keep the standard-library imports explicit even for renamed imports.
func checkLicenseReader(reader, lists []byte, imports types.Importer) error {
	files := token.NewFileSet()
	source, err := parser.ParseFile(files, "license.go", reader, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	mobile, err := parser.ParseFile(files, "exported_list.go", lists, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	var declarations []ast.Decl
	for _, decl := range mobile.Decls {
		if licenseListDeclaration(decl) {
			declarations = append(declarations, decl)
		}
	}
	mobile.Decls = declarations
	unit := []*ast.File{source, mobile}
	for _, file := range unit {
		for _, spec := range file.Imports {
			switch spec.Path.Value {
			case `"bytes"`, `"compress/gzip"`, `"embed"`, `"encoding/json"`, `"io"`, `"reflect"`, `"slices"`, `"strings"`, `"sync"`, `"time"`:
			default:
				return fmt.Errorf("unexpected license reader import %s", spec.Path.Value)
			}
		}
	}
	// The declarations left out above may be the only ones to use an import of exported_list.go.
	config := types.Config{Importer: imports, DisableUnusedImportCheck: true}
	pkg, err := config.Check("sdk", files, unit, nil)
	if err != nil {
		return err
	}
	for _, name := range []string{"GetLicenses", "loadLicenseFile", "licenseFile", "licenseFileEntry"} {
		if pkg.Scope().Lookup(name) == nil {
			return fmt.Errorf("missing license reader declaration %s", name)
		}
	}
	return nil
}

// A test binary built with -trimpath can have no embedded GOROOT.
// Ask the active toolchain for just the permitted standard library archives.
func licenseReaderImporter(t *testing.T) types.Importer {
	t.Helper()
	paths := []string{"bytes", "compress/gzip", "embed", "encoding/json", "io", "reflect", "slices", "strings", "sync", "time"}
	args := append([]string{"list", "-deps", "-export", "-json=Standard,DepOnly,ImportPath,Export"}, paths...)
	cmd := exec.CommandContext(t.Context(), "go", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	output, err := cmd.Output()
	if err != nil {
		t.Fatalf("list license reader exports: %v\n%s", err, stderr.String())
	}
	exports := make(map[string]string)
	decoder := json.NewDecoder(bytes.NewReader(output))
	for {
		var pkg struct {
			Standard   bool
			DepOnly    bool
			ImportPath string
			Export     string
		}
		if err := decoder.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if !pkg.Standard || pkg.ImportPath == "" || (!pkg.DepOnly && !slices.Contains(paths, pkg.ImportPath)) {
			t.Fatalf("unexpected license reader package %q", pkg.ImportPath)
		}
		// The compiler supplies unsafe directly, without an archive.
		if pkg.ImportPath == "unsafe" && pkg.DepOnly {
			continue
		}
		if pkg.Export == "" || exports[pkg.ImportPath] != "" {
			t.Fatalf("unexpected license reader export for %q", pkg.ImportPath)
		}
		exports[pkg.ImportPath] = pkg.Export
	}
	for _, path := range paths {
		if exports[path] == "" {
			t.Fatalf("missing license reader export for %q", path)
		}
	}
	imports := importer.ForCompiler(token.NewFileSet(), runtime.Compiler, func(path string) (io.ReadCloser, error) {
		name, ok := exports[path]
		if !ok {
			return nil, fmt.Errorf("unexpected license reader package %q", path)
		}
		return os.Open(name)
	})
	if imports == nil {
		t.Fatalf("unsupported export compiler %q", runtime.Compiler)
	}
	return imports
}

// Type-check the two untagged sources independently of the rest of the SDK.
func licenseReaderUnit(t *testing.T) ([]byte, []byte, types.Importer) {
	t.Helper()
	reader, err := os.ReadFile("license.go")
	if err != nil {
		t.Fatal(err)
	}
	lists, err := os.ReadFile("exported_list.go")
	if err != nil {
		t.Fatal(err)
	}
	imports := licenseReaderImporter(t)
	if err := checkLicenseReader(reader, lists, imports); err != nil {
		t.Fatal(err)
	}
	// A method outside this unit could intercept json.Unmarshal implicitly.
	if reflect.TypeFor[*licenseFile]().NumMethod() != 0 || reflect.TypeFor[*licenseFileEntry]().NumMethod() != 0 {
		t.Fatal("wire catalog types must remain plain data")
	}
	return reader, lists, imports
}

// Disguising the parser behind a sibling function, even one called only
// while adding an entry to the mobile list, must break the isolated build.
func TestLicenseReaderIsolation(t *testing.T) {
	reader, lists, imports := licenseReaderUnit(t)
	alias := bytes.Replace(reader, []byte(`"encoding/json"`), []byte(`json "gopkg.in/yaml.v3"`), 1)
	if err := checkLicenseReader(alias, lists, imports); err == nil || !strings.Contains(err.Error(), "unexpected license reader import") {
		t.Fatalf("aliased YAML reader: %v", err)
	}
	indirect := bytes.Replace(reader, []byte("json.Unmarshal(data, &f)"), []byte("readNotices(data, &f)"), 1)
	if err := checkLicenseReader(indirect, lists, imports); err == nil || !strings.Contains(err.Error(), "undefined: readNotices") {
		t.Fatalf("indirect catalog reader: %v", err)
	}
	indirect = bytes.Replace(lists, []byte("append(self.values, value)"), []byte("readNotices(self.values, value)"), 1)
	if err := checkLicenseReader(reader, indirect, imports); err == nil || !strings.Contains(err.Error(), "undefined: readNotices") {
		t.Fatalf("indirect list helper: %v", err)
	}
}

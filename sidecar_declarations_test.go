//go:build !ios_extension && !js

// Wire parity tests on native and mobile builds read the same source declarations.
package sdk

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"testing"
)

// The top-level declarations of files, by name, each printed without its comments: a type, a constant or variable
// with its value, a function with its body.
func testSidecarDeclarations(t *testing.T, files ...string) map[string]string {
	t.Helper()
	declarations := map[string]string{}
	fileSet := token.NewFileSet()
	printed := func(node any) string {
		out := &bytes.Buffer{}
		if err := printer.Fprint(out, fileSet, node); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, file := range files {
		parsed, err := parser.ParseFile(fileSet, file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range parsed.Decls {
			switch declaration := declaration.(type) {
			case *ast.FuncDecl:
				if declaration.Recv == nil {
					declaration.Doc = nil
					declarations[declaration.Name.Name] = printed(declaration)
				}
			case *ast.GenDecl:
				for _, spec := range declaration.Specs {
					switch spec := spec.(type) {
					case *ast.TypeSpec:
						spec.Doc, spec.Comment = nil, nil
						declarations[spec.Name.Name] = printed(spec)
					case *ast.ValueSpec:
						spec.Doc, spec.Comment = nil, nil
						for _, name := range spec.Names {
							declarations[name.Name] = printed(spec)
						}
					}
				}
			}
		}
	}
	return declarations
}

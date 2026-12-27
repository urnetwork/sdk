// Package bindingscan reads which values the sdk's binding equals cannot tell
// apart, and finds the Android app's state that keeps one (CODESTYLE, SDK).
//
// The equals a binding generates compares the exported fields alone (gomobile's
// Java equals, bindingEqual), so a list, which has none, and a type with no
// exported field equal any other of their type, and a value that holds one is
// blind to it. Android's Compose state (mutableStateOf with its default
// policy) and Kotlin's state flows keep the value they hold when the next one
// is equal to it, so they keep drawing the value before (owner's phone,
// 2026-12-08: the Advanced panel's speed check and chips).
//
// The sdk's binding equality guard (binding_equality_guard_test.go) and
// tools/androidstatescan, which android's build and the nightly run, share it.
// It uses the standard library alone, and reads sources as text: it compiles
// nothing.
package bindingscan

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// The exported struct types of a Go package, read from its sources.
type Types struct {
	// each type's exported fields: the name of each, and the type a pointer
	// field points to when it is a type of the package
	fields map[string][]typeField
	// the types with a Version field
	versioned map[string]bool
	// the list types (exportedList)
	lists map[string]bool
}

type typeField struct {
	name   string
	target string
}

// Reads the exported struct types of the package in the directory, from its
// sources other than tests, under every build constraint.
func ReadTypes(directory string) (*Types, error) {
	types := &Types{
		fields:    map[string][]typeField{},
		versioned: map[string]bool{},
		lists:     map[string]bool{},
	}
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		return nil, err
	}
	fileSet := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gen.Specs {
				typeSpec, ok := spec.(*ast.TypeSpec)
				if !ok || !typeSpec.Name.IsExported() {
					continue
				}
				structType, ok := typeSpec.Type.(*ast.StructType)
				if !ok {
					continue
				}
				name := typeSpec.Name.Name
				fields := []typeField{}
				for _, field := range structType.Fields.List {
					if len(field.Names) == 0 {
						// embedded: a list embeds exportedList
						if index, ok := field.Type.(*ast.IndexExpr); ok {
							if ident, ok := index.X.(*ast.Ident); ok && ident.Name == "exportedList" {
								types.lists[name] = true
							}
						}
						continue
					}
					target := ""
					if star, ok := field.Type.(*ast.StarExpr); ok {
						if ident, ok := star.X.(*ast.Ident); ok {
							target = ident.Name
						}
					}
					for _, fieldName := range field.Names {
						if !fieldName.IsExported() {
							continue
						}
						if fieldName.Name == "Version" {
							types.versioned[name] = true
						}
						fields = append(fields, typeField{name: fieldName.Name, target: target})
					}
				}
				// a type declared under two build tags keeps the declaration
				// with more fields
				if existing, ok := types.fields[name]; !ok || len(existing) < len(fields) {
					types.fields[name] = fields
				}
			}
		}
	}
	return types, nil
}

// The names of the types, in order.
func (self *Types) Names() []string {
	return slices.Sorted(maps.Keys(self.fields))
}

// Whether the type has a Version field.
func (self *Types) Versioned(name string) bool {
	return self.versioned[name]
}

// The path to a list the type holds, through its exported fields, its own
// name when it is one; "" for none.
func (self *Types) ListPath(name string) string {
	return self.listPath(name, map[string]bool{})
}

func (self *Types) listPath(name string, seen map[string]bool) string {
	if self.lists[name] {
		return name
	}
	if seen[name] {
		return ""
	}
	seen[name] = true
	for _, field := range self.fields[name] {
		if field.target == "" {
			continue
		}
		if path := self.listPath(field.target, seen); path != "" {
			return field.name + " " + path
		}
	}
	return ""
}

// The path to what the type's generated equals cannot tell apart: a list, or a
// type with no exported field (a view controller, a handle); "" for none, and
// for a name that is no exported struct type of the package. A type with its
// Version tells every change apart.
func (self *Types) BlindPath(name string) string {
	return self.blindPath(name, map[string]bool{})
}

func (self *Types) blindPath(name string, seen map[string]bool) string {
	fields, ok := self.fields[name]
	if !ok || self.versioned[name] {
		return ""
	}
	if self.lists[name] {
		return name + " (a list)"
	}
	if len(fields) == 0 {
		return name + " (no exported field)"
	}
	if seen[name] {
		return ""
	}
	seen[name] = true
	for _, field := range fields {
		if field.target == "" {
			continue
		}
		if path := self.blindPath(field.target, seen); path != "" {
			return name + "." + field.name + " " + path
		}
	}
	return ""
}

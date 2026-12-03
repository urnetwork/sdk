// Keeps every type the generated bindings spell exported. gobind leaves out a
// function or an interface method that uses an unexported type, but not a
// struct's method or field or a package variable: there it decides only by the
// package the type belongs to (x/mobile bind, Generator.isSupported and
// isCallable). The generated code then names a Go selector, a Java class and an
// Objective-C protocol that do not exist, and none of the three compile.
// gobind does not compile what it writes, so only the app bindings' builds
// would see it.
package main

import (
	"fmt"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The named type gobind spells for a value of this type, nil if it spells none:
// an interface, or a pointer to any named type.
func testingSpelledNamedType(candidateType types.Type) *types.Named {
	switch candidateType := types.Unalias(candidateType).(type) {
	case *types.Pointer:
		if named, ok := types.Unalias(candidateType.Elem()).(*types.Named); ok {
			return named
		}
	case *types.Named:
		switch candidateType.Underlying().(type) {
		case *types.Interface, *types.Pointer:
			return candidateType
		}
	}
	return nil
}

// Whether gobind binds a value of this type, as Generator.isSupported decides
// it. A declaration with a value it does not bind is left out whole, so the
// declaration's other types are not spelled either.
func testingIsBoundType(candidateType types.Type, boundPackage *types.Package) bool {
	if types.Identical(candidateType, types.Universe.Lookup("error").Type()) {
		return true
	}
	if named := testingSpelledNamedType(candidateType); named != nil {
		return named.Obj().Pkg() == boundPackage
	}
	switch candidateType := types.Unalias(candidateType).(type) {
	case *types.Basic:
		switch candidateType.Kind() {
		case types.Uint, types.Uint16, types.Uint32, types.Uint64, types.Uintptr,
			types.Complex64, types.Complex128, types.UnsafePointer:
			return false
		}
		return true
	case *types.Slice:
		element, ok := types.Unalias(candidateType.Elem()).(*types.Basic)
		return ok && element.Kind() == types.Uint8
	}
	return false
}

// The device's hotspot proxy hooks (DeviceLocal.SetHotspotProxy and
// RemoveHotspotProxy) took an unexported interface, so neither the android nor
// the apple binding compiled.
func TestMobileApiNamesNoUnexportedType(t *testing.T) {
	views := []struct {
		goos string
		tags string
	}{
		{goos: "android", tags: "sdk_mobile_bind"},
		// build_apple's macos targets select the same files as ios
		{goos: "ios", tags: "sdk_mobile_bind"},
		{goos: "ios", tags: "sdk_mobile_bind,ios_extension"},
	}
	violationLines := map[string]bool{}
	for _, view := range views {
		sdkPackage := testingLoadMobileView(t, view.goos, view.tags)
		declarationCount := 0
		check := func(object types.Object, name string, declaredTypes ...types.Type) {
			for _, declaredType := range declaredTypes {
				if !testingIsBoundType(declaredType, sdkPackage.Types) {
					return
				}
			}
			declarationCount += 1
			for _, declaredType := range declaredTypes {
				named := testingSpelledNamedType(declaredType)
				if named == nil || named.Obj().Exported() || named.Obj().Pkg() != sdkPackage.Types {
					continue
				}
				position := sdkPackage.Fset.Position(object.Pos())
				violationLines[fmt.Sprintf("%s:%d: %s uses the unexported type %s, which the generated code cannot name",
					filepath.Base(position.Filename), position.Line, name, named.Obj().Name())] = true
			}
		}

		scope := sdkPackage.Types.Scope()
		for _, name := range scope.Names() {
			object := scope.Lookup(name)
			if !object.Exported() {
				continue
			}
			if variable, ok := object.(*types.Var); ok {
				check(variable, name, variable.Type())
				continue
			}
			typeName, ok := object.(*types.TypeName)
			if !ok {
				continue
			}
			named, ok := typeName.Type().(*types.Named)
			if !ok {
				continue
			}
			structType, ok := named.Underlying().(*types.Struct)
			if !ok {
				continue
			}
			for index := 0; index < structType.NumFields(); index++ {
				if field := structType.Field(index); field.Exported() {
					check(field, name+"."+field.Name(), field.Type())
				}
			}
			methodSet := types.NewMethodSet(types.NewPointer(named))
			for index := 0; index < methodSet.Len(); index++ {
				method := methodSet.At(index).Obj()
				if !method.Exported() {
					continue
				}
				signature := method.Type().(*types.Signature)
				declaredTypes := []types.Type{}
				for _, tuple := range []*types.Tuple{signature.Params(), signature.Results()} {
					for variableIndex := 0; variableIndex < tuple.Len(); variableIndex++ {
						declaredTypes = append(declaredTypes, tuple.At(variableIndex).Type())
					}
				}
				check(method, name+"."+method.Name(), declaredTypes...)
			}
		}
		// the sdk binds thousands; none means the check lost its subject
		if declarationCount == 0 {
			t.Fatalf("the %s %s view binds no struct methods or fields", view.goos, view.tags)
		}
	}
	if 0 < len(violationLines) {
		lines := slices.Sorted(maps.Keys(violationLines))
		t.Errorf("%d mobile api declarations do not compile as bindings:\n%s", len(lines), strings.Join(lines, "\n"))
	}
}

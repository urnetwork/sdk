// QD-2246. The VPN's private net/rpc arguments need exported fields for
// gob. Only the two connect identifiers are absent from the Java class.
package main

import (
	"errors"
	"go/ast"
	"path/filepath"
	"strings"
)

// As elsewhere in the scanner, use the Go package and generated class.
var mobileHarnessRouteClass = filepath.Join("sdk", "DeviceHarnessRouteArgs.java")

// Bind the two identifier restrictions to the marked SDK declaration
// selected for Android. A fixture without the type cannot justify either
// omission. Other RPC types and ordinary field annotations are unchanged.
func addHarnessRouteRestrictions(setters mobileFieldSetters, pkg mobileSourcePackage) error {
	source, ok := pkg.types["DeviceHarnessRouteArgs"]
	if !ok {
		return nil
	}
	if pkg.name != "sdk" || !source.goOnly || !mobileHarnessRouteFields(source) {
		return errors.New("expected the marked Go-only DeviceHarnessRouteArgs RPC declaration")
	}
	if setters[mobileHarnessRouteClass] == nil {
		setters[mobileHarnessRouteClass] = map[string]string{}
	}
	for _, name := range []string{"NetworkId", "TargetSidecarId"} {
		setters[mobileHarnessRouteClass]["set"+name] = "sdk.DeviceHarnessRouteArgs." + name
	}
	return nil
}

// Check both the field shapes and the import behind the qualifier.
// An unrelated package named connect cannot supply these identifiers.
func mobileHarnessRouteFields(source mobileSourceType) bool {
	body, ok := source.definition.(*ast.StructType)
	if !ok || len(body.Fields.List) != 3 {
		return false
	}
	const path = "github.com/urnetwork/connect"
	packages := map[string]mobileSourcePackage{path: {name: "connect"}}
	for index, name := range []string{"NetworkId", "TargetSidecarId", "Role"} {
		field := body.Fields.List[index]
		if len(field.Names) != 1 || field.Names[0].Name != name {
			return false
		}
		if name == "Role" {
			role, ok := field.Type.(*ast.Ident)
			return ok && role.Name == "string"
		}
		selector, ok := field.Type.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Id" {
			return false
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if !ok || boundMobileImport(qualifier.Name, source.imports, packages) != path {
			return false
		}
	}
	return false
}

// The generated-only command has no SDK checkout. Its evidence is the
// complete gobind field diagnostic in the exact class. The source check
// additionally requires both restrictions from the reviewed declaration.
func mobileHarnessRouteOmission(classPath string, line string, setters mobileFieldSetters) bool {
	if classPath != mobileHarnessRouteClass {
		return false
	}
	switch strings.TrimSpace(line) {
	case "// skipped field DeviceHarnessRouteArgs.NetworkId with unsupported type: github.com/urnetwork/connect.Id",
		"// skipped field DeviceHarnessRouteArgs.TargetSidecarId with unsupported type: github.com/urnetwork/connect.Id":
		fields := setters[classPath]
		return setters == nil || fields["setNetworkId"] == "sdk.DeviceHarnessRouteArgs.NetworkId" &&
			fields["setTargetSidecarId"] == "sdk.DeviceHarnessRouteArgs.TargetSidecarId"
	}
	return false
}

// An identifier accessor is a binding change even if the same file still
// contains the generator's omission comment.
func mobileHarnessRouteAccessor(classPath string, getter string, setter string) bool {
	return classPath == mobileHarnessRouteClass &&
		(getter == "getNetworkId" || getter == "getTargetSidecarId" || setter == "setNetworkId" || setter == "setTargetSidecarId")
}

// Keeps the Objective-C selectors gobind writes for the mobile api in step.
// gobind spells a method's selector from its Go parameter names: every
// parameter after the first is a key of the selector (x/mobile bind,
// ObjcGen.funcSummary and funcSummary.asSignature). A parameter with no name,
// a name that starts with '_' or a name of the form p<N> is renamed p<its
// position> (basicParamName). gobind declares a struct's class to conform to
// the protocol of each bound interface the struct's pointer implements, so the
// class's selector for a method must be the protocol's: with any other, clang
// stops the Apple binding's build ("method ... in protocol ... not
// implemented", -Werror,-Wprotocol). gobind does not compile what it writes,
// so only the Apple build would see it. Java names parameters too, but a Java
// method's parameter names are not part of what it overrides.
package main

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/packages"
)

// The package views gomobile binds. build_apple's macos targets select the
// same files as ios. hotspot is bound into the Android library and into the
// iOS packet tunnel extension's.
var testingObjcSelectorViews = []struct {
	goos    string
	tags    string
	apple   bool
	hotspot bool
}{
	{goos: "android", tags: "sdk_mobile_bind", apple: false, hotspot: true},
	{goos: "ios", tags: "sdk_mobile_bind", apple: true, hotspot: false},
	{goos: "ios", tags: "sdk_mobile_bind,ios_extension", apple: true, hotspot: true},
}

// Loads hotspot in place of the sdk. hotspot imports the sdk, so its load
// type-checks both.
var testingHotspotViews = mobileViewPackageLoader{
	loadPackages: func(config *packages.Config, _ ...string) ([]*packages.Package, error) {
		return packages.Load(config, "github.com/urnetwork/sdk/v2026/hotspot")
	},
}

type testingBoundView struct {
	fset     *token.FileSet
	packages []*types.Package
}

// The packages one view binds: the sdk, and hotspot when the view binds it.
func testingLoadBoundView(t *testing.T, goos string, tags string, hotspot bool) testingBoundView {
	t.Helper()
	if !hotspot {
		sdkPackage := testingLoadMobileView(t, goos, tags)
		return testingBoundView{fset: sdkPackage.Fset, packages: []*types.Package{sdkPackage.Types}}
	}
	hotspotPackage, err := testingHotspotViews.load(testingMobileViewConfig(goos, tags))
	if err != nil {
		t.Fatalf("load the %s %s hotspot view: %v", goos, tags, err)
	}
	sdkPackage := hotspotPackage.Imports["github.com/urnetwork/sdk/v2026"]
	if sdkPackage == nil || sdkPackage.Types == nil {
		t.Fatalf("the %s %s hotspot view does not import the sdk", goos, tags)
	}
	return testingBoundView{fset: hotspotPackage.Fset, packages: []*types.Package{sdkPackage.Types, hotspotPackage.Types}}
}

// Whether gobind binds a signature: it binds every parameter and result type
// (Generator.isSigSupported, which accepts a named type from any bound
// package). gobind leaves a method it does not bind out of a struct's class
// and out of an interface's protocol.
func testingIsBoundSignature(signature *types.Signature, boundPackages []*types.Package) bool {
	isBound := func(candidateType types.Type) bool {
		for _, boundPackage := range boundPackages {
			if testingIsBoundType(candidateType, boundPackage) {
				return true
			}
		}
		return false
	}
	for _, tuple := range []*types.Tuple{signature.Params(), signature.Results()} {
		for index := 0; index < tuple.Len(); index += 1 {
			if !isBound(tuple.At(index).Type()) {
				return false
			}
		}
	}
	return true
}

var testingGobindPositionalName = regexp.MustCompile(`^p[0-9]*$`)

// The name gobind gives a parameter, and whether it is the parameter's own
// (basicParamName).
func testingGobindParamName(params *types.Tuple, position int) (string, bool) {
	name := params.At(position).Name()
	if name == "" || name[0] == '_' || testingGobindPositionalName.MatchString(name) {
		return fmt.Sprintf("p%d", position), false
	}
	return name, true
}

// The Objective-C selector gobind writes for a method, with the Go method name
// as its first part (ObjcGen.funcSummary and funcSummary.asSignature; the
// reserved-word suffix objcNameReplacer adds changes no comparison). A result
// is a key too when gobind passes it out by pointer: an error, and the value of
// a (value, error) pair whose value can't be nil.
func testingGobindObjcSelector(method *types.Func) string {
	signature := method.Type().(*types.Signature)
	var selector strings.Builder
	selector.WriteString(method.Name())
	parts := 0
	addPart := func(key string) {
		if 0 < parts {
			selector.WriteString(key)
		}
		selector.WriteString(":")
		parts += 1
	}
	params := signature.Params()
	for position := 0; position < params.Len(); position += 1 {
		name, _ := testingGobindParamName(params, position)
		addPart(name)
	}
	errorType := types.Universe.Lookup("error").Type()
	results := signature.Results()
	switch results.Len() {
	case 1:
		if types.Identical(results.At(0).Type(), errorType) {
			addPart("error")
		}
	case 2:
		valueType := types.Unalias(results.At(0).Type())
		nullable := types.AssignableTo(types.Typ[types.UntypedNil], valueType) || valueType.String() == "string"
		if !nullable {
			name := results.At(0).Name()
			if name == "" || testingGobindPositionalName.MatchString(name) {
				name = "ret0_"
			}
			addPart(name)
		}
		addPart("error")
	}
	return selector.String()
}

// The exported struct and interface types of a bound package.
func testingBoundStructsAndInterfaces(boundPackage *types.Package) (structs []*types.TypeName, interfaces []*types.TypeName) {
	scope := boundPackage.Scope()
	for _, name := range scope.Names() {
		typeName, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || !typeName.Exported() {
			continue
		}
		named, ok := typeName.Type().(*types.Named)
		if !ok {
			continue
		}
		switch named.Underlying().(type) {
		case *types.Struct:
			structs = append(structs, typeName)
		case *types.Interface:
			interfaces = append(interfaces, typeName)
		}
	}
	return
}

// The methods gobind binds on a struct's class: the exported methods of the
// struct's pointer (exportedMethodSet) that it binds.
func testingBoundStructMethods(typeName *types.TypeName, boundPackages []*types.Package) []*types.Func {
	var methods []*types.Func
	methodSet := types.NewMethodSet(types.NewPointer(typeName.Type()))
	for index := 0; index < methodSet.Len(); index += 1 {
		method, ok := methodSet.At(index).Obj().(*types.Func)
		if !ok || !method.Exported() {
			continue
		}
		if testingIsBoundSignature(method.Type().(*types.Signature), boundPackages) {
			methods = append(methods, method)
		}
	}
	return methods
}

// The methods gobind binds on an interface's protocol.
func testingBoundInterfaceMethods(typeName *types.TypeName, boundPackages []*types.Package) []*types.Func {
	var methods []*types.Func
	underlying := typeName.Type().Underlying().(*types.Interface)
	for index := 0; index < underlying.NumMethods(); index += 1 {
		method := underlying.Method(index)
		if !method.Exported() {
			continue
		}
		if testingIsBoundSignature(method.Type().(*types.Signature), boundPackages) {
			methods = append(methods, method)
		}
	}
	return methods
}

func testingObjcSelectorLocation(fset *token.FileSet, method *types.Func) string {
	position := fset.Position(method.Pos())
	return fmt.Sprintf("%s:%d: ", filepath.Base(position.Filename), position.Line)
}

// sdk interface methods whose unnamed parameters spell a selector an app's
// class implements. Naming them renames that selector, so the app changes in
// the same release.
var testingUnnamedParamsAnAppImplements = map[string]string{
	"SessionSignOutCallback.Result": "the apple app's ServerCleanupCallback implements result(_:p1:)",
}

// A bound method with two or more parameters names every one of them. gobind
// renames a parameter with no name, a '_' name or a p<N> name to p<position>.
// The selector then no longer says what the parameter is, and it differs from
// the selector of the same method spelled with names: a struct that blanks a
// parameter its protocol names, or names one its protocol leaves blank, does
// not implement the protocol. sdk 0442345d blanked both parameters of
// DeviceLocalRpc.OfflineChanged, which implements OfflineChangeListener: its
// selector became offlineChanged:p1:, the protocol's is
// offlineChanged:vpnInterfaceWhileOffline:, and the iOS binding of sdk main
// stopped building.
func TestMobileApiMethodsNameEveryParameter(t *testing.T) {
	violationLines := map[string]bool{}
	excepted := map[string]bool{}
	for _, view := range testingObjcSelectorViews {
		boundView := testingLoadBoundView(t, view.goos, view.tags, view.hotspot)
		check := func(owner *types.TypeName, method *types.Func) {
			params := method.Type().(*types.Signature).Params()
			if params.Len() < 2 {
				return
			}
			var renamed []string
			for position := 0; position < params.Len(); position += 1 {
				if name, own := testingGobindParamName(params, position); !own {
					renamed = append(renamed, fmt.Sprintf("%q at %d becomes %s", params.At(position).Name(), position, name))
				}
			}
			if len(renamed) == 0 {
				return
			}
			key := owner.Name() + "." + method.Name()
			if _, ok := testingUnnamedParamsAnAppImplements[key]; ok && owner.Pkg().Path() == "github.com/urnetwork/sdk/v2026" {
				excepted[key] = true
				return
			}
			violationLines[fmt.Sprintf("%s%s.%s: %s; selector %s",
				testingObjcSelectorLocation(boundView.fset, method), owner.Pkg().Name(), key,
				strings.Join(renamed, ", "), testingGobindObjcSelector(method))] = true
		}
		for _, boundPackage := range boundView.packages {
			structs, interfaces := testingBoundStructsAndInterfaces(boundPackage)
			for _, typeName := range structs {
				for _, method := range testingBoundStructMethods(typeName, boundView.packages) {
					check(typeName, method)
				}
			}
			for _, typeName := range interfaces {
				for _, method := range testingBoundInterfaceMethods(typeName, boundView.packages) {
					check(typeName, method)
				}
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(testingUnnamedParamsAnAppImplements)) {
		if !excepted[key] {
			t.Errorf("%s has no unnamed parameter now (%s): remove it from testingUnnamedParamsAnAppImplements",
				key, testingUnnamedParamsAnAppImplements[key])
		}
	}
	if 0 < len(violationLines) {
		lines := slices.Sorted(maps.Keys(violationLines))
		t.Errorf("%d bound methods with two or more parameters leave a parameter for gobind to name; name every parameter:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
}

// A struct's class has the selector of every protocol method it is declared to
// implement. gobind declares the class to conform to each bound interface the
// struct's pointer implements, from the struct's own package or one it
// imports (ObjcGen.genStructH), and declares the class's methods with the
// struct's own parameter names.
func TestMobileApiClassesHaveTheirProtocolsSelectors(t *testing.T) {
	violationLines := map[string]bool{}
	for _, view := range testingObjcSelectorViews {
		if !view.apple {
			continue
		}
		boundView := testingLoadBoundView(t, view.goos, view.tags, view.hotspot)
		for _, structPackage := range boundView.packages {
			structs, _ := testingBoundStructsAndInterfaces(structPackage)
			for _, interfacePackage := range boundView.packages {
				if interfacePackage != structPackage && !slices.Contains(structPackage.Imports(), interfacePackage) {
					continue
				}
				_, interfaces := testingBoundStructsAndInterfaces(interfacePackage)
				for _, structName := range structs {
					pointer := types.NewPointer(structName.Type())
					methodSet := types.NewMethodSet(pointer)
					for _, interfaceName := range interfaces {
						if !types.AssignableTo(pointer, interfaceName.Type()) {
							continue
						}
						for _, protocolMethod := range testingBoundInterfaceMethods(interfaceName, boundView.packages) {
							selection := methodSet.Lookup(protocolMethod.Pkg(), protocolMethod.Name())
							if selection == nil {
								t.Fatalf("%s implements %s without %s", structName.Name(), interfaceName.Name(), protocolMethod.Name())
							}
							classMethod := selection.Obj().(*types.Func)
							classSelector := testingGobindObjcSelector(classMethod)
							protocolSelector := testingGobindObjcSelector(protocolMethod)
							if classSelector != protocolSelector {
								violationLines[fmt.Sprintf("%s%s.%s.%s is %s; protocol %s.%s has %s",
									testingObjcSelectorLocation(boundView.fset, classMethod),
									structPackage.Name(), structName.Name(), classMethod.Name(), classSelector,
									interfacePackage.Name(), interfaceName.Name(), protocolSelector)] = true
							}
						}
					}
				}
			}
		}
	}
	if 0 < len(violationLines) {
		lines := slices.Sorted(maps.Keys(violationLines))
		t.Errorf("%d struct methods have a selector other than their protocol's; name their parameters as the protocol does:\n%s",
			len(lines), strings.Join(lines, "\n"))
	}
}

//go:build !ios_extension && !js

package sdk

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The package-level expressions that are compiled when a process starts, by directory: none in the package the apps link
// but the hotspot's, which only the desktop apps do, and none that a new one should join. A new one is a lazyRegexp, or a
// sync.OnceValue where its expression is computed.
var testRegexpsAtStart = map[string][]string{
	".":        {},
	"hotspot":  {},
	"licenses": {"bsdRe", "copyrightRe", "gplNoticeRe", "gradleDepRe", "licenseFileRe", "mitRe", "nonWordRe", "sidecarUnicodeLicenses"},
}

// The package-level values that compile an expression in a function, or one the source does not spell out, each by its first use.
var testRegexpsComputed = map[string]func() error{
	"apiAdminRoutePatterns":                func() error { apiAdminRoutePatterns(); return nil },
	"exitDiagnosticsMeasurePattern":        func() error { exitDiagnosticsMeasurePattern(); return nil },
	"exitDiagnosticsReasonPatternsOnce":    func() error { exitDiagnosticsReasonPatternsOnce(); return nil },
	"logEmailPattern":                      func() error { logEmailPattern(); return nil },
	"metricKitOtherExitCountKeyPattern":    func() error { metricKitOtherExitCountKeyPattern(); return nil },
	"networkAcquisitionHostLabelPattern":   func() error { networkAcquisitionHostLabelPattern(); return nil },
	"networkAcquisitionHostPattern":        func() error { networkAcquisitionHostPattern(); return nil },
	"networkAcquisitionPathSegmentPattern": func() error { networkAcquisitionPathSegmentPattern(); return nil },
	"networkAcquisitionUuidPattern":        func() error { networkAcquisitionUuidPattern(); return nil },
	"networkAcquisitionValuePattern":       func() error { networkAcquisitionValuePattern(); return nil },
	"planAccountGuestNamePattern":          func() error { planAccountGuestNamePattern(); return nil },
	"redactAddrBytesPattern":               func() error { redactAddrBytesPattern(); return nil },
	"redactIPv4Pattern":                    func() error { redactIPv4Pattern(); return nil },
	"redactIPv6Pattern":                    func() error { redactIPv6Pattern(); return nil },
	"redactUUIDPattern":                    func() error { redactUUIDPattern(); return nil },
	"signInRefusalCodePattern":             func() error { signInRefusalCodePattern(); return nil },
	"signInRefusalStatusPattern":           func() error { signInRefusalStatusPattern(); return nil },
	"snHexRe":                              func() error { snHexRe(); return nil },
	"subscriptionStoreAppleRe":             func() error { subscriptionStoreAppleRe(); return nil },
	"subscriptionStoreCryptoRe":            func() error { subscriptionStoreCryptoRe(); return nil },
	"subscriptionStoreGoogleRe":            func() error { subscriptionStoreGoogleRe(); return nil },
	"subscriptionStoreStripeRe":            func() error { subscriptionStoreStripeRe(); return nil },
	"userAuthEmailPattern":                 func() error { userAuthEmailPattern(); return nil },
}

// Every expression the package compiles at first use does compile, those of other platforms' files too: a broken one
// fails here, not in front of a person.
func TestLazyRegexpsCompile(t *testing.T) {
	source := testReadRegexpSource(t, ".")
	expressions, unread := source.lazyExpressions()
	for _, name := range unread {
		t.Errorf("%s: write its expression as strings and constants of its file, so that this test can read it", name)
	}
	if len(expressions) == 0 {
		t.Fatal("no lazyRegexp found")
	}
	for name, expression := range expressions {
		if _, err := regexp.Compile(expression); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if found, named := source.computed(), slices.Sorted(maps.Keys(testRegexpsComputed)); !slices.Equal(found, named) {
		t.Errorf("computed expressions %q, and this test builds %q", found, named)
	}
	for name, build := range testRegexpsComputed {
		if err := build(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// No package compiles an expression at start but those named above, and each of those still does.
func TestRegexpsCompileAtFirstUse(t *testing.T) {
	directories := []string{"."}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		// a directory of a module of its own is not this one's
		if _, err := os.Stat(filepath.Join(entry.Name(), "go.mod")); entry.IsDir() && err != nil {
			directories = append(directories, entry.Name())
		}
	}
	for _, directory := range directories {
		found := testReadRegexpSource(t, directory).atStart()
		for _, name := range found {
			if !slices.Contains(testRegexpsAtStart[directory], name) {
				t.Errorf("%s: %s compiles an expression at start; use a lazyRegexp", directory, name)
			}
		}
		for _, name := range testRegexpsAtStart[directory] {
			if !slices.Contains(found, name) {
				t.Errorf("%s: %s no longer compiles at start; take it off the list", directory, name)
			}
		}
	}
}

// What the two tests above rely on, on sources of each form.
func TestRegexpSourceForms(t *testing.T) {
	source := testParseRegexpSource(t, map[string][]byte{
		"a.go": []byte(`package a
const part = "[a-z]"
var direct = regexp.MustCompile("a")
var (
	invoked = func() *regexp.Regexp { return regexp.MustCompile("b") }()
	listed  = []*regexp.Regexp{regexp.MustCompile("c")}
	once    = sync.OnceValue(func() *regexp.Regexp { return regexp.MustCompile("d") })
	spelled = &lazyRegexp{expression: "^" + (part) + ` + "`+$`" + `}
	broken  = &lazyRegexp{expression: "("}
	hidden  = &lazyRegexp{expression: strings.Repeat("a", 2)}
	several = []*lazyRegexp{{expression: "h"}}
)
func builder() *regexp.Regexp { return regexp.MustCompile("e") }
func (self *kept) method() *regexp.Regexp { return regexp.MustCompile("f") }
`),
		"b.go": []byte(`package a
var called = outer()
var quiet = regexp.QuoteMeta("g")
func outer() any { return builder() }
func init() { outer() }
`),
		"c.go": []byte(`package a
var local = &unrelated{}
`),
	})
	if found := source.atStart(); !slices.Equal(found, []string{"called", "direct", "init", "invoked", "listed"}) {
		t.Errorf("at start %q", found)
	}
	if found := source.computed(); !slices.Equal(found, []string{"once"}) {
		t.Errorf("computed %q", found)
	}
	expressions, unread := source.lazyExpressions()
	if !maps.Equal(expressions, map[string]string{"spelled": "^[a-z]+$", "broken": "("}) {
		t.Errorf("expressions %q", expressions)
	}
	if !slices.Equal(unread, []string{"?", "hidden"}) {
		t.Errorf("unread %q", unread)
	}
}

// Goroutines that meet at an expression's first use all get the one that was compiled, and use it.
func TestLazyRegexpFirstUseIsShared(t *testing.T) {
	const useCount = 32
	pattern := &lazyRegexp{expression: `^a+$`}
	compiled := make([]*regexp.Regexp, useCount)
	matched := make([]bool, useCount)
	start := make(chan struct{})
	var wait sync.WaitGroup
	for i := range useCount {
		wait.Go(func() {
			<-start
			matched[i] = pattern.MatchString("aaa")
			compiled[i] = pattern.get()
		})
	}
	if pattern.compiled != nil {
		t.Fatal("compiled before its first use")
	}
	close(start)
	wait.Wait()
	for i := range useCount {
		if !matched[i] || compiled[i] == nil || compiled[i] != compiled[0] {
			t.Fatalf("use %d: matched %t, expression %p, want %p", i, matched[i], compiled[i], compiled[0])
		}
	}
}

// The parsed files of one package that name an expression, or a function that compiles one.
type testRegexpSource struct {
	files []*ast.File
	// the functions that compile an expression when they are called
	builders map[string]bool
}

// A directory's sources but its tests, for every platform.
func testReadRegexpSource(t *testing.T, directory string) *testRegexpSource {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	contents := map[string][]byte{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		contents[path] = content
	}
	return testParseRegexpSource(t, contents)
}

// Parses the files that name the regexp package or a lazyRegexp, then those that call a function found to compile one,
// until no other is found.
func testParseRegexpSource(t *testing.T, contents map[string][]byte) *testRegexpSource {
	t.Helper()
	source := &testRegexpSource{builders: map[string]bool{}}
	parsed := map[string]bool{}
	names := []string{"regexp.", "lazyRegexp{"}
	for 0 < len(names) {
		for path, content := range contents {
			if parsed[path] || !slices.ContainsFunc(names, func(name string) bool { return bytes.Contains(content, []byte(name)) }) {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, content, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			parsed[path] = true
			source.files = append(source.files, file)
		}
		names = source.addBuilders()
	}
	return source
}

// Adds the functions that compile an expression, themselves or through another, and returns the new ones as calls.
func (self *testRegexpSource) addBuilders() []string {
	calls := []string{}
	for added := true; added; {
		added = false
		for _, file := range self.files {
			for _, declaration := range file.Decls {
				function, ok := declaration.(*ast.FuncDecl)
				if !ok || function.Recv != nil || function.Body == nil || function.Name.Name == "init" ||
					self.builders[function.Name.Name] || !self.compiles(function.Body, false) {
					continue
				}
				self.builders[function.Name.Name] = true
				calls = append(calls, function.Name.Name+"(")
				added = true
			}
		}
	}
	return calls
}

// Whether evaluating node compiles an expression. A function literal counts where it is called at once, and anywhere
// with inside.
func (self *testRegexpSource) compiles(node ast.Node, inside bool) bool {
	called := map[*ast.FuncLit]bool{}
	found := false
	ast.Inspect(node, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return inside || called[node]
		case *ast.CallExpr:
			switch function := ast.Unparen(node.Fun).(type) {
			case *ast.FuncLit:
				called[function] = true
			case *ast.Ident:
				found = found || self.builders[function.Name]
			case *ast.SelectorExpr:
				if name, ok := function.X.(*ast.Ident); ok && name.Name == "regexp" {
					found = found || strings.HasPrefix(strings.TrimPrefix(function.Sel.Name, "Must"), "Compile")
				}
			}
		}
		return !found
	})
	return found
}

// Visits each package-level name of a var or const with its value.
func (self *testRegexpSource) values(visit func(name string, value ast.Expr)) {
	for _, file := range self.files {
		for _, declaration := range file.Decls {
			group, ok := declaration.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range group.Specs {
				if spec, ok := spec.(*ast.ValueSpec); ok {
					for i, value := range spec.Values {
						visit(spec.Names[i].Name, value)
					}
				}
			}
		}
	}
}

// The package-level names whose expressions are compiled when the process starts, and "init" for an init function.
func (self *testRegexpSource) atStart() []string {
	names := []string{}
	self.values(func(name string, value ast.Expr) {
		if self.compiles(value, false) {
			names = append(names, name)
		}
	})
	for _, file := range self.files {
		for _, declaration := range file.Decls {
			if function, ok := declaration.(*ast.FuncDecl); ok && function.Recv == nil && function.Name.Name == "init" &&
				self.compiles(function.Body, false) {
				names = append(names, "init")
			}
		}
	}
	slices.Sort(names)
	return names
}

// The package-level names whose expressions a function compiles later.
func (self *testRegexpSource) computed() []string {
	names := []string{}
	self.values(func(name string, value ast.Expr) {
		if !self.compiles(value, false) && self.compiles(value, true) {
			names = append(names, name)
		}
	})
	slices.Sort(names)
	return names
}

// The expression of each package-level lazyRegexp, and the names of those the source does not spell out. A lazyRegexp
// anywhere else, in a list or a function, is "?" among them.
func (self *testRegexpSource) lazyExpressions() (map[string]string, []string) {
	constants := map[string]ast.Expr{}
	self.values(func(name string, value ast.Expr) { constants[name] = value })
	var spell func(value ast.Expr) (string, bool)
	spell = func(value ast.Expr) (string, bool) {
		switch value := ast.Unparen(value).(type) {
		case *ast.BasicLit:
			text, err := strconv.Unquote(value.Value)
			return text, err == nil
		case *ast.BinaryExpr:
			left, leftOk := spell(value.X)
			right, rightOk := spell(value.Y)
			return left + right, leftOk && rightOk && value.Op == token.ADD
		case *ast.Ident:
			if constant, ok := constants[value.Name]; ok {
				return spell(constant)
			}
		}
		return "", false
	}
	literal := func(node ast.Node) *ast.CompositeLit {
		if composite, ok := node.(*ast.CompositeLit); ok {
			if name, ok := composite.Type.(*ast.Ident); ok && name.Name == "lazyRegexp" {
				return composite
			}
		}
		return nil
	}
	expressions := map[string]string{}
	unread := []string{}
	read := map[*ast.CompositeLit]bool{}
	self.values(func(name string, value ast.Expr) {
		pointer, ok := value.(*ast.UnaryExpr)
		if !ok || literal(pointer.X) == nil {
			return
		}
		composite := literal(pointer.X)
		read[composite] = true
		if len(composite.Elts) == 1 {
			if field, ok := composite.Elts[0].(*ast.KeyValueExpr); ok {
				if expression, ok := spell(field.Value); ok {
					expressions[name] = expression
					return
				}
			}
		}
		unread = append(unread, name)
	})
	for _, file := range self.files {
		ast.Inspect(file, func(node ast.Node) bool {
			composite, ok := node.(*ast.CompositeLit)
			if !ok || composite.Type == nil || read[composite] {
				return true
			}
			ast.Inspect(composite.Type, func(node ast.Node) bool {
				if name, ok := node.(*ast.Ident); ok && name.Name == "lazyRegexp" {
					unread = append(unread, "?")
				}
				return true
			})
			return true
		})
	}
	slices.Sort(unread)
	return expressions, unread
}

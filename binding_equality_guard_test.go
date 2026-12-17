package sdk

// binding_equality_guard_test.go -- no value the apps keep is one their
// binding's equals cannot tell from the one before (CODESTYLE, SDK).
//
// The equals a binding generates compares the exported fields alone (gomobile's
// Java equals, bindingEqual), so a list, which has none, and a type with no
// exported field equal any other of their type, and a value that holds one is
// blind to it. Android's Compose state (mutableStateOf with its default
// policy) and Kotlin's state flows keep the value they hold when the next one
// is equal to it, so they keep drawing the value before (owner's phone,
// 2026-12-08: the Advanced panel's speed check and chips).

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The exported struct types of the package, read from its sources.
type bindingTypes struct {
	// each type's exported fields: the name of each, and the type a pointer
	// field points to when it is a type of the package
	fields map[string][]bindingTypeField
	// the types with a Version field
	versioned map[string]bool
	// the list types (exportedList)
	lists map[string]bool
}

type bindingTypeField struct {
	name   string
	target string
}

func readBindingTypes(t *testing.T, directory string) *bindingTypes {
	t.Helper()
	types := &bindingTypes{
		fields:    map[string][]bindingTypeField{},
		versioned: map[string]bool{},
		lists:     map[string]bool{},
	}
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fileSet := token.NewFileSet()
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, path, nil, 0)
		if err != nil {
			t.Fatal(err)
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
				fields := []bindingTypeField{}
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
						fields = append(fields, bindingTypeField{name: fieldName.Name, target: target})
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
	return types
}

// The path to a list the type holds, through its exported fields, its own
// name when it is one; "" for none.
func (self *bindingTypes) listPath(name string, seen map[string]bool) string {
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
// type with no exported field (a view controller, a handle); "" for none. A
// type with its Version tells every change apart.
func (self *bindingTypes) blindPath(name string, seen map[string]bool) string {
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

// Every snapshot with a list carries its Version, which increases on every
// change (CODESTYLE, SDK). Without it a change of a list alone is the snapshot
// before through the binding's equals.
func TestEverySnapshotWithAListCarriesItsVersion(t *testing.T) {
	types := readBindingTypes(t, ".")
	names := []string{}
	for name := range types.fields {
		if strings.HasSuffix(name, "Snapshot") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) < 10 {
		t.Fatalf("read only %d snapshot types; the scan is broken", len(names))
	}
	withLists := 0
	for _, name := range names {
		path := types.listPath(name, map[string]bool{})
		if path == "" {
			continue
		}
		withLists += 1
		if !types.versioned[name] {
			t.Errorf("%s holds a list (%s) and has no Version", name, path)
		}
	}
	t.Logf("%d snapshot types, %d with a list", len(names), withLists)
}

// The Android app's state that keeps a value only while the next one is not
// equal to it, and holds a value whose equals is blind, allowed because the
// blind part never changes alone there: the source, the type as written, and
// why.
var androidBlindStateAllowed = map[string]string{
	"main/java/com/bringyour/network/ui/blocked_regions/BlockedRegionsViewModel.kt|List<ConnectLocation>": "" +
		"the countries of the locations feed: a location carries exclusions only as the connection's location, " +
		"which the sdk stamps (withExcludedExitLocations), never in a list",
	"main/java/com/bringyour/network/ui/connect/LocationsListViewModel.kt|List<ConnectLocation>": "" +
		"the favorites as the local state keeps them, with no exclusions (storedLocation)",
	"main/java/com/bringyour/network/ui/excluded_exit_locations/ExcludedExitLocationsViewModel.kt|List<ConnectLocation>": "" +
		"the excluded exit locations as the local state keeps them, with no exclusions (storedLocation)",
	"main/java/com/bringyour/network/ui/excluded_exit_locations/ExcludedExitLocationsViewModel.kt|ExcludedExitLocationSearch": "" +
		"the search over the locations feed and the excluded list, whose locations carry no exclusions",
	"main/java/com/bringyour/network/MainApplication.kt|com.bringyour.network.ui.account.SignInClientLimit?": "" +
		"each offer carries its own sequence, so two offers are never equal whatever their api",
	"main/java/com/bringyour/network/ReengageInAppOwner.kt|ReengageWelcomeBack?": "" +
		"set only while none is held, and back to none when the sheet closes, so never replaced by one equal to it",
}

// One Kotlin source of the app.
type androidSource struct {
	path    string
	source  string
	imports map[string]bool
}

// The app's state holders: Compose's mutableStateOf and Kotlin's state flows,
// with the type as written or as its constructor call says.
var androidStateHolder = regexp.MustCompile(`\b(mutableStateOf|MutableStateFlow|StateFlow)\s*(<)?`)

// Each state holder of the app's sources whose value's equals is blind, as
// "path|type: what": the path from the source root.
func androidBlindState(t *testing.T, types *bindingTypes, sourceRoot string) []string {
	t.Helper()
	sources := []*androidSource{}
	sdkImport := regexp.MustCompile(`(?m)^import com\.bringyour\.sdk\.([A-Za-z0-9_]+)\s*$`)
	// block comments, and line comments that are the whole line
	comments := regexp.MustCompile(`(?s:/\*.*?\*/)|(?m:^[ \t]*//[^\n]*)`)
	err := filepath.WalkDir(sourceRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(sourceRoot, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			// the source sets the app builds from; the tests' do not ship
			sourceSet := strings.Split(relative, "/")[0]
			if strings.HasPrefix(sourceSet, "test") || strings.HasPrefix(sourceSet, "androidTest") || sourceSet == "acceptanceShared" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".kt") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		source := &androidSource{path: relative, source: comments.ReplaceAllString(string(content), ""), imports: map[string]bool{}}
		for _, match := range sdkImport.FindAllStringSubmatch(source.source, -1) {
			source.imports[match[1]] = true
		}
		sources = append(sources, source)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// the data classes, whose equals is their properties'
	type dataClass struct {
		source     *androidSource
		properties []string
	}
	dataClasses := map[string]*dataClass{}
	dataClassDecl := regexp.MustCompile(`\bdata class ([A-Za-z0-9_]+)\s*(?:<[^>]*>)?\s*(?:(?:private|internal)\s+)?(?:constructor\s*)?\(`)
	property := regexp.MustCompile(`^(?:@[A-Za-z.]+\s+)*(?:(?:private|internal|override)\s+)*(?:val|var)\s+[A-Za-z0-9_]+\s*:\s*(.+?)\s*(?:=.*)?$`)
	for _, source := range sources {
		for _, match := range dataClassDecl.FindAllStringSubmatchIndex(source.source, -1) {
			name := source.source[match[2]:match[3]]
			properties := []string{}
			for _, parameter := range kotlinSplitTopLevel(kotlinBracketed(source.source, match[1]-1, '(', ')')) {
				if found := property.FindStringSubmatch(strings.TrimSpace(parameter)); found != nil {
					properties = append(properties, found[1])
				}
			}
			dataClasses[name] = &dataClass{source: source, properties: properties}
		}
	}

	identifier := regexp.MustCompile(`(?:com\.bringyour\.sdk\.)?[A-Za-z_][A-Za-z0-9_.]*`)
	var blind func(typeText string, source *androidSource, seen map[string]bool) string
	blind = func(typeText string, source *androidSource, seen map[string]bool) string {
		for _, name := range identifier.FindAllString(typeText, -1) {
			sdkName, fullyNamed := strings.CutPrefix(name, "com.bringyour.sdk.")
			if fullyNamed || source.imports[sdkName] {
				if path := types.blindPath(sdkName, map[string]bool{}); path != "" {
					return path
				}
				continue
			}
			simple := name[strings.LastIndex(name, ".")+1:]
			if data := dataClasses[simple]; data != nil && !seen[simple] {
				seen[simple] = true
				for _, propertyType := range data.properties {
					if path := blind(propertyType, data.source, seen); path != "" {
						return simple + " > " + path
					}
				}
			}
		}
		return ""
	}
	constructorCall := regexp.MustCompile(`^([A-Z][A-Za-z0-9_.]*)\s*\(`)
	findings := []string{}
	for _, source := range sources {
		for _, match := range androidStateHolder.FindAllStringSubmatchIndex(source.source, -1) {
			holder := source.source[match[2]:match[3]]
			typeText := ""
			after := match[1]
			if match[4] >= 0 {
				typeText = kotlinBracketed(source.source, match[4], '<', '>')
				after = match[4] + len(typeText) + 2
			}
			arguments := ""
			if rest := strings.TrimLeft(source.source[after:], " \t"); strings.HasPrefix(rest, "(") {
				arguments = kotlinBracketed(source.source, after+strings.Index(source.source[after:], "("), '(', ')')
			}
			if holder == "mutableStateOf" && strings.Contains(arguments, "Policy()") {
				// a policy of its own decides what a change is
				continue
			}
			if typeText == "" {
				if call := constructorCall.FindStringSubmatch(strings.TrimSpace(arguments)); call != nil {
					typeText = call[1]
				}
			}
			if typeText == "" {
				continue
			}
			if path := blind(typeText, source, map[string]bool{}); path != "" {
				findings = append(findings, source.path+"|"+typeText+": "+holder+", "+path)
			}
		}
	}
	return findings
}

// The text between the bracket at open and the one that closes it.
func kotlinBracketed(source string, open int, opening byte, closing byte) string {
	depth := 0
	for i := open; i < len(source); i += 1 {
		switch source[i] {
		case opening:
			depth += 1
		case closing:
			depth -= 1
			if depth == 0 {
				return source[open+1 : i]
			}
		}
	}
	return ""
}

// Splits at the commas outside every bracket.
func kotlinSplitTopLevel(text string) []string {
	parts := []string{}
	depth := 0
	start := 0
	for i := 0; i < len(text); i += 1 {
		switch text[i] {
		case '(', '<', '[', '{':
			depth += 1
		case ')', '>', ']', '}':
			depth -= 1
		case ',':
			if depth == 0 {
				parts = append(parts, text[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, text[start:])
}

// The Android app keeps no value in state that keeps the value before an
// equal one, when the value's equals is blind: a list, a type with no exported
// field, or a value that holds one, unless the type has its Version. Each such
// holder takes a policy of its own (referentialEqualityPolicy) or a value of
// the app's that compares what it shows. Runs where the android checkout is
// beside the sdk, as in the nightly's build home.
func TestAndroidKeepsNoValueItsBindingCannotTellApart(t *testing.T) {
	sourceRoot := filepath.Join("..", "android", "app", "app", "src")
	if _, err := os.Stat(sourceRoot); err != nil {
		t.Skipf("no android checkout beside the sdk (%s)", sourceRoot)
	}
	findings := androidBlindState(t, readBindingTypes(t, "."), sourceRoot)
	allowedSeen := map[string]bool{}
	for _, finding := range findings {
		key, _, _ := strings.Cut(finding, ": ")
		if _, ok := androidBlindStateAllowed[key]; ok {
			allowedSeen[key] = true
			continue
		}
		t.Errorf("android holds a value its binding's equals cannot tell apart: %s", finding)
	}
	for key, why := range androidBlindStateAllowed {
		if !allowedSeen[key] {
			t.Errorf("androidBlindStateAllowed has %s (%s), which no state holds any more", key, why)
		}
	}
	t.Logf("%d holders found, %d allowed", len(findings), len(allowedSeen))
}

// The scan finds what a fixture plants: an sdk list and a snapshot without its
// version in state, directly and through a data class, and passes a holder
// with a policy of its own and a snapshot with its version.
func TestTheAndroidStateScanFindsWhatAFixturePlants(t *testing.T) {
	sourceRoot := t.TempDir()
	directory := filepath.Join(sourceRoot, "main", "java", "fixture")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	source := `package fixture

import com.bringyour.sdk.AdvancedSpeedRowList
import com.bringyour.sdk.AdvancedSettingsSnapshot
import com.bringyour.sdk.ConnectGrid

data class Rows(val rows: AdvancedSpeedRowList?, val count: Int)

class Holder {
    val listed = MutableStateFlow<AdvancedSpeedRowList?>(null)
    var wrapped by mutableStateOf(Rows(null, 0))
    var grid by mutableStateOf<ConnectGrid?>(null, referentialEqualityPolicy())
    var snapshot by mutableStateOf<AdvancedSettingsSnapshot?>(null)
    // var commented by mutableStateOf<AdvancedSpeedRowList?>(null)
}
`
	if err := os.WriteFile(filepath.Join(directory, "Holder.kt"), []byte(source), 0o644); err != nil {
		t.Fatal(err)
	}
	findings := androidBlindState(t, readBindingTypes(t, "."), sourceRoot)
	keys := []string{}
	for _, finding := range findings {
		key, _, _ := strings.Cut(finding, ": ")
		keys = append(keys, key)
	}
	want := []string{
		"main/java/fixture/Holder.kt|AdvancedSpeedRowList?",
		"main/java/fixture/Holder.kt|Rows",
	}
	if strings.Join(keys, "\n") != strings.Join(want, "\n") {
		t.Fatalf("findings %v, want %v", findings, want)
	}
}

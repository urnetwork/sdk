//go:build sidecar_alone

package alone

// list_test.go -- sidecar's EVERY-APP.md, the list of everything that a person does in an app (owner decision 1423). One
// test holds the list against the design, the core, the sdk, the apps and the journeys: nothing of them is in no row, and
// nothing in a row is made up. The other fails while a row is proven by nothing in one of the apps.

import (
	"cmp"
	"go/ast"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The output of runs of the journeys (go test -v), a path each between colons: every journey of the list has passed there in
// each app. Without it the tests only say that each row has its journeys.
const resultsEnv = "URNETWORK_ALONE_RESULTS"

// The columns of "The apps' own tests", and each one's repo. ur has none: its journeys are at the real program's terminal.
var listApps = []struct{ column, repo string }{
	{"iPhone, iPad and Mac", "apple"}, {"Android", "android"}, {"Browser", "mmm"}, {"Windows", "windows"}, {"Linux", "linux"},
}

type listRow struct {
	name                                                 string
	design, cases, pages, kinds, settings, journeys, own []string
}

type everyApp struct {
	rows []*listRow
	// what is named so that nothing is unnamed: design rows, kinds, pages and settings that are no person's row
	noRow map[string][]string
	calls []string
	// why an app can't: row and app
	cannot map[string]bool
}

func sourcesFolder() string {
	return cmp.Or(os.Getenv(sourcesEnv), "../../..")
}

func readSource(t *testing.T, parts ...string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(append([]string{sourcesFolder()}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// The rows of the tables under each heading, without their first and second line.
func tablesOf(text string) map[string][][]string {
	tables, heading, line := map[string][][]string{}, "", 0
	for _, each := range strings.Split(text, "\n") {
		if name, ok := strings.CutPrefix(each, "## "); ok {
			heading, line = name, 0
			continue
		}
		if !strings.HasPrefix(each, "|") {
			continue
		}
		if line += 1; line <= 2 {
			continue
		}
		cells := strings.Split(strings.Trim(strings.TrimSpace(each), "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		tables[heading] = append(tables[heading], cells)
	}
	return tables
}

func readEveryApp(t *testing.T) *everyApp {
	t.Helper()
	list := &everyApp{noRow: map[string][]string{}, cannot: map[string]bool{}}
	own := map[string][]string{}
	quoted := regexp.MustCompile(`\s+`)
	for heading, table := range tablesOf(readSource(t, "sidecar", "EVERY-APP.md")) {
		for _, cells := range table {
			switch heading {
			case "No row of a person's":
				kind, names, _ := strings.Cut(cells[0], " ")
				if names == "" {
					kind, names = "design", cells[0]
				}
				list.noRow[kind] = append(list.noRow[kind], strings.Fields(names)...)
			case "Calls that apps make outside of a page":
				list.calls = append(list.calls, strings.Fields(cells[1])...)
			case "Why an app can't":
				// the sentence stands in the design as it is quoted, or it is the platform's own documentation
				if !strings.HasPrefix(cells[3], "https://") &&
					!strings.Contains(quoted.ReplaceAllString(readSource(t, "sidecar", cells[3]), " "), quoted.ReplaceAllString(cells[2], " ")) {
					t.Errorf("%s doesn't say %q", cells[3], cells[2])
				}
				list.cannot[cells[0]+" "+cells[1]] = true
			case "The apps' own tests":
				own[cells[0]] = cells[1:]
			default:
				if len(cells) < 8 {
					t.Fatalf("the row %v under %q has %d cells", cells, heading, len(cells))
				}
				list.rows = append(list.rows, &listRow{name: cells[0], design: strings.Fields(cells[2]), cases: strings.Fields(cells[3]),
					pages: strings.Fields(cells[4]), kinds: strings.Fields(cells[5]), settings: strings.Fields(cells[6]), journeys: strings.Fields(cells[7])})
			}
		}
	}
	for _, row := range list.rows {
		row.own = own[row.name]
		if len(row.own) != len(listApps) {
			t.Errorf("%s has %d cells under the apps' own tests", row.name, len(row.own))
		}
		delete(own, row.name)
	}
	for name := range own {
		t.Errorf("the apps' own tests name %s, which is no row", name)
	}
	return list
}

func (self *everyApp) all(of func(row *listRow) []string) (names []string) {
	for _, row := range self.rows {
		names = append(names, of(row)...)
	}
	return names
}

func (self *everyApp) hold(t *testing.T, what string, there []string, named []string) {
	t.Helper()
	if len(there) == 0 {
		t.Errorf("found no %s: read this test again", what)
	}
	for _, name := range slices.Compact(slices.Sorted(slices.Values(there))) {
		if !slices.Contains(named, name) {
			t.Errorf("%s %s is in no row", what, name)
		}
	}
	for _, name := range slices.Compact(slices.Sorted(slices.Values(named))) {
		if !slices.Contains(there, name) {
			t.Errorf("a row names the %s %s, which isn't there", what, name)
		}
	}
}

func firstOf(matches [][]string) (names []string) {
	for _, match := range matches {
		names = append(names, match[1])
	}
	return names
}

func TestTheListNamesEverything(t *testing.T) {
	list := readEveryApp(t)
	names := []string{}
	for _, row := range list.rows {
		if slices.Contains(names, row.name) {
			t.Errorf("%s is there twice", row.name)
		}
		names = append(names, row.name)
	}

	list.hold(t, "design row", firstOf(regexp.MustCompile(`(?m)^\| *\**((?:T|B|CN|ST|TM|CL|A|L|BR|D|S|C)\d+)\** *\|`).FindAllStringSubmatch(readSource(t, "sidecar", "DESIGN-UI.md"), -1)),
		append(list.all(func(row *listRow) []string { return row.design }), list.noRow["design"]...))
	cases := firstOf(regexp.MustCompile(`(?m)^##### ([A-Z]+-\d+)\.`).FindAllStringSubmatch(readSource(t, "sidecar", "INTEGRATION.md"), -1))
	for _, name := range list.all(func(row *listRow) []string { return row.cases }) {
		if !slices.Contains(cases, name) {
			t.Errorf("INTEGRATION.md has no %s", name)
		}
	}

	_, gate, _ := strings.Cut(readSource(t, "sidecar", "sidecar_gate.go"), "var sidecarGateKinds = [...]SidecarActionKind{\n")
	gate, _, _ = strings.Cut(gate, "\n}")
	kinds := []string{}
	for i := range strings.Count(gate, "SidecarAction") {
		kinds = append(kinds, strconv.Itoa(i+1))
	}
	list.hold(t, "kind of action", kinds, append(list.all(func(row *listRow) []string { return row.kinds }), list.noRow["kind"]...))

	pages, settings := []string{}, []string{}
	owners := map[string][]string{}
	opens := regexp.MustCompile(`(?m)^func \(\w+ \*(\w+)\) (Open(\w+)ViewController\w*|[A-Z]\w+)\(`)
	setting := regexp.MustCompile(`(?m)^\s+Sidecar(?:Shell|Account)Row\w+\s*=\s*"(\w+)"`)
	sources, err := filepath.Glob(filepath.Join(sourcesFolder(), "sdk", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range sources {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		settings = append(settings, firstOf(setting.FindAllStringSubmatch(string(content), -1))...)
		for _, match := range opens.FindAllStringSubmatch(string(content), -1) {
			if match[3] != "" {
				pages = append(pages, strings.Replace(strings.TrimPrefix(match[2], "Open"), "ViewController", "", 1))
			} else if !slices.Contains(owners[match[2]], match[1]) {
				owners[match[2]] = append(owners[match[2]], match[1])
			}
		}
	}
	list.hold(t, "page", pages, append(list.all(func(row *listRow) []string { return row.pages }), list.noRow["pages"]...))
	list.hold(t, "setting", settings, append(list.all(func(row *listRow) []string { return row.settings }), list.noRow["settings"]...))

	journeys := []string{}
	for name, function := range journeysHere(t) {
		journeys = append(journeys, name)
		eachApp := false
		ast.Inspect(function, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.SelectorExpr:
				if strings.HasPrefix(node.Sel.Name, "Skip") {
					t.Errorf("the journey %s can be skipped", name)
				}
			case *ast.Ident:
				eachApp = eachApp || node.Name == "forEachApp" || node.Name == "appKinds" || strings.HasPrefix(node.Name, "journey")
			}
			return true
		})
		if !eachApp {
			t.Errorf("the journey %s doesn't run in each app", name)
		}
	}
	list.hold(t, "journey", journeys, list.all(func(row *listRow) []string { return row.journeys }))

	// a call that one type of the sdk alone has, and whose name is no common word
	words := regexp.MustCompile(`[A-Z]`)
	call := regexp.MustCompile(`(?:\.|->|::)(\w{6,})\s*\(`)
	made := []string{}
	for _, app := range listApps {
		if app.repo == "mmm" {
			// a page is all that ur.io opens
			continue
		}
		eachFile(t, app.repo, func(path string, test bool, content string) {
			if test {
				return
			}
			for _, name := range firstOf(call.FindAllStringSubmatch(content, -1)) {
				name = strings.ToUpper(name[:1]) + name[1:]
				if of := owners[name]; len(of) == 1 && strings.HasPrefix(of[0], "Sidecar") && !strings.HasSuffix(of[0], "ViewController") &&
					1 < len(words.FindAllString(name, -1)) && !regexp.MustCompile(`^(Get|Open|Is|Len)`).MatchString(name) && !slices.Contains(made, name) {
					made = append(made, name)
				}
			}
		})
	}
	list.hold(t, "call", made, list.calls)
}

func TestEveryRowIsProvenInEveryApp(t *testing.T) {
	list := readEveryApp(t)
	passed := map[string]bool{}
	results := filepath.SplitList(os.Getenv(resultsEnv))
	for _, path := range results {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range firstOf(regexp.MustCompile(`(?m)^\s*--- PASS: TestJourney(\w+/\w+) `).FindAllStringSubmatch(string(content), -1)) {
			passed[name] = true
		}
	}
	tests := map[string]map[string]string{}
	for _, app := range listApps {
		tests[app.repo] = map[string]string{}
		eachFile(t, app.repo, func(path string, test bool, content string) {
			if test {
				tests[app.repo][filepath.Base(path)] += content
			}
		})
	}
	for _, row := range list.rows {
		if len(row.journeys) == 0 {
			t.Errorf("%s: no journey", row.name)
		}
		for _, app := range appKinds {
			for _, journey := range row.journeys {
				if 0 < len(results) && !passed[journey+"/"+app.name] && !list.cannot[row.name+" "+app.name] {
					t.Errorf("%s: %s hasn't passed in %s", row.name, journey, app.name)
				}
			}
		}
		for i, app := range listApps {
			if len(row.own) != len(listApps) || list.cannot[row.name+" "+app.repo] {
				continue
			}
			file, name, _ := strings.Cut(row.own[i], ": ")
			switch content := tests[app.repo][file]; {
			case row.own[i] == "":
				t.Errorf("%s: no test of the app's own screen in %s", row.name, app.repo)
			case strings.HasPrefix(row.own[i], "?"):
				t.Errorf("%s: nobody has read the test of %s", row.name, app.repo)
			case content == "":
				t.Errorf("%s: %s has no test file %s", row.name, app.repo, file)
			case name != strings.TrimSuffix(file, filepath.Ext(file)) && !strings.Contains(content, name):
				t.Errorf("%s: %s has no %q", row.name, file, name)
			}
		}
	}
}

func journeysHere(t *testing.T) map[string]*ast.FuncDecl {
	t.Helper()
	paths, err := filepath.Glob("journey_*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	journeys := map[string]*ast.FuncDecl{}
	for _, path := range paths {
		for _, declaration := range parseFile(t, path).Decls {
			if function, ok := declaration.(*ast.FuncDecl); ok && function.Recv == nil {
				if name, ok := strings.CutPrefix(function.Name.Name, "TestJourney"); ok {
					journeys[name] = function
				}
			}
		}
	}
	return journeys
}

var testFile = regexp.MustCompile(`(^|/)(test|tests|androidTest\w*|test\w*Debug|playwright|[A-Za-z]*Tests?)/|[Tt]est[A-Za-z]*\.\w+$|\.(test|spec)\.|_test\.\w+$`)

// Each source file of an app's repo, and whether it is a test's.
func eachFile(t *testing.T, repo string, each func(path string, test bool, content string)) {
	t.Helper()
	root, err := filepath.EvalSymlinks(filepath.Join(sourcesFolder(), repo))
	if err != nil {
		t.Fatal(err)
	}
	left := []string{".git", "node_modules", "build", "vendor", "dist", "third_party", "subprojects"}
	endings := []string{".kt", ".java", ".swift", ".cpp", ".hpp", ".h", ".cc", ".go", ".mjs", ".js", ".jsx", ".ts", ".tsx"}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && slices.Contains(left, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil || !entry.Type().IsRegular() || !slices.Contains(endings, filepath.Ext(path)) || 3<<20 < info.Size() {
			return err
		}
		content, err := os.ReadFile(path)
		if err == nil {
			relative, _ := filepath.Rel(root, path)
			each(relative, testFile.MatchString(filepath.ToSlash(relative)), string(content))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

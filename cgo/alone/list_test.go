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
// each app, and each page and call of theirs is one that the app's own screens make: a journey drives the sdk, so it could pass
// in an app that has no button for it. Without it the tests only say that each row has its journeys. The runs of the tests that
// prove a row beside the journeys go there too, as Go, Swift, Gradle (its XML), node and Linux' own program write them.
const resultsEnv = "URNETWORK_ALONE_RESULTS"

// The rows that no journey can walk, each one here by the word of who leads the release and with its reason in the list, under
// "Proved beside the journeys". Its tests there and each app's own have to have passed, so it is unproven without results.
var besideJourneys = []string{"digest-notice", "mail-deletions"}

// The main things: setup, sign-in, payment, storage, mail and chats. Each needs a read test of the app's own screen in every
// app that can do it. For any other row a missing or unread one is only listed (owner decision 1724): its journeys and the
// check that the app's screens make their calls are its proof. EVERY-APP.md names the same rows.
var mainRows = []string{
	"start-community", "start-pro", "buy-pro", "words", "restart", "unlock", "who-reads",
	"device-in", "device-remove", "words-back", "keys-lost", "sign-out", "export", "restore",
	"mail-on", "mail-address", "mail-read", "mail-search", "mail-send", "mail-block",
	"bot-run", "bot-question", "bot-approve", "bot-search", "bot-attached", "bot-left-open",
	"compute-balance", "compute-buy", "compute-change-plan", "paygo", "compute-limit",
	"storage-see", "storage-cap", "storage-move", "storage-home", "storage-bring-back", "storage-copies",
}

// The columns of "The apps' own tests", and each one's repo. ur has none: its journeys are at the real program's terminal.
var listApps = []struct{ column, repo string }{
	{"iPhone, iPad and Mac", "apple"}, {"Android", "android"}, {"Browser", "mmm"}, {"Windows", "windows"}, {"Linux", "linux"},
}

// Where the screens of a journey's app stand.
var listRepos = map[string]string{"ios": "apple", "mac": "apple", "android": "android", "browser": "mmm", "windows": "windows", "linux": "linux"}

type listRow struct {
	name                                                 string
	design, cases, pages, kinds, settings, journeys, own []string
}

type everyApp struct {
	rows []*listRow
	// what is named so that nothing is unnamed: design rows, kinds, pages, settings and journeys that are no person's row
	noRow map[string][]string
	calls []string
	// the app has no button for it, by the design's or the platform's word: row and app. The journey still passes there, and
	// shows what the person has instead
	cannot map[string]bool
	// a row that no journey walks, and the tests that prove it together with each app's own
	beside map[string][]string
}

var besideLine = regexp.MustCompile(`(?m)^- (\S+): proved beside the journeys, because \S.*\. Tests: (.+)$`)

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
	list := &everyApp{noRow: map[string][]string{}, cannot: map[string]bool{}, beside: map[string][]string{}}
	own := map[string][]string{}
	quoted := regexp.MustCompile(`\s+`)
	text := readSource(t, "sidecar", "EVERY-APP.md")
	for _, match := range besideLine.FindAllStringSubmatch(text, -1) {
		for _, test := range strings.Split(match[2], ", ") {
			_, name, _ := strings.Cut(test, ": ")
			if name == "" {
				t.Errorf("%s: %q is no file and test", match[1], test)
			}
			list.beside[match[1]] = append(list.beside[match[1]], name)
		}
	}
	for heading, table := range tablesOf(text) {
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
				if _, ok := listRepos[cells[1]]; !ok {
					t.Errorf("%s: %q is no app", cells[0], cells[1])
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
	for name := range list.beside {
		if !slices.Contains(besideJourneys, name) {
			t.Errorf("%s may not be proved beside the journeys", name)
		}
		if !slices.ContainsFunc(list.rows, func(row *listRow) bool { return row.name == name && len(row.journeys) == 0 }) {
			t.Errorf("%s is no row without a journey, and is proved beside them", name)
		}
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
	// one that shows what an app says instead of the thing stands under no row, since it proves none
	list.hold(t, "journey", journeys, append(list.all(func(row *listRow) []string { return row.journeys }), list.noRow["journeys"]...))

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
	outputs := []string{}
	for _, path := range results {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		outputs = append(outputs, string(content))
		for _, name := range firstOf(regexp.MustCompile(`(?m)^\s*--- PASS: TestJourney(\w+/[\w-]+) `).FindAllStringSubmatch(string(content), -1)) {
			passed[name] = true
		}
	}
	tests, made := map[string]map[string]string{}, map[string]map[string]bool{}
	for _, app := range listApps {
		tests[app.repo], made[app.repo] = map[string]string{}, map[string]bool{}
		eachFile(t, app.repo, func(path string, test bool, content string) {
			if test {
				tests[app.repo][filepath.Base(path)] += content
			} else {
				screenCalls(app.repo, path, content, made[app.repo])
			}
		})
	}
	for _, path := range results {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range regexp.MustCompile(`(?m)calls of (\w+): (.*)$`).FindAllStringSubmatch(string(content), -1) {
			repo, ok := listRepos[match[1]]
			if !ok {
				// ur's journeys type its commands, and nothing else
				continue
			}
			for _, name := range strings.Fields(match[2]) {
				page, call, isCall := strings.Cut(name, ".")
				if isCall && !made[repo][strings.ToLower(call)] || !isCall && !made[repo][strings.ToLower(strings.TrimPrefix(page, "Sidecar"))+"viewcontroller"] {
					t.Errorf("no screen of %s makes the call %s, which a journey makes there", match[1], name)
				}
			}
		}
	}
	for _, name := range mainRows {
		if !slices.ContainsFunc(list.rows, func(row *listRow) bool { return row.name == name }) {
			t.Errorf("%s is a main thing and no row", name)
		}
	}
	unwalked, untested := 0, 0
	for _, row := range list.rows {
		beside, isBeside := list.beside[row.name]
		if isBeside {
			for i, app := range listApps {
				if len(row.own) == len(listApps) {
					// an empty cell is told below
					if _, name, ok := strings.Cut(row.own[i], ": "); ok && !strings.HasPrefix(row.own[i], "?") && !passedIn(outputs, name) {
						t.Errorf("%s: %s hasn't passed in %s", row.name, name, app.repo)
					}
				}
			}
			for _, name := range beside {
				if !passedIn(outputs, name) {
					t.Errorf("%s: %s hasn't passed", row.name, name)
				}
			}
		} else if len(row.journeys) == 0 {
			unwalked += 1
			t.Errorf("%s: no journey", row.name)
		}
		for _, app := range appKinds {
			for _, journey := range row.journeys {
				if 0 < len(results) && !passed[journey+"/"+app.name] {
					t.Errorf("%s: %s hasn't passed in %s", row.name, journey, app.name)
				}
			}
		}
		for i, app := range listApps {
			if len(row.own) != len(listApps) || !slices.ContainsFunc(appKinds, func(kind appKind) bool {
				return listRepos[kind.app] == app.repo && !list.cannot[row.name+" "+kind.app]
			}) {
				continue
			}
			file, name, _ := strings.Cut(row.own[i], ": ")
			missing := t.Errorf
			if !isBeside && !slices.Contains(mainRows, row.name) {
				missing = t.Logf
			}
			switch content := tests[app.repo][file]; {
			case row.own[i] == "":
				untested += 1
				missing("%s: no test of the app's own screen in %s", row.name, app.repo)
			case strings.HasPrefix(row.own[i], "?"):
				untested += 1
				missing("%s: nobody has read the test of %s", row.name, app.repo)
			case content == "":
				t.Errorf("%s: %s has no test file %s", row.name, app.repo, file)
			case name != strings.TrimSuffix(file, filepath.Ext(file)) && !strings.Contains(content, name):
				t.Errorf("%s: %s has no %q", row.name, file, name)
			}
		}
	}
	t.Logf("%d rows: %d have no journey yet, %d are proved beside the journeys, %d screens have no read test of their own",
		len(list.rows), unwalked, len(list.beside), untested)
}

func TestARowBesideTheJourneysNeedsATestThatPassed(t *testing.T) {
	for _, each := range []struct {
		output string
		passed bool
	}{
		{"--- PASS: TestWeek (0.10s)", true}, {"--- SKIP: TestWeek (0.00s)", false}, {"--- FAIL: TestWeek (0.10s)", false}, {"--- PASS: TestWeeks (0.10s)", false},
		{"✔ Test TestWeek() passed after 0.012 seconds.", true}, {"✘ Test TestWeek() failed after 0.012 seconds with 1 issue.", false}, {"➜ Test TestWeek() skipped.", false},
		{`<testcase name="TestWeek" classname="a.B" time="0.1"/>`, true}, {"<testcase name=\"TestWeek\" classname=\"a.B\" time=\"0.1\">\n<skipped/>", false},
		{"✔ TestWeek (812.5ms)", true}, {"ok 3 - TestWeek", true}, {"ok 3 - TestWeek # SKIP", false}, {"not ok 3 - TestWeek", false}, {"﹣ TestWeek (0.1ms) # SKIP", false},
		{"ok    TestWeek", true}, {"SKIP  TestWeek: no display", false}, {"FAIL  TestWeek", false}, {"", false},
	} {
		if passedIn([]string{"", each.output}, "TestWeek") != each.passed {
			t.Errorf("%q is read as passed: %v", each.output, !each.passed)
		}
	}
}

// Whether one of the outputs says that the test called name ran and passed. One that was skipped didn't.
func passedIn(outputs []string, name string) bool {
	name = regexp.QuoteMeta(name)
	said := regexp.MustCompile(`(?m)^\s*--- PASS: ` + name + ` \(|` + // Go
		`^\W*Test ` + name + `\(\) passed after |` + // Swift
		`<testcase name="` + name + `"[^>]*/>|` + // Gradle
		`^\s*(?:✔|ok \d+ -) ` + name + `(?: \([\d.]+m?s\))?\s*$|` + // node
		`^ok    ` + name + `$`) // Linux' own program
	return slices.ContainsFunc(outputs, said.MatchString)
}

var (
	pageName     = regexp.MustCompile(`\b(?:open|Open)?(?:Sdk)?(?:Sidecar)?(\w+)ViewController\b`)
	anyName      = regexp.MustCompile(`[A-Za-z_]\w*`)
	memberName   = regexp.MustCompile(`(?:\.|->)\s*(\w+)`)
	swiftCall    = regexp.MustCompile(`\.(\w+)\(\s*(\w+)\s*:`)
	kotlinCall   = regexp.MustCompile(`(fun\s+)?\b([a-z]\w*)\s*\(|::([a-z]\w*)`)
	functionName = regexp.MustCompile(`&\w+(?:::\w+)*::(\w+)`)
)

// The names, in small letters, of the pages that a source file of an app opens and of the calls that it makes on an object.
// Too many are no harm but a gap unseen, so a function of the file's own doesn't count where the language tells it apart.
func screenCalls(repo string, path string, content string, into map[string]bool) {
	add := func(name string) { into[strings.ToLower(name)] = true }
	for _, name := range firstOf(pageName.FindAllStringSubmatch(content, -1)) {
		add(name + "ViewController")
	}
	switch repo {
	case "mmm":
		if strings.HasPrefix(filepath.ToSlash(path), "ur.io/react/src/") {
			// ur.io names a page and a call as text
			for _, name := range anyName.FindAllString(content, -1) {
				add(name)
				add(name + "ViewController")
			}
		}
	case "android":
		for _, match := range kotlinCall.FindAllStringSubmatch(content, -1) {
			if match[1] == "" {
				add(match[2] + match[3])
			}
		}
	default:
		for _, name := range firstOf(memberName.FindAllStringSubmatch(content, -1)) {
			// the C++ of export and delete is export_ and delete_
			add(strings.TrimSuffix(name, "_"))
		}
		for _, name := range firstOf(functionName.FindAllStringSubmatch(content, -1)) {
			add(name)
		}
		for _, match := range swiftCall.FindAllStringSubmatch(content, -1) {
			// Swift's name of confirmTurnOn: is confirmTurn(on:)
			add(match[1] + match[2])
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

//go:build ignore

// Generate what the core can put before the key origin's sheet.
//
// In a browser the core asks for the person's own key before it saves something that their agents follow or that
// changes their network (sidecar's harness_save.go), and the ceremony says in lines what is done
// (harness_save_facts.go). The key origin's frame asks nobody where a save is none of its own or where the lines don't
// say what it needs (mmm's sidecar.ur.io/v1/loader.js, saveFacts), so an act that the frame doesn't know can't be done at
// ur.io at all. This reads the core's page build and writes page_saves.gen.json, which mmm's tests hold beside the frame's
// tables:
//
//	saves         by its name, the questions that the core can build for it: what is done, by the word that says so ("" where
//	              no word does), and the lines that can stand under it. "alone" has each question that says no less in
//	              another, and "beside" what is only ever done along with one of those
//	lines, words  the names of all lines and of all words that they hold, those of an approval's page too, and
//	notes         the names of the sentences on such a page
//	worker_saves  the saves that the page's Worker lets through to the frame, and what it asks for itself
//	network_asks  the requests that the Worker may have the page send
//
// A question is read from the functions that make its lines, along every way through them: what stands under a condition can
// be there, and what a loop does can be done once or not at all. Which conditions go together isn't read, so a line that is
// said to be possible may lack in one case or another. What this can't follow is an error, and never left out.
//
// What this browser's device signs for the network's log has its lines from the statement itself (signedActFacts), and the
// sdk names the save that the frame knows it by (sidecar.HarnessSaveStep). signedSaves says which statement goes by which.
//
// Run it with make generate_saves, and make check_saves to compare.

package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const savesDataPath = "page_saves.gen.json"

// A word that only a run knows, as a role that somebody named.
const anyWord = "*"

// The saves of what the device signs, with the acts that are asked for by that save alone. One without any has the others.
var signedSaves = map[string][]string{"team_change": nil, "team_auth_key": {"auth_key_lets_in"}}

// What is done in a question, each with the lines that can stand under it.
type savesQuestion map[string][]string

type savesQuestions struct {
	Alone  []savesQuestion `json:"alone"`
	Beside savesQuestion   `json:"beside,omitempty"`
}

type savesData struct {
	Saves       map[string]*savesQuestions `json:"saves"`
	Lines       []string                   `json:"lines"`
	Words       []string                   `json:"words"`
	Notes       []string                   `json:"notes"`
	WorkerSaves []string                   `json:"worker_saves"`
	NetworkAsks []string                   `json:"network_asks"`
}

func main() {
	check := flag.Bool("check", false, "compare against committed output without writing it")
	core := flag.String("sidecar", filepath.Join("..", "..", "sidecar"), "sidecar's checkout")
	worker := flag.String("worker", filepath.Join("cmd", "sidecarwasm"), "the page's Worker")
	flag.Parse()
	if err := runSaves(*core, *worker, *check); err != nil {
		fmt.Fprintf(os.Stderr, "Error generating the page's saves: %v\n", err)
		os.Exit(1)
	}
}

func runSaves(core string, worker string, check bool) error {
	source, err := readSaves(core)
	if err != nil {
		return err
	}
	data := &savesData{Lines: source.constants("HarnessSaveFact", "ApprovalLine", "ApprovalField"), Words: source.constants("HarnessSaveWord", "ApprovalWord"), Notes: source.constants("ApprovalNote")}
	if data.Saves, err = source.saves(); err != nil {
		return err
	}
	if err := data.readWorker(worker, source); err != nil {
		return err
	}
	if err := data.readSdk("..", source); err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(data, "", " ")
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	if !check {
		return os.WriteFile(savesDataPath, encoded, 0644)
	}
	if current, err := os.ReadFile(savesDataPath); err != nil || !bytes.Equal(current, encoded) {
		return fmt.Errorf("%s is stale; run `make generate_saves` and commit the result", savesDataPath)
	}
	return nil
}

// The files of a directory's page build.
func parsePageBuild(files *token.FileSet, directory string) ([]*ast.File, error) {
	leg := build.Default
	leg.GOOS, leg.GOARCH, leg.BuildTags, leg.CgoEnabled = "js", "wasm", []string{"sidecar_page"}, false
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		return nil, err
	}
	parsed := []*ast.File{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		if matched, err := leg.MatchFile(directory, filepath.Base(path)); err != nil || !matched {
			continue
		}
		file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, file)
	}
	if len(parsed) == 0 {
		return nil, fmt.Errorf("no page build in %s", directory)
	}
	return parsed, nil
}

// One of the values that an expression answers, as `gate, err := open()` has two.
type savesOrigin struct {
	expr  ast.Expr
	index int
}

// A function's parameter.
type savesParam struct {
	function types.Object
	index    int
	variadic bool
}

// The core's page build, with what its own package says of each name. What it takes from others isn't read.
type savesSource struct {
	files     *token.FileSet
	info      *types.Info
	scope     *types.Scope
	functions map[types.Object]*ast.FuncDecl
	params    map[types.Object]savesParam
	// what each variable and each field of a struct is given anywhere
	given map[types.Object][]savesOrigin
	calls map[types.Object][]*ast.CallExpr
	// what a variable is each one of, by a range
	ranged   map[types.Object]ast.Expr
	literals []*ast.CompositeLit
	// where a save gets its lines, or its name, after it was made
	factsSet []*ast.AssignStmt
	saveSet  []*ast.AssignStmt
}

// Another package, of which only the name is known here.
type unreadImporter struct{}

func (self unreadImporter) Import(path string) (*types.Package, error) {
	return nil, errors.New("not read")
}

func readSaves(directory string) (*savesSource, error) {
	source := &savesSource{
		files: token.NewFileSet(),
		info: &types.Info{
			Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{}, Uses: map[*ast.Ident]types.Object{},
			Selections: map[*ast.SelectorExpr]*types.Selection{}, Implicits: map[ast.Node]types.Object{},
		},
		functions: map[types.Object]*ast.FuncDecl{}, params: map[types.Object]savesParam{}, given: map[types.Object][]savesOrigin{},
		calls: map[types.Object][]*ast.CallExpr{}, ranged: map[types.Object]ast.Expr{},
	}
	parsed, err := parsePageBuild(source.files, directory)
	if err != nil {
		return nil, err
	}
	// what comes from other packages has no type here, and none of what is read below does
	config := &types.Config{Importer: unreadImporter{}, Error: func(error) {}, DisableUnusedImportCheck: true}
	checked, _ := config.Check("sidecar", source.files, parsed, source.info)
	source.scope = checked.Scope()
	for _, file := range parsed {
		source.index(file)
	}
	return source, nil
}

func (self *savesSource) index(file *ast.File) {
	give := func(target ast.Expr, value ast.Expr, index int) {
		if object := self.objectOf(target); object != nil && value != nil {
			self.given[object] = append(self.given[object], savesOrigin{value, index})
		}
	}
	addParams := func(function types.Object, fields *ast.FieldList) {
		at := 0
		for _, field := range fields.List {
			_, variadic := field.Type.(*ast.Ellipsis)
			for _, name := range field.Names {
				if object := self.info.Defs[name]; object != nil {
					self.params[object] = savesParam{function, at, variadic}
				}
				at += 1
			}
			if len(field.Names) == 0 {
				at += 1
			}
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			object := self.info.Defs[node.Name]
			self.functions[object] = node
			addParams(object, node.Type.Params)
		case *ast.AssignStmt:
			for i, target := range node.Lhs {
				if len(node.Rhs) == len(node.Lhs) {
					give(target, node.Rhs[i], 0)
				} else {
					give(target, node.Rhs[0], i)
				}
				if self.isField(target, "harnessSaving", "facts") {
					self.factsSet = append(self.factsSet, node)
				}
				if self.isField(target, "harnessSaving", "save") {
					self.saveSet = append(self.saveSet, node)
				}
			}
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if i < len(node.Values) && len(node.Values) == len(node.Names) {
					give(name, node.Values[i], 0)
				} else if len(node.Values) == 1 {
					give(name, node.Values[0], i)
				}
			}
		case *ast.RangeStmt:
			if object := self.objectOf(node.Value); object != nil {
				self.ranged[object] = node.X
			}
		case *ast.CallExpr:
			if object := self.objectOf(node.Fun); object != nil {
				self.calls[object] = append(self.calls[object], node)
			}
		case *ast.CompositeLit:
			if named(self.info.TypeOf(node)) == "harnessSaving" {
				self.literals = append(self.literals, node)
			}
			for _, element := range node.Elts {
				if pair, ok := element.(*ast.KeyValueExpr); ok {
					if key, ok := pair.Key.(*ast.Ident); ok {
						if field, ok := self.info.Uses[key].(*types.Var); ok && field.IsField() {
							self.given[field] = append(self.given[field], savesOrigin{pair.Value, 0})
						}
					}
				}
			}
		}
		return true
	})
}

// The variable, field or function that an expression names, nil for any other.
func (self *savesSource) objectOf(expression ast.Expr) types.Object {
	switch expression := expression.(type) {
	case *ast.ParenExpr:
		return self.objectOf(expression.X)
	case *ast.Ident:
		if object := self.info.Defs[expression]; object != nil {
			return object
		}
		return self.info.Uses[expression]
	case *ast.SelectorExpr:
		if selection := self.info.Selections[expression]; selection != nil {
			return selection.Obj()
		}
		return self.info.Uses[expression.Sel]
	}
	return nil
}

// The name of a type of the core's under its pointers, "" for any other.
func named(of types.Type) string {
	if pointer, ok := of.(*types.Pointer); ok {
		return named(pointer.Elem())
	}
	if name, ok := of.(*types.Named); ok {
		return name.Obj().Name()
	}
	return ""
}

func isBool(of types.Type) bool {
	basic, ok := of.(*types.Basic)
	return ok && basic.Info()&types.IsBoolean != 0
}

func isLines(of types.Type) bool {
	slice, ok := of.(*types.Slice)
	return ok && named(slice.Elem()) == "ApprovalLine"
}

func (self *savesSource) isField(expression ast.Expr, owner string, name string) bool {
	selector, ok := expression.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != name {
		return false
	}
	selection := self.info.Selections[selector]
	return selection != nil && named(selection.Recv()) == owner
}

func (self *savesSource) at(node ast.Node) string {
	position := self.files.Position(node.Pos())
	return fmt.Sprintf("%s:%d", filepath.Base(position.Filename), position.Line)
}

// The texts of the constants whose names begin with one of prefixes.
func (self *savesSource) constants(prefixes ...string) []string {
	texts := []string{}
	for _, name := range self.scope.Names() {
		held, ok := self.scope.Lookup(name).(*types.Const)
		if !ok || held.Val().Kind() != constant.String || !slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
			continue
		}
		texts = append(texts, constant.StringVal(held.Val()))
	}
	slices.Sort(texts)
	return slices.Compact(texts)
}

// What a function was called with, by its parameters' names, and what those stood for where it was called.
type savesScope map[types.Object]savesBound

type savesBound struct {
	exprs []ast.Expr
	scope savesScope
}

// A function as a value.
type savesFunction struct {
	declared *ast.FuncDecl
	literal  *ast.FuncLit
	scope    savesScope
}

func (self savesFunction) body() *ast.BlockStmt {
	if self.declared != nil {
		return self.declared.Body
	}
	return self.literal.Body
}

func (self savesFunction) node() ast.Node {
	if self.declared != nil {
		return self.declared
	}
	return self.literal
}

// What a variable can be: what it is bound to here, what every caller passes for a parameter, or all that it is ever given.
func (self *savesSource) origins(object types.Object, scope savesScope) ([]savesOrigin, savesScope) {
	if bound, ok := scope[object]; ok {
		origins := []savesOrigin{}
		for _, expr := range bound.exprs {
			origins = append(origins, savesOrigin{expr, 0})
		}
		return origins, bound.scope
	}
	if param, ok := self.params[object]; ok {
		origins := []savesOrigin{}
		for _, call := range self.calls[param.function] {
			if param.variadic {
				for _, arg := range call.Args[min(param.index, len(call.Args)):] {
					origins = append(origins, savesOrigin{arg, 0})
				}
			} else if param.index < len(call.Args) {
				origins = append(origins, savesOrigin{call.Args[param.index], 0})
			}
		}
		return origins, nil
	}
	return self.given[object], scope
}

// The expressions that a function answers at index.
func (self *savesSource) answers(body *ast.BlockStmt, index int) []ast.Expr {
	answers := []ast.Expr{}
	ast.Inspect(body, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.ReturnStmt:
			if index < len(node.Results) {
				answers = append(answers, node.Results[index])
			}
		}
		return true
	})
	return answers
}

// The texts that an expression can be, with anyWord in the place of what isn't written down.
func (self *savesSource) texts(expression ast.Expr, scope savesScope, seen []ast.Node) []string {
	if held := self.info.Types[expression]; held.Value != nil && held.Value.Kind() == constant.String {
		return []string{constant.StringVal(held.Value)}
	}
	if slices.Contains(seen, ast.Node(expression)) {
		return nil
	}
	seen = append(slices.Clone(seen), expression)
	texts := []string{}
	from := func(origins []savesOrigin, scope savesScope) []string {
		for _, origin := range origins {
			if _, isCall := origin.expr.(*ast.CallExpr); isCall && origin.index != 0 {
				texts = append(texts, anyWord)
				continue
			}
			texts = append(texts, self.texts(origin.expr, scope, seen)...)
		}
		return texts
	}
	switch expression := expression.(type) {
	case *ast.ParenExpr:
		return self.texts(expression.X, scope, seen)
	case *ast.Ident:
		object := self.objectOf(expression)
		if origins, scope := self.origins(object, scope); len(origins) != 0 {
			return from(origins, scope)
		}
	case *ast.SelectorExpr:
		if origins := self.given[self.objectOf(expression)]; len(origins) != 0 {
			return from(origins, nil)
		}
	case *ast.BinaryExpr:
		if expression.Op == token.ADD {
			for _, left := range self.texts(expression.X, scope, seen) {
				for _, right := range self.texts(expression.Y, scope, seen) {
					texts = append(texts, left+right)
				}
			}
			return texts
		}
	case *ast.IndexExpr:
		values := []ast.Expr{expression.X}
		if object := self.objectOf(expression.X); object != nil {
			values = nil
			for _, origin := range self.given[object] {
				values = append(values, origin.expr)
			}
		}
		for _, value := range values {
			if literal, ok := value.(*ast.CompositeLit); ok {
				for _, element := range literal.Elts {
					if pair, ok := element.(*ast.KeyValueExpr); ok {
						texts = append(texts, self.texts(pair.Value, scope, seen)...)
					}
				}
			}
		}
		if len(texts) != 0 {
			return texts
		}
	}
	return []string{anyWord}
}

// The functions that an expression can be.
func (self *savesSource) functionsOf(expression ast.Expr, scope savesScope, seen []ast.Node) []savesFunction {
	if slices.Contains(seen, ast.Node(expression)) {
		return nil
	}
	seen = append(slices.Clone(seen), expression)
	functions := []savesFunction{}
	from := func(origins []savesOrigin, scope savesScope) {
		for _, origin := range origins {
			functions = append(functions, self.functionsOf(origin.expr, scope, seen)...)
		}
	}
	switch expression := expression.(type) {
	case *ast.ParenExpr:
		return self.functionsOf(expression.X, scope, seen)
	case *ast.FuncLit:
		return []savesFunction{{literal: expression, scope: scope}}
	case *ast.CallExpr:
		// a function that answers one
		for _, called := range self.functionsOf(expression.Fun, scope, seen) {
			within := self.bind(called, expression, scope)
			for _, answer := range self.answers(called.body(), 0) {
				functions = append(functions, self.functionsOf(answer, within, seen)...)
			}
		}
	case *ast.Ident, *ast.SelectorExpr:
		object := self.objectOf(expression)
		if declared := self.functions[object]; declared != nil {
			if declared.Body != nil {
				functions = append(functions, savesFunction{declared: declared})
			}
			return functions
		}
		if each, ok := self.ranged[object]; ok {
			from(self.origins(self.objectOf(each), scope))
			return functions
		}
		if _, isVariable := object.(*types.Var); isVariable {
			from(self.origins(object, scope))
		}
	}
	return functions
}

// The scope of a call's own names.
func (self *savesSource) bind(function savesFunction, call *ast.CallExpr, scope savesScope) savesScope {
	fields := []*ast.Field{}
	if function.declared != nil {
		fields = function.declared.Type.Params.List
	} else {
		fields = function.literal.Type.Params.List
	}
	within := maps.Clone(function.scope)
	if within == nil {
		within = savesScope{}
	}
	at := 0
	for _, field := range fields {
		_, variadic := field.Type.(*ast.Ellipsis)
		for _, name := range field.Names {
			if object := self.info.Defs[name]; object != nil && at < len(call.Args) {
				if variadic {
					within[object] = savesBound{call.Args[at:], scope}
				} else {
					within[object] = savesBound{call.Args[at : at+1], scope}
				}
			}
			at += 1
		}
		if len(field.Names) == 0 {
			at += 1
		}
	}
	return within
}

// One way through the functions that make a question's lines: what is done, each with its lines, the act that the next line is
// for, and what this way knows of the functions' own yes or no.
type savesWay struct {
	acts  map[string]map[string]bool
	act   string
	knows map[types.Object]bool
}

func (self *savesWay) key() string {
	knows := []string{}
	for object, is := range self.knows {
		knows = append(knows, fmt.Sprintf("%d %t", object.Pos(), is))
	}
	slices.Sort(knows)
	return fmt.Sprintf("%q %q %q", slices.Sorted(maps.Keys(self.acts)), self.act, knows)
}

func (self *savesWay) clone() *savesWay {
	acts := map[string]map[string]bool{}
	for act, lines := range self.acts {
		acts[act] = maps.Clone(lines)
	}
	return &savesWay{acts: acts, act: self.act, knows: maps.Clone(self.knows)}
}

func (self *savesWay) add(line string) {
	if self.acts[self.act] == nil {
		self.acts[self.act] = map[string]bool{}
	}
	self.acts[self.act][line] = true
}

func joinLines(one map[string]bool, other map[string]bool) map[string]bool {
	both := maps.Clone(one)
	if both == nil {
		both = map[string]bool{}
	}
	maps.Copy(both, other)
	return both
}

// The ways so far, one for each set of acts: the lines of two with the same acts are possible in both.
type savesWays map[string]*savesWay

// Nothing is said yet.
func newSavesWays() savesWays {
	begin := &savesWay{acts: map[string]map[string]bool{}, knows: map[types.Object]bool{}}
	return savesWays{begin.key(): begin}
}

func (self savesWays) join(others savesWays) savesWays {
	joined := maps.Clone(self)
	if joined == nil {
		joined = savesWays{}
	}
	for key, other := range others {
		held := joined[key]
		if held == nil {
			joined[key] = other
			continue
		}
		// both have the same acts, by their key
		both := held.clone()
		for act, lines := range other.acts {
			both.acts[act] = joinLines(both.acts[act], lines)
		}
		joined[key] = both
	}
	return joined
}

func (self savesWays) each(change func(way *savesWay)) savesWays {
	changed := savesWays{}
	for _, way := range self {
		next := way.clone()
		change(next)
		changed = changed.join(savesWays{next.key(): next})
	}
	return changed
}

// Follows the functions that make one question's lines.
type savesReader struct {
	source *savesSource
	// the save whose question is read
	save     string
	stack    []ast.Node
	failures []error
}

func (self *savesReader) fail(node ast.Node, why string) {
	self.failures = append(self.failures, fmt.Errorf("%s: %s", self.source.at(node), why))
}

// The ways as a function is left, and those of them on which it can have answered true, or false.
type savesLeft struct {
	all, whenTrue, whenFalse savesWays
	// where a loop or a switch is left before its end
	turned savesWays
}

func (self *savesLeft) join(all savesWays, whenTrue savesWays, whenFalse savesWays) {
	self.all, self.whenTrue, self.whenFalse = self.all.join(all), self.whenTrue.join(whenTrue), self.whenFalse.join(whenFalse)
}

// Runs a function.
func (self *savesReader) run(function savesFunction, scope savesScope, ways savesWays) *savesLeft {
	node, left := function.node(), &savesLeft{}
	if slices.Contains(self.stack, node) {
		left.join(ways, ways, ways)
		return left
	}
	self.stack = append(self.stack, node)
	defer func() { self.stack = self.stack[:len(self.stack)-1] }()
	ways = self.block(function.body().List, scope, ways, left)
	left.join(ways, ways, ways)
	// what it knew of its own ends with it
	forget := func(ways savesWays) savesWays {
		return ways.each(func(way *savesWay) {
			maps.DeleteFunc(way.knows, func(object types.Object, _ bool) bool { return node.Pos() <= object.Pos() && object.Pos() < node.End() })
		})
	}
	return &savesLeft{all: forget(left.all), whenTrue: forget(left.whenTrue), whenFalse: forget(left.whenFalse)}
}

// Runs what a break or a continue leaves.
func (self *savesReader) within(left *savesLeft, run func() savesWays) savesWays {
	outer := left.turned
	left.turned = nil
	after := run()
	after, left.turned = after.join(left.turned), outer
	return after
}

// Keeps what a variable of a function is set to, where that is written down as a yes or a no.
func (self *savesReader) set(target ast.Expr, value ast.Expr, ways savesWays) savesWays {
	name, ok := target.(*ast.Ident)
	if !ok || name.Name == "_" {
		return ways
	}
	object := self.source.objectOf(name)
	if object == nil || !isBool(object.Type()) {
		return ways
	}
	var held constant.Value
	if value != nil {
		held = self.source.info.Types[value].Value
	}
	return ways.each(func(way *savesWay) {
		if held == nil {
			delete(way.knows, object)
		} else {
			way.knows[object] = constant.BoolVal(held)
		}
	})
}

// The ways on which a condition is true, and those on which it is false: what a function says that it couldn't do, it
// hasn't done.
func (self *savesReader) condition(condition ast.Expr, scope savesScope, ways savesWays) (whenTrue savesWays, whenFalse savesWays) {
	if held := self.source.info.Types[condition].Value; held != nil && held.Kind() == constant.Bool {
		if constant.BoolVal(held) {
			return ways, nil
		}
		return nil, ways
	}
	switch condition := condition.(type) {
	case *ast.Ident:
		object := self.source.objectOf(condition)
		for key, way := range ways {
			is, known := way.knows[object]
			if !known || is {
				whenTrue = whenTrue.join(savesWays{key: way})
			}
			if !known || !is {
				whenFalse = whenFalse.join(savesWays{key: way})
			}
		}
		return whenTrue, whenFalse
	case *ast.ParenExpr:
		return self.condition(condition.X, scope, ways)
	case *ast.UnaryExpr:
		if condition.Op == token.NOT {
			whenFalse, whenTrue = self.condition(condition.X, scope, ways)
			return whenTrue, whenFalse
		}
	case *ast.BinaryExpr:
		switch condition.Op {
		case token.LAND:
			first, firstNot := self.condition(condition.X, scope, ways)
			second, secondNot := self.condition(condition.Y, scope, first)
			return second, firstNot.join(secondNot)
		case token.LOR:
			first, firstNot := self.condition(condition.X, scope, ways)
			second, secondNot := self.condition(condition.Y, scope, firstNot)
			return first.join(second), secondNot
		case token.EQL:
			// the save that is asked for is known here
			if held := self.source.info.Types[condition.Y].Value; held != nil && self.source.isField(condition.X, "harnessSaving", "save") {
				if constant.StringVal(held) == self.save {
					return ways, nil
				}
				return nil, ways
			}
		}
	case *ast.CallExpr:
		left := self.call(condition, scope, ways)
		return left.whenTrue, left.whenFalse
	}
	ways = self.expression(condition, scope, ways)
	return ways, ways
}

func (self *savesReader) block(statements []ast.Stmt, scope savesScope, ways savesWays, left *savesLeft) savesWays {
	for _, statement := range statements {
		if len(ways) == 0 {
			return ways
		}
		ways = self.statement(statement, scope, ways, left)
	}
	return ways
}

func (self *savesReader) statement(statement ast.Stmt, scope savesScope, ways savesWays, left *savesLeft) savesWays {
	switch statement := statement.(type) {
	case nil:
	case *ast.BlockStmt:
		return self.block(statement.List, scope, ways, left)
	case *ast.ExprStmt:
		return self.expression(statement.X, scope, ways)
	case *ast.AssignStmt:
		for _, value := range statement.Rhs {
			ways = self.expression(value, scope, ways)
		}
		for i, target := range statement.Lhs {
			var value ast.Expr
			if len(statement.Rhs) == len(statement.Lhs) {
				value = statement.Rhs[i]
			}
			ways = self.set(target, value, ways)
		}
	case *ast.BranchStmt:
		if statement.Label != nil || statement.Tok != token.BREAK && statement.Tok != token.CONTINUE {
			self.fail(statement, "goes on somewhere that isn't followed")
		}
		left.turned = left.turned.join(ways)
		return nil
	case *ast.DeclStmt:
		if declared, ok := statement.Decl.(*ast.GenDecl); ok {
			for _, spec := range declared.Specs {
				if spec, ok := spec.(*ast.ValueSpec); ok {
					for _, value := range spec.Values {
						ways = self.expression(value, scope, ways)
					}
				}
			}
		}
	case *ast.ReturnStmt:
		if len(statement.Results) == 1 && isBool(self.source.info.TypeOf(statement.Results[0])) {
			whenTrue, whenFalse := self.condition(statement.Results[0], scope, ways)
			left.join(whenTrue.join(whenFalse), whenTrue, whenFalse)
			return nil
		}
		for _, value := range statement.Results {
			ways = self.expression(value, scope, ways)
		}
		left.join(ways, ways, ways)
		return nil
	case *ast.LabeledStmt:
		return self.statement(statement.Stmt, scope, ways, left)
	case *ast.IfStmt:
		whenTrue, whenFalse := self.condition(statement.Cond, scope, self.statement(statement.Init, scope, ways, left))
		return self.block(statement.Body.List, scope, whenTrue, left).join(self.statement(statement.Else, scope, whenFalse, left))
	case *ast.ForStmt:
		ways = self.expression(statement.Cond, scope, self.statement(statement.Init, scope, ways, left))
		return ways.join(self.within(left, func() savesWays { return self.block(statement.Body.List, scope, ways, left) }))
	case *ast.RangeStmt:
		ways = self.expression(statement.X, scope, ways)
		return ways.join(self.within(left, func() savesWays { return self.block(statement.Body.List, scope, ways, left) }))
	case *ast.SwitchStmt:
		ways = self.expression(statement.Tag, scope, self.statement(statement.Init, scope, ways, left))
		return self.cases(statement.Body, scope, ways, left)
	case *ast.TypeSwitchStmt:
		return self.cases(statement.Body, scope, self.statement(statement.Assign, scope, self.statement(statement.Init, scope, ways, left), left), left)
	}
	return ways
}

func (self *savesReader) cases(body *ast.BlockStmt, scope savesScope, ways savesWays, left *savesLeft) savesWays {
	after, hasDefault := savesWays{}, false
	for _, clause := range body.List {
		clause := clause.(*ast.CaseClause)
		hasDefault = hasDefault || clause.List == nil
		within := ways
		for _, value := range clause.List {
			within = self.expression(value, scope, within)
		}
		after = after.join(self.within(left, func() savesWays { return self.block(clause.Body, scope, within, left) }))
	}
	if !hasDefault {
		after = after.join(ways)
	}
	return after
}

func (self *savesReader) expression(expression ast.Expr, scope savesScope, ways savesWays) savesWays {
	switch expression := expression.(type) {
	case *ast.ParenExpr:
		return self.expression(expression.X, scope, ways)
	case *ast.UnaryExpr:
		return self.expression(expression.X, scope, ways)
	case *ast.StarExpr:
		return self.expression(expression.X, scope, ways)
	case *ast.BinaryExpr:
		if expression.Op == token.LAND || expression.Op == token.LOR {
			whenTrue, whenFalse := self.condition(expression, scope, ways)
			return whenTrue.join(whenFalse)
		}
		return self.expression(expression.Y, scope, self.expression(expression.X, scope, ways))
	case *ast.SelectorExpr:
		ways = self.expression(expression.X, scope, ways)
		if selection := self.source.info.Selections[expression]; selection != nil && selection.Kind() == types.FieldVal && isLines(selection.Type()) &&
			!holdsLines(selection.Recv()) {
			// lines that were made before
			return self.made(expression, self.source.given[selection.Obj()], nil, ways)
		}
	case *ast.CompositeLit:
		for _, element := range expression.Elts {
			ways = self.expression(element, scope, ways)
		}
	case *ast.KeyValueExpr:
		return self.expression(expression.Value, scope, ways)
	case *ast.CallExpr:
		return self.call(expression, scope, ways).all
	}
	return ways
}

// Adds the lines that one of origins is.
func (self *savesReader) made(node ast.Node, origins []savesOrigin, scope savesScope, ways savesWays) savesWays {
	if slices.Contains(self.stack, node) {
		return ways
	}
	self.stack = append(self.stack, node)
	defer func() { self.stack = self.stack[:len(self.stack)-1] }()
	after := savesWays{}
	for _, origin := range origins {
		if object := self.source.objectOf(origin.expr); object != nil {
			if variable, ok := object.(*types.Var); ok && !variable.IsField() {
				from, within := self.source.origins(object, scope)
				after = after.join(self.made(origin.expr, from, within, ways))
				continue
			}
		}
		after = after.join(self.expression(origin.expr, scope, ways))
	}
	if len(after) == 0 {
		return ways
	}
	return after
}

func holdsLines(of types.Type) bool {
	return named(of) == "harnessSaveFacts" || named(of) == "approvalBodyLines"
}

// Whether a call of that type can add lines.
func addsLines(signature *types.Signature) bool {
	if signature.Recv() != nil && holdsLines(signature.Recv().Type()) {
		return true
	}
	for i := range signature.Params().Len() {
		if holdsLines(signature.Params().At(i).Type()) {
			return true
		}
	}
	for i := range signature.Results().Len() {
		if isLines(signature.Results().At(i).Type()) {
			return true
		}
	}
	return false
}

func (self *savesReader) call(call *ast.CallExpr, scope savesScope, ways savesWays) *savesLeft {
	source, left := self.source, &savesLeft{}
	if selector, ok := call.Fun.(*ast.SelectorExpr); ok {
		ways = self.expression(selector.X, scope, ways)
	}
	for _, arg := range call.Args {
		ways = self.expression(arg, scope, ways)
	}
	object := source.objectOf(call.Fun)
	signature, isFunction := source.info.TypeOf(call.Fun).(*types.Signature)
	if declared, ok := object.(*types.Func); ok {
		// which has its receiver too
		signature = declared.Type().(*types.Signature)
		if receiver := signature.Recv(); receiver != nil && holdsLines(receiver.Type()) && (declared.Name() == "add" || declared.Name() == "word") {
			ways = self.line(call, declared.Name() == "word", scope, ways)
			left.join(ways, ways, ways)
			return left
		}
	}
	_, isBuiltin := object.(*types.Builtin)
	_, isVariable := object.(*types.Var)
	functions := source.functionsOf(call.Fun, scope, nil)
	switch {
	case isBuiltin:
	case isFunction && addsLines(signature) || isVariable && len(functions) != 0:
		if len(functions) == 0 {
			self.fail(call, "makes lines in a function that can't be found here")
		}
		for _, function := range functions {
			ran := self.run(function, source.bind(function, call, scope), ways)
			left.join(ran.all, ran.whenTrue, ran.whenFalse)
		}
		return left
	default:
		// it may call what it is given
		for _, arg := range call.Args {
			if literal, ok := arg.(*ast.FuncLit); ok {
				ways = ways.join(self.run(savesFunction{literal: literal, scope: scope}, scope, ways).all)
			}
		}
	}
	left.join(ways, ways, ways)
	return left
}

// Adds the line of a call of add or word. One that names what is done begins the lines of that.
func (self *savesReader) line(call *ast.CallExpr, isWord bool, scope savesScope, ways savesWays) savesWays {
	after := savesWays{}
	for _, line := range self.source.texts(call.Args[0], scope, nil) {
		switch {
		case strings.Contains(line, anyWord):
			self.fail(call, "adds a line whose name isn't written down")
		case line == "act" && isWord:
			for _, act := range self.source.texts(call.Args[2], scope, nil) {
				after = after.join(ways.each(func(way *savesWay) {
					way.act = act
					way.add(line)
				}))
			}
		default:
			after = after.join(ways.each(func(way *savesWay) { way.add(line) }))
		}
	}
	return after
}

// The literals that a save's gate or the save itself can be.
func (self *savesSource) savings(expression ast.Expr, scope savesScope, seen []ast.Node) []*ast.CompositeLit {
	if slices.Contains(seen, ast.Node(expression)) {
		return nil
	}
	seen = append(slices.Clone(seen), expression)
	literals := []*ast.CompositeLit{}
	switch expression := expression.(type) {
	case *ast.ParenExpr:
		return self.savings(expression.X, scope, seen)
	case *ast.UnaryExpr:
		return self.savings(expression.X, scope, seen)
	case *ast.CompositeLit:
		if named(self.info.TypeOf(expression)) == "harnessSaving" {
			return []*ast.CompositeLit{expression}
		}
	case *ast.Ident:
		origins, within := self.origins(self.objectOf(expression), scope)
		for _, origin := range origins {
			literals = append(literals, self.savings(origin.expr, within, seen)...)
		}
	case *ast.SelectorExpr:
		// a gate's save
		return self.savings(expression.X, scope, seen)
	case *ast.CallExpr:
		for _, arg := range expression.Args {
			if named(self.info.TypeOf(arg)) == "harnessSaving" {
				literals = append(literals, self.savings(arg, scope, seen)...)
			}
		}
		if len(literals) != 0 {
			return literals
		}
		for _, function := range self.functionsOf(expression.Fun, scope, nil) {
			for _, answer := range self.answers(function.body(), 0) {
				literals = append(literals, self.savings(answer, function.scope, seen)...)
			}
		}
	}
	return literals
}

// The saves that a page may be asked for: the prompt of a run, whose name the core keeps to itself, asks nobody.
func (self *savesSource) askedSaves() map[string]bool {
	asked := map[string]bool{}
	for _, name := range self.scope.Names() {
		if held, ok := self.scope.Lookup(name).(*types.Const); ok && held.Exported() && named(held.Type()) == "HarnessSave" {
			asked[constant.StringVal(held.Val())] = true
		}
	}
	return asked
}

func (self *savesSource) fieldsOf(literal *ast.CompositeLit) map[string]ast.Expr {
	fields := map[string]ast.Expr{}
	for _, element := range literal.Elts {
		if pair, ok := element.(*ast.KeyValueExpr); ok {
			if key, ok := pair.Key.(*ast.Ident); ok {
				fields[key.Name] = pair.Value
			}
		}
	}
	return fields
}

// The names that the literal's save can have, with those that it is given later.
func (self *savesSource) namesOf(literal *ast.CompositeLit) []string {
	names := []string{}
	if save := self.fieldsOf(literal)["save"]; save != nil {
		names = self.texts(save, nil, nil)
	}
	for _, assigned := range self.saveSet {
		if slices.Contains(self.savings(assigned.Lhs[0].(*ast.SelectorExpr).X, nil, nil), literal) {
			names = append(names, self.texts(assigned.Rhs[0], nil, nil)...)
		}
	}
	return slices.DeleteFunc(names, func(name string) bool { return name == "" })
}

// Each save's questions.
func (self *savesSource) saves() (map[string]*savesQuestions, error) {
	reader := &savesReader{source: self}
	asked, questions := self.askedSaves(), map[string]savesWays{}
	askFor := func(literal *ast.CompositeLit, facts ast.Expr) {
		names := self.namesOf(literal)
		if len(names) == 0 || slices.Contains(names, anyWord) {
			reader.fail(literal, "asks for a save whose name isn't written down")
			return
		}
		for _, name := range names {
			if asked[name] {
				reader.save = name
				questions[name] = questions[name].join(reader.made(literal, []savesOrigin{{facts, 0}}, nil, newSavesWays()))
			}
		}
	}
	for _, literal := range self.literals {
		if facts := self.fieldsOf(literal)["facts"]; facts != nil {
			askFor(literal, facts)
		}
	}
	for _, assigned := range self.factsSet {
		for i, target := range assigned.Lhs {
			if !self.isField(target, "harnessSaving", "facts") {
				continue
			}
			literals := self.savings(target.(*ast.SelectorExpr).X, nil, nil)
			if len(literals) == 0 {
				reader.fail(assigned, "gives lines to a save that can't be found here")
			}
			value := assigned.Rhs[0]
			if len(assigned.Rhs) == len(assigned.Lhs) {
				value = assigned.Rhs[i]
			}
			for _, literal := range literals {
				askFor(literal, value)
			}
		}
	}
	signed := savesWays{}
	for object, function := range self.functions {
		if method, ok := object.(*types.Func); ok && method.Name() == "facts" && function.Body != nil {
			if receiver := method.Type().(*types.Signature).Recv(); receiver != nil && named(receiver.Type()) == "sidecarAct" {
				signed = reader.run(savesFunction{declared: function}, nil, newSavesWays()).all
			}
		}
	}
	if err := errors.Join(reader.failures...); err != nil {
		return nil, err
	}
	if len(questions) == 0 || len(signed) == 0 {
		return nil, errors.New("the core asks for no save, or signs nothing")
	}
	own := slices.Concat(slices.Collect(maps.Values(signedSaves))...)
	for name, acts := range signedSaves {
		questions[name] = questions[name].join(signed).only(func(act string) bool {
			// each statement is told by an act, or by its type's name
			return act != "" && len(acts) == 0 && !slices.Contains(own, act) || slices.Contains(acts, act)
		})
	}
	saves := map[string]*savesQuestions{}
	for name := range asked {
		saves[name] = questions[name].questions()
	}
	return saves, nil
}

// The ways on which nothing else is done than what is true for only.
func (self savesWays) only(only func(act string) bool) savesWays {
	kept := savesWays{}
	for key, way := range self {
		if !slices.ContainsFunc(slices.Collect(maps.Keys(way.acts)), func(act string) bool { return act != anyWord && !only(act) }) {
			kept[key] = way
		}
	}
	return kept
}

func (self savesWays) questions() *savesQuestions {
	said := map[string]map[string]map[string]bool{}
	for _, way := range self {
		// a statement that the core can't say is told by its type's name, and one alone asks nobody (signedActFacts)
		acts := slices.DeleteFunc(slices.Sorted(maps.Keys(way.acts)), func(act string) bool { return act == anyWord })
		// nor does the core ask where nothing says what is done (checkHarnessSaveFacts)
		if len(acts) == 0 {
			continue
		}
		key := strings.Join(acts, " ")
		if said[key] == nil {
			said[key] = way.acts
			continue
		}
		both := map[string]map[string]bool{}
		for _, act := range acts {
			both[act] = joinLines(said[key][act], way.acts[act])
		}
		said[key] = both
	}
	questions, beside := &savesQuestions{Alone: []savesQuestion{}}, map[string]map[string]bool{}
	for _, key := range slices.Sorted(maps.Keys(said)) {
		acts := said[key]
		delete(acts, anyWord)
		saysMore := slices.ContainsFunc(slices.Collect(maps.Values(said)), func(other map[string]map[string]bool) bool {
			return len(other) < len(acts) && !slices.ContainsFunc(slices.Collect(maps.Keys(other)), func(act string) bool { return acts[act] == nil })
		})
		if !saysMore {
			questions.Alone = append(questions.Alone, newSavesQuestion(acts))
			continue
		}
		for act, lines := range acts {
			beside[act] = joinLines(beside[act], lines)
		}
	}
	for _, question := range questions.Alone {
		for act := range question {
			delete(beside, act)
		}
	}
	questions.Beside = newSavesQuestion(beside)
	return questions
}

func newSavesQuestion(acts map[string]map[string]bool) savesQuestion {
	question := savesQuestion{}
	for act, lines := range acts {
		question[act] = slices.Sorted(maps.Keys(lines))
	}
	return question
}

func inspectAll(files []*ast.File, visit func(node ast.Node)) {
	for _, file := range files {
		ast.Inspect(file, func(node ast.Node) bool {
			visit(node)
			return true
		})
	}
}

// The text that is written there, "" for any other expression.
func writtenText(expression ast.Expr) string {
	if literal, ok := expression.(*ast.BasicLit); ok && literal.Kind == token.STRING {
		return constant.StringVal(constant.MakeFromLiteral(literal.Value, token.STRING, 0))
	}
	return ""
}

// The core's constant that a file of another package names, "" for any other expression.
func (self *savesSource) constantText(expression ast.Expr) string {
	if selector, ok := expression.(*ast.SelectorExpr); ok {
		if held, ok := self.scope.Lookup(selector.Sel.Name).(*types.Const); ok && held.Val().Kind() == constant.String {
			return constant.StringVal(held.Val())
		}
	}
	return ""
}

// Reads which saves the page's Worker lets through (pagePresenceNames).
func (self *savesData) readWorker(directory string, core *savesSource) error {
	files := token.NewFileSet()
	parsed, err := parsePageBuild(files, directory)
	if err != nil {
		return err
	}
	texts, failures := map[string]string{}, []error{}
	inspectAll(parsed, func(node ast.Node) {
		if spec, ok := node.(*ast.ValueSpec); ok && len(spec.Values) == len(spec.Names) {
			for i, name := range spec.Names {
				texts[name.Name] = writtenText(spec.Values[i])
			}
		}
	})
	inspectAll(parsed, func(node ast.Node) {
		declared, ok := node.(*ast.FuncDecl)
		if !ok || declared.Name.Name != "pagePresenceNames" {
			return
		}
		ast.Inspect(declared.Body, func(node ast.Node) bool {
			clause, ok := node.(*ast.CaseClause)
			if !ok {
				return true
			}
			for _, value := range clause.List {
				text := cmp.Or(core.constantText(value), writtenText(value))
				if name, ok := value.(*ast.Ident); ok {
					text = texts[name.Name]
				}
				if text != "" {
					self.WorkerSaves = append(self.WorkerSaves, text)
				} else if literal, ok := value.(*ast.BasicLit); !ok || literal.Value != `""` {
					failures = append(failures, fmt.Errorf("%s: a save whose name isn't written down", files.Position(value.Pos())))
				}
			}
			return true
		})
	})
	slices.Sort(self.WorkerSaves)
	if len(self.WorkerSaves) == 0 {
		failures = append(failures, errors.New("the page's Worker names no save"))
	}
	return errors.Join(failures...)
}

// Reads what the sdk's controllers have the page send, and that each statement they have signed goes by one of signedSaves.
func (self *savesData) readSdk(directory string, core *savesSource) error {
	files := token.NewFileSet()
	parsed, err := parsePageBuild(files, directory)
	if err != nil {
		return err
	}
	failures, signed := []error{}, map[string]bool{}
	inspectAll(parsed, func(node ast.Node) {
		switch node := node.(type) {
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if len(node.Values) != len(node.Names) {
					break
				}
				if text := writtenText(node.Values[i]); text != "" && strings.HasPrefix(name.Name, "sidecarPageNetwork") {
					self.NetworkAsks = append(self.NetworkAsks, text)
				}
				// the requests of one screen by their paths
				if literal, ok := node.Values[i].(*ast.CompositeLit); ok && name.Name == "sidecarPublishNamePageAsks" {
					for _, element := range literal.Elts {
						self.NetworkAsks = append(self.NetworkAsks, writtenText(element.(*ast.KeyValueExpr).Value))
					}
				}
			}
		case *ast.CompositeLit:
			selector, ok := node.Type.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "HarnessSaveStep" {
				return
			}
			fields := core.fieldsOf(node)
			save := core.constantText(fields["Save"])
			if _, isSigned := signedSaves[save]; !isSigned || fields["Facts"] != nil {
				failures = append(failures, fmt.Errorf("%s: asks for %q, of which signedSaves doesn't say what is signed", files.Position(node.Pos()), save))
			}
			signed[save] = true
		}
	})
	for save := range signedSaves {
		if !signed[save] {
			failures = append(failures, fmt.Errorf("signedSaves has %s, for which the sdk has nothing signed", save))
		}
	}
	slices.Sort(self.NetworkAsks)
	self.NetworkAsks = slices.Compact(self.NetworkAsks)
	if len(self.NetworkAsks) == 0 || self.NetworkAsks[0] == "" {
		failures = append(failures, errors.New("the sdk has the page send nothing, or something without a name"))
	}
	return errors.Join(failures...)
}

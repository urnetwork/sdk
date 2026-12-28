//go:build ignore

// Generate what ur.io's page may ask of the sidecar's view controllers.
//
// The sdk's controllers of the sidecar's screens run in ur.io's page Worker, beside the core (sidecar DESIGN.md
// §18.10). page_views.json names the ones the page may open, and this reads their openers, actions and snapshots from
// the sdk's source, and writes:
//
//	cmd/sidecarwasm/page_controllers_table_js.go   the Worker's table: each opener and action as a direct typed call.
//	                                               A call by name through reflection would keep every exported method
//	                                               of every type in the binary, which has a size gate
//	page_views.gen.json                            the same as data, with every field a snapshot carries. The key
//	                                               origin's loader takes its closed table from it (mmm's
//	                                               sidecar.ur.io/views.mjs)
//
// The controllers whose only source is the Api run in sdk.wasm, under the ur.io sign-in, with no Worker and no browser
// that was set up. account_views.json names those the same way, and this writes account_controllers_table_js.go, which
// the account host opens them from, and account_views.gen.json. Their openers are *sdk.Api's, by the name
// OpenSidecar<Name>ViewController.
//
// A controller the page may open has, for each exported method, an entry here or in the generated table:
//
//   - An action takes string, bool, int, int32, int64 and float64, and answers nothing, one of them or an error.
//   - One that names what the person saw, by a version, revision or digest, needs no entry.
//   - One listed under "asked", with the parameter that names the question that the person answers,
//     does nothing where the page asks another by now, or none.
//   - Any other is listed under "unversioned", once somebody has read that it only changes what the screen shows, or
//     that doing it on a page that is behind does no harm.
//   - One the page cannot or must not ask is listed under "left_out" with why.
//   - One under "frame" is the key origin's own frame's, which draws what must not reach the page. It may answer a
//     list of texts, and take []byte: a secret that the person typed there, which crosses beside the request's JSON.
//
// "before_admission" opens a controller in a browser that is enrolled and not admitted, for what it needs to get there.
// "after_deletion" opens one only in a browser whose network the server said is deleted, where nothing else opens.
// "after_removal" opens one also in a browser that was removed from the network and still keeps its storage.
//
// Run it with make generate_views, and make check_views to compare.

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"
)

// Where the page opens a controller, and what is written for it.
type viewsLeg struct {
	viewsPath string
	dataPath  string
	goPath    string
	// the build that has them, and the first line of its table
	tags  []string
	build string
	// the type whose method opens one, and what that method's name begins with
	owner  string
	opener string
	// what an opener takes before the owner: a context that ends with the view
	opensWithin string
	// what the table's names begin with
	prefix string
}

// Beside the core, in the page's Worker.
var pageLeg = &viewsLeg{
	viewsPath:   "page_views.json",
	dataPath:    "page_views.gen.json",
	goPath:      "cmd/sidecarwasm/page_controllers_table_js.go",
	tags:        []string{"sidecar_page"},
	build:       "js && wasm && sidecar_page && !ios_extension && !sidecar_http",
	owner:       "Sidecar",
	opener:      "Open",
	opensWithin: "ctx context.Context, ",
	prefix:      "pageController",
}

// Over the Api alone, in sdk.wasm.
var accountLeg = &viewsLeg{
	viewsPath: "account_views.json",
	dataPath:  "account_views.gen.json",
	goPath:    "account_controllers_table_js.go",
	build:     "js",
	owner:     "Api",
	opener:    "OpenSidecar",
	prefix:    "accountController",
}

// What a controller has besides its actions.
var lifecycleMethods = []string{"Start", "Stop", "Close", "AddListener", "GetSnapshot", "GetSnapshotSince"}

// A parameter with one of these names is what the person saw.
func namesWhatWasSeen(name string) bool {
	return slices.ContainsFunc([]string{"version", "revision", "digest"}, func(word string) bool {
		return name == word || strings.HasSuffix(name, "_"+word)
	})
}

// One controller of page_views.json.
type pageView struct {
	// the opener's name where it isn't Open<Name>ViewController, "" where it is
	Opener      string   `json:"opener,omitempty"`
	Unversioned []string `json:"unversioned"`
	// each one with the parameter that names the question it answers
	Asked   map[string]string `json:"asked,omitempty"`
	LeftOut map[string]string `json:"left_out,omitempty"`
	// each one with why the page doesn't have it
	Frame map[string]string `json:"frame,omitempty"`
	// why the frame alone opens it, "" for one of the page's. All that it has is then the frame's, listed or not, and the
	// page gets neither a snapshot nor a change of it
	FrameOnly string `json:"frame_only,omitempty"`
	// why it can't wait for the admission, "" where it does
	BeforeAdmission string `json:"before_admission,omitempty"`
	// why it is for a network that was deleted, "" for any other
	AfterDeletion string `json:"after_deletion,omitempty"`
	// why a browser that was removed still has it, "" for what it hasn't
	AfterRemoval string `json:"after_removal,omitempty"`
	// the rows of a window whose name does not say them: "inbox_list" to "inboxes"
	Lists map[string]string `json:"lists,omitempty"`
}

// One plain value, as text, bool, integer or number.
type viewParam struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// what the call takes, "" where the decoded value is passed as it is
	goType string
	// what the Worker passes itself, "" for a value of the page's: it has no *Api, and asks the browser's own key
	given string
}

type viewAction struct {
	Params []*viewParam `json:"params"`
	// it answers a value, beside what the snapshot shows
	Answers bool `json:"answers,omitempty"`
	method  string
	fails   bool
}

type viewController struct {
	Params  []*viewParam           `json:"params"`
	Actions map[string]*viewAction `json:"actions"`
	// the frame's own
	Frame     map[string]*viewAction `json:"frame,omitempty"`
	FrameOnly bool                   `json:"frame_only,omitempty"`
	// every field the page receives
	Fields []string `json:"fields"`
	// each window's rows, but for `x_list` with `x_rows`
	Lists map[string]string `json:"lists,omitempty"`

	opener       string
	openerParams []*viewParam
	changed      string
	// it answers what changed since a version, not only everything
	since bool
	// it opens on the enrollment alone
	beforeAdmission bool
	afterDeletion   bool
	afterRemoval    bool
}

// The sdk's declarations on the page Worker's leg.
type sdkSource struct {
	structs map[string]*ast.StructType
	methods map[string][]*ast.FuncDecl
	// the one method of each listener interface
	listeners map[string]string
	aliases   map[string]ast.Expr
}

func main() {
	check := flag.Bool("check", false, "compare against committed output without writing it")
	flag.StringVar(&pageLeg.viewsPath, "views", pageLeg.viewsPath, "the controllers the page may open in its Worker")
	flag.Parse()
	for _, leg := range []*viewsLeg{pageLeg, accountLeg} {
		if err := leg.run(*check); err != nil {
			fmt.Fprintf(os.Stderr, "Error generating the page's view controllers: %v\n", err)
			os.Exit(1)
		}
	}
}

func (self *viewsLeg) run(check bool) error {
	encoded, err := os.ReadFile(self.viewsPath)
	if err != nil {
		return err
	}
	views := map[string]*pageView{}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&views); err != nil {
		return fmt.Errorf("%s: %w", self.viewsPath, err)
	}
	source, err := readSdk("..", self.tags)
	if err != nil {
		return err
	}
	controllers := map[string]*viewController{}
	failures := []error{}
	for _, name := range slices.Sorted(maps.Keys(views)) {
		controller, err := source.controller(self, name, views[name])
		if err != nil {
			failures = append(failures, err)
			continue
		}
		controllers[name] = controller
	}
	if err := errors.Join(failures...); err != nil {
		return err
	}
	data, err := json.MarshalIndent(controllers, "", "  ")
	if err != nil {
		return err
	}
	table, err := self.goTable(controllers)
	if err != nil {
		return err
	}
	for path, output := range map[string][]byte{self.dataPath: append(data, '\n'), self.goPath: table} {
		if !check {
			if err := os.WriteFile(path, output, 0644); err != nil {
				return err
			}
			continue
		}
		if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, output) {
			return fmt.Errorf("%s is stale; run `make generate_views` and commit the result", path)
		}
	}
	return nil
}

func readSdk(directory string, tags []string) (*sdkSource, error) {
	leg := build.Default
	leg.GOOS, leg.GOARCH, leg.BuildTags, leg.CgoEnabled = "js", "wasm", tags, false
	paths, err := filepath.Glob(filepath.Join(directory, "*.go"))
	if err != nil {
		return nil, err
	}
	source := &sdkSource{
		structs:   map[string]*ast.StructType{},
		methods:   map[string][]*ast.FuncDecl{},
		listeners: map[string]string{},
		aliases:   map[string]ast.Expr{},
	}
	files := token.NewFileSet()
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
		for _, declaration := range file.Decls {
			source.add(declaration)
		}
	}
	return source, nil
}

func (self *sdkSource) add(declaration ast.Decl) {
	switch declared := declaration.(type) {
	case *ast.FuncDecl:
		if declared.Recv != nil && declared.Name.IsExported() {
			receiver := typeName(declared.Recv.List[0].Type)
			self.methods[receiver] = append(self.methods[receiver], declared)
		}
	case *ast.GenDecl:
		for _, spec := range declared.Specs {
			typed, ok := spec.(*ast.TypeSpec)
			if !ok {
				continue
			}
			switch of := typed.Type.(type) {
			case *ast.StructType:
				self.structs[typed.Name.Name] = of
			case *ast.InterfaceType:
				if methods := of.Methods.List; len(methods) == 1 && len(methods[0].Names) == 1 {
					if signature, ok := methods[0].Type.(*ast.FuncType); ok && signature.Params.NumFields() == 0 && signature.Results.NumFields() == 0 {
						self.listeners[typed.Name.Name] = methods[0].Names[0].Name
					}
				}
			default:
				self.aliases[typed.Name.Name] = typed.Type
			}
		}
	}
}

func (self *sdkSource) method(receiver string, name string) *ast.FuncDecl {
	for _, method := range self.methods[receiver] {
		if method.Name.Name == name {
			return method
		}
	}
	return nil
}

// A controller's exported methods, those of the parts it embeds among them (sidecarTeamRulesFoot): its own name goes before a
// part's.
func (self *sdkSource) methodsOf(typed string) []*ast.FuncDecl {
	methods := slices.Clone(self.methods[typed])
	declared := self.structs[typed]
	if declared == nil {
		return methods
	}
	for _, field := range declared.Fields.List {
		if len(field.Names) != 0 {
			continue
		}
		for _, method := range self.methodsOf(typeName(field.Type)) {
			if !slices.ContainsFunc(methods, func(own *ast.FuncDecl) bool { return own.Name.Name == method.Name.Name }) {
				methods = append(methods, method)
			}
		}
	}
	return methods
}

func (self *sdkSource) controller(leg *viewsLeg, name string, view *pageView) (*viewController, error) {
	failures := []error{}
	fail := func(format string, args ...any) {
		failures = append(failures, fmt.Errorf("%s: "+format, append([]any{name}, args...)...))
	}
	opener := leg.opener + upperFirst(name) + "ViewController"
	if view.Opener != "" {
		opener = view.Opener
	}
	open := self.method(leg.owner, opener)
	if open == nil {
		return nil, fmt.Errorf("%s: *sdk.%s has no %s on the leg of %s", name, leg.owner, opener, leg.goPath)
	}
	controller := &viewController{opener: opener, Params: []*viewParam{}, Actions: map[string]*viewAction{},
		Frame: map[string]*viewAction{}, FrameOnly: view.FrameOnly != "", beforeAdmission: view.BeforeAdmission != "", afterDeletion: view.AfterDeletion != "", afterRemoval: view.AfterRemoval != ""}
	if leg != pageLeg && (0 < len(view.Frame) || controller.FrameOnly || controller.beforeAdmission || controller.afterDeletion || controller.afterRemoval) {
		fail("frame, frame_only, before_admission, after_deletion and after_removal are the page Worker's")
	}
	if controller.FrameOnly && (0 < len(view.Unversioned) || controller.beforeAdmission || controller.afterDeletion || controller.afterRemoval) {
		fail("one that the frame alone opens is an admitted browser's, and has no action of the page's")
	}
	params, err := paramsOf(open.Type.Params, false)
	if err != nil {
		fail("%s: %v", opener, err)
	}
	controller.openerParams = params
	for _, param := range params {
		if leg != pageLeg && param.given != "" && param.given != "nil" {
			fail("%s: the browser's own key is the page Worker's", opener)
		}
		if param.given == "" {
			controller.Params = append(controller.Params, param)
		}
	}
	if open.Type.Results.NumFields() != 1 {
		return nil, fmt.Errorf("%s: %s does not answer a controller alone", name, opener)
	}
	typed := typeName(open.Type.Results.List[0].Type)
	if listen := self.method(typed, "AddListener"); listen != nil && listen.Type.Params.NumFields() == 1 {
		controller.changed = self.listeners[typeName(listen.Type.Params.List[0].Type)]
	}
	if controller.changed == "" {
		fail("AddListener does not take a listener of one method without arguments")
	}
	read := self.method(typed, "GetSnapshotSince")
	controller.since = read != nil
	if read == nil {
		read = self.method(typed, "GetSnapshot")
	}
	if read == nil || read.Type.Results.NumFields() != 1 {
		fail("no GetSnapshot or GetSnapshotSince(version)")
	} else {
		snapshot := typeName(read.Type.Results.List[0].Type)
		fields, err := self.fields(snapshot, "", nil)
		if err != nil {
			fail("%v", err)
		}
		controller.Fields = fields
		if !slices.Contains(fields, "version") {
			fail("%s has no version", snapshot)
		}
		windowed := func(field string) bool { return strings.HasSuffix(field, ".edits") }
		if !controller.since && slices.ContainsFunc(fields, windowed) {
			fail("%s has a windowed list, and the controller no GetSnapshotSince(version)", snapshot)
		}
		controller.Lists = view.Lists
		if err := checkNames(fields, view.Lists); err != nil {
			fail("%s: %v", snapshot, err)
		}
	}
	listed := map[string]bool{}
	for _, method := range self.methodsOf(typed) {
		if slices.Contains(lifecycleMethods, method.Name.Name) {
			if slices.Contains([]string{"Start", "Stop", "Close"}, method.Name.Name) && method.Type.Params.NumFields() != 0 {
				fail("%s hides the controller's own: give the action another name", method.Name.Name)
			}
			continue
		}
		action := lowerFirst(method.Name.Name)
		if _, leftOut := view.LeftOut[action]; leftOut {
			listed[action] = true
			continue
		}
		_, framed := view.Frame[action]
		framed = framed || controller.FrameOnly
		params, err := paramsOf(method.Type.Params, framed)
		if err != nil {
			fail("%s: %v: list it under left_out if the page does without it", action, err)
			continue
		}
		answers, fails, err := resultOf(method.Type.Results, framed)
		if err != nil || slices.ContainsFunc(params, func(param *viewParam) bool { return param.given != "" }) {
			fail("%s: takes or answers what does not cross: list it under left_out if the page does without it", action)
			continue
		}
		if framed {
			listed[action] = true
			controller.Frame[action] = &viewAction{Params: params, Answers: answers, method: method.Name.Name, fails: fails}
			continue
		}
		seen := slices.ContainsFunc(params, func(param *viewParam) bool { return namesWhatWasSeen(param.Name) })
		if asked, ok := view.Asked[action]; ok {
			listed[action] = true
			if seen || !slices.ContainsFunc(params, func(param *viewParam) bool { return param.Name == asked && param.Kind == "text" }) {
				fail("%s is listed under asked by %q, and takes no such text or a version beside it", action, asked)
			}
			seen = true
		}
		if unversioned := slices.Contains(view.Unversioned, action); unversioned == seen {
			if seen {
				fail("%s names what the person saw: take it from unversioned", action)
			} else {
				fail("%s names no version, revision or digest: list it under unversioned if it does no harm on a page that is behind", action)
			}
		} else if unversioned {
			listed[action] = true
		}
		controller.Actions[action] = &viewAction{Params: params, Answers: answers, method: method.Name.Name, fails: fails}
	}
	for _, action := range slices.Concat(view.Unversioned, slices.Collect(maps.Keys(view.Asked)), slices.Collect(maps.Keys(view.LeftOut)), slices.Collect(maps.Keys(view.Frame))) {
		if !listed[action] {
			fail("%s is listed, and the controller has no such action", action)
		}
	}
	return controller, errors.Join(failures...)
}

// The Go types that cross as they are, by the kind the page's value has.
var paramKinds = map[string]string{
	"string": "text", "bool": "bool", "int": "integer", "int32": "integer", "int64": "integer", "float64": "number",
}

// A parameter that no page fills in, by its type, with the Worker's own value for it.
var givenKinds = map[string]string{
	"Api":                          "nil",
	"sidecar.SidecarPresenceCheck": "owner.PagePresenceCheck(ctx)",
}

// The parameters of an opener or an action. Bytes cross to the frame's own actions alone.
func paramsOf(fields *ast.FieldList, framed bool) ([]*viewParam, error) {
	params := []*viewParam{}
	for _, field := range fields.List {
		typed := typeName(field.Type)
		_, pointer := field.Type.(*ast.StarExpr)
		_, plain := field.Type.(*ast.Ident)
		kind := paramKinds[typed]
		if list, ok := field.Type.(*ast.ArrayType); ok && framed && list.Len == nil && typed == "byte" {
			plain, kind = true, "bytes"
		}
		given := givenKinds[typed]
		if given != "" && pointer != (typed == "Api") {
			given = ""
		}
		if given == "" && (!plain || kind == "") {
			return nil, fmt.Errorf("a parameter of type %s does not cross", typed)
		}
		if len(field.Names) == 0 {
			return nil, errors.New("a parameter has no name")
		}
		for _, name := range field.Names {
			param := &viewParam{Name: snakeCase(name.Name), Kind: kind, given: given}
			if typed == "int" || typed == "int32" {
				param.goType = typed
			}
			params = append(params, param)
		}
	}
	return params, nil
}

// Whether a method answers a plain value, or an error. A list of texts crosses to the frame alone.
func resultOf(fields *ast.FieldList, framed bool) (answers bool, fails bool, err error) {
	switch fields.NumFields() {
	case 0:
		return false, false, nil
	case 1:
		if typed, ok := fields.List[0].Type.(*ast.Ident); ok {
			if typed.Name == "error" {
				return false, true, nil
			}
			if paramKinds[typed.Name] != "" {
				return true, false, nil
			}
		}
		if framed && typeName(fields.List[0].Type) == "StringList" {
			return true, false, nil
		}
	}
	return false, false, errors.New("a result does not cross")
}

// The page lays an answer over what it holds by its fields' names alone (ur.io's connection/snapshot.js): the rows of
// `x_list` are `x_rows` or what lists says, which names those of a window of any other name, and it keeps its `x` where
// `keep_x` is true.
func checkNames(fields []string, lists map[string]string) error {
	failures := []error{}
	windows := map[string]bool{}
	for _, field := range fields {
		if window, ok := strings.CutSuffix(field, ".edits"); ok {
			windows[window] = true
			rows, named := lists[window]
			if !named {
				rows = strings.TrimSuffix(window, "list") + "rows"
			}
			if !slices.Contains(fields, rows) || !named && (strings.Contains(window, ".") || !strings.HasSuffix(window, "list")) {
				failures = append(failures, fmt.Errorf("name the rows of %s under lists", window))
			}
		}
		if kept, ok := strings.CutPrefix(field, "keep_"); ok && !slices.Contains(fields, kept) {
			failures = append(failures, fmt.Errorf("%s names no field that is kept", field))
		}
	}
	for _, window := range slices.Sorted(maps.Keys(lists)) {
		if !windows[window] {
			failures = append(failures, fmt.Errorf("%s is under lists, and is no window", window))
		}
	}
	return errors.Join(failures...)
}

// Every field of the type's JSON, as a path. A list is its element's. A row may hold rows of its own kind, as a connected
// harness holds its sessions, and those hold none: their fields are named once, and what lies deeper is not.
func (self *sdkSource) fields(name string, path string, within []string) ([]string, error) {
	held := 0
	for _, holder := range within {
		if holder == name {
			held += 1
		}
	}
	if 2 <= held {
		return nil, nil
	}
	within = append(slices.Clone(within), name)
	structure, ok := self.structs[name]
	if !ok {
		if alias, ok := self.aliases[name]; ok {
			return self.fields(typeName(alias), path, within)
		}
		return nil, nil
	}
	paths := []string{}
	for _, field := range structure.Fields.List {
		typed := typeName(field.Type)
		if len(field.Names) == 0 {
			// a list embeds exportedList of its element, and nothing else is embedded in a snapshot
			index, ok := field.Type.(*ast.IndexExpr)
			if !ok || typed != "exportedList" {
				return nil, fmt.Errorf("%s embeds %s", name, typed)
			}
			return self.fields(typeName(index.Index), path, within)
		}
		for _, fieldName := range field.Names {
			if !fieldName.IsExported() {
				continue
			}
			tag := ""
			if field.Tag != nil {
				tag = reflect.StructTag(strings.Trim(field.Tag.Value, "`")).Get("json")
			}
			jsonName, _, _ := strings.Cut(tag, ",")
			if jsonName == "-" {
				continue
			}
			if jsonName == "" {
				return nil, fmt.Errorf("%s.%s has no json name", name, fieldName.Name)
			}
			paths = append(paths, path+jsonName)
			inner, err := self.fields(typed, path+jsonName+".", within)
			if err != nil {
				return nil, err
			}
			paths = append(paths, inner...)
		}
	}
	return paths, nil
}

func (self *viewsLeg) goTable(controllers map[string]*viewController) ([]byte, error) {
	var output bytes.Buffer
	fmt.Fprintf(&output, `//go:build %s

// Code generated by gen_views.go from the sdk's source and %s. DO NOT EDIT.

package main
`, self.build, self.viewsPath)
	if 0 < len(controllers) {
		imports := `"github.com/urnetwork/sdk"`
		if self.opensWithin != "" {
			imports = "(\n\"context\"\n\n" + imports + "\n)"
		}
		fmt.Fprintf(&output, "\nimport %s\n", imports)
	}
	fmt.Fprintf(&output, `
// The listeners of the controllers below, each one function.
type %sListener func()
`, self.prefix)
	changed := map[string]bool{}
	for _, controller := range controllers {
		changed[controller.changed] = true
	}
	for _, method := range slices.Sorted(maps.Keys(changed)) {
		fmt.Fprintf(&output, "\nfunc (self %sListener) %s() { self() }\n", self.prefix, method)
	}
	// all of it is plain data: a map's entries would be code that runs at every start
	fmt.Fprintf(&output, "\n// Every controller the page may open.\nvar %[1]sTable = []%[1]sOpener{\n", self.prefix)
	for _, name := range slices.Sorted(maps.Keys(controllers)) {
		controller := controllers[name]
		params := self.goParams(controller.Params)
		fmt.Fprintf(&output, "{\nname: %q,\nparams: %s,\nactions: %sActions{\n", name, params, self.prefix)
		self.goActions(&output, controller.Actions)
		if 0 < len(controller.Frame) {
			fmt.Fprintf(&output, "},\nframe: %sActions{\n", self.prefix)
			self.goActions(&output, controller.Frame)
		}
		opens := ""
		if controller.FrameOnly {
			opens = "frameOnly: true,\n"
		}
		if controller.beforeAdmission {
			opens = "beforeAdmission: true,\n"
		}
		if controller.afterDeletion {
			opens += "afterDeletion: true,\n"
		}
		if controller.afterRemoval {
			opens += "afterRemoval: true,\n"
		}
		all := maps.Clone(controller.Actions)
		maps.Copy(all, controller.Frame)
		snapshotCall, unchanged := "GetSnapshot()", ""
		if controller.since {
			// some answer nothing where nothing changed
			snapshotCall, unchanged = "GetSnapshotSince(version)", "if snapshot == nil {\nreturn nil, version\n}\n"
		}
		fmt.Fprintf(&output, `},
%[6]sopen: func(%[7]sowner *sdk.%[2]s, args %[1]sArgs) *%[1]sCalls {
	controller := owner.%[3]s(%[4]s)
	if controller == nil {
		return nil
	}
	return &%[1]sCalls{
		lifecycle: controller,
		listen: func(changed func()) sdk.Sub { return controller.AddListener(%[1]sListener(changed)) },
		since: func(version int64) (any, int64) {
			snapshot := controller.%[5]s
%[8]s			return snapshot, snapshot.Version
		},
		act: func(action string, args %[1]sArgs) (any, error) {
			switch action {
`, self.prefix, self.owner, controller.opener, goArgs(controller.openerParams), snapshotCall, opens, self.opensWithin, unchanged)
		for _, name := range slices.Sorted(maps.Keys(all)) {
			action := all[name]
			call := fmt.Sprintf("controller.%s(%s)", action.method, goArgs(action.Params))
			switch {
			case action.fails:
				call = "return nil, " + call
			case action.Answers:
				call = "return " + call + ", nil"
			}
			fmt.Fprintf(&output, "case %q:\n%s\n", name, call)
		}
		output.WriteString("}\nreturn nil, nil\n},\n}\n},\n},\n")
	}
	output.WriteString("}\n")
	return format.Source(output.Bytes())
}

func (self *viewsLeg) goActions(output *bytes.Buffer, actions map[string]*viewAction) {
	for _, action := range slices.Sorted(maps.Keys(actions)) {
		fmt.Fprintf(output, "{%q, %s},\n", action, self.goParams(actions[action].Params))
	}
}

func (self *viewsLeg) goParams(params []*viewParam) string {
	if len(params) == 0 {
		return "nil"
	}
	parts := []string{}
	for _, param := range params {
		parts = append(parts, fmt.Sprintf("{%q, %sArg%s}", param.Name, self.prefix, upperFirst(param.Kind)))
	}
	return self.prefix + "Params{" + strings.Join(parts, ", ") + "}"
}

func goArgs(params []*viewParam) string {
	parts := []string{}
	for _, param := range params {
		part := fmt.Sprintf("args.%s(%q)", param.Kind, param.Name)
		if param.goType != "" {
			part = param.goType + "(" + part + ")"
		}
		if param.given != "" {
			part = param.given
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, ", ")
}

// The name of a type under its pointers, slices and type arguments.
func typeName(expression ast.Expr) string {
	switch typed := expression.(type) {
	case *ast.Ident:
		return typed.Name
	case *ast.StarExpr:
		return typeName(typed.X)
	case *ast.ArrayType:
		return typeName(typed.Elt)
	case *ast.IndexExpr:
		return typeName(typed.X)
	case *ast.SelectorExpr:
		return typeName(typed.X) + "." + typed.Sel.Name
	}
	return fmt.Sprintf("%T", expression)
}

func upperFirst(name string) string {
	return strings.ToUpper(name[:1]) + name[1:]
}

func lowerFirst(name string) string {
	return strings.ToLower(name[:1]) + name[1:]
}

func snakeCase(name string) string {
	var words strings.Builder
	for i, letter := range name {
		if unicode.IsUpper(letter) && 0 < i {
			words.WriteByte('_')
		}
		words.WriteRune(unicode.ToLower(letter))
	}
	return words.String()
}

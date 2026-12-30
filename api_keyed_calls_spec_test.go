package sdk

// The sdk's keyed calls against the pinned connect spec
// (js/connect-spec-pin/bringyour.yml). A call made as a connect
// IdempotentOperation is sent again with its key while its outcome is unknown,
// and may have two copies on their way at once, so its route must run a key
// once. The spec documents the key on exactly the routes that do (server
// api/route_idempotency_spec_test.go). The calls are derived from the sdk's
// sources, so a new one is covered the moment it is written.

import (
	"go/ast"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Keyed calls whose route documents no key, and why their copies are safe.
var sdkKeyedCallsWithoutADocumentedKey = map[string]string{
	"/auth/code-login":                  "the body's request_id is the key: the server spends a code once for each request id, and answers a repeat with the same session",
	"/subscription/stripe/trial-answer": "the subscription the answer names is the key: the server makes one paid plan for it and charges that once, also when two answers come at the same time",
	// a network's name and its address: a repeat does nothing twice, and its answer is as true as the first
	"/names/claim":               "the body's act_id is the key: the server makes one case for it, and answers a repeat with that case",
	"/names/report":              "the body's act_id is the key: the server keeps one report for it",
	"/names/case-act":            "the body's act_id is the key: the server does an act once in its case, and answers a repeat with the case",
	"/names/case":                "it reads a case and changes nothing",
	"/network/name/x-start":      "it changes nothing of the network's: each copy begins an attempt at X of its own, and one that nobody goes on with ends by itself",
	"/network/name/show-handle":  "it sets the switch to the value in the body",
	"/network/dns/alias-claim":   "the server answers a claim of the alias that the network has with that alias",
	"/network/dns/alias-release": "the server answers a release of an alias that is retiring with that alias, and its time stays",
}

// Functions that make an operation for a call whose path another function
// holds, and that path.
var sdkOperationsSentElsewhere = map[string]string{
	// the rotation of the loop's request, sent by rotateClientExit
	"deviceUniqueExit.run": "/network/client-exit/rotate",
}

// Whether node calls a function or method of one of the names.
func sdkCallsAny(node ast.Node, names map[string]bool) bool {
	found := false
	ast.Inspect(node, func(node ast.Node) bool {
		if call, ok := node.(*ast.CallExpr); ok {
			switch function := call.Fun.(type) {
			case *ast.SelectorExpr:
				found = found || names[function.Sel.Name]
			case *ast.Ident:
				found = found || names[function.Name]
			}
		}
		return !found
	})
	return found
}

// A function's name, a method's with its receiver's type before it.
func sdkFunctionName(function *ast.FuncDecl) string {
	if function.Recv == nil || len(function.Recv.List) == 0 {
		return function.Name.Name
	}
	receiver := function.Recv.List[0].Type
	if pointer, ok := receiver.(*ast.StarExpr); ok {
		receiver = pointer.X
	}
	if name, ok := receiver.(*ast.Ident); ok {
		return name.Name + "." + function.Name.Name
	}
	return function.Name.Name
}

// Every value that function gives the variable name. One that isn't written
// there, as a parameter's, is told by an expression that is no text.
func sdkValuesOf(function *ast.FuncDecl, name string) []ast.Expr {
	values := []ast.Expr{}
	give := func(names []ast.Expr, given []ast.Expr, plain bool) {
		for i, each := range names {
			if ident, ok := each.(*ast.Ident); !ok || ident.Name != name {
				continue
			}
			if plain && len(names) == len(given) {
				values = append(values, given[i])
			} else {
				values = append(values, each)
			}
		}
	}
	ast.Inspect(function, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.AssignStmt:
			give(node.Lhs, node.Rhs, node.Tok == token.ASSIGN || node.Tok == token.DEFINE)
		case *ast.ValueSpec:
			names := []ast.Expr{}
			for _, each := range node.Names {
				names = append(names, each)
			}
			give(names, node.Values, true)
		case *ast.RangeStmt:
			give([]ast.Expr{node.Key, node.Value}, nil, false)
		case *ast.Field:
			for _, each := range node.Names {
				give([]ast.Expr{each}, nil, false)
			}
		case *ast.UnaryExpr:
			// whoever has its address may set it
			if node.Op == token.AND {
				give([]ast.Expr{node.X}, nil, false)
			}
		}
		return true
	})
	return values
}

// The sdk's functions with a body, and the values of its named constants.
type sdkSources struct {
	fset      *token.FileSet
	functions []*ast.FuncDecl
	constants map[string][]ast.Expr
	// the functions that make an operation, by the name they are called with
	makes map[string]bool
	// the keyed calls that are given their path, by their function's whole
	// name: which of its arguments that is
	forwards map[string]int
}

// The paths that expr, in function, can be: a text, or a constant or a
// variable of function that is nothing but texts. parameter is the place of the
// function's own parameter where expr is that and never set: its callers name
// the path then. Neither for a path that is made in any other way.
func (self *sdkSources) paths(function *ast.FuncDecl, expr ast.Expr) (paths []string, parameter int) {
	values := []ast.Expr{expr}
	if name, ok := expr.(*ast.Ident); ok {
		values = sdkValuesOf(function, name.Name)
		if len(values) == 0 {
			values = self.constants[name.Name]
		}
		place := 0
		for _, field := range function.Type.Params.List {
			for _, each := range field.Names {
				if len(values) == 1 && values[0] == ast.Expr(each) {
					return nil, place
				}
				place++
			}
		}
	}
	for _, value := range values {
		literal, ok := value.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return nil, -1
		}
		text, err := strconv.Unquote(literal.Value)
		if err != nil || !strings.HasPrefix(text, "/") {
			return nil, -1
		}
		path, _, _ := strings.Cut(text, "?")
		paths = append(paths, path)
	}
	return paths, -1
}

// What is joined to the api's url in node, `apiUrl+path` or
// `fmt.Sprintf("%s%s", apiUrl, path)`.
func sdkJoinedToApiUrlIn(node ast.Node) []ast.Expr {
	isApiUrl := func(expr ast.Expr) bool {
		selector, ok := expr.(*ast.SelectorExpr)
		return ok && selector.Sel.Name == "apiUrl"
	}
	joined := []ast.Expr{}
	ast.Inspect(node, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.BinaryExpr:
			if node.Op == token.ADD && isApiUrl(node.X) {
				joined = append(joined, node.Y)
			}
		case *ast.CallExpr:
			if len(node.Args) != 3 || !isApiUrl(node.Args[1]) {
				return true
			}
			if format, ok := node.Args[0].(*ast.BasicLit); ok && format.Value == `"%s%s"` {
				joined = append(joined, node.Args[2])
			}
		}
		return true
	})
	return joined
}

// The urls in node, a part of function: those of sdkApiUrlsIn, and every path
// that is joined to the api's url.
func (self *sdkSources) urlsIn(function *ast.FuncDecl, node ast.Node) []*sdkApiUrl {
	urls := sdkApiUrlsIn(self.fset, node)
	for _, joined := range sdkJoinedToApiUrlIn(node) {
		paths, _ := self.paths(function, joined)
		for _, path := range paths {
			urls = append(urls, &sdkApiUrl{path: path, position: self.fset.Position(joined.Pos()).String()})
		}
	}
	return urls
}

// Whether expr, in function, makes an operation, or is of a variable of
// function that was given one.
func (self *sdkSources) isKeyed(function *ast.FuncDecl, expr ast.Expr) bool {
	if sdkCallsAny(expr, self.makes) {
		return true
	}
	keyed := false
	ast.Inspect(expr, func(node ast.Node) bool {
		if name, ok := node.(*ast.Ident); ok {
			keyed = keyed || slices.ContainsFunc(sdkValuesOf(function, name.Name), func(value ast.Expr) bool {
				return sdkCallsAny(value, self.makes)
			})
		}
		return !keyed
	})
	return keyed
}

// The argument of call, in function, that is the url of a keyed post, nil when
// call is none. The raw function is given to HttpPostWithRawFunction, made there
// or a variable, or is called itself.
func (self *sdkSources) keyedUrl(function *ast.FuncDecl, call *ast.CallExpr) ast.Expr {
	if len(call.Args) < 3 {
		return nil
	}
	switch called := call.Fun.(type) {
	case *ast.Ident:
		if self.isKeyed(function, called) {
			return call.Args[1]
		}
	case *ast.SelectorExpr:
		if called.Sel.Name != "HttpPostWithRawFunction" {
			return nil
		}
		_, variable := call.Args[1].(*ast.Ident)
		if variable && sdkCallsAny(function.Body, self.makes) || self.isKeyed(function, call.Args[1]) {
			return call.Args[2]
		}
	}
	return nil
}

// The path that call, in function, gives a function of forwards, nil when it
// calls none: a plain function, or another method of the same receiver.
func (self *sdkSources) forwardedPath(function *ast.FuncDecl, call *ast.CallExpr) ast.Expr {
	name := ""
	switch called := call.Fun.(type) {
	case *ast.Ident:
		name = called.Name
	case *ast.SelectorExpr:
		receiver, ok := called.X.(*ast.Ident)
		if !ok || function.Recv == nil || len(function.Recv.List[0].Names) == 0 || function.Recv.List[0].Names[0].Name != receiver.Name {
			return nil
		}
		typeName, _, _ := strings.Cut(sdkFunctionName(function), ".")
		name = typeName + "." + called.Sel.Name
	}
	place, ok := self.forwards[name]
	if !ok || len(call.Args) <= place {
		return nil
	}
	return call.Args[place]
}

// Finds the functions that send a keyed call to a path they are given, and
// those that give one of them a path they are given themselves.
func (self *sdkSources) findForwards() {
	for found := true; found; {
		found = false
		for _, function := range self.functions {
			name := sdkFunctionName(function)
			if _, ok := self.forwards[name]; ok {
				continue
			}
			ast.Inspect(function.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				given := []ast.Expr{}
				if url := self.keyedUrl(function, call); url != nil {
					given = sdkJoinedToApiUrlIn(url)
				}
				if path := self.forwardedPath(function, call); path != nil {
					given = append(given, path)
				}
				for _, path := range given {
					if _, parameter := self.paths(function, path); 0 <= parameter {
						self.forwards[name] = parameter
						found = true
					}
				}
				return true
			})
		}
	}
}

// The urls of the sdk's keyed calls. A call is keyed when the raw function it
// posts with is an operation's, made in the call or before it in the same
// function, there or in a helper that returns it. A path that such a call is
// given is the one each of its callers names.
func sdkKeyedApiUrls(t *testing.T, sdkDir string) []*sdkApiUrl {
	t.Helper()
	sources := &sdkSources{
		fset:      token.NewFileSet(),
		constants: map[string][]ast.Expr{},
		makes:     map[string]bool{"NewIdempotentOperation": true},
		forwards:  map[string]int{},
	}
	for _, file := range sdkSourceFiles(t, sources.fset, sdkDir) {
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Body != nil {
					sources.functions = append(sources.functions, decl)
				}
			case *ast.GenDecl:
				for _, spec := range decl.Specs {
					if values, ok := spec.(*ast.ValueSpec); ok && decl.Tok == token.CONST && len(values.Names) == len(values.Values) {
						for i, name := range values.Names {
							sources.constants[name.Name] = append(sources.constants[name.Name], values.Values[i])
						}
					}
				}
			}
		}
	}
	sources.findForwards()
	isForward := func(function *ast.FuncDecl) bool {
		_, ok := sources.forwards[sdkFunctionName(function)]
		return ok
	}

	urls := []*sdkApiUrl{}
	// helpers first: they make an operation, and their callers name the path
	helpers := map[string]bool{}
	for _, function := range sources.functions {
		if isForward(function) || !sdkCallsAny(function.Body, sources.makes) || 0 < len(sources.urlsIn(function, function.Body)) {
			continue
		}
		if path, ok := sdkOperationsSentElsewhere[sdkFunctionName(function)]; ok {
			urls = append(urls, &sdkApiUrl{path: path, position: sources.fset.Position(function.Pos()).String()})
			continue
		}
		helpers[function.Name.Name] = true
	}
	for name := range helpers {
		sources.makes[name] = true
	}

	calledHelpers := map[string]bool{}
	for _, function := range sources.functions {
		keyedUrls := []*sdkApiUrl{}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			if url := sources.keyedUrl(function, call); url != nil {
				keyedUrls = append(keyedUrls, sources.urlsIn(function, url)...)
			}
			if given := sources.forwardedPath(function, call); given != nil {
				paths, parameter := sources.paths(function, given)
				position := sources.fset.Position(call.Pos()).String()
				if len(paths) == 0 && parameter < 0 {
					t.Errorf("%s (%s) makes a keyed call, and its path was not found", sdkFunctionName(function), position)
				}
				for _, path := range paths {
					urls = append(urls, &sdkApiUrl{path: path, position: position})
				}
			}
			return true
		})
		if helpers[function.Name.Name] || isForward(function) || !sdkCallsAny(function.Body, sources.makes) {
			continue
		}
		for name := range helpers {
			if sdkCallsAny(function.Body, map[string]bool{name: true}) {
				calledHelpers[name] = true
			}
		}
		if len(keyedUrls) == 0 {
			if _, ok := sdkOperationsSentElsewhere[sdkFunctionName(function)]; !ok {
				t.Errorf("%s makes an operation, and no path was found for it", sdkFunctionName(function))
			}
		}
		urls = append(urls, keyedUrls...)
	}
	for name := range helpers {
		if !calledHelpers[name] {
			t.Errorf("%s makes an operation, and no call of it was found", name)
		}
	}
	return urls
}

// Every keyed call goes to a route that takes a key, as the pinned spec of the
// api or of a sidecar's routes documents it, but for the listed ones, which have another reason to be safe.
// A listed route whose spec documents the key is no exception any more.
func TestKeyedCallsGoToRoutesThatDocumentTheKey(t *testing.T) {
	const keyRef = "#/components/parameters/UrIdempotencyKey"
	specs := []map[string]any{
		testSpecMap(t, readConnectSpecPin(t), "paths"),
		testSpecMap(t, readSpecPin(t, sidecarSpecPinPath), "paths"),
	}
	documented := func(path string) bool {
		return slices.ContainsFunc(specs, func(paths map[string]any) bool {
			operations, _ := paths[path].(map[string]any)
			operation, _ := operations["post"].(map[string]any)
			parameters, _ := operation["parameters"].([]any)
			return slices.ContainsFunc(parameters, func(parameter any) bool {
				fields, _ := parameter.(map[string]any)
				return fields["$ref"] == keyRef
			})
		})
	}

	called := map[string]bool{}
	for _, url := range sdkKeyedApiUrls(t, ".") {
		called[url.path] = true
		if strings.Contains(url.path, "%") {
			t.Errorf("the keyed call %s (%s) has a parameter in its path, which this test does not look up", url.path, url.position)
			continue
		}
		if _, ok := sdkKeyedCallsWithoutADocumentedKey[url.path]; !ok && !documented(url.path) {
			t.Errorf("the sdk sends %s (%s) with an idempotency key, and neither pinned spec documents one there", url.path, url.position)
		}
	}
	for path := range sdkKeyedCallsWithoutADocumentedKey {
		if !called[path] || documented(path) {
			t.Errorf("%s is listed as a keyed call without a documented key: called with a key %t, documented %t", path, called[path], documented(path))
		}
	}
	// the scan finds every form a keyed call has in the sources
	for _, path := range []string{
		"/auth/network-create",
		"/auth/network-delete",
		"/network/auth-client",
		"/network/client-exit/rotate",
		"/network/team-delete",
		"/network/name/claim",
		"/network/name/claim-cancel",
		"/pay/crypto/intent",
		"/subscription/stripe/payment-sheet",
		"/sn/claim-relay/claim-now",
	} {
		if !called[path] {
			t.Errorf("the scan did not find the keyed call %s", path)
		}
	}
	if len(called) < 25 {
		t.Errorf("the scan found %d keyed routes, fewer than the sdk calls", len(called))
	}
}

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

	// the network's name (nameApiPost), whose routes keep no record of a key
	"/network/name/x-start":      "it begins one more sign-in at X, and claims nothing",
	"/network/name/x-finish":     "the server ends an attempt once, and claims nothing by it",
	"/network/name/claim":        "the server claims only what the person was shown, one copy after the other, and a second one finds it changed, or binds the same account to the network's own name again",
	"/network/name/claim-cancel": "a second copy finds the claim ended",
	"/network/name/hand-over":    "a second copy finds the claim ended",
	"/network/name/object":       "a second copy finds the objection made",
	"/network/name/show-handle":  "it sets a value",
	"/names/claim":               "the body's act_id is the key",
	"/names/report":              "the body's act_id is the key",
	"/names/case":                "it only reads",
	"/names/case-act":            "the body's act_id is the key",
	"/network/dns/alias-claim":   "a second copy is answered with the address that the first one claimed",
	"/network/dns/alias-release": "a second copy is answered with the address that already ends",
}

// Functions that make an operation for a call whose path another function
// holds, or that write the path in another way, and its paths.
var sdkOperationsSentElsewhere = map[string][]string{
	// the rotation of the loop's request, sent by rotateClientExit
	"deviceUniqueExit.run": {"/network/client-exit/rotate"},
	// the account's or a Team's
	"Api.requestDeletion":                  {"/auth/network-delete", "/network/team-delete"},
	"sidecarComputePlansApiSource.invoice": {"/pay/crypto/intent"},
	// its callers name one of the names routes, every one but the one it only reads
	"nameApiPost": sdkNamePostRoutes,
}

// The names routes that a call posts to. They are written out here, since the
// packet tunnel's build has no names calls. TestEveryNamesRouteIsAKeyedCall
// holds them to the constants.
var sdkNamePostRoutes = []string{
	"/network/name/x-start",
	"/network/name/x-finish",
	"/network/name/claim",
	"/network/name/claim-cancel",
	"/network/name/hand-over",
	"/network/name/object",
	"/network/name/show-handle",
	"/names/claim",
	"/names/report",
	"/names/case",
	"/names/case-act",
	"/network/dns/alias-claim",
	"/network/dns/alias-release",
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

// The urls of the sdk's keyed calls. A call is keyed when the raw function it
// posts with is an operation's, made in the call or before it in the same
// function, there or in a helper that returns it.
func sdkKeyedApiUrls(t *testing.T, sdkDir string) []*sdkApiUrl {
	t.Helper()
	fset := token.NewFileSet()
	functions := []*ast.FuncDecl{}
	for _, file := range sdkSourceFiles(t, fset, sdkDir) {
		for _, decl := range file.Decls {
			if function, ok := decl.(*ast.FuncDecl); ok && function.Body != nil {
				functions = append(functions, function)
			}
		}
	}

	makes := map[string]bool{"NewIdempotentOperation": true}
	urls := []*sdkApiUrl{}
	// helpers first: they make an operation, and their callers name the path
	helpers := map[string]bool{}
	for _, function := range functions {
		if !sdkCallsAny(function.Body, makes) || 0 < len(sdkApiUrlsIn(fset, function.Body)) {
			continue
		}
		if paths, ok := sdkOperationsSentElsewhere[sdkFunctionName(function)]; ok {
			for _, path := range paths {
				urls = append(urls, &sdkApiUrl{path: path, position: fset.Position(function.Pos()).String()})
			}
			continue
		}
		helpers[function.Name.Name] = true
	}
	for name := range helpers {
		makes[name] = true
	}

	calledHelpers := map[string]bool{}
	for _, function := range functions {
		if helpers[function.Name.Name] || !sdkCallsAny(function.Body, makes) {
			continue
		}
		for name := range helpers {
			if sdkCallsAny(function.Body, map[string]bool{name: true}) {
				calledHelpers[name] = true
			}
		}
		keyedUrls := []*sdkApiUrl{}
		ast.Inspect(function.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok || len(call.Args) < 3 {
				return true
			}
			if selector, ok := call.Fun.(*ast.SelectorExpr); !ok || selector.Sel.Name != "HttpPostWithRawFunction" {
				return true
			}
			// the raw function: made here, or a variable of this function
			_, variable := call.Args[1].(*ast.Ident)
			if variable || sdkCallsAny(call.Args[1], makes) {
				keyedUrls = append(keyedUrls, sdkApiUrlsIn(fset, call.Args[2])...)
			}
			return true
		})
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

// Every keyed call goes to a route that takes a key, as the pinned spec
// documents it, but for the listed ones, which have another reason to be safe.
// A listed route whose spec documents the key is no exception any more.
func TestKeyedCallsGoToRoutesThatDocumentTheKey(t *testing.T) {
	const keyRef = "#/components/parameters/UrIdempotencyKey"
	paths := testSpecMap(t, readConnectSpecPin(t), "paths")
	documented := func(path string) bool {
		operations, _ := paths[path].(map[string]any)
		operation, _ := operations["post"].(map[string]any)
		parameters, _ := operation["parameters"].([]any)
		return slices.ContainsFunc(parameters, func(parameter any) bool {
			fields, _ := parameter.(map[string]any)
			return fields["$ref"] == keyRef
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
			t.Errorf("the sdk sends %s (%s) with an idempotency key, and the pinned spec documents none there", url.path, url.position)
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
		"/network/auth-client",
		"/network/client-exit/rotate",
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

// A names route added to the constants is among the keyed calls, or it is the
// one that is only read (nameApiGet).
func TestEveryNamesRouteIsAKeyedCall(t *testing.T) {
	routes := []string{}
	for _, file := range sdkSourceFiles(t, token.NewFileSet(), ".") {
		ast.Inspect(file, func(node ast.Node) bool {
			value, ok := node.(*ast.ValueSpec)
			if !ok {
				return true
			}
			for i, name := range value.Names {
				if !strings.HasPrefix(name.Name, "nameRoute") || len(value.Values) <= i {
					continue
				}
				literal, ok := value.Values[i].(*ast.BasicLit)
				if !ok {
					t.Errorf("%s is no literal", name.Name)
					continue
				}
				route, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				routes = append(routes, route)
			}
			return true
		})
	}
	want := append([]string{"/network/name"}, sdkNamePostRoutes...)
	slices.Sort(routes)
	slices.Sort(want)
	if !slices.Equal(routes, want) {
		t.Errorf("the names routes are %q, and the keyed calls know %q", routes, want)
	}
}

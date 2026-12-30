package sdk

// The sdk's api urls are checked against the pinned server's route table
// (testdata/server-route-pin.txt, api_server_route_pin_test.go), so a route the
// server removes fails here, once the pin moves past the removal, instead of
// 404ing in production (UPGRADE.md S6, §4.7); go run ./tools/serverroutepin
// check lists the removal before then. The urls are derived from the sdk
// sources -- every fmt.Sprintf("%s/...", apiUrl) -- rather than a hand-written
// list, so a new call is covered the moment it is written.

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// one api url the sdk builds
type sdkApiUrl struct {
	// the format's path, without the query, e.g. "/key/%s/history"
	path     string
	position string
}

// sdkApiUrls scans the non-test go files in sdkDir for urls built on the api
// base url: fmt.Sprintf calls whose format starts with "%s/" and whose first
// argument is apiUrl (a field or a local). Other bases (the network space
// service url, the sn artifact host) are not the api server's.
func sdkApiUrls(t *testing.T, sdkDir string) []*sdkApiUrl {
	t.Helper()
	fset := token.NewFileSet()
	urls := []*sdkApiUrl{}
	for _, file := range sdkSourceFiles(t, fset, sdkDir) {
		urls = append(urls, sdkApiUrlsIn(fset, file)...)
	}
	return urls
}

// The non-test go files in sdkDir, parsed.
func sdkSourceFiles(t *testing.T, fset *token.FileSet, sdkDir string) []*ast.File {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(sdkDir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	files := []*ast.File{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	return files
}

// The urls sdkApiUrls looks for, in one node.
func sdkApiUrlsIn(fset *token.FileSet, node ast.Node) []*sdkApiUrl {
	urls := []*sdkApiUrl{}
	ast.Inspect(node, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok || len(call.Args) < 2 {
			return true
		}
		if selector, ok := call.Fun.(*ast.SelectorExpr); !ok || selector.Sel.Name != "Sprintf" {
			return true
		}
		literal, ok := call.Args[0].(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		format, err := strconv.Unquote(literal.Value)
		if err != nil || !strings.HasPrefix(format, "%s/") {
			return true
		}
		base := ""
		switch baseExpr := call.Args[1].(type) {
		case *ast.SelectorExpr:
			base = baseExpr.Sel.Name
		case *ast.Ident:
			base = baseExpr.Name
		}
		if base != "apiUrl" {
			return true
		}
		path, _, _ := strings.Cut(strings.TrimPrefix(format, "%s"), "?")
		urls = append(urls, &sdkApiUrl{
			path:     path,
			position: fset.Position(call.Pos()).String(),
		})
		return true
	})
	return urls
}

// The server's routes, each "METHOD pattern" as the route pin holds it,
// compiled and keyed by pattern: a url is routed when a route of any method
// matches its path. A pattern is a regular expression over the path, e.g.
// "/key/([^/]+)/history", anchored as the server's router anchors it.
func serverRoutePatterns(t *testing.T, routes []string) map[string]*regexp.Regexp {
	t.Helper()
	patterns := map[string]*regexp.Regexp{}
	for _, route := range routes {
		_, path, found := strings.Cut(route, " ")
		if !found {
			t.Fatalf("server route %q is not \"METHOD pattern\"", route)
		}
		pattern, err := regexp.Compile("^" + path + "$")
		if err != nil {
			t.Fatalf("server route %q is not a valid pattern: %s", route, err)
		}
		patterns[path] = pattern
	}
	if len(patterns) == 0 {
		t.Fatal("no server routes")
	}
	return patterns
}

// unroutedSdkApiUrls returns the sdk urls no server route serves, with a
// sample value standing in for each format verb.
func unroutedSdkApiUrls(urls []*sdkApiUrl, routes map[string]*regexp.Regexp) []*sdkApiUrl {
	sample := strings.NewReplacer("%s", "x", "%d", "1", "%v", "x")
	unrouted := []*sdkApiUrl{}
	for _, url := range urls {
		samplePath := sample.Replace(url.path)
		routed := false
		for _, pattern := range routes {
			if pattern.MatchString(samplePath) {
				routed = true
				break
			}
		}
		if !routed {
			unrouted = append(unrouted, url)
		}
	}
	return unrouted
}

// Urls the sdk calls ahead of the server: the spec marks their operations
// `x-status: planned` (connect api/bringyour.yml) until a later server change
// routes them. While the pinned server does not route one it is logged, not
// failed, so the sdk can lead the server by one deploy, as the spec does.
// Remove an entry, with the spec's marker, once the pinned server routes it.
// The 16 urls it held until 2026-12-21 are routed by server main, and
// production serves them (owner 2026-12-21). They were the Top 200 claim's
// routes, the payout wallet disconnect, the account email change, and the
// Microsoft, X and sign-in methods routes.
var sdkApiUrlsPlannedOnServer = map[string]bool{
	// the change of a monthly card plan to yearly (plan_change_api.go)
	"/subscription/stripe/plan-change/preview": true,
	"/subscription/stripe/plan-change":         true,
	// the answer after a free trial that didn't start (stripe_trial_answer_api.go)
	"/subscription/stripe/trial-answer": true,
}

// splitPlannedSdkApiUrls separates the unrouted urls that are planned on the
// server from the ones to report.
func splitPlannedSdkApiUrls(unrouted []*sdkApiUrl, planned map[string]bool) (reported []*sdkApiUrl, plannedUrls []*sdkApiUrl) {
	for _, url := range unrouted {
		if planned[url.path] {
			plannedUrls = append(plannedUrls, url)
		} else {
			reported = append(reported, url)
		}
	}
	return reported, plannedUrls
}

// A url planned on the server is not reported while the server does not route
// it, and a route the server dropped still is. Runs on a synthetic route
// table.
func TestSdkApiUrlPlannedOnServerIsNotReported(t *testing.T) {
	urls := []*sdkApiUrl{
		{path: "/sn/head", position: "synthetic"},
		{path: "/sn/top", position: "synthetic"},
		{path: "/solana/payment-intent", position: "synthetic"},
	}
	routes := serverRoutePatterns(t, []string{"GET /sn/head"})
	reported, planned := splitPlannedSdkApiUrls(unroutedSdkApiUrls(urls, routes), map[string]bool{"/sn/top": true})
	if len(reported) != 1 || reported[0].path != "/solana/payment-intent" {
		t.Fatalf("reported = %v, want exactly [/solana/payment-intent]", reported)
	}
	if len(planned) != 1 || planned[0].path != "/sn/top" {
		t.Fatalf("planned = %v, want exactly [/sn/top]", planned)
	}
}

// Every planned entry names a url the sdk calls, so the list cannot outlive
// the call it excuses.
func TestSdkApiUrlsPlannedOnServerAreCalled(t *testing.T) {
	paths := map[string]bool{}
	for _, url := range sdkApiUrls(t, ".") {
		paths[url.path] = true
	}
	for path := range sdkApiUrlsPlannedOnServer {
		if !paths[path] {
			t.Errorf("planned url %s is not called by the sdk; remove it", path)
		}
	}
}

// The scan must find the sdk's whole api surface, including the payment
// endpoints the old hand-written list missed, or it is checking nothing.
func TestSdkApiUrlScanFindsTheApiSurface(t *testing.T) {
	urls := sdkApiUrls(t, ".")
	if len(urls) < 50 {
		t.Fatalf("scanned %d api urls from the sdk sources, expected the whole api surface", len(urls))
	}
	paths := []string{}
	for _, url := range urls {
		paths = append(paths, url.path)
	}
	for _, path := range []string{
		"/solana/payment-intent",
		"/subscription/stripe/payment-sheet",
		"/subscription/stripe/prices",
		"/subscription/balance",
		"/key/%s/history",
	} {
		if !slices.Contains(paths, path) {
			t.Errorf("the scan did not find %s", path)
		}
	}
}

// A route the server drops is reported, whichever call uses it. Runs on a
// synthetic route table.
func TestSdkApiUrlMissingFromServerRoutesIsReported(t *testing.T) {
	urls := sdkApiUrls(t, ".")

	routes := []string{}
	sample := strings.NewReplacer("%s", "([^/]+)", "%d", "([0-9]+)")
	for _, url := range urls {
		if url.path == "/solana/payment-intent" {
			// the route the server dropped
			continue
		}
		routes = append(routes, "POST "+sample.Replace(url.path))
	}

	unrouted := unroutedSdkApiUrls(urls, serverRoutePatterns(t, routes))
	if len(unrouted) != 1 || unrouted[0].path != "/solana/payment-intent" {
		reported := []string{}
		for _, url := range unrouted {
			reported = append(reported, url.path)
		}
		t.Fatalf("unrouted = %v, want exactly [/solana/payment-intent]", reported)
	}
}

// Every url the sdk calls is a route of the pinned server, of any method.
// Reads the pin, never a server checkout, so a server merge alone does not
// change the verdict.
func TestSdkApiUrlsMatchServerRoutes(t *testing.T) {
	pin := readServerRoutePin(t)
	routes := serverRoutePatterns(t, slices.Sorted(maps.Keys(pin.routeClasses)))

	reported, planned := splitPlannedSdkApiUrls(unroutedSdkApiUrls(sdkApiUrls(t, "."), routes), sdkApiUrlsPlannedOnServer)
	for _, url := range planned {
		t.Logf("SDK calls %s (%s), planned on the server and not routed by the pinned server %.10s yet", url.path, url.position, pin.commit)
	}
	for _, url := range reported {
		t.Errorf("SDK calls %s (%s) but the pinned server %.10s does not route it", url.path, url.position, pin.commit)
	}

	// the deprecated guest-upgrade methods must STAY deprecated while the
	// routes are gone; if the server restores them, this fails, once the pin
	// moves to it, to prompt un-deprecating the SDK methods
	for _, route := range []string{"/auth/upgrade-guest", "/auth/upgrade-guest-existing"} {
		if _, ok := routes[route]; ok {
			t.Errorf("the pinned server %.10s restored %s; un-deprecate the SDK guest-upgrade method", pin.commit, route)
		}
	}
}

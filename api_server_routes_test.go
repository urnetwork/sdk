package sdk

// The sdk's api urls are checked against the server's route table, so a route
// the server removes fails here instead of 404ing in production (UPGRADE.md S6,
// §4.7). The urls are derived from the sdk sources -- every
// fmt.Sprintf("%s/...", apiUrl) -- rather than a hand-written list, so a new
// call is covered the moment it is written.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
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
	paths, err := filepath.Glob(filepath.Join(sdkDir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	urls := []*sdkApiUrl{}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(node ast.Node) bool {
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
	}
	return urls
}

// serverRoutePatterns parses the server's api.go route table, the
// router.NewRoute and router.NewStreamingRoute registrations alike. Routes are
// regular expressions over the path, e.g. "/key/([^/]+)/history".
func serverRoutePatterns(t *testing.T, routesSource string) map[string]*regexp.Regexp {
	t.Helper()
	routeRe := regexp.MustCompile(`New(?:Streaming)?Route\("(?:GET|POST|PUT|DELETE)",\s*"([^"]+)"`)
	routes := map[string]*regexp.Regexp{}
	for _, m := range routeRe.FindAllStringSubmatch(routesSource, -1) {
		pattern, err := regexp.Compile("^" + m[1] + "$")
		if err != nil {
			t.Fatalf("server route %q is not a valid pattern: %s", m[1], err)
		}
		routes[m[1]] = pattern
	}
	if len(routes) == 0 {
		t.Fatal("no routes parsed from server api.go; the route regex is stale")
	}
	return routes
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
// routes them. While the server does not route one it is logged, not failed,
// so the sdk can lead the server by one deploy, as the spec does. Remove an
// entry, with the spec's marker, once the server routes it.
var sdkApiUrlsPlannedOnServer = map[string]bool{
	// the Top 200 claim's routes, which the server gains after the sdk and the
	// provider that call them
	"/sn/fleet/authorization":     true,
	"/sn/fleet/claim":             true,
	"/sn/fleet/device":            true,
	"/sn/fleet/device/binding":    true,
	"/sn/fleet/device/leave":      true,
	"/sn/fleet/device/signature":  true,
	"/sn/fleet/hotkey-signatures": true,
	"/sn/fleet/top-up":            true,
	// the payout wallet disconnect, the account email change and the
	// Microsoft sign-in start, on server branches until they deploy
	"/sn/wallet/disconnect-code": true,
	"/sn/wallet/disconnect":      true,
	"/auth/email-change":         true,
	"/auth/email-change/confirm": true,
	"/auth/email-change/cancel":  true,
	"/auth/microsoft/start":      true,
	// the sign-in methods and Sign in with X, on server branches until they
	// deploy (2026-12-06)
	"/auth/sign-in-methods": true,
	"/auth/x/start":         true,
}

// Urls the sdk calls, or lists in apiAdminRouteAccess, that server's main
// routes and server's sidecar branch does not yet: the sdk's sidecar branch
// merged its main before server's did (QD-1462), and server's merge of its main
// (main-merge-server) brings their routes. While the server checkout beside the
// sdk lacks one it is logged, not failed, as a planned url is; once the server
// routes one, it is checked like any other. Remove the list once server's
// sidecar branch has merged its main.
var sdkApiUrlsOnServerMain = map[string]bool{
	// called: the blocker list's update, the ctf client and the Stripe
	// checkout's verification
	"/blocker/update":                      true,
	"/sn/ctf/client":                       true,
	"/subscription/verify-stripe-checkout": true,
	// admin routes apiAdminRouteAccess lists before any sdk call sends them
	"/pay/gamma/settings": true,
	"/lag/drift-test":     true,
}

// Every entry of sdkApiUrlsOnServerMain names a url the sdk calls or a route
// apiAdminRouteAccess lists, so the list cannot outlive what it excuses.
func TestSdkApiUrlsOnServerMainAreTheSdks(t *testing.T) {
	paths := map[string]bool{}
	for _, url := range sdkApiUrls(t, ".") {
		paths[url.path] = true
	}
	for route := range apiAdminRouteAccess {
		if _, path, found := strings.Cut(route, " "); found {
			paths[path] = true
		}
	}
	for path := range sdkApiUrlsOnServerMain {
		if !paths[path] {
			t.Errorf("%s is neither called by the sdk nor listed in apiAdminRouteAccess; remove it", path)
		}
	}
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
// table, so it needs no server checkout.
func TestSdkApiUrlPlannedOnServerIsNotReported(t *testing.T) {
	urls := []*sdkApiUrl{
		{path: "/sn/head", position: "synthetic"},
		{path: "/sn/top", position: "synthetic"},
		{path: "/solana/payment-intent", position: "synthetic"},
	}
	routes := serverRoutePatterns(t, `router.NewRoute("GET", "/sn/head", handlers.SnHead),`)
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
// synthetic route table, so it needs no server checkout.
func TestSdkApiUrlMissingFromServerRoutesIsReported(t *testing.T) {
	urls := sdkApiUrls(t, ".")

	var routesSource strings.Builder
	sample := strings.NewReplacer("%s", "([^/]+)", "%d", "([0-9]+)")
	for _, url := range urls {
		if url.path == "/solana/payment-intent" {
			// the route the server dropped
			continue
		}
		fmt.Fprintf(&routesSource, "router.NewRoute(\"POST\", %q, handler),\n", sample.Replace(url.path))
	}

	unrouted := unroutedSdkApiUrls(urls, serverRoutePatterns(t, routesSource.String()))
	if len(unrouted) != 1 || unrouted[0].path != "/solana/payment-intent" {
		reported := []string{}
		for _, url := range unrouted {
			reported = append(reported, url.path)
		}
		t.Fatalf("unrouted = %v, want exactly [/solana/payment-intent]", reported)
	}
}

// A route registered with router.NewStreamingRoute, whose body the server
// reads at the client's pace, serves its url like any other route. Runs on a
// synthetic route table, so it needs no server checkout.
func TestSdkApiUrlServedByStreamingRouteIsRouted(t *testing.T) {
	routes := serverRoutePatterns(t, `router.NewStreamingRoute("POST", "/provider-work/v1/cuts", providerWork.ServeHTTP, providerWorkBody),`)
	if _, ok := routes["/provider-work/v1/cuts"]; !ok || len(routes) != 1 {
		t.Fatalf("parsed routes %v, want exactly the streaming route /provider-work/v1/cuts", routes)
	}
	urls := []*sdkApiUrl{{path: "/provider-work/v1/cuts", position: "synthetic"}}
	if unrouted := unroutedSdkApiUrls(urls, routes); len(unrouted) != 0 {
		t.Fatalf("the streaming route does not serve %s", unrouted[0].path)
	}
}

// The route source a server checkout's api serves: api.go's table, and each
// mount it appends from a file of its own (api/*_mount.go, such as the compute
// model routes' compute_models_mount.go), whose registrations are as literal.
func serverRoutesSource(serverApiPath string) ([]byte, error) {
	routesSource, err := os.ReadFile(serverApiPath)
	if err != nil {
		return nil, err
	}
	mountPaths, err := filepath.Glob(filepath.Join(filepath.Dir(serverApiPath), "*_mount.go"))
	if err != nil {
		return nil, err
	}
	for _, mountPath := range mountPaths {
		mountSource, err := os.ReadFile(mountPath)
		if err != nil {
			return nil, err
		}
		routesSource = append(append(routesSource, '\n'), mountSource...)
	}
	return routesSource, nil
}

// A mount's literal registrations count as the server's routes, as api.go's do.
// Runs on a synthetic checkout.
func TestServerRoutesSourceReadsTheMounts(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, "api.go"), []byte(`router.NewRoute("GET", "/clock", handlers.Clock),`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "compute_models_mount.go"), []byte(`router.NewRoute("GET", "/compute/models/([^/]+)/index", index),`), 0o600); err != nil {
		t.Fatal(err)
	}
	routesSource, err := serverRoutesSource(filepath.Join(directory, "api.go"))
	if err != nil {
		t.Fatal(err)
	}
	routes := serverRoutePatterns(t, string(routesSource))
	urls := []*sdkApiUrl{{path: "/clock", position: "synthetic"}, {path: "/compute/models/%s/index", position: "synthetic"}}
	if unrouted := unroutedSdkApiUrls(urls, routes); len(unrouted) != 0 || len(routes) != 2 {
		t.Fatalf("routes %v leave %v unrouted", routes, unrouted)
	}
}

// Reads the sibling server checkout read-only. Without one it skips with a note
// on stderr, so the skip is never silent.
func TestSdkApiUrlsMatchServerRoutes(t *testing.T) {
	serverApiPath := filepath.Join("..", "server", "api", "api.go")
	routesSource, err := serverRoutesSource(serverApiPath)
	if err != nil {
		message := fmt.Sprintf(
			"server route conformance needs the server repo beside the sdk (%s): %s",
			serverApiPath, err,
		)
		fmt.Fprintf(os.Stderr, "NOTE: %s; skipping (check out ../server to run it)\n", message)
		t.Skip(message)
	}
	routes := serverRoutePatterns(t, string(routesSource))

	reported, planned := splitPlannedSdkApiUrls(unroutedSdkApiUrls(sdkApiUrls(t, "."), routes), sdkApiUrlsPlannedOnServer)
	for _, url := range planned {
		t.Logf("SDK calls %s (%s), planned on the server and not routed yet", url.path, url.position)
	}
	reported, onServerMain := splitPlannedSdkApiUrls(reported, sdkApiUrlsOnServerMain)
	for _, url := range onServerMain {
		t.Logf("SDK calls %s (%s), routed on server's main and not yet on this server branch", url.path, url.position)
	}
	for _, url := range reported {
		t.Errorf("SDK calls %s (%s) but the server no longer routes it", url.path, url.position)
	}

	// the deprecated guest-upgrade methods must STAY deprecated while the
	// routes are gone; if the server restores them, this fails to prompt
	// un-deprecating the SDK methods
	for _, route := range []string{"/auth/upgrade-guest", "/auth/upgrade-guest-existing"} {
		if _, ok := routes[route]; ok {
			t.Errorf("server restored %s; un-deprecate the SDK guest-upgrade method", route)
		}
	}
}

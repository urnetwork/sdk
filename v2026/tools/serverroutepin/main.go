// Writes and checks the sdk's server route pin, testdata/server-route-pin.txt:
// every route the server serves and its credential class, as server
// api/route_authz.go's routeAccessByRoute holds them at one server commit (the
// server's api/route_authz_test.go keeps that table equal to the routes it
// serves). The sdk's route tests read the pin, never a server checkout, so a
// server merge alone does not change their verdict (owner 2026-12-21). Moving
// the pin is a deliberate sdk commit (AUTHZ-CLIENT.md, "The server route pin").
//
// Run from the sdk repo:
//
//	go run ./tools/serverroutepin update <server commit>  # pin the server at that commit
//	go run ./tools/serverroutepin verify                  # the pin is exactly its commit's table
//	go run ./tools/serverroutepin check [server ref]      # the server at ref (HEAD) against the pin
//
// -server names the server repository (../server) and -pin the pin
// (testdata/server-route-pin.txt). The server is read with git alone, at a
// commit, never from its working tree, and nothing is fetched: a commit the
// repository does not hold cannot be read.
//
// Exit codes follow the server's nightly lock check
// (local/source-graph/nightly-lock-check.sh): check exits 0 when the server at
// the ref serves the pinned routes with the pinned classes, 1 when it differs,
// listing each difference with the ones the sdk must decide first, and 2 when
// it cannot tell. verify exits 0 when a fresh render of the pinned commit is the
// pin byte for byte, 1 when it is not, and 2 when it cannot tell. update exits
// 0 when it wrote the pin and 2 when it could not. Through go run any failure
// exits 1, and go prints the code; a script that needs it builds the tool.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// the server file and the map in it that classify every route
const (
	routeAuthzPath  = "api/route_authz.go"
	routeAuthzTable = "routeAccessByRoute"
	classPrefix     = "routeAccess"
)

// the classes of administration routes: the sdk decides the credential it
// sends on each one (apiAdminRouteAccess)
var adminClasses = map[string]bool{
	"AppAdmin": true,
	"Network":  true,
}

// the classes that take the current credential in the sdk
var currentCredentialClasses = map[string]bool{
	"Public":          true,
	"Client":          true,
	"OwnClient":       true,
	"OwnClientPayout": true,
}

const pinHeader = `# The routes server api/route_authz.go classifies (routeAccessByRoute) at the
# server commit below: every route the server serves, as "METHOD pattern", a
# tab, and its credential class. The sdk's route tests read this pin, not a
# server checkout. Written by go run ./tools/serverroutepin update <server
# commit>; do not edit it by hand (AUTHZ-CLIENT.md, "The server route pin").
`

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// failures that mean the answer is unknown, exit 2
type unknownError struct {
	err error
}

func (self unknownError) Error() string {
	return self.err.Error()
}

func unknown(format string, a ...any) error {
	return unknownError{err: fmt.Errorf(format, a...)}
}

func main() {
	flags := flag.NewFlagSet("serverroutepin", flag.ContinueOnError)
	serverDir := flags.String("server", "../server", "the server repository")
	pinPath := flags.String("pin", "testdata/server-route-pin.txt", "the pin")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "usage: go run ./tools/serverroutepin [-server dir] [-pin file] update <server commit> | verify | check [server ref]\n")
		flags.PrintDefaults()
	}
	if err := flags.Parse(os.Args[1:]); err != nil {
		os.Exit(2)
	}
	arguments := flags.Args()
	if len(arguments) == 0 {
		flags.Usage()
		os.Exit(2)
	}

	var err error
	switch command := arguments[0]; {
	case command == "update" && len(arguments) == 2:
		err = update(*serverDir, *pinPath, arguments[1])
	case command == "verify" && len(arguments) == 1:
		err = verify(*serverDir, *pinPath)
	case command == "check" && len(arguments) <= 2:
		ref := "HEAD"
		if len(arguments) == 2 {
			ref = arguments[1]
		}
		err = check(*serverDir, *pinPath, ref)
	default:
		flags.Usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		if errors.As(err, &unknownError{}) {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func update(serverDir string, pinPath string, ref string) error {
	commit, routeClasses, err := serverRouteClasses(serverDir, ref)
	if err != nil {
		return err
	}
	if err := os.WriteFile(pinPath, renderPin(commit, routeClasses), 0o644); err != nil {
		return unknown("write the pin: %w", err)
	}
	fmt.Printf("%s: pinned the server at %s, %d routes\n", pinPath, commit, len(routeClasses))
	return nil
}

func verify(serverDir string, pinPath string) error {
	raw, commit, _, err := readPin(pinPath)
	if err != nil {
		return err
	}
	_, routeClasses, err := serverRouteClasses(serverDir, commit)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, renderPin(commit, routeClasses)) {
		return fmt.Errorf("%s is not the route table of its server commit %s: run go run ./tools/serverroutepin update %s", pinPath, commit, commit)
	}
	fmt.Printf("%s is the route table of the server at %s\n", pinPath, commit)
	return nil
}

func check(serverDir string, pinPath string, ref string) error {
	_, pinCommit, pinRouteClasses, err := readPin(pinPath)
	if err != nil {
		return err
	}
	commit, routeClasses, err := serverRouteClasses(serverDir, ref)
	if err != nil {
		return err
	}
	decide, other := routeDifferences(pinRouteClasses, routeClasses)
	if len(decide) == 0 && len(other) == 0 {
		fmt.Printf("the server at %s (%s) serves the routes pinned at %s\n", ref, commit[:10], pinCommit[:10])
		return nil
	}
	var out strings.Builder
	fmt.Fprintf(&out, "the server at %s (%s) differs from the route pin (%s), from the pin to the server:\n", ref, commit[:10], pinCommit[:10])
	if 0 < len(decide) {
		fmt.Fprintf(&out, "%d the sdk decides (an administration route or class, a route it may call that is gone, or a class it does not know):\n", len(decide))
		for _, line := range decide {
			fmt.Fprintf(&out, "  %s\n", line)
		}
	}
	if 0 < len(other) {
		fmt.Fprintf(&out, "%d other:\n", len(other))
		for _, line := range other {
			fmt.Fprintf(&out, "  %s\n", line)
		}
	}
	fmt.Fprintf(&out, "decide each administration route's credential in apiAdminRouteAccess, then go run ./tools/serverroutepin update %s and run the sdk's route tests (AUTHZ-CLIENT.md)", commit)
	return errors.New(out.String())
}

// The differences from the pin to the server, each a line: "+ route class"
// added, "- route class" removed, "~ route old -> new" reclassified. decide
// holds what the sdk must act on: a change to or from an administration class,
// a class neither the admin nor the current-credential list knows, and a
// removed route, which the sdk may call. Sorted by route.
func routeDifferences(pinRouteClasses map[string]string, routeClasses map[string]string) (decide []string, other []string) {
	routes := []string{}
	for route := range pinRouteClasses {
		routes = append(routes, route)
	}
	for route := range routeClasses {
		if _, ok := pinRouteClasses[route]; !ok {
			routes = append(routes, route)
		}
	}
	slices.Sort(routes)
	known := func(class string) bool {
		return adminClasses[class] || currentCredentialClasses[class]
	}
	for _, route := range routes {
		pinClass, pinned := pinRouteClasses[route]
		class, served := routeClasses[route]
		switch {
		case !served:
			decide = append(decide, fmt.Sprintf("- %s %s", route, pinClass))
		case !pinned:
			line := fmt.Sprintf("+ %s %s", route, class)
			if adminClasses[class] || !known(class) {
				decide = append(decide, line)
			} else {
				other = append(other, line)
			}
		case pinClass != class:
			line := fmt.Sprintf("~ %s %s -> %s", route, pinClass, class)
			if adminClasses[pinClass] || adminClasses[class] || !known(class) {
				decide = append(decide, line)
			} else {
				other = append(other, line)
			}
		}
	}
	return decide, other
}

// The full commit ref names in the server repository, and the route table of
// its api/route_authz.go there.
func serverRouteClasses(serverDir string, ref string) (commit string, routeClasses map[string]string, err error) {
	if ref == "" || strings.HasPrefix(ref, "-") {
		return "", nil, unknown("%q is not a server commit or ref", ref)
	}
	commit, err = git(serverDir, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return "", nil, unknown("the server repository %s holds no commit %q (this never fetches): %w", serverDir, ref, err)
	}
	commit = strings.TrimSpace(commit)
	source, err := git(serverDir, "show", commit+":"+routeAuthzPath)
	if err != nil {
		return "", nil, unknown("read %s at the server commit %s: %w", routeAuthzPath, commit, err)
	}
	routeClasses, err = parseRouteClasses([]byte(source))
	if err != nil {
		return "", nil, unknown("%s at the server commit %s: %w", routeAuthzPath, commit, err)
	}
	return commit, routeClasses, nil
}

// git in dir, reading only what the repository holds: no lazy fetch of a
// partial clone, no prompt and no optional lock in a shared checkout.
func git(dir string, arguments ...string) (string, error) {
	command := exec.Command("git", append([]string{"-C", dir}, arguments...)...)
	command.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		if message := strings.TrimSpace(stderr.String()); message != "" {
			return "", fmt.Errorf("%w: %s", err, message)
		}
		return "", err
	}
	return string(output), nil
}

// The route table of a route_authz.go: its routeAccessByRoute literal, each
// key a string literal "METHOD pattern" and each value a routeAccess<Class>
// constant, as the class name. Anything else in the literal is an error, so a
// table the parse cannot read whole is never pinned in part.
func parseRouteClasses(source []byte) (map[string]string, error) {
	file, err := parser.ParseFile(token.NewFileSet(), routeAuthzPath, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var table *ast.CompositeLit
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.VAR {
			continue
		}
		for _, spec := range general.Specs {
			value := spec.(*ast.ValueSpec)
			for i, name := range value.Names {
				if name.Name != routeAuthzTable || len(value.Values) <= i {
					continue
				}
				literal, ok := value.Values[i].(*ast.CompositeLit)
				if !ok {
					return nil, fmt.Errorf("%s is not a map literal", routeAuthzTable)
				}
				if table != nil {
					return nil, fmt.Errorf("%s is declared twice", routeAuthzTable)
				}
				table = literal
			}
		}
	}
	if table == nil {
		return nil, fmt.Errorf("no %s", routeAuthzTable)
	}
	routeClasses := map[string]string{}
	for _, element := range table.Elts {
		pair, ok := element.(*ast.KeyValueExpr)
		if !ok {
			return nil, fmt.Errorf("%s holds an element that is not a key and value", routeAuthzTable)
		}
		key, ok := pair.Key.(*ast.BasicLit)
		if !ok || key.Kind != token.STRING {
			return nil, fmt.Errorf("%s holds a key that is not a string literal", routeAuthzTable)
		}
		route, err := strconv.Unquote(key.Value)
		if err != nil {
			return nil, fmt.Errorf("%s key %s: %w", routeAuthzTable, key.Value, err)
		}
		method, pattern, found := strings.Cut(route, " ")
		if !found || method == "" || pattern == "" || strings.ContainsAny(route, "\t\n") {
			return nil, fmt.Errorf("%s key %q is not \"METHOD pattern\"", routeAuthzTable, route)
		}
		value, ok := pair.Value.(*ast.Ident)
		if !ok {
			return nil, fmt.Errorf("%s value of %q is not a %s constant", routeAuthzTable, route, classPrefix)
		}
		class, prefixed := strings.CutPrefix(value.Name, classPrefix)
		if !prefixed || class == "" {
			return nil, fmt.Errorf("%s value of %q is not a %s constant", routeAuthzTable, route, classPrefix)
		}
		if _, ok := routeClasses[route]; ok {
			return nil, fmt.Errorf("%s holds %q twice", routeAuthzTable, route)
		}
		routeClasses[route] = class
	}
	if len(routeClasses) == 0 {
		return nil, fmt.Errorf("%s is empty", routeAuthzTable)
	}
	return routeClasses, nil
}

// The pin's text: the header, the commit and one route a line, sorted, so one
// table has one pin.
func renderPin(commit string, routeClasses map[string]string) []byte {
	routes := []string{}
	for route := range routeClasses {
		routes = append(routes, route)
	}
	slices.Sort(routes)
	var out bytes.Buffer
	out.WriteString(pinHeader)
	fmt.Fprintf(&out, "server %s\n", commit)
	for _, route := range routes {
		fmt.Fprintf(&out, "%s\t%s\n", route, routeClasses[route])
	}
	return out.Bytes()
}

// The pin as written, its commit and its route table. The sdk's tests read it
// with their own reader of the same format (api_server_route_pin_test.go).
func readPin(pinPath string) (raw []byte, commit string, routeClasses map[string]string, err error) {
	raw, err = os.ReadFile(pinPath)
	if err != nil {
		return nil, "", nil, unknown("read the pin: %w", err)
	}
	routeClasses = map[string]string{}
	for i, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "#"):
		case commit == "":
			commit, _ = strings.CutPrefix(line, "server ")
			if !commitPattern.MatchString(commit) {
				return nil, "", nil, unknown("%s:%d: want the line server <full commit>", pinPath, i+1)
			}
		default:
			route, class, found := strings.Cut(line, "\t")
			if !found || class == "" || strings.Contains(class, "\t") {
				return nil, "", nil, unknown("%s:%d: want METHOD pattern, a tab and a class", pinPath, i+1)
			}
			if _, ok := routeClasses[route]; ok {
				return nil, "", nil, unknown("%s:%d: %q is pinned twice", pinPath, i+1, route)
			}
			routeClasses[route] = class
		}
	}
	if commit == "" {
		return nil, "", nil, unknown("%s pins no server commit", pinPath)
	}
	return raw, commit, routeClasses, nil
}

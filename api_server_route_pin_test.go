package sdk

// The sdk's route tests compare it with the server route pin
// (testdata/server-route-pin.txt): every route the server serves and its
// credential class, as server api/route_authz.go held them at one server
// commit. They never read a server checkout, so a server merge alone does not
// change their verdict; the pin moves only in an sdk commit, written by go run
// ./tools/serverroutepin update <server commit>, and go run
// ./tools/serverroutepin check reports where the server has moved past it
// (owner 2026-12-21, AUTHZ-CLIENT.md "The server route pin"). The sdk's tests
// that read the server's sources read them at the pin's commit
// (serverSources).

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

const serverRoutePinPath = "testdata/server-route-pin.txt"

// the server repository the pinned server's sources are read from: the one
// beside the sdk, tools/serverroutepin's -server default
const serverRoutePinServerDir = "../server"

// the server's route table at the pinned commit
type serverRoutePin struct {
	commit string
	// "METHOD pattern" to its class in server api/route_authz.go, without the
	// routeAccess prefix: Public, Client, OwnClient, OwnClientPayout, AppAdmin
	// or Network, or a class the server added since
	routeClasses map[string]string
}

var serverRoutePinCommitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// The pin as tools/serverroutepin writes it: comment lines, the line "server
// <full commit>", then one route a line, "METHOD pattern", a tab and its class.
func readServerRoutePin(t *testing.T) *serverRoutePin {
	t.Helper()
	raw, err := os.ReadFile(serverRoutePinPath)
	if err != nil {
		t.Fatal(err)
	}
	pin := &serverRoutePin{routeClasses: map[string]string{}}
	for i, line := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "#"):
		case pin.commit == "":
			commit, _ := strings.CutPrefix(line, "server ")
			if !serverRoutePinCommitPattern.MatchString(commit) {
				t.Fatalf("%s:%d: want the line server <full commit>", serverRoutePinPath, i+1)
			}
			pin.commit = commit
		default:
			route, class, found := strings.Cut(line, "\t")
			if _, _, isRoute := strings.Cut(route, " "); !found || !isRoute || class == "" || strings.Contains(class, "\t") {
				t.Fatalf("%s:%d: want METHOD pattern, a tab and a class", serverRoutePinPath, i+1)
			}
			if _, ok := pin.routeClasses[route]; ok {
				t.Fatalf("%s:%d: %q is pinned twice", serverRoutePinPath, i+1, route)
			}
			pin.routeClasses[route] = class
		}
	}
	if pin.commit == "" {
		t.Fatalf("%s pins no server commit", serverRoutePinPath)
	}
	// the server serves over 300 routes: a pin this short is not its table
	if len(pin.routeClasses) < 200 {
		t.Fatalf("%s pins only %d routes", serverRoutePinPath, len(pin.routeClasses))
	}
	return pin
}

// A reader of the server's sources at the pin's commit, each by its path from
// the server repository's root ("api/api.go"). It reads the server repository
// beside the sdk with git, as tools/serverroutepin reads api/route_authz.go:
// git show at the commit, never the working tree or the index, and never a
// fetch (no lazy fetch of a partial clone, no prompt, no optional lock). So
// neither a server merge nor the state of a server checkout changes what a
// test reads. A repository that is missing or does not hold the commit fails
// the test, never skips it (owner 2026-12-21).
func (self *serverRoutePin) serverSources(t *testing.T) func(path string) []byte {
	t.Helper()
	git := func(arguments ...string) ([]byte, error) {
		command := exec.Command("git", append([]string{"-C", serverRoutePinServerDir}, arguments...)...)
		command.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
		var stderr bytes.Buffer
		command.Stderr = &stderr
		output, err := command.Output()
		if err != nil {
			if message := strings.TrimSpace(stderr.String()); message != "" {
				return nil, fmt.Errorf("%w: %s", err, message)
			}
			return nil, err
		}
		return output, nil
	}
	if _, err := git("rev-parse", "--verify", "--quiet", self.commit+"^{commit}"); err != nil {
		t.Fatalf("the test reads the server's sources at the route pin's commit %s, and the server repository %s is missing or does not hold it; this never fetches (git: %v). Put a server repository that holds the commit at %s (AUTHZ-CLIENT.md, \"The server route pin\")", self.commit, serverRoutePinServerDir, err, serverRoutePinServerDir)
	}
	return func(path string) []byte {
		t.Helper()
		source, err := git("show", self.commit+":"+path)
		if err != nil {
			t.Fatalf("read %s at the pinned server commit %.10s: %v", path, self.commit, err)
		}
		return source
	}
}

// The SDK's admin route table is the pinned server's App admin and Network
// only classes (server api/route_authz.go), and every other server class takes
// the current credential. A server class or admin route new to the pin fails
// here, once the pin moves to it, until the sdk decides the credential it
// sends.
func TestApiAdminRoutesMatchTheServer(t *testing.T) {
	pin := readServerRoutePin(t)
	serverRoutes := map[string]apiRouteAccess{}
	for route, class := range pin.routeClasses {
		switch class {
		case "AppAdmin":
			serverRoutes[route] = apiRouteAccessAppAdmin
		case "Network":
			serverRoutes[route] = apiRouteAccessNetwork
		case "Public", "Client", "OwnClient", "OwnClientPayout", "OwnDevice":
			// the current credential. OwnClientPayout and OwnDevice refuse only an
			// Embed network's client token, which its backend never sends there.
			if _, ok := apiAdminRouteAccess()[route]; ok {
				t.Errorf("%q is routeAccess%s on the pinned server %.10s but an admin route in the sdk", route, class, pin.commit)
			}
		default:
			t.Errorf("%q: the server class routeAccess%s is new at the pinned server %.10s; decide the credential the sdk sends for it", route, class, pin.commit)
		}
	}
	for route, access := range serverRoutes {
		if sdkAccess, ok := apiAdminRouteAccess()[route]; !ok {
			t.Errorf("the pinned server %.10s's admin route %q is missing from apiAdminRouteAccess", pin.commit, route)
		} else if sdkAccess != access {
			t.Errorf("%q: the sdk class %d differs from the pinned server %.10s's %d", route, sdkAccess, pin.commit, access)
		}
	}
	for route := range apiAdminRouteAccess() {
		if _, ok := serverRoutes[route]; !ok {
			// a route the sdk calls ahead of the server leads it by one deploy, as
			// its url does (sdkApiUrlsPlannedOnServer)
			if _, path, found := strings.Cut(route, " "); found && sdkApiUrlsPlannedOnServer[path] {
				t.Logf("apiAdminRouteAccess has %q ahead of the pinned server %.10s, which plans it", route, pin.commit)
				continue
			}
			t.Errorf("apiAdminRouteAccess has %q, which is not an admin route on the pinned server %.10s", route, pin.commit)
		}
	}
}

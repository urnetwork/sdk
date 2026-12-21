package sdk

// The sdk's route tests compare it with the server route pin
// (testdata/server-route-pin.txt): every route the server serves and its
// credential class, as server api/route_authz.go held them at one server
// commit. They never read a server checkout, so a server merge alone does not
// change their verdict; the pin moves only in an sdk commit, written by go run
// ./tools/serverroutepin update <server commit>, and go run
// ./tools/serverroutepin check reports where the server has moved past it
// (owner 2026-12-21, AUTHZ-CLIENT.md "The server route pin").

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

const serverRoutePinPath = "testdata/server-route-pin.txt"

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
		case "Public", "Client", "OwnClient", "OwnClientPayout":
			// the current credential. OwnClientPayout refuses only an Embed
			// network's client token, which its backend never sends there.
			if _, ok := apiAdminRouteAccess[route]; ok {
				t.Errorf("%q is routeAccess%s on the pinned server %.10s but an admin route in the sdk", route, class, pin.commit)
			}
		default:
			t.Errorf("%q: the server class routeAccess%s is new at the pinned server %.10s; decide the credential the sdk sends for it", route, class, pin.commit)
		}
	}
	for route, access := range serverRoutes {
		if sdkAccess, ok := apiAdminRouteAccess[route]; !ok {
			t.Errorf("the pinned server %.10s's admin route %q is missing from apiAdminRouteAccess", pin.commit, route)
		} else if sdkAccess != access {
			t.Errorf("%q: the sdk class %d differs from the pinned server %.10s's %d", route, sdkAccess, pin.commit, access)
		}
	}
	for route := range apiAdminRouteAccess {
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

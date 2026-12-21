package sdk

// tunnel_local_routes_contract_test.go — the cross-platform contract for the
// one list of local destinations (tunnel_local_routes.go). Apple reads the
// list from the sdk at run time and keeps copies only as test fixtures.
// Android reads it at run time too, and compiles a copy for its Always-on
// guard, which runs before first unlock, where the sdk cannot load. Windows
// and Linux compile a copy into the app. Each platform's own tests hold its
// copy to this package's source, and each app's build.sh and the nightly run
// tools/localroutescopy, which holds the app's copies to the exported lists in
// order (tunnel_local_routes_copies_test.go holds what the tool reads to the
// getters). The sdk's suite reads no app checkout, so an app's change alone
// does not change its verdict (owner 2026-12-21). This test holds the
// source, which the platforms' tests read, to the exported getters.

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// The platforms' agreement tests read the lists out of tunnel_local_routes.go
// as `var tunnelExcludedRoutesIpv4 = []netip.Prefix{ ... }` blocks of
// netip.MustParsePrefix calls. What they read is what the getters export, in
// order, so a platform copy that agrees with the source agrees with the sdk.
func TestTunnelLocalRoutesSourceListsAreTheExportedLists(t *testing.T) {
	data, err := os.ReadFile("tunnel_local_routes.go")
	if err != nil {
		t.Fatal(err)
	}
	source := string(data)
	for _, list := range []struct {
		name string
		want func() *StringList
	}{
		{name: "tunnelExcludedRoutesIpv4", want: GetTunnelExcludedRoutesIpv4},
		{name: "tunnelExcludedRoutesIpv6", want: GetTunnelExcludedRoutesIpv6},
	} {
		block := regexp.MustCompile(`(?s)\nvar ` + list.name + ` = \[\]netip\.Prefix\{(.*?)\n\}`).FindStringSubmatch(source)
		if block == nil {
			t.Errorf("tunnel_local_routes.go has no %s block, which every platform's agreement test reads", list.name)
			continue
		}
		routes := []string{}
		for _, match := range regexp.MustCompile(`netip\.MustParsePrefix\("([^"]+)"\)`).FindAllStringSubmatch(block[1], -1) {
			routes = append(routes, match[1])
		}
		if want := list.want().getAll(); !slices.Equal(routes, want) {
			t.Errorf("the %s block reads %v, the getter exports %v", list.name, routes, want)
		}
	}
}

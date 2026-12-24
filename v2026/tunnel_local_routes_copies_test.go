package sdk_test

// tunnel_local_routes_copies_test.go -- the lists the apps' copies are held to
// are the lists the sdk exports.
//
// Each app's build.sh and the nightly run tools/localroutescopy against that
// app's checkout, so an app's change fails that app's build and never the
// sdk's suite (owner 2026-12-21). The tool reads the sdk's lists from
// tunnel_local_routes.go and computes their complements itself
// (internal/localroutecopies), to build from the standard library alone; this
// holds what it reads to the getters, so a change of the sdk's lists, of how
// they are written, or of how the complement is computed cannot leave the
// tool checking the apps against another list. tools/localroutescopy's tests
// hold each app's file format and the tool's exit statuses over fixtures.
//
// package sdk_test: package sdk imports none of its own subpackages (CODESTYLE,
// package layering).

import (
	"slices"
	"testing"

	"github.com/urnetwork/sdk/v2026"
	"github.com/urnetwork/sdk/v2026/internal/localroutecopies"
)

func TestTheLocalRoutesCopyCheckReadsTheExportedLists(t *testing.T) {
	lists, err := localroutecopies.ReadSdkLists(".")
	if err != nil {
		t.Fatal(err)
	}
	values := func(list *sdk.StringList) []string {
		routes := []string{}
		for i := range list.Len() {
			routes = append(routes, list.Get(i))
		}
		return routes
	}
	for _, c := range []struct {
		name string
		read []string
		want []string
	}{
		{name: "GetTunnelExcludedRoutesIpv4", read: lists.ExcludedIpv4, want: values(sdk.GetTunnelExcludedRoutesIpv4())},
		{name: "GetTunnelExcludedRoutesIpv6", read: lists.ExcludedIpv6, want: values(sdk.GetTunnelExcludedRoutesIpv6())},
		{name: "GetTunnelCaptureRoutesIpv4", read: lists.CaptureIpv4, want: values(sdk.GetTunnelCaptureRoutesIpv4())},
		{name: "GetTunnelCaptureRoutesIpv6", read: lists.CaptureIpv6, want: values(sdk.GetTunnelCaptureRoutesIpv6())},
	} {
		if len(c.want) == 0 {
			t.Errorf("%s exports no routes", c.name)
		}
		if !slices.Equal(c.read, c.want) {
			t.Errorf("the copy check reads %s as %v, the getter exports %v", c.name, c.read, c.want)
		}
	}
}

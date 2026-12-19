//go:build !ios && !android && !js

package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The provider extender role's dns carrier (owner, 2026-12-16): it decodes
// the tld it advertises first, then both well-known tlds, so a client with a
// record from before ww.dev. (ur.xyz.), or with no record
// (connect.DefaultExtenderDnsTld), reaches it as one with a new record does.
func TestDeviceLocalProviderExtenderDnsTlds(t *testing.T) {
	cases := []struct {
		advertised string
		want       []string
	}{
		{advertised: connect.WhodisDnsTld, want: []string{"ww.dev.", "ur.xyz."}},
		{advertised: connect.LegacyDnsTld, want: []string{"ur.xyz.", "ww.dev."}},
		// none takes the client default, which the activation advertises
		{advertised: "", want: connect.ExtenderDnsTlds(connect.DefaultDnsTld)},
	}
	for _, c := range cases {
		role := &deviceLocalExtender{
			settings: &deviceLocalExtenderSettings{
				NetworkSpace: &NetworkSpace{},
				DnsTld:       c.advertised,
			},
		}
		connect.AssertEqual(t, role.serverSettings(false).DnsTlds, c.want)
	}
}

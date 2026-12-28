//go:build !ios_extension

// The tests of extender_app_rules_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of extender_app_rules_test.go
// builds there.
package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// A field holding only whitespace is a blank field, so the settings screen
// shows the derived default as a placeholder rather than claiming an override
// the space does not have (K6).
func TestExtenderSettingsWhitespaceIsABlankField(t *testing.T) {
	networkSpaceManager := NewNetworkSpaceManager(t.TempDir())
	t.Cleanup(networkSpaceManager.Close)
	networkSpace := networkSpaceManager.updateNetworkSpace(
		NewNetworkSpaceKey("space.example", "main"),
		func(values *NetworkSpaceValues) {
			values.ExtenderDnsName = "  "
			values.GossipUrl = "\t\n"
			values.ExtenderRootPublicKeys = []string{"   ", ""}
			values.ExtenderHosts = []string{" ", ""}
		},
	)

	settings := extenderSettings(networkSpace)
	connect.AssertEqual(t, settings.DnsName, "extender.space.example")
	connect.AssertEqual(t, settings.DnsNameDefault, true)
	connect.AssertEqual(t, settings.GossipUrl, "wss://gossip.space.example")
	connect.AssertEqual(t, settings.GossipUrlDefault, true)
	connect.AssertEqual(t, settings.RootPublicKeysDefault, true)
	connect.AssertEqual(t, settings.RootPublicKeys.Len(), 0)
	connect.AssertEqual(t, settings.Hosts.Len(), 0)
	connect.AssertEqual(t, settings.NetworkHost, "space.example")

	// and the empty settings of no space at all are the same shape, never nil
	empty := extenderSettings(nil)
	connect.AssertEqual(t, empty.DnsName, "")
	connect.AssertEqual(t, empty.DnsNameDefault, false)
	if empty.Hosts == nil || empty.RootPublicKeys == nil {
		t.Fatal("the empty settings carried no lists")
	}
}

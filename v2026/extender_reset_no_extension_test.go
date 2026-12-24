//go:build !ios_extension

// The tests of extender_reset_test.go that need code the iOS network extension's
// binding (ios_extension) leaves out, so that the rest of extender_reset_test.go
// builds there.
package sdk

import (
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The account screen's action answers the settings the reset leaves, every
// one the default, and the directory behind them is fresh.
func TestExtenderViewControllerResetExtenders(t *testing.T) {
	vc, networkSpace, networkSpaceManager := testExtenderViewController(t)
	hosts := NewStringList()
	hosts.Add("192.0.2.1")
	vc.SetSettings("x.example", "wss://g.example", hosts)
	testExtenderResetLearn(t, networkSpace)

	settings := vc.ResetExtenders()
	connect.AssertEqual(t, settings.DnsName, "extender.space.example")
	connect.AssertEqual(t, settings.DnsNameDefault, true)
	connect.AssertEqual(t, settings.GossipUrl, "wss://gossip.space.example")
	connect.AssertEqual(t, settings.GossipUrlDefault, true)
	connect.AssertEqual(t, settings.Hosts.Len(), 0)
	connect.AssertEqual(t, settings.RootPublicKeysDefault, true)
	testExtenderResetRequireFresh(t, "after the controller's reset", networkSpace)
	if networkSpaceManager.GetNetworkSpace(networkSpace.GetKey()) != networkSpace {
		t.Fatal("the reset replaced the space the controller holds")
	}
	if vc.GetStatus() == nil {
		t.Fatal("the controller has no status after the reset")
	}
}

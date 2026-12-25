package sdk

import (
	"context"
	"errors"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
	"github.com/urnetwork/connect/v2026/protocol"
)

// "Route locally" with the kill switch on (owner 2026-12-08: "User's choice
// wins"). The offer made a route-local rule, and connect keeps a safety drop
// blocked under a route override alone (blockActionApply), so the traffic the
// row said would leave from the device's own address stayed blocked. The
// composed tests run the sdk's rule through its translation into a real connect
// multi client whose safety rules drop the destinations, with no local
// security bypass (the kill switch on) and a local egress that dials nothing.

// Drops every egress packet to its destinations, as the safety rules drop an
// unrecognized encrypted protocol, and allows the rest.
type testing_routeLocallyDropPolicy struct {
	connect.SecurityPolicy
	droppedIps map[string]bool
}

func (self *testing_routeLocallyDropPolicy) InspectEgress(provideMode protocol.ProvideMode, ipPath *connect.IpPath, payload []byte) (connect.SecurityPolicyResult, error) {
	if self.droppedIps[ipPath.DestinationIp.String()] {
		return connect.SecurityPolicyResultDrop, nil
	}
	return connect.SecurityPolicyResultAllow, nil
}

// A multi client with the kill switch on whose safety rules drop the given
// destinations.
func testing_routeLocallyMulti(t *testing.T, droppedIps ...net.IP) *connect.RemoteUserNatMultiClient {
	t.Helper()
	dropped := map[string]bool{}
	for _, ip := range droppedIps {
		dropped[ip.String()] = true
	}
	ctx, cancel := context.WithCancel(context.Background())
	settings := connect.DefaultMultiClientSettings()
	settings.Log = connect.NewNoopLogger()
	settings.ProviderProbe = false
	settings.SecurityPolicyGenerator = func(ctx context.Context, stats *connect.SecurityPolicyStatsCollector) connect.SecurityPolicy {
		return &testing_routeLocallyDropPolicy{
			SecurityPolicy: connect.DisableSecurityPolicyWithStats(ctx, stats),
			droppedIps:     dropped,
		}
	}
	settings.LocalDialContextSettings = &connect.DialContextSettings{
		DialContext: func(ctx context.Context, network string, address string) (net.Conn, error) {
			return nil, errors.New("the test dials nothing")
		},
	}
	multi := connect.NewRemoteUserNatMultiClient(
		ctx,
		&testingDnsOwnerGenerator{},
		func(connect.TransferPath, protocol.ProvideMode, *connect.IpPath, []byte) {},
		protocol.ProvideMode_Public,
		settings,
	)
	// the kill switch on: a safety drop is blocked, not routed locally
	multi.SetLocalSecurityBypass(false)
	t.Cleanup(func() {
		cancel()
		joinCtx, joinCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer joinCancel()
		if err := multi.CloseAndWait(joinCtx); err != nil {
			t.Errorf("join the multi client: %v", err)
		}
	})
	return multi
}

// Sends one connect to the destination and answers where it went.
func testing_routeLocallySend(t *testing.T, multi *connect.RemoteUserNatMultiClient, destination net.IP) (local bool, blocked bool) {
	t.Helper()
	before := multi.PacketStats()
	packet := connect.MessagePoolCopy(craftIpv4Packet(
		connect.IpProtocolTcp, net.IPv4(10, 0, 0, 20), 43122, destination, 443, true, nil,
	))
	if !multi.SendPacket(connect.SourceId(connect.NewId()), protocol.ProvideMode_Public, packet, 0) {
		connect.MessagePoolReturn(packet)
	}
	after := multi.PacketStats()
	return before.LocalEgressPacketCount < after.LocalEgressPacketCount,
		before.BlockEgressPacketCount < after.BlockEgressPacketCount
}

func testing_routeLocallyHosts(hosts ...string) *StringList {
	list := NewStringList()
	list.addAll(hosts...)
	return list
}

func TestNewRouteLocallyOverride(t *testing.T) {
	overrideId := NewId()
	rule := NewRouteLocallyOverride(overrideId, testing_routeLocallyHosts(" app.example ", "", "203.0.113.44", "app.example", "   "))
	if rule == nil {
		t.Fatal("no rule for two host values")
	}
	if rule.OverrideId != overrideId {
		t.Fatal("the rule does not carry the caller's id")
	}
	if hosts := rule.Hosts.getAll(); !slices.Equal(hosts, []string{"app.example", "203.0.113.44"}) {
		t.Fatalf("hosts = %v, want the trimmed values without blanks or repeats", hosts)
	}
	if rule.RouteOverride == nil || !rule.RouteOverride.Local || rule.RouteOverride.Pin {
		t.Fatalf("route = %+v, want local", rule.RouteOverride)
	}
	if rule.BlockOverride == nil || rule.BlockOverride.Block {
		t.Fatalf("block = %+v, want an explicit allow", rule.BlockOverride)
	}
	if rule.AppIds != nil {
		t.Fatal("the rule names apps")
	}
	if NewRouteLocallyOverride(nil, testing_routeLocallyHosts("app.example")) != nil {
		t.Fatal("a rule without an id")
	}
	if NewRouteLocallyOverride(overrideId, testing_routeLocallyHosts(" ", "")) != nil ||
		NewRouteLocallyOverride(overrideId, nil) != nil {
		t.Fatal("a rule without a host value")
	}
}

// With the kill switch on, the rule allows its destination and routes it
// locally; the kill switch still blocks the other dropped destination; and
// removing the rule restores the block.
func TestRouteLocallyRuleUnblocksOnlyItsDestinationWithTheKillSwitchOn(t *testing.T) {
	ruleIp := net.ParseIP("203.0.113.44")
	otherIp := net.ParseIP("203.0.113.45")
	multi := testing_routeLocallyMulti(t, ruleIp, otherIp)

	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); local || !blocked {
		t.Fatalf("before the rule: local %t, blocked %t; want blocked", local, blocked)
	}

	rule := NewRouteLocallyOverride(NewId(), testing_routeLocallyHosts(ruleIp.String()))
	multi.SetBlockActionOverrides(connectBlockActionOverrides([]*BlockActionOverride{rule}, false))
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); !local || blocked {
		t.Fatalf("the rule's destination: local %t, blocked %t; want allowed and routed locally", local, blocked)
	}
	if local, blocked := testing_routeLocallySend(t, multi, otherIp); local || !blocked {
		t.Fatalf("another destination: local %t, blocked %t; want still blocked", local, blocked)
	}

	multi.SetBlockActionOverrides(connectBlockActionOverrides([]*BlockActionOverride{}, false))
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); local || !blocked {
		t.Fatalf("the rule removed: local %t, blocked %t; want blocked again", local, blocked)
	}
}

// A host bypass stored as a plain local route, as every app wrote bypass rules
// before the shared model, lets its hosts out with the kill switch on (owner,
// 2026-12-21: "Kill switch ON: excluded apps and hosts GO OUT"): the
// translation gives it the allow the canonical bypass carries, so a safety
// drop of its destination routes locally. Before, the kill switch held it.
// Other destinations stay blocked, and the stored rule is not changed.
func TestSplitTunnelKillSwitchLetsLegacyBypassHostOut(t *testing.T) {
	ruleIp := net.ParseIP("203.0.113.44")
	otherIp := net.ParseIP("203.0.113.45")
	multi := testing_routeLocallyMulti(t, ruleIp, otherIp)

	plain := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testing_routeLocallyHosts(ruleIp.String()),
		RouteOverride: &RouteOverride{Local: true},
	}
	multi.SetBlockActionOverrides(connectBlockActionOverrides([]*BlockActionOverride{plain}, false))
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); !local || blocked {
		t.Fatalf("a plain route-local rule: local %t, blocked %t; want allowed and routed locally", local, blocked)
	}
	if local, blocked := testing_routeLocallySend(t, multi, otherIp); local || !blocked {
		t.Fatalf("another destination: local %t, blocked %t; want still blocked", local, blocked)
	}
	if plain.BlockOverride != nil {
		t.Fatal("the translation changed the stored rule")
	}
	// a hosted device still never routes it locally, nor un-blocks it
	hosted := connectBlockActionOverrides([]*BlockActionOverride{plain}, true)
	if hosted[0].BlockOverride != nil || hosted[0].RouteOverride.Local {
		t.Fatalf("hosted translation = %+v, want a remote route and no allow", hosted[0])
	}
}

// The canonical bypass the shared model makes (NewSplitHostRule) lets its
// hosts out with the kill switch on, and an explicit block rule over the same
// host still wins over it.
func TestSplitTunnelKillSwitchLetsBypassHostOutAndBlockWins(t *testing.T) {
	ruleIp := net.ParseIP("203.0.113.46")
	multi := testing_routeLocallyMulti(t, ruleIp)

	bypass := NewSplitHostRule(testing_routeLocallyHosts(ruleIp.String()), SplitModeBypass)
	multi.SetBlockActionOverrides(connectBlockActionOverrides([]*BlockActionOverride{bypass}, false))
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); !local || blocked {
		t.Fatalf("a bypass rule: local %t, blocked %t; want allowed and routed locally", local, blocked)
	}

	block := NewSplitHostRule(testing_routeLocallyHosts(ruleIp.String()), SplitModeBlock)
	multi.SetBlockActionOverrides(connectBlockActionOverrides([]*BlockActionOverride{bypass, block}, false))
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); local || !blocked {
		t.Fatalf("a bypass and a block rule: local %t, blocked %t; want blocked", local, blocked)
	}
}

// A hosted device never routes locally: the rule's allow goes with its route.
func TestRouteLocallyRuleOnAHostedDeviceNeverRoutesLocally(t *testing.T) {
	ruleIp := net.ParseIP("203.0.113.44")
	multi := testing_routeLocallyMulti(t, ruleIp)

	rule := NewRouteLocallyOverride(NewId(), testing_routeLocallyHosts(ruleIp.String()))
	hosted := connectBlockActionOverrides([]*BlockActionOverride{rule}, true)
	if len(hosted) != 1 || hosted[0].BlockOverride != nil || hosted[0].RouteOverride == nil || hosted[0].RouteOverride.Local {
		t.Fatalf("hosted translation = %+v, want a remote route and no allow", hosted)
	}
	multi.SetBlockActionOverrides(hosted)
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); local || !blocked {
		t.Fatalf("a hosted device: local %t, blocked %t; want blocked", local, blocked)
	}
	// any other block override is kept, as before
	blockRule := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testing_routeLocallyHosts(ruleIp.String()),
		BlockOverride: &BlockOverride{Block: true},
	}
	if kept := connectBlockActionOverrides([]*BlockActionOverride{blockRule}, true); kept[0].BlockOverride == nil || !kept[0].BlockOverride.Block {
		t.Fatal("a hosted device dropped a block rule")
	}
}

// Moving a "Route locally" rule back into the tunnel drops its allow, so the
// kill switch blocks the destination again; other block overrides are kept.
func TestBlockActionOverrideWithRoute(t *testing.T) {
	ruleIp := net.ParseIP("203.0.113.44")
	multi := testing_routeLocallyMulti(t, ruleIp)

	rule := NewRouteLocallyOverride(NewId(), testing_routeLocallyHosts(ruleIp.String()))
	tunnel := BlockActionOverrideWithRoute(rule, &RouteOverride{Local: false})
	if tunnel.BlockOverride != nil || tunnel.RouteOverride == nil || tunnel.RouteOverride.Local ||
		tunnel.OverrideId != rule.OverrideId || tunnel.Hosts != rule.Hosts {
		t.Fatalf("into the tunnel = %+v, want the same rule with a remote route and no allow", tunnel)
	}
	multi.SetBlockActionOverrides(connectBlockActionOverrides([]*BlockActionOverride{tunnel}, false))
	if local, blocked := testing_routeLocallySend(t, multi, ruleIp); local || !blocked {
		t.Fatalf("the rule moved into the tunnel: local %t, blocked %t; want blocked", local, blocked)
	}

	if stillLocal := BlockActionOverrideWithRoute(rule, &RouteOverride{Local: true}); stillLocal.BlockOverride == nil || stillLocal.BlockOverride.Block {
		t.Fatal("a rule kept local lost its allow")
	}
	blockRule := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testing_routeLocallyHosts(ruleIp.String()),
		BlockOverride: &BlockOverride{Block: true},
	}
	if edited := BlockActionOverrideWithRoute(blockRule, &RouteOverride{Local: false}); edited.BlockOverride != blockRule.BlockOverride {
		t.Fatal("a block rule lost its block")
	}
	allowRule := &BlockActionOverride{
		OverrideId:    NewId(),
		Hosts:         testing_routeLocallyHosts(ruleIp.String()),
		BlockOverride: &BlockOverride{Block: false},
	}
	if edited := BlockActionOverrideWithRoute(allowRule, &RouteOverride{Local: false}); edited.BlockOverride != allowRule.BlockOverride {
		t.Fatal("an allow rule that never routed locally lost its allow")
	}
	if BlockActionOverrideWithRoute(nil, &RouteOverride{Local: true}) != nil {
		t.Fatal("an edit of no rule")
	}
}

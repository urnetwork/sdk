//go:build !ios_extension

// The split rules activity row's reading of a block action, one rule for every
// app (owner 2026-12-08: "Fix now, through the SDK"). Android and Windows
// offered "Route locally" for a safety drop the kill switch already routed
// locally; Apple required a block, and Linux a block with no override.
package sdk

import (
	"context"
	"testing"
	"time"
)

func TestBlockActionRowOffersRouteLocalOnlyForABlockedSafetyDrop(t *testing.T) {
	stringList := func(values ...string) *StringList {
		list := NewStringList()
		list.addAll(values...)
		return list
	}
	hosts := func() *StringList { return stringList("app.example") }
	cases := []struct {
		name             string
		blockAction      *BlockAction
		safetyRule       bool
		offersRouteLocal bool
	}{
		{
			name:             "an encrypted protocol the kill switch blocked",
			blockAction:      &BlockAction{Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: hosts()},
			safetyRule:       true,
			offersRouteLocal: true,
		},
		{
			name:             "a port the kill switch blocked",
			blockAction:      &BlockAction{Reason: BlockActionReasonSecurityPort, Block: true, Ips: stringList("203.0.113.9")},
			safetyRule:       true,
			offersRouteLocal: true,
		},
		{
			// the kill switch off, the default: routed from the device's own
			// address already, which Android and Windows still offered to do
			name:        "the same drop routed locally",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityEncrypted, Local: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "a port routed locally",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityPort, Local: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "blocked and local at once",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityEncrypted, Block: true, Local: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "bittorrent",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityBittorrent, Block: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "a non-public address",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityIp, Block: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "smtp",
			blockAction: &BlockAction{Reason: BlockActionReasonSecuritySmtp, Block: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "another security rule",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurity, Block: true, Hosts: hosts()},
			safetyRule:  true,
		},
		{
			name:        "the blocker",
			blockAction: &BlockAction{Reason: BlockActionReasonBlocker, Block: true, Hosts: hosts()},
		},
		{
			name:        "an override",
			blockAction: &BlockAction{Reason: BlockActionReasonOverride, Block: true, Hosts: hosts()},
		},
		{
			name:        "provider routed",
			blockAction: &BlockAction{Hosts: hosts()},
		},
		{
			name: "a deciding override",
			blockAction: &BlockAction{
				Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: hosts(), OverrideId: NewId(),
			},
			safetyRule: true,
		},
		{
			name: "a block override",
			blockAction: &BlockAction{
				Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: hosts(), BlockOverride: &BlockOverride{Block: true},
			},
			safetyRule: true,
		},
		{
			name: "a route override",
			blockAction: &BlockAction{
				Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: hosts(), RouteOverride: &RouteOverride{Local: false},
			},
			safetyRule: true,
		},
		{
			name: "a host an override matched",
			blockAction: &BlockAction{
				Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: hosts(), MatchedHosts: stringList("api.app.example"),
			},
			safetyRule: true,
		},
		{
			name: "an ip an override matched",
			blockAction: &BlockAction{
				Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: hosts(), MatchedIps: stringList("203.0.113.9"),
			},
			safetyRule: true,
		},
		{
			name:        "no host value for the rule",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityEncrypted, Block: true, Hosts: NewStringList(), Ips: NewStringList()},
			safetyRule:  true,
		},
		{
			name:        "no host lists at all",
			blockAction: &BlockAction{Reason: BlockActionReasonSecurityEncrypted, Block: true},
			safetyRule:  true,
		},
	}
	for _, c := range cases {
		row := blockActionRow(c.blockAction)
		if row.SafetyRule != c.safetyRule || row.OffersRouteLocal != c.offersRouteLocal {
			t.Errorf("%s: safety rule %t, offers route locally %t; want %t, %t",
				c.name, row.SafetyRule, row.OffersRouteLocal, c.safetyRule, c.offersRouteLocal)
		}
		if row == c.blockAction || c.blockAction.SafetyRule || c.blockAction.OffersRouteLocal {
			t.Errorf("%s: the row is the device's own action, or set fields on it", c.name)
		}
	}
}

// The controller's rows carry the reading, whichever way the window arrives,
// and the device's actions stay as the device made them.
func TestBlockActionViewControllerRowsCarryTheReading(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	device, err := testing_newViewControllerDevice(t, ctx)
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	defer device.Close()

	vc := device.OpenBlockActionViewController()
	defer device.CloseViewController(vc)

	now := time.Now().UnixMilli()
	hosts := NewStringList()
	hosts.Add("app.example")
	blocked := &BlockAction{
		BlockActionId: NewId(),
		Time:          now,
		Hosts:         hosts,
		Block:         true,
		Reason:        BlockActionReasonSecurityEncrypted,
	}
	routedLocally := &BlockAction{
		BlockActionId: NewId(),
		Time:          now + 1,
		Hosts:         hosts,
		Local:         true,
		Reason:        BlockActionReasonSecurityEncrypted,
	}
	blockActions := NewBlockActionList()
	blockActions.Add(blocked)
	blockActions.Add(routedLocally)
	vc.BlockActionWindowChanged(&BlockActionWindow{BlockActions: blockActions})

	rows := vc.GetBlockActions()
	if rows.Len() != 2 {
		t.Fatalf("rows = %d, want 2", rows.Len())
	}
	blockedRow := rows.Get(0)
	routedLocallyRow := rows.Get(1)
	if *blockedRow.BlockActionId != *blocked.BlockActionId || *routedLocallyRow.BlockActionId != *routedLocally.BlockActionId {
		t.Fatal("rows are not in the window's order")
	}
	if !blockedRow.SafetyRule || !blockedRow.OffersRouteLocal {
		t.Errorf("blocked row: safety rule %t, offers %t", blockedRow.SafetyRule, blockedRow.OffersRouteLocal)
	}
	if !routedLocallyRow.SafetyRule || routedLocallyRow.OffersRouteLocal {
		t.Errorf("routed locally row: safety rule %t, offers %t", routedLocallyRow.SafetyRule, routedLocallyRow.OffersRouteLocal)
	}
	if blocked.SafetyRule || blocked.OffersRouteLocal || routedLocally.SafetyRule {
		t.Error("the controller set its reading on the device's own actions")
	}
}

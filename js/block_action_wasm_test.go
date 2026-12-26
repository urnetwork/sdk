//go:build js

// A block action row as a page reads it through the binding (jsBlockAction):
// the row's reading, the sdk's one rule for every app (BlockAction.SafetyRule
// and OffersRouteLocal, sdk 9203a138), and what decided the action.
package main

import (
	"syscall/js"
	"testing"

	"github.com/urnetwork/sdk/v2026"
)

func TestBlockActionWasmCarriesTheRowsReading(t *testing.T) {
	hosts := sdk.NewStringList()
	hosts.Add("unrecognized.example")
	// a safety drop the kill switch blocked, which the row offers to route
	// locally
	offered := jsBlockAction(&sdk.BlockAction{
		BlockActionId:    sdk.NewId(),
		Time:             1700000000000,
		Hosts:            hosts,
		Block:            true,
		Reason:           sdk.BlockActionReasonSecurityEncrypted,
		SafetyRule:       true,
		OffersRouteLocal: true,
		PacketCount:      3,
		ByteCount:        1500,
	})
	if offered.Get("reason").String() != "security-encrypted" || !offered.Get("safetyRule").Bool() || !offered.Get("offersRouteLocal").Bool() {
		t.Fatalf("the row reads reason %q, safety rule %v, route locally %v", offered.Get("reason").String(), offered.Get("safetyRule"), offered.Get("offersRouteLocal"))
	}
	if offered.Get("hasBlockOverride").Bool() || offered.Get("hasRouteOverride").Bool() || !offered.Get("overrideId").IsUndefined() {
		t.Fatal("an action no override decided names an override")
	}
	if offered.Get("packetCount").Int() != 3 || offered.Get("byteCount").Int() != 1500 {
		t.Fatalf("the row counts %d packets, %d bytes", offered.Get("packetCount").Int(), offered.Get("byteCount").Int())
	}

	// an action a block rule decided: the rule's id, which override took part,
	// no safety rule chip and no offer
	overrideId := sdk.NewId()
	decided := jsBlockAction(&sdk.BlockAction{
		Hosts:         hosts,
		Block:         true,
		Reason:        sdk.BlockActionReasonOverride,
		OverrideId:    overrideId,
		BlockOverride: &sdk.BlockOverride{Block: true},
	})
	if decided.Get("overrideId").String() != overrideId.String() || !decided.Get("hasBlockOverride").Bool() || decided.Get("hasRouteOverride").Bool() {
		t.Fatalf("the decided row names override %v, block %v, route %v", decided.Get("overrideId"), decided.Get("hasBlockOverride"), decided.Get("hasRouteOverride"))
	}
	if decided.Get("safetyRule").Type() != js.TypeBoolean || decided.Get("safetyRule").Bool() || decided.Get("offersRouteLocal").Bool() {
		t.Fatal("an action a rule decided reads as a safety rule, or offers to route locally")
	}
}

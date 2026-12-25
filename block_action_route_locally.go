//go:build !sidecar_page

// "Route locally", the split rules activity row's offer for traffic the safety
// rules blocked (BlockAction.OffersRouteLocal), as one rule for every app: the
// rule the offer makes, and what a later route edit does to it.
//
// The owner's decision (2026-12-08: "User's choice wins"): the rule sends its
// host values outside the tunnel from the device's own address, as the offer
// says, with the kill switch on too. A route override alone changes only the
// route and never un-blocks a safety drop (connect blockActionApply), so the
// offer's rule also carries an explicit allow for exactly its host values. The
// kill switch keeps blocking everything else.
//
// Since 2026-12-21 every host bypass behaves as this rule does (owner: "Kill
// switch ON: excluded apps and hosts GO OUT"): the canonical bypass
// (split_tunnel_rule.go) carries the allow, and a plain local route stored
// without one gets it where the rules go to connect (connectBlockActionOverrides).
package sdk

import (
	"strings"
)

// The rule "Route locally" makes: the host values the user kept, routed
// locally (RouteOverride{Local: true}) and allowed (BlockOverride{Block:
// false}). Each value is trimmed, and blank and repeated values are dropped.
// Nil without an id or a host value. The caller adds it as it adds any other
// override.
func NewRouteLocallyOverride(overrideId *Id, hosts *StringList) *BlockActionOverride {
	if overrideId == nil || hosts == nil {
		return nil
	}
	ruleHosts := NewStringList()
	seenHosts := map[string]bool{}
	for _, host := range hosts.getAll() {
		host = strings.TrimSpace(host)
		if host == "" || seenHosts[host] {
			continue
		}
		seenHosts[host] = true
		ruleHosts.Add(host)
	}
	if ruleHosts.Len() == 0 {
		return nil
	}
	return &BlockActionOverride{
		OverrideId:    overrideId,
		Hosts:         ruleHosts,
		BlockOverride: &BlockOverride{Block: false},
		RouteOverride: &RouteOverride{Local: true},
	}
}

// Reports whether an override has the shape of the rule "Route locally"
// makes: a local route with an explicit allow.
func isRouteLocallyOverride(override *BlockActionOverride) bool {
	return override != nil &&
		override.RouteOverride != nil && override.RouteOverride.Local &&
		override.BlockOverride != nil && !override.BlockOverride.Block
}

// A copy of an override with a new route, for an editor that changes a rule's
// mode. A "Route locally" rule's allow belongs to its local route: a route that
// no longer routes locally drops it, so the kill switch blocks the
// destination's safety drops again rather than routing them locally. Any other
// block override is kept as it is. The copy shares the override's id, hosts
// and app ids.
func BlockActionOverrideWithRoute(override *BlockActionOverride, routeOverride *RouteOverride) *BlockActionOverride {
	if override == nil {
		return nil
	}
	edited := &BlockActionOverride{
		OverrideId:    override.OverrideId,
		Hosts:         override.Hosts,
		AppIds:        override.AppIds,
		BlockOverride: override.BlockOverride,
		RouteOverride: routeOverride,
	}
	if isRouteLocallyOverride(override) && (routeOverride == nil || !routeOverride.Local) {
		edited.BlockOverride = nil
	}
	return edited
}

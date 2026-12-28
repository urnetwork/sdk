//go:build !sidecar_page

package sdk

// split_tunnel_plan.go -- what each platform can enforce of the split tunnel
// rules, and what its enforcement adapter applies (SPLIT-TUNNEL.md).
//
// The capability matrix is here, by platform and OS version, so the screens
// show only what the platform can enforce and no app forks on its platform:
//
//	           app bypass   app include   app pin     children   host rules
//	android    yes          yes           API 29+     yes (uid)  yes
//	ios        no           no            no          -          yes
//	macos      15+          no            no          helpers    yes
//	windows    yes*         yes*          no**        yes        yes
//	linux      yes*         yes*          no          yes        yes
//
//	*  while the platform's mechanism loads (Windows' split tunnel driver,
//	   Linux's cgroup v2 nftables match): the adapter reports it
//	   (SplitTunnelCapabilities.AppSplitAvailability)
//	** the flow owner lookup misses most new TCP flows until it answers them
//	   at their first packet
//
// The plan is the platform's input: which app ids go outside the tunnel or
// only through it, which are pinned, and the owner's rules for bypassed
// traffic, derived once here from the rules and the capabilities. Android's
// derivation (MainService.tunnelAppSplit, vpnPacketFlowMode,
// AppSplitRulePolicy) moved here unchanged; every other platform now gets the
// same sets.

import (
	"net/netip"
	"slices"
	"strings"
)

// The platforms (SplitTunnelCapabilities.Platform).
const (
	SplitPlatformAndroid = "android"
	SplitPlatformIos     = "ios"
	SplitPlatformMacos   = "macos"
	SplitPlatformWindows = "windows"
	SplitPlatformLinux   = "linux"
)

// Whether the platform's per-app mechanism takes effect on this device
// (SplitTunnelCapabilities.AppSplitAvailability).
const (
	// nothing said yet: drawn as available
	SplitAvailabilityUnknown   = ""
	SplitAvailabilityAvailable = "available"
	// app rules cannot take effect here: the adapter's reason says why, and
	// rules already set are kept to apply once they can
	SplitAvailabilityUnavailable = "unavailable"
)

// How the platform routes apps (SplitTunnelPlan.AppMode): Android's
// VpnPacketFlowMode DENYLIST and PER_APP_ALLOWLIST, and no app rule.
const (
	// no app rule takes effect: every app uses the tunnel
	SplitAppModeNone = "none"
	// the bypass apps go outside the tunnel; every other app uses it
	SplitAppModeDenylist = "denylist"
	// only the tunnel apps use the tunnel; every other app goes outside it
	SplitAppModeAllowlist = "allowlist"
)

// What a platform can enforce of the rules (NewSplitTunnelCapabilities). The
// adapter sets the availability and its own app ids; the rest is the matrix.
type SplitTunnelCapabilities struct {
	// a SplitPlatform* value
	Platform string
	// the identity app rules are in on this platform, a SplitAppIdKind*
	// value; "" when the platform has no app rules
	AppIdKind string
	// app rules the platform can enforce
	AppBypass  bool
	AppInclude bool
	AppPin     bool
	// an app's child processes (or helpers) follow its rule
	AppChildProcesses bool
	// host rules: every platform, applied by the sdk inside the tunnel
	HostRules bool
	// a SplitAvailability* value, set by the adapter from its mechanism
	AppSplitAvailability string
	// the adapter's reason code when unavailable (Windows' NotSigned,
	// Linux's NotCgroupV2, ...); the app draws its own string for it
	AppSplitUnavailableReason string
	// the app's own ids (its package, its exe and service paths): never in a
	// rule or a set, since the app is always outside its own tunnel (CODESTYLE
	// "Operator services are excluded from the tunnel")
	SelfAppIds *StringList
}

// The capabilities of `platform` at `osMajorVersion` (the Android API level,
// the macOS major version; ignored elsewhere), with the availability unknown
// and no own app ids.
func NewSplitTunnelCapabilities(platform string, osMajorVersion int) *SplitTunnelCapabilities {
	capabilities := &SplitTunnelCapabilities{
		Platform:   platform,
		HostRules:  true,
		SelfAppIds: NewStringList(),
	}
	switch platform {
	case SplitPlatformAndroid:
		capabilities.AppIdKind = SplitAppIdKindAndroidPackage
		capabilities.AppBypass = true
		capabilities.AppInclude = true
		// ConnectivityManager.getConnectionOwnerUid
		capabilities.AppPin = 29 <= osMajorVersion
		// one uid per app
		capabilities.AppChildProcesses = true
	case SplitPlatformMacos:
		capabilities.AppIdKind = SplitAppIdKindAppleSigningId
		// the split tunnel system extension (NETransparentProxyProvider);
		// include would need per-app VPN, which is MDM-only
		capabilities.AppBypass = 15 <= osMajorVersion
		capabilities.AppChildProcesses = capabilities.AppBypass
	case SplitPlatformWindows:
		capabilities.AppIdKind = SplitAppIdKindWindowsExePath
		capabilities.AppBypass = true
		capabilities.AppInclude = true
		// the service's flow-owner lookup names each new flow's process at
		// its first packet (windows Service/FlowOwner.h); offered, like the
		// other app modes, only while the split-tunnel driver loads
		// (AppSplitAvailability)
		capabilities.AppPin = true
		capabilities.AppChildProcesses = true
	case SplitPlatformLinux:
		capabilities.AppIdKind = SplitAppIdKindLinuxDesktopId
		capabilities.AppBypass = true
		capabilities.AppInclude = true
		capabilities.AppChildProcesses = true
	case SplitPlatformIos:
		// per-app VPN (NEAppRule) is MDM-only: host rules only
	}
	return capabilities
}

// Whether the platform has app rules at all.
func (self *SplitTunnelCapabilities) HasAppRules() bool {
	return self != nil && (self.AppBypass || self.AppInclude || self.AppPin)
}

// Whether the app rules can take effect now.
func (self *SplitTunnelCapabilities) AppRulesAvailable() bool {
	return self.HasAppRules() && self.AppSplitAvailability != SplitAvailabilityUnavailable
}

// The app modes the platform offers, in the order the screens show them.
func (self *SplitTunnelCapabilities) AppModes() *StringList {
	modes := NewStringList()
	if self == nil {
		return modes
	}
	if self.AppBypass {
		modes.Add(SplitModeBypass)
	}
	if self.AppInclude {
		modes.Add(SplitModeInclude)
	}
	if self.AppPin {
		modes.Add(SplitModePin)
	}
	return modes
}

func (self *SplitTunnelCapabilities) appModeOffered(mode string) bool {
	switch mode {
	case SplitModeBypass:
		return self.AppBypass
	case SplitModeInclude:
		return self.AppInclude
	case SplitModePin:
		return self.AppPin
	default:
		return false
	}
}

func (self *SplitTunnelCapabilities) isSelf(appId string) bool {
	if self == nil || self.SelfAppIds == nil {
		return false
	}
	for _, selfAppId := range self.SelfAppIds.getAll() {
		if SplitAppIdMatches(self.AppIdKind, selfAppId, appId) {
			return true
		}
	}
	return false
}

// Whether a rule's apps are in the platform's identity: its own kind, or ""
// (written on this device before the field).
func (self *SplitTunnelCapabilities) ownsAppIdKind(appIdKind string) bool {
	return appIdKind == "" || (self != nil && self.AppIdKind != "" && appIdKind == self.AppIdKind)
}

func (self *SplitTunnelCapabilities) copy() *SplitTunnelCapabilities {
	if self == nil {
		return NewSplitTunnelCapabilities("", 0)
	}
	out := *self
	out.SelfAppIds = NewStringList()
	if self.SelfAppIds != nil {
		out.SelfAppIds.addAll(self.SelfAppIds.getAll()...)
	}
	return &out
}

// What the platform's enforcement adapter applies (NewSplitTunnelPlan).
type SplitTunnelPlan struct {
	// a later one for each change of the plan (SplitTunnelEnforcement)
	Generation int64
	// a SplitAppMode* value
	AppMode string
	// denylist: the apps outside the tunnel. Empty otherwise
	BypassAppIds *StringList
	// allowlist: the only apps in the tunnel, the included and the pinned
	// apps. Empty otherwise
	TunnelAppIds *StringList
	// the apps held to one exit: the FlowOwnerLookup answers only for these
	// (the device filters its answers to them too)
	PinnedAppIds *StringList
	// the identity the app ids are in
	AppIdKind string
	// an app's child processes follow its decision
	AppChildProcesses bool

	// The owner's rules for traffic outside the tunnel (2026-12-21), the same
	// on every platform:

	// traffic outside the tunnel resolves with the device's own DNS (the
	// platform's resolver, Private DNS on android); tunnelled apps keep the
	// tunnel's DNS
	BypassDnsNative bool
	// the kill switch never holds traffic outside the tunnel: it holds only
	// traffic meant for the tunnel (SplitTunnelAppHeldByKillSwitch). The
	// firewall permits the apps outside the tunnel in every state
	KillSwitchHoldsTunnelOnly bool
	// the app decisions apply whenever the tunnel captures traffic,
	// connecting, connected or held by the kill switch, not only while
	// connected
	EnforceWhileCapturing bool
	// IPv6 follows the same decisions as IPv4: an app outside the tunnel keeps
	// its IPv6, and tunnelled traffic's IPv6 is captured or held, never left
	// on the physical network
	Ipv6FollowsDecisions bool

	// Rule changes reach connections already open (SplitTunnelEnforcement):

	// the apps whose decision changed since the last plan; the adapter closes
	// or resets their open connections, which keep the path they started on
	// otherwise (a driver redirects new sockets only)
	ChangedAppIds *StringList
	// the host rules changed since the last plan
	HostRulesChanged bool

	// The addresses and ranges (canonical: an address, or a masked range)
	// the host rules bypass, block-free: what a firewall floor lifts while the
	// kill switch holds traffic with no window and no packet reaches the sdk
	// (Windows' WFP, Linux's nft floor). A bypass by name cannot be lifted
	// there; inside a capturing tunnel the sdk routes names and addresses
	// alike (connect SplitBypass)
	BypassHostRoutes *StringList
}

// The plan the rules make on a platform. App rules in another platform's
// identity (from a sync, later) are kept and not applied. Per app, the first
// rule that names it decides (Android's and the sdk's dedup). A mode the
// platform cannot enforce takes no effect: an include rule on macOS leaves the
// app in the tunnel, and a bypass rule there before macOS 15 too.
func NewSplitTunnelPlan(overrides *BlockActionOverrideList, capabilities *SplitTunnelCapabilities) *SplitTunnelPlan {
	if capabilities == nil {
		capabilities = NewSplitTunnelCapabilities("", 0)
	}
	plan := &SplitTunnelPlan{
		AppMode:                   SplitAppModeNone,
		BypassAppIds:              NewStringList(),
		TunnelAppIds:              NewStringList(),
		PinnedAppIds:              NewStringList(),
		AppIdKind:                 capabilities.AppIdKind,
		AppChildProcesses:         capabilities.AppChildProcesses,
		BypassDnsNative:           true,
		KillSwitchHoldsTunnelOnly: true,
		EnforceWhileCapturing:     true,
		Ipv6FollowsDecisions:      true,
		ChangedAppIds:             NewStringList(),
		BypassHostRoutes:          NewStringList(),
	}
	plan.BypassHostRoutes.addAll(splitBypassHostRoutes(overrides)...)
	if !capabilities.HasAppRules() {
		return plan
	}

	decisions := splitAppDecisions(overrides, capabilities)
	var bypass, include, pinned []string
	// an app a rule includes, pinned or not
	anyIncluded := false
	for _, decision := range decisions {
		switch decision.mode {
		case SplitModeBypass:
			bypass = append(bypass, decision.appId)
		case SplitModeInclude:
			include = append(include, decision.appId)
			anyIncluded = true
		case SplitModePin:
			pinned = append(pinned, decision.appId)
			anyIncluded = anyIncluded || decision.included
		}
	}

	switch {
	case capabilities.AppInclude && anyIncluded:
		// Android's allowlist: the included apps, and the pinned apps, which
		// use the tunnel like any other (a pin is placement, not membership)
		plan.AppMode = SplitAppModeAllowlist
		plan.TunnelAppIds.addAll(include...)
		plan.TunnelAppIds.addAll(pinned...)
	case capabilities.AppBypass && 0 < len(bypass):
		plan.AppMode = SplitAppModeDenylist
		plan.BypassAppIds.addAll(bypass...)
	}
	if capabilities.AppPin {
		plan.PinnedAppIds.addAll(pinned...)
	}
	return plan
}

// One app's decision (splitAppDecisions).
type splitAppDecision struct {
	appId string
	mode  string
	// a pinned app a rule also includes: it counts as an include for the
	// allowlist, as Android's localOverrideAppIds counted it
	included bool
	ruleId   string
	origin   string
}

// The decision of every app the rules name in the platform's identity, in the
// order the rules first name them, the platform's own apps left out.
//
// Android's precedence (localOverrideAppIds with pinnedAppIdsOf), which every
// platform now shares, for an app more than one rule names:
//   - its membership is the first rule naming it that is not a pin: a local
//     route bypasses it, a remote route includes it, and a rule both local
//     and pinned bypasses it (local wins over a pin);
//   - a pin rule naming it pins it, in any order, unless it is bypassed.
//
// So [pin X, include X] includes and pins X (the allowlist, with X in it,
// pinned), [pin X, bypass X] bypasses X, and [include X, bypass X] includes X.
// The device keeps one rule per app on every write (splitOneRulePerApp), so
// two rules for one app come only from rules stored before that.
func splitAppDecisions(overrides *BlockActionOverrideList, capabilities *SplitTunnelCapabilities) []*splitAppDecision {
	var decisions []*splitAppDecision
	if overrides == nil {
		return decisions
	}
	type appRules struct {
		appId            string
		membership       string
		membershipRuleId string
		membershipOrigin string
		pinned           bool
		pinRuleId        string
		pinOrigin        string
	}
	var keys []string
	appRulesByKey := map[string]*appRules{}
	for _, override := range overrides.getAll() {
		if override == nil || override.AppIds == nil || !capabilities.ownsAppIdKind(override.AppIdKind) {
			continue
		}
		mode := splitAppModeOf(override)
		if mode == SplitModeDefault {
			continue
		}
		ruleId := ""
		if override.OverrideId != nil {
			ruleId = override.OverrideId.String()
		}
		for _, appId := range override.AppIds.getAll() {
			if appId == "" || capabilities.isSelf(appId) {
				continue
			}
			key := splitAppIdKey(capabilities.AppIdKind, appId)
			rules, ok := appRulesByKey[key]
			if !ok {
				rules = &appRules{appId: appId}
				appRulesByKey[key] = rules
				keys = append(keys, key)
			}
			if mode == SplitModePin {
				if !rules.pinned {
					rules.pinned = true
					rules.pinRuleId = ruleId
					rules.pinOrigin = override.Origin
				}
			} else if rules.membership == "" {
				rules.membership = mode
				rules.membershipRuleId = ruleId
				rules.membershipOrigin = override.Origin
			}
		}
	}
	for _, key := range keys {
		rules := appRulesByKey[key]
		decision := &splitAppDecision{appId: rules.appId}
		switch {
		case rules.membership == SplitModeBypass:
			decision.mode = SplitModeBypass
			decision.ruleId = rules.membershipRuleId
			decision.origin = rules.membershipOrigin
		case rules.pinned:
			decision.mode = SplitModePin
			decision.included = rules.membership == SplitModeInclude
			decision.ruleId = rules.pinRuleId
			decision.origin = rules.pinOrigin
		default:
			decision.mode = rules.membership
			decision.ruleId = rules.membershipRuleId
			decision.origin = rules.membershipOrigin
		}
		decisions = append(decisions, decision)
	}
	return decisions
}

// Keeps one rule per app as a rule is written, so two rules can no longer
// decide one app differently on two platforms (owner, 2026-12-21): the apps of
// a written app rule leave every other app rule of the same identity, and a
// rule left naming no app is removed. The newest write wins, as a user's last
// choice does, and two concurrent writes for one app leave one rule. Rules
// with hosts are left as they are (the migration splits mixed rules).
// `current` already holds `added`.
func splitOneRulePerApp(current []*BlockActionOverrideRpc, added *BlockActionOverrideRpc) []*BlockActionOverrideRpc {
	if added == nil || len(added.AppIds) == 0 || 0 < len(added.Hosts) {
		return current
	}
	out := make([]*BlockActionOverrideRpc, 0, len(current))
	for _, override := range current {
		if override == added || override == nil || len(override.AppIds) == 0 || 0 < len(override.Hosts) {
			out = append(out, override)
			continue
		}
		kind := added.AppIdKind
		if kind == "" {
			kind = override.AppIdKind
		} else if override.AppIdKind != "" && override.AppIdKind != kind {
			// another platform's identity
			out = append(out, override)
			continue
		}
		var rest []string
		for _, appId := range override.AppIds {
			named := false
			for _, addedAppId := range added.AppIds {
				if appId != "" && splitAppIdKey(kind, appId) == splitAppIdKey(kind, addedAppId) {
					named = true
					break
				}
			}
			if !named {
				rest = append(rest, appId)
			}
		}
		switch {
		case len(rest) == len(override.AppIds):
			out = append(out, override)
		case len(rest) == 0:
			// it named only the written rule's apps
		default:
			remaining := *override
			remaining.AppIds = rest
			out = append(out, &remaining)
		}
	}
	return out
}

// The address values of the host rules a bypass decides, canonical, sorted,
// each once: what a firewall lifts while the kill switch holds traffic with
// no window, where the sdk sees no packet (Windows' WFP floor, Linux's nft
// floor; owner decision 2). Names are left out, since a firewall cannot match
// a name. A value a block rule's address or range overlaps is left out too,
// since a block wins (SplitHostDecision).
func splitBypassHostRoutes(overrides *BlockActionOverrideList) []string {
	if overrides == nil {
		return nil
	}
	var blocked []netip.Prefix
	for _, override := range overrides.getAll() {
		if override == nil || override.Hosts == nil || override.BlockOverride == nil || !override.BlockOverride.Block {
			continue
		}
		for _, value := range override.Hosts.getAll() {
			if prefix, err := parseSplitAddrOrPrefix(strings.TrimSpace(value)); err == nil {
				blocked = append(blocked, prefix)
			}
		}
	}
	seen := map[string]bool{}
	var routes []string
	for _, override := range overrides.getAll() {
		if override == nil || override.Hosts == nil || SplitRuleKindOf(override) != SplitRuleKindHost ||
			SplitRuleModeOf(override) != SplitModeBypass {
			continue
		}
		for _, value := range override.Hosts.getAll() {
			prefix, err := parseSplitAddrOrPrefix(strings.TrimSpace(value))
			if err != nil {
				continue
			}
			overlapped := false
			for _, block := range blocked {
				if block.Overlaps(prefix) {
					overlapped = true
					break
				}
			}
			if overlapped {
				continue
			}
			route := prefix.String()
			if prefix.IsSingleIP() {
				route = prefix.Addr().String()
			}
			if !seen[route] {
				seen[route] = true
				routes = append(routes, route)
			}
		}
	}
	slices.Sort(routes)
	return routes
}

// Whether an app's traffic leaves outside the tunnel under the plan: a bypass
// app in denylist mode, and every app but the tunnel apps in allowlist mode.
// The firewall permits such traffic in every state, the kill switch's
// included (KillSwitchHoldsTunnelOnly).
func SplitTunnelAppOutside(plan *SplitTunnelPlan, appId string) bool {
	if plan == nil {
		return false
	}
	switch plan.AppMode {
	case SplitAppModeDenylist:
		return splitAppListContains(plan.AppIdKind, plan.BypassAppIds, appId)
	case SplitAppModeAllowlist:
		return !splitAppListContains(plan.AppIdKind, plan.TunnelAppIds, appId)
	default:
		return false
	}
}

// Whether the kill switch holds an app's traffic: only traffic meant for the
// tunnel, while the kill switch is on and the tunnel is not connected (owner,
// 2026-12-21: "The kill switch protects only traffic meant for the VPN").
func SplitTunnelAppHeldByKillSwitch(plan *SplitTunnelPlan, appId string, killSwitch bool, tunnelConnected bool) bool {
	if !killSwitch || tunnelConnected {
		return false
	}
	return !SplitTunnelAppOutside(plan, appId)
}

// Whether an app's own DNS lookups go to the device's resolver: an app outside
// the tunnel resolves natively (BypassDnsNative).
func SplitTunnelAppResolvesNatively(plan *SplitTunnelPlan, appId string) bool {
	return plan != nil && plan.BypassDnsNative && SplitTunnelAppOutside(plan, appId)
}

func splitAppListContains(appIdKind string, list *StringList, appId string) bool {
	if list == nil {
		return false
	}
	for _, listAppId := range list.getAll() {
		if SplitAppIdMatches(appIdKind, listAppId, appId) {
			return true
		}
	}
	return false
}

// The apps whose decision differs between two plans: outside or not, or
// pinned or not. Sorted.
func splitPlanChangedAppIds(previous *SplitTunnelPlan, next *SplitTunnelPlan) []string {
	appIds := map[string]bool{}
	for _, plan := range []*SplitTunnelPlan{previous, next} {
		if plan == nil {
			continue
		}
		for _, list := range []*StringList{plan.BypassAppIds, plan.TunnelAppIds, plan.PinnedAppIds} {
			if list != nil {
				for _, appId := range list.getAll() {
					appIds[appId] = true
				}
			}
		}
	}
	modeChanged := previous == nil || next == nil || previous.AppMode != next.AppMode
	var changed []string
	for appId := range appIds {
		outsideChanged := SplitTunnelAppOutside(previous, appId) != SplitTunnelAppOutside(next, appId)
		pinnedChanged := (previous != nil && splitAppListContains(previous.AppIdKind, previous.PinnedAppIds, appId)) !=
			(next != nil && splitAppListContains(next.AppIdKind, next.PinnedAppIds, appId))
		if outsideChanged || pinnedChanged {
			changed = append(changed, appId)
		}
	}
	if modeChanged && previous != nil && next != nil &&
		(previous.AppMode == SplitAppModeAllowlist || next.AppMode == SplitAppModeAllowlist) {
		// entering or leaving allowlist mode moves every app not named: the
		// adapter resets all, which "*" says
		changed = append(changed, "*")
	}
	slices.Sort(changed)
	return changed
}

// The plan's content without its generation and changes, for comparing two.
func splitPlanKey(plan *SplitTunnelPlan) string {
	if plan == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(plan.AppMode)
	b.WriteString("|")
	b.WriteString(plan.AppIdKind)
	for _, list := range []*StringList{plan.BypassAppIds, plan.TunnelAppIds, plan.PinnedAppIds} {
		b.WriteString("|")
		if list != nil {
			b.WriteString(strings.Join(list.getAll(), "\x00"))
		}
	}
	if plan.AppChildProcesses {
		b.WriteString("|children")
	}
	b.WriteString("|")
	if plan.BypassHostRoutes != nil {
		b.WriteString(strings.Join(plan.BypassHostRoutes.getAll(), "\x00"))
	}
	return b.String()
}

// The host rules' content, for telling a change of them.
func splitHostRulesKey(overrides *BlockActionOverrideList) string {
	if overrides == nil {
		return ""
	}
	var b strings.Builder
	for _, override := range overrides.getAll() {
		if override == nil || override.OverrideId == nil || override.Hosts == nil || override.Hosts.Len() == 0 {
			continue
		}
		b.WriteString(override.OverrideId.String())
		b.WriteString(":")
		b.WriteString(SplitRuleModeOf(override))
		b.WriteString(":")
		b.WriteString(strings.Join(override.Hosts.getAll(), ","))
		b.WriteString(";")
	}
	return b.String()
}

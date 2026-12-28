//go:build !sidecar_page

package sdk

// split_tunnel_rule.go -- the one split tunnel rule model every app uses
// (SPLIT-TUNNEL.md; owner, 2026-12-21: "split tunnel rules on all platforms
// to be the same with shared logic in go").
//
// A rule is a BlockActionOverride, stored as the device stores them today
// (LocalState .block_action_overrides, per network space), so Android's
// stored decisions and every other platform's read back unchanged. This file
// reads a rule as one of the modes below and makes the canonical shape of
// each, and holds the shared pieces each app used to keep its own copy of:
// the typed host checker, the host decision (which rule decides a host), the
// presets and the app identity matcher.
//
// A rule targets either hosts or apps:
//   - A host rule names hosts (an exact name, "*.H" for H's subdomains, "**.H"
//     for H and its subdomains, an address or a range). connect applies it
//     inside the tunnel on every platform.
//   - An app rule names apps by the platform's identity (AppIdKind). The
//     platform applies it through its enforcement adapter
//     (split_tunnel_plan.go).
//
// The modes and their canonical shapes:
//
//	host bypass   RouteOverride{Local: true} with BlockOverride{Block: false}
//	host tunnel   RouteOverride{Local: false}
//	host pin      RouteOverride{Local: false, Pin: true}
//	host block    BlockOverride{Block: true}
//	host allow    BlockOverride{Block: false}
//	app bypass    RouteOverride{Local: true}
//	app include   RouteOverride{Local: false}
//	app pin       RouteOverride{Local: false, Pin: true}
//
// The app shapes are Android's (AppSplitMode.of(local, pin)), read exactly as
// Android reads them: local is bypass whatever the pin, else pin, else
// include.
//
// A host bypass carries the allow (owner, 2026-12-21: "Kill switch ON:
// excluded apps and hosts GO OUT. The kill switch protects only traffic meant
// for the VPN"): bypassed traffic leaves as if URnetwork were off, safety
// drops and the ad blocker included. A host rule stored as a plain local
// route, as every app wrote them before, reads as bypass and gets the allow
// where the rules go to connect (connectBlockActionOverrides), so its stored
// bytes never change. An explicit block rule still wins over a bypass.

import (
	"net/netip"
	"slices"
	"strings"
	"time"
)

// What a rule targets (SplitRuleKindOf).
const (
	SplitRuleKindHost = "host"
	SplitRuleKindApp  = "app"
	// both hosts and apps: connect applies the hosts to every app, so the
	// app ids say nothing of the hosts. No app writes one; the migration
	// splits a stored one into a host rule and an app rule
	SplitRuleKindMixed = "mixed"
	// no hosts and no apps: the rule does nothing
	SplitRuleKindNone = ""
)

// What a rule does with what it targets (SplitRuleModeOf). Untyped so gomobile
// exports them on every platform.
const (
	// no rule: an app row's choice to remove the app's rule, and the mode of
	// a rule that does nothing
	SplitModeDefault = ""
	// host or app: outside the tunnel, from the device's own address, with
	// the device's own DNS, and never held by the kill switch
	SplitModeBypass = "bypass"
	// host: through the tunnel, the countermand of a broader bypass
	SplitModeTunnel = "tunnel"
	// app: only the included apps use the tunnel (the platform's allowlist);
	// while any app is included, bypass rules have no effect
	SplitModeInclude = "include"
	// host or app: through the tunnel, held to one exit
	SplitModePin = "pin"
	// host: dropped
	SplitModeBlock = "block"
	// host: un-blocked, the countermand of a blocker or safety block
	SplitModeAllow = "allow"
)

// The identity an app rule's AppIds are in. A rule with "" was written on
// this device before the field existed, by this device's platform, and is
// read as the platform's own kind.
const (
	// android: the package name, "com.example.app"
	SplitAppIdKindAndroidPackage = "android_package"
	// macOS: the code signing identifier, "com.example.App"
	SplitAppIdKindAppleSigningId = "apple_signing_id"
	// windows: the full path of the executable image
	SplitAppIdKindWindowsExePath = "windows_exe_path"
	// linux: the desktop entry id, "org.example.App.desktop"
	SplitAppIdKindLinuxDesktopId = "linux_desktop_id"
)

// Where a rule came from (BlockActionOverride.Origin).
const (
	// the user made it
	SplitRuleOriginUser = ""
	// URnetwork added it as a default (the platform's built-in bypass apps,
	// split_tunnel_migration.go); the user can change or remove it
	SplitRuleOriginDefault = "default"
	// carried over from the platform's own store at migration (Linux's
	// "(outside VPN)" launchers)
	SplitRuleOriginImport = "import"
	// a preset made it: the prefix of "preset:<preset id>"
	SplitRuleOriginPresetPrefix = "preset:"
)

// Why a typed host is refused (SplitHostValidation.Error).
const (
	SplitHostErrorNone        = ""
	SplitHostErrorNotAscii    = "not_ascii"
	SplitHostErrorBadName     = "bad_name"
	SplitHostErrorBadWildcard = "bad_wildcard"
	SplitHostErrorBadRange    = "bad_range"
	SplitHostErrorDuplicate   = "duplicate"
	// another value of the rule already covers it (CoveredBy)
	SplitHostErrorCovered = "covered"
)

// The kind of a rule: hosts, apps, both or neither.
func SplitRuleKindOf(override *BlockActionOverride) string {
	if override == nil {
		return SplitRuleKindNone
	}
	hasHosts := override.Hosts != nil && 0 < override.Hosts.Len()
	hasApps := override.AppIds != nil && 0 < override.AppIds.Len()
	switch {
	case hasHosts && hasApps:
		return SplitRuleKindMixed
	case hasHosts:
		return SplitRuleKindHost
	case hasApps:
		return SplitRuleKindApp
	default:
		return SplitRuleKindNone
	}
}

// The mode a rule has, read from its shape (see the file comment). A mixed
// rule reads as its host part does.
func SplitRuleModeOf(override *BlockActionOverride) string {
	switch SplitRuleKindOf(override) {
	case SplitRuleKindApp:
		return splitAppModeOf(override)
	case SplitRuleKindHost, SplitRuleKindMixed:
		return splitHostModeOf(override)
	default:
		return SplitModeDefault
	}
}

// Android's AppSplitMode.of(local, pin), and nothing for a rule with no route.
func splitAppModeOf(override *BlockActionOverride) string {
	route := override.RouteOverride
	switch {
	case route == nil:
		return SplitModeDefault
	case route.Local:
		return SplitModeBypass
	case route.Pin:
		return SplitModePin
	default:
		return SplitModeInclude
	}
}

// As connect merges a rule's own block and route: a block wins, then a local
// route, then a pin, then a remote route, then an allow alone.
func splitHostModeOf(override *BlockActionOverride) string {
	block := override.BlockOverride
	route := override.RouteOverride
	switch {
	case block != nil && block.Block:
		return SplitModeBlock
	case route != nil && route.Local:
		return SplitModeBypass
	case route != nil && route.Pin:
		return SplitModePin
	case route != nil:
		return SplitModeTunnel
	case block != nil:
		return SplitModeAllow
	default:
		return SplitModeDefault
	}
}

// Whether `mode` is one a host rule can have.
func isSplitHostMode(mode string) bool {
	switch mode {
	case SplitModeBypass, SplitModeTunnel, SplitModePin, SplitModeBlock, SplitModeAllow:
		return true
	default:
		return false
	}
}

// Whether `mode` is one an app rule can have.
func isSplitAppMode(mode string) bool {
	switch mode {
	case SplitModeBypass, SplitModeInclude, SplitModePin:
		return true
	default:
		return false
	}
}

// The preset origin of a preset's rule.
func SplitRuleOriginPreset(presetId string) string {
	return SplitRuleOriginPresetPrefix + presetId
}

// The canonical host rule of `mode` over `hosts` (trimmed, lowercased, blank
// and repeated values dropped), with a new id. Nil for a mode no host rule has
// or no host value.
func NewSplitHostRule(hosts *StringList, mode string) *BlockActionOverride {
	return newSplitHostRule(NewId(), hosts, mode, SplitRuleOriginUser, time.Now())
}

func newSplitHostRule(ruleId *Id, hosts *StringList, mode string, origin string, now time.Time) *BlockActionOverride {
	if ruleId == nil || !isSplitHostMode(mode) {
		return nil
	}
	ruleHosts := NewStringList()
	seen := map[string]bool{}
	if hosts != nil {
		for _, host := range hosts.getAll() {
			host = strings.ToLower(strings.TrimSpace(host))
			if host == "" || seen[host] {
				continue
			}
			seen[host] = true
			ruleHosts.Add(host)
		}
	}
	if ruleHosts.Len() == 0 {
		return nil
	}
	rule := &BlockActionOverride{
		OverrideId:   ruleId,
		Hosts:        ruleHosts,
		Origin:       origin,
		ModifiedTime: now.UnixMilli(),
	}
	switch mode {
	case SplitModeBypass:
		rule.RouteOverride = &RouteOverride{Local: true}
		rule.BlockOverride = &BlockOverride{Block: false}
	case SplitModeTunnel:
		rule.RouteOverride = &RouteOverride{Local: false}
	case SplitModePin:
		rule.RouteOverride = &RouteOverride{Local: false, Pin: true}
	case SplitModeBlock:
		rule.BlockOverride = &BlockOverride{Block: true}
	case SplitModeAllow:
		rule.BlockOverride = &BlockOverride{Block: false}
	}
	return rule
}

// The canonical app rule of `mode` for one app, with a new id. Nil for a mode
// no app rule has or an empty app id.
func NewSplitAppRule(appId string, appIdKind string, mode string) *BlockActionOverride {
	return newSplitAppRule(NewId(), appId, appIdKind, mode, SplitRuleOriginUser, time.Now())
}

func newSplitAppRule(ruleId *Id, appId string, appIdKind string, mode string, origin string, now time.Time) *BlockActionOverride {
	appId = strings.TrimSpace(appId)
	if ruleId == nil || appId == "" || !isSplitAppMode(mode) {
		return nil
	}
	appIds := NewStringList()
	appIds.Add(appId)
	rule := &BlockActionOverride{
		OverrideId:   ruleId,
		AppIds:       appIds,
		AppIdKind:    appIdKind,
		Origin:       origin,
		ModifiedTime: now.UnixMilli(),
	}
	switch mode {
	case SplitModeBypass:
		rule.RouteOverride = &RouteOverride{Local: true}
	case SplitModeInclude:
		rule.RouteOverride = &RouteOverride{Local: false}
	case SplitModePin:
		rule.RouteOverride = &RouteOverride{Local: false, Pin: true}
	}
	return rule
}

// What a typed host value checks to (ValidateSplitRuleHost).
type SplitHostValidation struct {
	// the value the rule stores, "" when refused or empty
	Normalized string
	// a SplitHostError* value, SplitHostErrorNone when accepted or empty
	Error string
	// with SplitHostErrorCovered: the value that covers it
	CoveredBy string
	// the stored form when it differs from what was typed (a masked range,
	// a canonical address), for the editor to show
	Note string
	// Normalized is set and Error is none
	Accepted bool
}

const (
	splitHostMaxNameLength  = 253
	splitHostMaxLabelLength = 63
)

// Checks a typed host value for a rule whose other values are `existing`. It
// is never more permissive than connect's matcher: the matcher files anything
// it cannot parse as an exact host name, so an invalid value would make a rule
// that is saved and never matches. Accepted values are:
//   - an exact name of two or more labels (ascii letters, digits, hyphens);
//   - "*.H" (H's subdomains) or "**.H" (H and its subdomains) over such a name;
//   - an IPv4 or IPv6 address, stored canonical (an IPv4-mapped IPv6 address
//     as IPv4);
//   - an IPv4 or IPv6 range, stored masked.
//
// Android's SplitRuleHostInput and Apple's, moved here.
func ValidateSplitRuleHost(raw string, existing *StringList) *SplitHostValidation {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return &SplitHostValidation{}
	}
	refused := func(err string) *SplitHostValidation {
		return &SplitHostValidation{Error: err}
	}
	for i := 0; i < len(host); i += 1 {
		if 127 < host[i] {
			// the matcher compares bytes, and a resolved name arrives as
			// punycode, so a unicode name could never match
			return refused(SplitHostErrorNotAscii)
		}
	}

	var normalized string
	var note string
	if base, ok := splitWildcardBase(host); ok {
		if !isValidSplitHostName(base) {
			return refused(SplitHostErrorBadWildcard)
		}
		normalized = host
	} else if strings.Contains(host, "/") {
		masked, ok := maskedSplitHostRange(host)
		if !ok {
			return refused(SplitHostErrorBadRange)
		}
		normalized = masked
		if masked != host {
			note = masked
		}
	} else if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
		normalized = addr.Unmap().String()
		if normalized != host {
			note = normalized
		}
	} else {
		if !isValidSplitHostName(host) {
			return refused(SplitHostErrorBadName)
		}
		normalized = host
	}

	if existing != nil {
		values := existing.getAll()
		for _, value := range values {
			if strings.ToLower(strings.TrimSpace(value)) == normalized {
				return refused(SplitHostErrorDuplicate)
			}
		}
		for _, value := range values {
			value = strings.ToLower(strings.TrimSpace(value))
			if splitWildcardCovers(value, normalized) {
				return &SplitHostValidation{Error: SplitHostErrorCovered, CoveredBy: value}
			}
		}
	}
	return &SplitHostValidation{
		Normalized: normalized,
		Note:       note,
		Accepted:   true,
	}
}

// The base of "*.H" or "**.H".
func splitWildcardBase(host string) (string, bool) {
	if base, ok := strings.CutPrefix(host, "**."); ok {
		return base, true
	}
	if base, ok := strings.CutPrefix(host, "*."); ok {
		return base, true
	}
	return "", false
}

// Two or more labels of ascii letters, digits and inner hyphens.
func isValidSplitHostName(name string) bool {
	if name == "" || splitHostMaxNameLength < len(name) || strings.HasSuffix(name, ".") {
		return false
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" || splitHostMaxLabelLength < len(label) {
			return false
		}
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return false
		}
		for i := 0; i < len(label); i += 1 {
			c := label[i]
			if !('a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

// A range as netip.ParsePrefix reads it, masked. The bits are digits with no
// leading zero, as ParsePrefix requires.
func maskedSplitHostRange(value string) (string, bool) {
	prefix, err := netip.ParsePrefix(value)
	if err != nil || prefix.Addr().Zone() != "" {
		return "", false
	}
	return prefix.Masked().String(), true
}

// Whether the wildcard `wildcard` covers `candidate`, as the matcher does:
// "**.H" covers H and its subdomains, "*.H" its subdomains only.
func splitWildcardCovers(wildcard string, candidate string) bool {
	if base, ok := strings.CutPrefix(wildcard, "**."); ok {
		return candidate == base || strings.HasSuffix(candidate, "."+base)
	}
	if base, ok := strings.CutPrefix(wildcard, "*."); ok {
		return strings.HasSuffix(candidate, "."+base)
	}
	return false
}

// Whether one rule value matches a host name or address, as connect's matcher
// (ip_block_action.go newBlockActionMatcher, matchAddrWith) does: values and
// names compare lowercased; "**.H" matches H and its subdomains, "*.H" its
// subdomains; a range matches the addresses in it and an address itself.
func splitHostValueMatches(value string, host string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" || host == "" {
		return false
	}
	if base, ok := strings.CutPrefix(value, "**."); ok {
		return host == base || strings.HasSuffix(host, "."+base)
	}
	if base, ok := strings.CutPrefix(value, "*."); ok {
		return strings.HasSuffix(host, "."+base)
	}
	addr, addrErr := netip.ParseAddr(host)
	if addrErr == nil {
		addr = addr.Unmap()
	}
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return addrErr == nil && prefix.Masked().Contains(addr)
	}
	if valueAddr, err := netip.ParseAddr(value); err == nil {
		return addrErr == nil && valueAddr.Unmap() == addr
	}
	return value == host
}

// Which rules decide a host, and how (SplitHostDecision).
type SplitHostCheck struct {
	// a rule matches the host
	Matched bool
	// the effective mode: block, else bypass, else pin, else tunnel, else
	// allow; SplitModeDefault when no rule matches
	Mode string
	// the rule that decides the mode
	RuleId string
	// the rules that decide the block and the route, "" for none
	BlockRuleId string
	RouteRuleId string
	// an allow is in force (an explicit allow, or a bypass's)
	Allowed bool
}

// Which rules decide `host` (a name or an address) and the mode that results:
// the shared host checker, as connect merges overrides (ip_block_action.go
// blockActionMatch.merge). A block wins over an allow, a local route over a
// pin, a pin over a remote route, each order-independent; a block stops the
// route. connect also extends a matched block to the destination's address
// cluster, which a host alone cannot show; a local route applies only to the
// destination it matches, as here. A host rule's legacy plain local route
// carries the allow (connectBlockActionOverrides). Only host rules match.
func SplitHostDecision(overrides *BlockActionOverrideList, host string) *SplitHostCheck {
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	check := &SplitHostCheck{Mode: SplitModeDefault}
	if overrides == nil || host == "" {
		return check
	}
	var block *BlockOverride
	var route *RouteOverride
	for _, override := range overrides.getAll() {
		if override == nil || override.OverrideId == nil || override.Hosts == nil {
			continue
		}
		matched := false
		for _, value := range override.Hosts.getAll() {
			if splitHostValueMatches(value, host) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		ruleId := override.OverrideId.String()
		ruleBlock := override.BlockOverride
		if ruleBlock == nil && override.RouteOverride != nil && override.RouteOverride.Local {
			ruleBlock = &BlockOverride{Block: false}
		}
		if ruleBlock != nil {
			if block == nil || !block.Block && ruleBlock.Block {
				block = ruleBlock
				check.BlockRuleId = ruleId
			}
		}
		if ruleRoute := override.RouteOverride; ruleRoute != nil {
			if route == nil ||
				(!route.Local && ruleRoute.Local) ||
				(!route.Local && !route.Pin && ruleRoute.Pin) {
				route = ruleRoute
				check.RouteRuleId = ruleId
			}
		}
		check.Matched = true
	}
	switch {
	case block != nil && block.Block:
		check.Mode = SplitModeBlock
		check.RuleId = check.BlockRuleId
	case route != nil && route.Local:
		check.Mode = SplitModeBypass
		check.RuleId = check.RouteRuleId
	case route != nil && route.Pin:
		check.Mode = SplitModePin
		check.RuleId = check.RouteRuleId
	case route != nil:
		check.Mode = SplitModeTunnel
		check.RuleId = check.RouteRuleId
	case block != nil:
		check.Mode = SplitModeAllow
		check.RuleId = check.BlockRuleId
	}
	check.Allowed = block != nil && !block.Block
	return check
}

// Whether a name the device resolves goes to the device's own resolver rather
// than the tunnel's (owner, 2026-12-21: DNS for bypassed apps and hosts is
// native, like their traffic; tunnelled traffic keeps the VPN's DNS). A name a
// bypass decides resolves natively, so the answer suits the local address the
// connection leaves from.
func SplitHostResolvesNatively(overrides *BlockActionOverrideList, name string) bool {
	return SplitHostDecision(overrides, name).Mode == SplitModeBypass
}

// A preset: the ranges a service publishes for routing its traffic around a
// VPN, made into one bypass rule. Apple's SplitRulePreset, moved here so every
// app offers it.
type SplitPreset struct {
	PresetId string
	// the service's name in English; the apps show their own string for the
	// preset id
	Name string
	// the rule's values, as the matcher stores them
	Hosts *StringList
	// where the service publishes them
	SourceUrl string
}

type SplitPresetList struct {
	exportedList[*SplitPreset]
}

func NewSplitPresetList() *SplitPresetList {
	return &SplitPresetList{
		exportedList: *newExportedList[*SplitPreset](),
	}
}

const (
	SplitPresetMicrosoftTeams = "microsoft-teams"
	SplitPresetGoogleMeet     = "google-meet"
)

// The ranges change rarely, but they do change: check them against the
// sources when touching this (last checked 2026-10-04, Apple's copy).
var splitPresets = []struct {
	presetId  string
	name      string
	hosts     []string
	sourceUrl string
}{
	{
		// Microsoft 365 endpoint set 11 ("Optimize"): Teams media, which
		// Microsoft says to route outside a VPN
		presetId:  SplitPresetMicrosoftTeams,
		name:      "Microsoft Teams calls",
		hosts:     []string{"52.112.0.0/14", "52.122.0.0/15", "2603:1063::/38"},
		sourceUrl: "https://learn.microsoft.com/en-us/microsoft-365/enterprise/microsoft-365-vpn-implement-split-tunnel",
	},
	{
		// the Meet media ranges (Workspace, then consumer), which Google says
		// to route outside a VPN by prefix
		presetId: SplitPresetGoogleMeet,
		name:     "Google Meet calls",
		hosts: []string{
			"74.125.250.0/24",
			"74.125.247.128/32",
			"2001:4860:4864:5::/64",
			"2001:4860:4864:4:8000::/128",
			"142.250.82.0/24",
			"2001:4860:4864:6::/64",
		},
		sourceUrl: "https://knowledge.workspace.google.com/admin/meet/prepare-your-network-for-meet-meetings-and-live-streams",
	},
}

// The presets every app offers, in order.
func SplitPresets() *SplitPresetList {
	presets := NewSplitPresetList()
	for _, preset := range splitPresets {
		hosts := NewStringList()
		hosts.addAll(preset.hosts...)
		presets.Add(&SplitPreset{
			PresetId:  preset.presetId,
			Name:      preset.name,
			Hosts:     hosts,
			SourceUrl: preset.sourceUrl,
		})
	}
	return presets
}

func splitPresetHosts(presetId string) []string {
	for _, preset := range splitPresets {
		if preset.presetId == presetId {
			return preset.hosts
		}
	}
	return nil
}

// Whether one rule already holds every value of the preset, so applying it
// again would only add a second copy.
func splitPresetApplied(presetId string, overrides []*BlockActionOverride) bool {
	presetHosts := splitPresetHosts(presetId)
	if len(presetHosts) == 0 {
		return false
	}
	for _, override := range overrides {
		if override == nil || override.Hosts == nil {
			continue
		}
		hosts := override.Hosts.getAll()
		all := true
		for _, presetHost := range presetHosts {
			if !slices.Contains(hosts, presetHost) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// Whether an app identity the platform observed (a flow's owner, a running
// process) is the app a rule names, by the kind's own rule:
//   - windows exe paths compare ignoring case and slash direction;
//   - Apple signing identifiers compare ignoring case, and an app of three or
//     more labels also covers its helpers below it ("com.example.App" covers
//     "com.example.App.helper"), as macOS's split tunnel extension matched;
//   - Android packages and Linux desktop ids compare exactly (a desktop id
//     with or without its ".desktop").
func SplitAppIdMatches(appIdKind string, ruleAppId string, observedAppId string) bool {
	if ruleAppId == "" || observedAppId == "" {
		return false
	}
	switch appIdKind {
	case SplitAppIdKindWindowsExePath:
		return splitWindowsPathKey(ruleAppId) == splitWindowsPathKey(observedAppId)
	case SplitAppIdKindAppleSigningId:
		rule := strings.ToLower(ruleAppId)
		observed := strings.ToLower(observedAppId)
		if rule == observed {
			return true
		}
		if strings.Count(rule, ".") < 2 || strings.Contains(rule, "..") {
			// a short identifier never takes a whole vendor out
			return false
		}
		return strings.HasPrefix(observed, rule+".")
	case SplitAppIdKindLinuxDesktopId:
		return strings.TrimSuffix(ruleAppId, ".desktop") == strings.TrimSuffix(observedAppId, ".desktop")
	default:
		return ruleAppId == observedAppId
	}
}

func splitWindowsPathKey(path string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(path), "/", `\`))
}

// The key two app ids of a kind share when they name the same app, for
// first-wins dedup. Apple helpers are separate apps for dedup.
func splitAppIdKey(appIdKind string, appId string) string {
	switch appIdKind {
	case SplitAppIdKindWindowsExePath:
		return splitWindowsPathKey(appId)
	case SplitAppIdKindAppleSigningId:
		return strings.ToLower(appId)
	case SplitAppIdKindLinuxDesktopId:
		return strings.TrimSuffix(appId, ".desktop")
	default:
		return appId
	}
}

// An address or a range, as the matcher parses one.
func parseSplitAddrOrPrefix(value string) (netip.Prefix, error) {
	if prefix, err := netip.ParsePrefix(value); err == nil {
		return prefix, nil
	}
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Prefix{}, err
	}
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

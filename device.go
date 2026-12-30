//go:build !sidecar_page

package sdk

import (
	"strings"

	"github.com/urnetwork/connect"
)

// the device upgrades the api, including setting the client jwt
// closing the device does not close the api

// the app handling the packet transfer should instantiate `DeviceLocal`
// which has additional packet flow functions than the `Device` interface
// most users should just use the `Device` type which is compatible with
// running in multiple processes via RPC

type ProvideChangeListener interface {
	ProvideChanged(provideEnabled bool)
}

type ProvideModeChangeListener interface {
	ProvideModeChanged(provideMode int)
}

type ProvidePausedChangeListener interface {
	ProvidePausedChanged(providePaused bool)
}

type ProvideNetworkModeChangeListener interface {
	ProvideNetworkModeChanged(provideNetworkMode string)
}

type ProvideControlModeChangeListener interface {
	ProvideControlModeChanged(provideControlMode string)
}

type PerformanceProfileChangeListener interface {
	PerformanceProfileChanged(performanceProfile *PerformanceProfile)
}

// fired whenever the set of providers with an established, identity-verified
// e2e session may have changed. Consumers re-read
// `Device.GetProviderIdentities`.
type ProviderIdentityChangeListener interface {
	ProviderIdentitiesChanged()
}

type OfflineChangeListener interface {
	OfflineChanged(offline bool, vpnInterfaceWhileOffline bool)
}

type ConnectChangeListener interface {
	ConnectChanged(connectEnabled bool)
}

type RouteLocalChangeListener interface {
	RouteLocalChanged(routeLocal bool)
}

type BlockerEnabledChangeListener interface {
	BlockerEnabledChanged(blockerEnabled bool)
}

type VpnInterfaceWhileOfflineChangeListener interface {
	VpnInterfaceWhileOfflineChanged(vpnInterfaceWhileOffline bool)
}

type ConnectLocationChangeListener interface {
	ConnectLocationChanged(location *ConnectLocation)
}

type DefaultLocationChangeListener interface {
	DefaultLocationChanged(location *ConnectLocation)
}

type CanShowRatingDialogChangeListener interface {
	CanShowRatingDialogChanged(canShowRatingDialog bool)
}

type CanPromptIntroFunnelChangeListener interface {
	CanPromptIntroFunnelChanged(canPromptIntroFunnel bool)
}

type AllowForegroundChangeListener interface {
	AllowForegroundChanged(allowForeground bool)
}

type CanReferChangeListener interface {
	CanReferChanged(canRefer bool)
}

// FIXME rename to ProvideSecretKeysChangeListener
type ProvideSecretKeysListener interface {
	ProvideSecretKeysChanged(provideSecretKeyList *ProvideSecretKeyList)
}

type BlockActionWindowChangeListener interface {
	BlockActionWindowChanged(blockActionWindow *BlockActionWindow)
}

type BlockActionOverridesChangeListener interface {
	BlockActionOverridesChanged(blockActionOverrides *BlockActionOverrideList)
}

type BlockStatsChangeListener interface {
	BlockStatsChanged(blockStats *BlockStats)
}

type ContractStatsChangeListener interface {
	ContractStatsChanged(contractStats *ContractStats)
}

type ContractDetailsChangeListener interface {
	ContractDetailsChanged(contractDetails *ContractDetails)
}

type DnsResolverSettingsChangeListener interface {
	DnsResolverSettingsChanged(dnsResolverSettings *DnsResolverSettings)
}

// fired when the dns resolver status changes: its state, its verification or
// the selection it describes (dns_resolver_status.go). The blocked-lookups
// count changes without a callback; read it with `GetDnsBlockedCount`.
type DnsResolverStatusChangeListener interface {
	DnsResolverStatusChanged(dnsResolverStatus *DnsResolverStatus)
}

type TransportSettingsChangeListener interface {
	TransportSettingsChanged(transportSettings *TransportSettings)
}

type ProviderTransportSettingsChangeListener interface {
	ProviderTransportSettingsChanged(transportSettings *TransportSettings)
}

type TransportStatusChangeListener interface {
	TransportStatusChanged(transportStatus *TransportStatus)
}

type ProviderTransportStatusChangeListener interface {
	ProviderTransportStatusChanged(transportStatus *TransportStatus)
}

type PacketStatsChangeListener interface {
	PacketStatsChanged(packetStats *PacketStats)
}

type NetworkPeersChangeListener interface {
	NetworkPeersChanged(networkPeers *NetworkPeers)
}

// receive a packet into the local raw socket
type ReceivePacket interface {
	ReceivePacket(ipVersion int, ipProtocol int, packet []byte)
}

type TunnelChangeListener interface {
	TunnelChanged(tunnelStarted bool)
}

type ContractStatusChangeListener interface {
	ContractStatusChanged(contractStatus *ContractStatus)
}

type WindowStatusChangeListener interface {
	WindowStatusChanged(windowStatus *WindowStatus)
}

type JwtRefreshListener interface {
	// JWT refresh is intentionally handled by each Device implementation.
	// DeviceRemote refreshes on the remote/app side, so this listener is not
	// bridged over DeviceLocal RPC like durable device-state listeners.
	// JwtRefreshed(jwt *ByJwt)
	JwtRefreshed(jwt string)
}

type AuthLogoutListener interface {
	// fired when the stored auth is no longer valid on the server (for
	// example the jwt's client was removed) and the local auth state has
	// been cleared. The app must treat this as a logout: drop the device
	// and return to the login flow. The device's GetAuthLogoutCause, read
	// here, says why.
	AuthLogout()
}

type IpProtocol = int

const (
	IpProtocolUnknown int = 0
	IpProtocolUdp     int = 1
	IpProtocolTcp     int = 2
)

type ContractStatus struct {
	InsufficientBalance bool
	NoPermission        bool
	// Retired, always false: it was the paid status the platform sealed into
	// contracts, for the old idea that paid traffic earned the provider more
	// and should be prioritized, and no contract carries it any more. It stays
	// only because the apps still name it; drop it once they no longer do.
	Premium bool
}

type BlockStats struct {
	AllowedCount int
	BlockedCount int
}

type BlockActionWindow struct {
	BlockActions *BlockActionList
}

type BlockActionOverride struct {
	// this is set by the caller and must be ensured unique by the caller
	OverrideId *Id
	// hosts mean the traffic overlaps any of the hosts
	// a host can be 1. an exact hostname 2. a wildcard host name (*.H matches subdomains of H,
	// **.H matches H and subdomains) 3. an ipv4 or ipv6 subnet 4. an ipv4 or ipv6
	Hosts *StringList
	// the apps, in the identity AppIdKind names: package names on android,
	// signing identifiers on macOS, exe paths on windows, desktop ids on linux
	AppIds        *StringList
	BlockOverride *BlockOverride
	RouteOverride *RouteOverride
	// The fields below make a rule mean the same on any device, so the rules
	// can sync network-wide later with no format change (SPLIT-TUNNEL.md).
	// Each is empty or zero on a rule stored before it, which reads as before.

	// the identity AppIds are in, a SplitAppIdKind* value; "" is this
	// device's own platform's
	AppIdKind string
	// where the rule came from, a SplitRuleOrigin* value; "" is the user
	Origin string
	// when the rule was last made or changed, unix epoch milliseconds; 0 is
	// before this field
	ModifiedTime int64
}

type OverrideLocalAppIds struct {
	Included *StringList
	Excluded *StringList
}

type BlockOverride struct {
	Block bool
}

type RouteOverride struct {
	Local bool
	// Pin holds the matching traffic to one stable exit. For an APP rule
	// every flow the app owns joins one app-scoped group instead of its
	// per-domain groups, so the app's api and cdns share an exit across both
	// ip versions; for a HOST rule the flows keep their ordinary domain
	// grouping and gain only a longer tolerance for a quarantined exit.
	// Routing (local/remote) is unchanged. Stored rules from before this
	// field read back unpinned (the store is json).
	Pin bool
}

// a routing decision, aggregated per cluster per event epoch.
// decisions are made on the cluster level (destinations that activity-associate
// share the decision), so one action carries all the ips and hosts in the cluster
type BlockAction struct {
	BlockActionId *Id
	Time          int64
	// cluster ips that did NOT match an override (disjoint from MatchedIps)
	Ips *StringList
	// cluster hosts that did NOT match an override (disjoint from MatchedHosts)
	Hosts *StringList
	// the exact ips and hosts that matched an override rule, disjoint from Ips/Hosts
	// so nothing is shown or counted twice (empty when no override matched). The UI
	// renders these distinctly (green) at the front of the row.
	MatchedIps   *StringList
	MatchedHosts *StringList
	// the cluster's addresses and names the action does not list: past the
	// device's per-action bound, 16 of each on iOS, matched values first
	// (DeviceLocalSettings.blockActionMaxIpCount, blockActionMaxHostCount).
	// Zero when the lists hold the whole cluster. A row can show them as "and
	// N more"; a rule made from a row ("Route locally") names only the listed
	// hosts
	OmittedIpCount   int
	OmittedHostCount int
	Block            bool
	Local            bool
	// the applied overrides, when an override determined the decision.
	// `OverrideId` is the deciding override (see `BlockActionOverride.OverrideId`);
	// the block override's id when the block and route decisions came from
	// different overrides. the override may have been removed since the decision
	OverrideId    *Id
	BlockOverride *BlockOverride
	RouteOverride *RouteOverride
	PacketCount   int
	ByteCount     int64
	// what decided a blocked or locally routed action, one of the
	// BlockActionReason values; empty for ordinary provider-routed traffic
	Reason string

	// The split rules activity row's reading of the action, set on the rows
	// BlockActionViewController returns and false on an action read from the
	// device itself. Fields rather than methods, so the c abi carries them.

	// the URnetwork safety rules decided the action (IsSecurity): the row's
	// "Safety rule" chip
	SafetyRule bool
	// the row offers "Route locally", a new local split rule with the action's
	// host values: the safety rules blocked the action, its reason is one a
	// route-local rule is offered for (RouteLocalOverridable), no override
	// decided it or matched any of its hosts, and it has a host value for the
	// rule. What the rules route locally already (with the kill switch off, the
	// default: a program's own protocol such as ssh, and an unrecognized
	// encrypted one) is not offered.
	OffersRouteLocal bool
}

// BlockAction reasons. The security reasons mean the URnetwork safety rules kept
// the traffic off the providers. With the kill switch on it is blocked. With it
// off, a program's own protocol on its tcp port (ssh, ftp), smtp's port 25 and
// unrecognized encrypted traffic take the device's own route, and what else the
// port and address rules refuse is blocked (connect ip_security_local_route.go).
const (
	// looked fully encrypted and matched no recognized protocol
	BlockActionReasonSecurityEncrypted = connect.BlockActionReasonSecurityEncrypted
	// a BitTorrent signature; never overridable
	BlockActionReasonSecurityBittorrent = connect.BlockActionReasonSecurityBittorrent
	// the destination port is not allowed
	BlockActionReasonSecurityPort = connect.BlockActionReasonSecurityPort
	// the destination address is not public or is on the reputation blocklist
	BlockActionReasonSecurityIp = connect.BlockActionReasonSecurityIp
	// smtp must be encrypted, and port 25 is routed locally
	BlockActionReasonSecuritySmtp = connect.BlockActionReasonSecuritySmtp
	// another security rule
	BlockActionReasonSecurity = connect.BlockActionReasonSecurity
	// the ad/tracker blocker matched
	BlockActionReasonBlocker = connect.BlockActionReasonBlocker
	// a user block or route override decided
	BlockActionReasonOverride = connect.BlockActionReasonOverride
)

// IsSecurity reports whether the URnetwork safety rules decided the action.
func (self *BlockAction) IsSecurity() bool {
	switch self.Reason {
	case BlockActionReasonSecurityEncrypted,
		BlockActionReasonSecurityBittorrent,
		BlockActionReasonSecurityPort,
		BlockActionReasonSecurityIp,
		BlockActionReasonSecuritySmtp,
		BlockActionReasonSecurity:
		return true
	default:
		return false
	}
}

// RouteLocalOverridable reports whether the apps offer a route-local override
// (a host or app rule) for the reason: an unrecognized encrypted protocol, or
// a port that is not allowed. The safety rules drop that traffic rather than
// refuse it outright: it never goes to a provider, it is blocked with the kill
// switch on, and with it off some of it takes the device's own route (the
// reasons above).
// BitTorrent and non-public destinations are refused whatever an override
// says, and the other security reasons are not offered.
func (self *BlockAction) RouteLocalOverridable() bool {
	switch self.Reason {
	case BlockActionReasonSecurityEncrypted, BlockActionReasonSecurityPort:
		return true
	default:
		return false
	}
}

// cumulative packet counts by route.
// remote is traffic egressed to providers. local is traffic routed
// to the local user nat (route local and security bypass).
// block counts traffic dropped by the security rules, split by direction:
// egress is blocked on the way out, ingress on the way in
type PacketStats struct {
	RemoteEgressPacketCount  int64
	RemoteEgressByteCount    int64
	RemoteIngressPacketCount int64
	RemoteIngressByteCount   int64
	LocalEgressPacketCount   int64
	LocalEgressByteCount     int64
	LocalIngressPacketCount  int64
	LocalIngressByteCount    int64
	BlockEgressPacketCount   int64
	BlockEgressByteCount     int64
	BlockIngressPacketCount  int64
	BlockIngressByteCount    int64
	// Packets the device's tunnel nat dropped, unsent, because no tun mapped
	// their source (connect TunnelNat.Egress), by the source's family: IPv4,
	// IPv6, and anything that is neither. A tun that sends before its Map
	// drops everything it sends, so a count that rises reads as a fault on
	// the device, not a provider that never answered; the device's log reports
	// the drops too. Client stats only: zero in provider stats and in the
	// carrier breakdown.
	TunnelNatUnheldIpv4DropPacketCount  int64
	TunnelNatUnheldIpv6DropPacketCount  int64
	TunnelNatUnheldOtherDropPacketCount int64
	// TransportStats partitions the remote totals by the physical carrier.
	// The top-level fields remain the aggregate; local and blocked traffic are
	// intentionally absent from the carrier breakdown.
	TransportStats *TransportPacketStatsList
}

// TransportPacketStats maps one stable transport type to its contribution to
// the enclosing aggregate PacketStats. Stats.TransportStats is nil so the
// value does not recursively contain another breakdown.
type TransportPacketStats struct {
	TransportType TransportType
	Stats         *PacketStats
	// Live negotiated H1 connections, independent of the cumulative byte
	// counters. Both can be nonzero in a mixed provider window. Zero for other
	// transport types and older SDK peers. H1+ remains TransportTypeH1.
	H1WebSocketConnectionCount int64
	H1PlusConnectionCount      int64
}

type TransportPacketStatsList struct {
	exportedList[*TransportPacketStats]
}

func NewTransportPacketStatsList() *TransportPacketStatsList {
	return &TransportPacketStatsList{
		exportedList: *newExportedList[*TransportPacketStats](),
	}
}

type ContractStats struct {
	ContractUsedByteCount int64
	ContractByteCount     int64
	ContractBitRate       int

	CompanionContractUsedByteCount int64
	CompanionContractByteCount     int64
	CompanionContractBitRate       int
}

// Contract lifecycle status carried on ContractDetails.Status.
//
// A contract is Open while active. When it closes it is reported ONE more time
// with Closed -- a one-shot tombstone -- so consumers see its final byte counts,
// then it is evicted. There is no pairing between contracts: a renewal is simply
// a close of one contract and an open of another.
const (
	ContractStatusOpen   = "open"
	ContractStatusClosed = "closed"
)

// ContractDetails is one contract of one direction (egress or ingress, per the
// feed it is reported on). Contracts are not paired across directions -- the
// send and receive contracts of a peer are fundamentally many-to-many.
type ContractDetails struct {
	ContractId            *Id
	ContractUsedByteCount int64
	ContractByteCount     int64
	ContractBitRate       int
	ContractTransferPath  *TransferPath

	// ContractStatusOpen or ContractStatusClosed. Closed appears once (a
	// tombstone) then the contract is evicted.
	Status string
}

type WindowStatus struct {
	// ConnectionGeneration changes only when the destination transport is
	// replaced. It distinguishes a new window that is honestly forming from
	// ordinary readiness churn inside the current window, and lets consumers
	// discard late events from a retired window.
	ConnectionGeneration          int64
	TargetSize                    int
	MinSatisfied                  bool
	ProviderStateInEvaluation     int
	ProviderStateEvaluationFailed int
	ProviderStateNotAdded         int
	ProviderStateAdded            int
	ProviderStateRemoved          int
	// The Added providers split by address-family category (see ip_family.go).
	// They sum to ProviderStateAdded. A legacy provider counts as v4-only.
	ProviderDualstackCount int
	ProviderV4OnlyCount    int
	ProviderV6OnlyCount    int
	// Ipv6Available is true while at least one Added provider can carry IPv6
	// (dualstack or v6-only). While false after the window has formed, the
	// tunnel answers AAAA queries empty and refuses v6 flows with an ICMPv6
	// no-route reply, so apps connect over v4 at once (connect/IPV6.md B6).
	Ipv6Available bool
	// True while a window client can carry UDP: the server's network checks
	// label it dualproto (server FP2-PROTOCOL.md §7.2). While false after the
	// window has formed, the tunnel answers UDP with an ICMP port unreachable,
	// so QUIC falls back to TCP at once (§7.7). A fixed destination carries
	// every flow, as a legacy provider reads dualproto.
	UdpAvailable bool
	// How many clients the limited window holds: providers whose network
	// checks failed only over UDP, offered for the TCP flows they can carry
	// (§7.4). They are not in the Provider* counts, which stay on the normal
	// windows, and a change to them alone sends no window status. 0 for a
	// fixed destination.
	LimitedWindowSize int
	// StallReason is the machine-readable diagnosis while the window is still
	// forming: evaluating | platform-unreachable | providers-unresponsive |
	// rate-limited | auth-failing | device-clock-wrong (the connect
	// WindowStall* constants). device-clock-wrong is platform-unreachable on a
	// device whose clock is measured wrong (DeviceClockWrong): the app shows
	// the device clock message, not the connection region picker
	// (DeviceClockWrongOnStall, CantReachOnStall). Empty when the source
	// predates the field; treat as evaluating.
	StallReason string
	// Failed is the terminal presentation-state latch: the window hit its
	// outcome deadline twice with zero providers Added (see the connect
	// package's window honesty layer). It never stops fill, resize, evaluation,
	// or carrier retry machinery. A provider landing later clears it. The
	// connect view controller mirrors it as the CONNECT_FAILED connection
	// status while the retries continue underneath.
	Failed bool
	// Filled is true while the window holds every exit it means to for now
	// (connect WindowExpandEvent.Filled): MinSatisfied and TargetSize do not
	// say so. False when the source predates the field.
	Filled bool
	// FormGeneration changes when the windows of one connection start over, as
	// for another mode or after an outage that took every exit. Single exits
	// replaced leave it. With ConnectionGeneration it tells one window from
	// the next. 0 when the source predates the field.
	FormGeneration int64
	// DeviceClockWrong is true while the device's clock is measured more than
	// 5 minutes off URnetwork's (device_clock.go). The app shows the device
	// clock message: the clock is wrong, and how to set it right. URnetwork
	// itself corrects for the clock, so the connection may well work; other
	// checks and apps do not. False while nothing is measured, and when the
	// source predates the field.
	DeviceClockWrong bool
	// DeviceClockSkewMillis is how far the device's clock is off while
	// DeviceClockWrong, to the minute: positive when the device clock is
	// ahead of URnetwork's, negative when it is behind. 0 otherwise.
	DeviceClockSkewMillis int64
}

type NetworkPeers struct {
	Connected         *NetworkPeerList
	DisconnectedCount int
}

type NetworkPeer struct {
	ClientId       *Id
	ProvideEnabled bool
	Principal      string
	Roles          *StringList
	DeviceSpec     string
	DeviceName     string
}

// DnsResolverSettings is the gomobile-friendly surface for how the device resolves
// DNS — plain DNS and/or DoH, against local and/or remote servers. It mirrors the
// resolver configuration in the connect package; the string lists hold resolver IPs
// and DoH endpoint URLs. TLS/cert-pinning is applied internally and not exposed here.
//
// The selection (PresetId, dns_presets.go) is the source of truth: while it is
// set, the device derives the lists from it and ignores the lists given, and
// the lists it reads back are the derived ones. Editors never build this from
// scratch; they start from the dns_presets_ui.go helpers, so every field
// survives a save.
type DnsResolverSettings struct {
	// The selection: DnsPresetIdDefault for URnetwork's built-in resolver,
	// a catalog preset id, "regional-<cc>" for a country's regional
	// recommendation, or empty for the explicit lists below (Custom).
	// Custom settings that name no resolver, no toggle on with a server in
	// its list, apply as DnsPresetIdDefault (DnsResolverSettingsHasResolver).
	PresetId string
	// The user's configuration id of a personal preset, else empty. It
	// travels only in the DoH path and is never logged or sent to URnetwork.
	PresetPersonalId string

	EnableRemoteDoh bool
	EnableLocalDoh  bool
	EnableRemoteDns bool
	EnableLocalDns  bool
	// EnableFallback ("fast DNS on connect", off by default) races a handicapped
	// resolver over the local host network when the tunnel resolver is slow,
	// bridging tunnel startup at the cost of revealing those lookups to the local
	// network. The fallback servers are derived as the host-side projection of the
	// resolver settings above. When false, DNS only ever resolves through the tunnel
	EnableFallback bool
	// DnsUpgradeMaskAddress is the plain-DNS address advertised to the OS while
	// the UpgradeMux intercepts UDP/TCP :53. It is a stand-in for the mux, not
	// an upstream resolver.
	DnsUpgradeMaskAddress string

	RemoteDohUrlsIpv4 *StringList
	RemoteDohUrlsIpv6 *StringList
	LocalDohUrlsIpv4  *StringList
	LocalDohUrlsIpv6  *StringList
	RemoteDnsIpv4     *StringList
	RemoteDnsIpv6     *StringList
	LocalDnsIpv4      *StringList
	LocalDnsIpv6      *StringList
}

// a well known regional dns server, associated to a country code.
// these are suggestions the ui can surface when connected to the region
type RegionalDnsServer struct {
	CountryCode string
	Name        string
	Ipv4        string
}

// GetRegionalDnsServers enumerates the well known regional dns servers
func GetRegionalDnsServers() *RegionalDnsServerList {
	servers := NewRegionalDnsServerList()
	for _, server := range connect.RegionalDnsServers() {
		servers.Add(&RegionalDnsServer{
			CountryCode: server.CountryCode,
			Name:        server.Name,
			Ipv4:        server.Ipv4,
		})
	}
	return servers
}

// HasRegionalDnsRecommendation reports whether the country has a recommended
// dns configuration (the strong-privacy defaults are known not to work there)
func HasRegionalDnsRecommendation(countryCode string) bool {
	return 0 < len(connect.RegionalDnsServerIps(countryCode))
}

// GetRecommendedDnsResolverSettings returns the recommended dns settings for a
// country (unencrypted remote dns only, using the region's known-working
// servers), or nil when there is no recommendation. shares the connect
// recommendation used by the server proxy config. The settings select the
// country's regional pick ("regional-<cc>").
func GetRecommendedDnsResolverSettings(countryCode string) *DnsResolverSettings {
	resolver := connect.RegionalDnsResolverSettings(countryCode)
	if resolver == nil {
		return nil
	}
	settings := dnsResolverSettingsFromConnect(resolver)
	settings.PresetId = DnsPresetIdRegionalPrefix + strings.ToLower(strings.TrimSpace(countryCode))
	return settings
}

// GetDefaultDnsResolverSettings returns the default, most secure dns settings:
// encrypted DNS over HTTPS through the tunnel only. The host-side DoH fallback
// while the tunnel starts is off (an opt-in). This is what the device uses out
// of the box, and it selects URnetwork's default (DnsPresetIdDefault).
func GetDefaultDnsResolverSettings() *DnsResolverSettings {
	muxSettings := connect.DefaultUpgradeMuxSettings()
	if muxSettings == nil || muxSettings.Dns == nil || muxSettings.Dns.Resolver == nil {
		return nil
	}
	settings := dnsResolverSettingsFromConnect(muxSettings.Dns.Resolver)
	settings.EnableFallback = muxSettings.Dns.Fallback != nil
	settings.PresetId = DnsPresetIdDefault
	return settings
}

// The native tunnel interface and provider packetizer share the 1280-byte
// inner mtu. Carrier framing accounts for its outer overhead separately.
// The interface remains wide enough for ipv6 (connect/IPV6.md C1).
func GetDefaultTunnelMtu() int32 {
	return int32(connect.DefaultTunnelMtu)
}

// every device must also support the unexported `device` interface
type Device interface {
	deviceSocketDialer
	// OpenSocket is the mobile-compatible socket entry point. Nil TLS options
	// mean plain TCP/UDP; non-nil options enable TLS/DTLS with verification.
	OpenSocket(network, address string, timeoutMillis int64, tlsOptions *SocketTLSOptions) (*Socket, error)

	GetClientId() *Id
	GetInstanceId() *Id

	GetNetworkSpace() *NetworkSpace

	GetApi() *Api

	GetStats() *DeviceStats

	// GetLicenses returns the open source licenses and data attributions the
	// app must publish, for `app` (one of the LicenseApp* constants). The
	// list is embedded in the SDK (license.yml) and needs no network.
	GetLicenses(app string) *LicenseInfoList

	GetShouldShowRatingDialog() bool

	GetCanShowRatingDialog() bool

	SetCanShowRatingDialog(canShowRatingDialog bool)

	AddCanShowRatingDialogChangeListener(listener CanShowRatingDialogChangeListener) Sub

	GetCanPromptIntroFunnel() bool

	SetCanPromptIntroFunnel(canPrompt bool)

	AddCanPromptIntroFunnelChangeListener(listener CanPromptIntroFunnelChangeListener) Sub

	GetAllowForeground() bool

	SetAllowForeground(allowForeground bool)

	AddAllowForegroundChangeListener(listener AllowForegroundChangeListener) Sub

	GetProvideControlMode() string // auto, always, never

	SetProvideControlMode(mode string)

	AddProvideControlModeChangeListener(listener ProvideControlModeChangeListener) Sub

	GetProvideNetworkMode() string // wifi, cellular, etc.

	SetProvideNetworkMode(mode string)

	AddProvideNetworkModeChangeListener(listener ProvideNetworkModeChangeListener) Sub

	GetCanRefer() bool

	SetCanRefer(canRefer bool)

	AddCanReferChangeListener(listener CanReferChangeListener) Sub

	SetRouteLocal(routeLocal bool)

	GetRouteLocal() bool

	SetBlockerEnabled(blockerEnabled bool)

	GetBlockerEnabled() bool

	LoadProvideSecretKeys(provideSecretKeyList *ProvideSecretKeyList)

	InitProvideSecretKeys()

	GetProvideEnabled() bool

	GetConnectEnabled() bool

	SetProvideMode(provideMode int)

	GetProvideMode() int

	AddProvideModeChangeListener(listener ProvideModeChangeListener) Sub

	// the platform's pause, the battery and power policy; the share budget's
	// pause is GetProvideShareStatus().BudgetReached
	SetProvidePaused(providePaused bool)

	GetProvidePaused() bool

	// GetProvideShareLimits is the owner's cap on how much this device shares
	// (provide_share.go): the sharing speed and the monthly data budget, zero
	// for none. A device that cannot be reached reads the value queued for
	// it, else the last value read, else none.
	GetProvideShareLimits() *ProvideShareLimits

	// applied at once and kept across restarts; queued while the device
	// cannot be reached and replayed at the next sync, as the provide mode is.
	// It replaces both limits: a screen that changes one uses the setters
	// below, which leave the other as the device has it
	SetProvideShareLimits(limits *ProvideShareLimits)

	// the sharing speed alone, zero for none
	SetProvideShareMaxBytesPerSecond(maxBytesPerSecond int64)

	// the monthly data budget alone, zero for none
	SetProvideShareMonthlyByteCount(monthlyByteCount int64)

	// GetProvideShareStatus is this month's sharing against the limits: the
	// data shared, when the month ends, and whether the budget paused
	// providing. Never nil.
	GetProvideShareStatus() *ProvideShareStatus

	// at most about once a second while the device shares, and at once when
	// the limits, the month or the budget state change
	AddProvideShareStatusChangeListener(listener ProvideShareStatusChangeListener) Sub

	// GetHotspotProxyStatus is the hotspot proxy the device's process runs
	// (hotspot_proxy.go): whether there is one, whether its owner turned it
	// on, where it listens and its credentials. Never nil. A remote whose
	// device process cannot be reached answers the last status it read, not
	// listening, with HotspotProxyErrorNotRunning while the choice is on.
	GetHotspotProxyStatus() *HotspotProxyStatus

	// kept in the space's local state; queued while the device process
	// cannot be reached and replayed at the next sync, as the share limits
	// are, and dropped by a device process that has no proxy
	SetHotspotProxyEnabled(enabled bool)

	// new credentials, which disconnect the devices signed in with the old
	// ones; dropped while the device process cannot be reached
	RegenerateHotspotProxyCredentials()

	// on each change of the status, including a remote's device process
	// coming and going
	AddHotspotProxyStatusChangeListener(listener HotspotProxyStatusChangeListener) Sub

	// GetHotspotProxyDevices is the devices on the hotspot proxy
	// (hotspot_proxy_devices.go): the connected ones with their usage, the
	// blocked addresses and the notify on join setting. Never nil. A device
	// whose process attached no proxy answers none; a remote whose device
	// process cannot be reached answers no connected device and no usage,
	// with the blocked addresses and the setting it last knew.
	GetHotspotProxyDevices() *HotspotProxyDevices

	// on each change of the devices, and the usage about once a second while
	// a device moves data
	AddHotspotProxyDevicesChangeListener(listener HotspotProxyDevicesChangeListener) Sub

	// each join and leave, in order
	AddHotspotProxyDeviceEventListener(listener HotspotProxyDeviceEventListener) Sub

	// closes the device's connections and blocks its address until
	// AllowHotspotProxyDevice; dropped while the device process cannot be
	// reached
	DisconnectHotspotProxyDevice(deviceId string)

	// lets a blocked address connect again; dropped while the device process
	// cannot be reached
	AllowHotspotProxyDevice(deviceId string)

	// names the device at the address; an empty label removes the name.
	// Dropped while the device process cannot be reached
	SetHotspotProxyDeviceLabel(deviceId string, label string)

	// kept in the space's local state; queued while the device process
	// cannot be reached and replayed at the next sync
	SetHotspotProxyNotifyOnJoin(notifyOnJoin bool)

	SetOffline(offline bool)

	GetOffline() bool

	SetVpnInterfaceWhileOffline(vpnInterfaceWhileOffline bool)

	GetVpnInterfaceWhileOffline() bool

	AddVpnInterfaceWhileOfflineChangeListener(listener VpnInterfaceWhileOfflineChangeListener) Sub

	RemoveDestination()

	SetDestination(location *ConnectLocation, specs *ProviderSpecList)

	SetConnectLocation(location *ConnectLocation)

	// Reconnect installs `location` like `SetConnectLocation` but always
	// rebuilds the connection, even when that location is already the
	// installed destination: a NEW multi client and a fresh set of peers.
	//
	// This is the explicit "connect to this" action — tapping a location in
	// the chooser, including the one already connected. `SetConnectLocation`
	// deliberately leaves a live connection alone when nothing about the
	// destination changed, because it is re-applied implicitly (the device rpc
	// replays pending state, and apps persist and restore it); reconnecting on
	// those would drop every flow for no reason.
	Reconnect(location *ConnectLocation)

	GetConnectLocation() *ConnectLocation

	SetDefaultLocation(location *ConnectLocation)

	GetDefaultLocation() *ConnectLocation

	AddDefaultLocationChangeListener(listener DefaultLocationChangeListener) Sub

	Shuffle()

	SetTunnelStarted(tunnelStarted bool)

	GetTunnelStarted() bool

	GetContractStatus() *ContractStatus

	Close()

	Cancel()

	GetDone() bool

	AddProvideChangeListener(listener ProvideChangeListener) Sub

	AddProvidePausedChangeListener(listener ProvidePausedChangeListener) Sub

	AddOfflineChangeListener(listener OfflineChangeListener) Sub

	AddConnectChangeListener(listener ConnectChangeListener) Sub

	AddRouteLocalChangeListener(listener RouteLocalChangeListener) Sub

	AddBlockerEnabledChangeListener(listener BlockerEnabledChangeListener) Sub

	AddConnectLocationChangeListener(listener ConnectLocationChangeListener) Sub

	AddProvideSecretKeysListener(listener ProvideSecretKeysListener) Sub

	AddTunnelChangeListener(listener TunnelChangeListener) Sub

	AddContractStatusChangeListener(listener ContractStatusChangeListener) Sub

	// privacy block

	GetBlockStats() *BlockStats

	// the recent routing decisions, one per cluster, gated by a time window
	GetBlockActions() *BlockActionWindow

	AddBlockActionOverride(override *BlockActionOverride)

	// removes the override with the same override id
	RemoveBlockActionOverride(overrideId *Id)

	SetBlockActionOverrides(overrides *BlockActionOverrideList)

	GetBlockActionOverrides() *BlockActionOverrideList

	// these are derived from the set BlockActionOverrides
	GetLocalOverrideAppIds() *OverrideLocalAppIds

	// rate limited window updates
	AddBlockActionWindowChangeListener(listener BlockActionWindowChangeListener) Sub
	// rate limited
	AddBlockStatsChangeListener(listener BlockStatsChangeListener) Sub
	// fires with the full list when the overrides change
	AddBlockActionOverridesChangeListener(listener BlockActionOverridesChangeListener) Sub

	// transport settings

	SetTransportSettings(transportSettings *TransportSettings)

	GetTransportSettings() *TransportSettings

	AddTransportSettingsChangeListener(listener TransportSettingsChangeListener) Sub

	GetTransportStatus() *TransportStatus

	AddTransportStatusChangeListener(listener TransportStatusChangeListener) Sub

	SetProviderTransportSettings(transportSettings *TransportSettings)

	GetProviderTransportSettings() *TransportSettings

	AddProviderTransportSettingsChangeListener(listener ProviderTransportSettingsChangeListener) Sub

	GetProviderTransportStatus() *TransportStatus

	AddProviderTransportStatusChangeListener(listener ProviderTransportStatusChangeListener) Sub

	// GetProviderFamilyTransportStatus is the per-family readout of the
	// provider's platform transports (connect/IPV6.md A4): whether the v4 and
	// v6 pinned transports exist and their states, and the standby. Never
	// nil; every state is "unknown" when there is no provider or the device
	// cannot be reached.
	GetProviderFamilyTransportStatus() *ProviderFamilyTransportStatus

	// GetClientLimitStatus is the client limit status of the device's platform
	// connection (client_limit_status.go): ClientLimitStatusExceeded, with the
	// unix millisecond time the device reconnects and the prompt the app
	// shows, while the platform has closed the device for its network's
	// concurrent client limit and the device holds off reconnecting;
	// ClientLimitStatusNone otherwise. Never nil. A remote device reads
	// through to the device process, with the last value cached while it
	// cannot be reached.
	GetClientLimitStatus() *ClientLimitStatus

	// fires on every change of the client limit status
	AddClientLimitStatusChangeListener(listener ClientLimitStatusChangeListener) Sub

	// GetPostQuantumUnavailable is the device's notice that the selected
	// location has no post-quantum exits right now (post_quantum_unavailable.go),
	// for the apps to say "No post-quantum exits in <location> right now" in
	// place of connecting, on the connect screen and on every surface that
	// runs without it. nil while there is none: post-quantum encryption off, a
	// selection that is not a location or a group, disconnected or connected,
	// and until the device's check has answered. The device decides it
	// (device_local_post_quantum.go); a remote device reads through to the
	// device process, with the last value it answered or pushed while it
	// cannot be reached, and none from a device process too old to have it.
	GetPostQuantumUnavailable() *PostQuantumUnavailable

	// fires on every change of the notice, with the new value, and on a
	// remote device once more each time it syncs with the device process
	AddPostQuantumUnavailableChangeListener(listener PostQuantumUnavailableChangeListener) Sub

	// GetExitFilterStatus is what the server said about the exit filter of the
	// connection, the advanced settings' residential exits only, carrier and
	// nearby locations (device_local_advanced.go), for the apps to show:
	// ExitFilterStatusUpgradeRequired (offer UR Pro),
	// ExitFilterStatusNoResidentialSupply (no residential exit for the
	// destination right now; there is no fallback),
	// ExitFilterStatusNoLocationSupply (nearby locations are off and the
	// chosen location has no provider right now), or
	// ExitFilterStatusCarrierUnsupported (the server does not filter by carrier
	// yet). ExitFilterStatusNone otherwise. A remote device reads through to
	// the device process, with the last value it answered or pushed while it
	// cannot be reached, and none from a device process too old to have it.
	GetExitFilterStatus() string

	// fires on every change of the exit filter status, with the new value
	AddExitFilterStatusChangeListener(listener ExitFilterStatusChangeListener) Sub

	// TestConnectedProviders starts one speed check pass over the connection's
	// exits in the background and returns how many exits it measures, 0 while
	// disconnected (device_local_speed_check.go). The Advanced editor uses it
	// through ProviderSpeedCheckViewController, which reads the results.
	TestConnectedProviders() int32

	// TestConnectedProvidersRun starts one speed check pass of the run runId,
	// a positive id of the caller's, and returns the run whose pass runs: runId,
	// or while a pass runs that pass's own run, 0 for a pass with none; -1 when
	// none can run (device_local_speed_check.go). Each exit of the pass carries
	// its run (Exit.TestRunId), so the caller takes only the results of its own.
	// A remote device asks the device process; one too old to have runs starts
	// a pass with none, answered 0.
	TestConnectedProvidersRun(runId int64) int64

	// RotateUniqueIp moves the device's unique exit to a new one in its
	// destination, once a minute and 60 times a day
	// (device_local_unique_exit.go). The new exit arrives as a new connection,
	// and GetUniqueIpRotationState says what the rotation came to. Returns
	// false, doing nothing, while there is no exit to move.
	RotateUniqueIp() bool

	// GetUniqueIpRotationState is whether the unique exit can be rotated now,
	// and what the last rotation came to: one of the UniqueIpRotationState
	// values (device_local_unique_exit_rotation.go). A remote device reads
	// through to the device process, with the last value it answered or pushed
	// while it cannot be reached, and UniqueIpRotationStateUnavailable from a
	// device process too old to have it.
	GetUniqueIpRotationState() string

	// fires on every change of the rotation state, with the new value
	AddUniqueIpRotationStateChangeListener(listener UniqueIpRotationStateChangeListener) Sub

	// StopTestingConnectedProviders stops the running speed check pass at
	// once (device_local_speed_check.go): its pings and downloads cancel, a
	// provider whose test completed keeps it, and one it did not complete
	// waits again with what it had measured. Returns whether a pass was
	// running.
	StopTestingConnectedProviders() bool

	// Optimize improves the connection's providers in one run: it measures the
	// latency and the download speed of each connected provider, replaces those
	// that do not work, or are slow beside the others and not fast by themselves
	// (within 100 ms, at least 10 Mbit/s), and tests the replacements once. A
	// provider that answers no speed test is judged by its latency. It needs no
	// view controller. It returns without waiting for the run, on a remote device
	// once the device process has the call. The run takes up to 2 minutes, and
	// GetOptimizeStatus and its listener tell how it goes and how it ends
	// (OptimizeStatus).
	//
	// It downloads up to 4 MiB through each provider, the replacements too,
	// which counts as the account's data. It removes no provider when what it
	// measured does not prove one bad, as over a slow or broken link of the
	// device's own, and never goes below the connection's fewest providers. A
	// provider it removes goes at once, with the connections open over it, and
	// stays out for the day. So does one that an automatic run removed and that
	// has connections still; it counts in RemovedCount again.
	//
	// In an iOS packet tunnel short of memory it tests one provider at a time
	// with less data, waits while memory is too short even for that, and ends
	// with what it measured until then.
	//
	// Nothing happens unless OptimizeStatus.CanTap: while a run or a speed test
	// goes on, while disconnected, with one provider, or with a location that is
	// one chosen provider. On a remote device, nothing either while the device
	// process cannot be reached.
	Optimize()

	// GetOptimizeStatus is what Optimize does now, never nil. A remote device
	// answers what its device process last said, and OptimizeStateHidden while it
	// cannot be reached; a process too old to have Optimize is not Supported.
	GetOptimizeStatus() *OptimizeStatus

	// fires on every change of GetOptimizeStatus, with the new status, a few
	// times a second while a run goes on
	AddOptimizeStatusChangeListener(listener OptimizeStatusChangeListener) Sub

	// SetAutomaticOptimize turns the runs that start by themselves on or off.
	// On until it is set. On, each new connection, and each time its providers
	// all start over, gets one run once its providers are in. Such a run
	// downloads 512 KiB through each provider, at most 10 MiB in all and 50 MiB
	// in a day, 12 runs a day and 10 minutes apart for the same location. It
	// cuts no connection: a provider it removes gets no new ones, and leaves
	// once those open over it have ended or gone quiet, as an aged provider
	// does. It stays out for this connection only. A hosted device starts a run
	// only while somebody listens to its status.
	//
	// Off ends an automatic run that goes on, and leaves Optimize as it is. The
	// device keeps the setting for its life and stores it nowhere: set it again
	// for each device. A remote device sets it again whenever its device process
	// comes back.
	SetAutomaticOptimize(automaticOptimize bool)

	// GetAutomaticOptimize is whether runs start by themselves
	GetAutomaticOptimize() bool

	// RetryClientLimit ends the device's client limit hold so its platform
	// connection dials again at once, for an app whose user acted on the
	// status's prompt: a confirmed upgrade, or a slot freed on another
	// device. At most one hold per ClientLimitRetryMinInterval, and none
	// when no hold is in force (DeviceLocal.RetryClientLimit). Returns
	// whether a hold was ended. A remote device asks the device process; one
	// too old to answer ends none.
	RetryClientLimit() bool

	// RetryClientLimitAfterChange ends the device's client limit hold at once
	// after a change the server confirmed that frees a slot or raises the
	// limit: a device removed from the network's device list, or the plan
	// turning Pro after a purchase. Unlike RetryClientLimit it starts the
	// retry floor over, since the earlier refused retries were before the
	// change, so the retry dials now however many came before. At most one per
	// ClientLimitRetryMinInterval among these, and none when no hold is in
	// force; the floor starts over at most once per 30 minutes, so both
	// retries in a loop get this bound plus RetryClientLimit's own backoff
	// (DeviceLocal.RetryClientLimitAfterChange). Returns whether a hold was
	// ended. A remote device asks the device process; one too old to answer
	// gets its RetryClientLimit.
	RetryClientLimitAfterChange() bool

	// GetTransportDelay is the transport quality of the device's connection
	// (transport_delay.go, connect/DELAY.md §10): per direction a quality from
	// 0 (normal) to 1 (worst) in steps, the link throughput and standing queue
	// it scored, and whether a DNS-carried fallback transport carried the
	// second that set the level. The window transports of the multi client
	// measure it, so a device with no destination reads 0. Never nil. A
	// remote device reads through to the device process, with the last value
	// cached while it cannot be reached; an app hides the readout while
	// GetRemoteConnected is false rather than show a stale level.
	GetTransportDelay() *TransportDelay

	// fires when either direction's quality level changes, or Fallback does
	AddTransportDelayChangeListener(listener TransportDelayChangeListener) Sub

	// GetExtenderStatus is the extender network of the device's network space
	// (EXTENDER.md K5): the role, the gossip state, the counts, the event rate
	// and every known address. It reads the space the DEVICE runs in -- on ios
	// the packet tunnel extension, whose directory carries the dials that
	// matter -- so a remote device reads it through the rpc rather than from
	// its own process. Never nil; empty when there is no extender network to
	// describe.
	GetExtenderStatus() *ExtenderStatus

	// rate limited to one callback per second
	AddExtenderStatusChangeListener(listener ExtenderStatusChangeListener) Sub

	// GetAlwaysUseExtenders is the user's always use extenders setting
	// (EXTENDER-ALWAYS.md, connect EXTENDER.md E9): on, the device reaches the
	// platform only through extenders, never directly, and keeps trying them
	// while none is reachable. Off by default. The device saves it with its
	// other settings and applies it at its start, so it holds with the app
	// closed; a remote device reads the value queued for the device, else the
	// device's, else the last value it knew, else off.
	GetAlwaysUseExtenders() bool
	// SetAlwaysUseExtenders sets the always use extenders setting and applies
	// it at once: turning it on moves every live connection to the platform
	// onto an extender. A remote device queues it while the device cannot be
	// reached and replays it at the next sync, as the ad blocker setting.
	SetAlwaysUseExtenders(alwaysUseExtenders bool)

	// GetExtenderProvideStatus is the provider extender role of the process
	// the DEVICE runs in (EXTENDER.md N2, F3): whether this build carries the
	// role at all, the state and reason an app renders (N3), and the
	// underlying listen and activation readout. A remote device reads it
	// through the rpc with the last value cached; a build with no role, a
	// device process out of contact and one too old to answer all report
	// `Supported` false, which is what hides the row. Never nil.
	GetExtenderProvideStatus() *ExtenderProvideStatus

	// rate limited to one callback per second
	AddExtenderProvideStatusChangeListener(listener ExtenderProvideStatusChangeListener) Sub

	// GetProvideExtender is the user's provider extender setting, stored per
	// network space, or held by the device for its life on a space that keeps
	// no local state, and independent of the provide mode (N4). Until the user
	// sets it, the device default applies, which is
	// DeviceLocalSettings.DefaultProvideExtender, on unless the embedder turned
	// it off; a device that cannot be reached reads the value queued for it,
	// else the last value read, else the default.
	GetProvideExtender() bool

	// queued while the device cannot be reached and replayed at the next sync,
	// as the provide mode is
	SetProvideExtender(provideExtender bool)

	// GetSupportsExtenderPin reports whether the device process keeps a
	// stayed-on exit on its extender (EXTENDER.md K10), the capability that
	// gates `ConnectLocation.ExtenderIp`: an older device process would decode
	// the pin as nothing and stay on the exit alone, so an app offers the pin
	// only when this is true.
	GetSupportsExtenderPin() bool

	// GetProvideExtenderPortMapping is the user's router port mapping setting
	// (connect EXTENDER.md S10): whether the provider extender role asks the
	// router, by PCP, NAT-PMP or UPnP, to forward its ports -- tcp 443, udp 443
	// and udp 4053 -- to this device, which opens them on the router. Stored per
	// network space; until the user sets it, the device default applies
	// (DeviceLocalSettings.DefaultProvideExtenderPortMapping, off on every app
	// and on in the sn miner).
	GetProvideExtenderPortMapping() bool
	// SetProvideExtenderPortMapping sets the router port mapping setting and
	// applies it at once: a running role is replaced, so turning it off removes
	// what the router forwards to this device.
	SetProvideExtenderPortMapping(portMapping bool)

	// GetMeasurementsEnabled is the owner's lag.dev measurements setting
	// (lag.dev/PLAN.md C4, decision 18): whether the provider extender role
	// serves the measurement API, stored per network space, or held by the
	// device for its life on a space that keeps no local state. On until the
	// owner opts out; a device that cannot be reached reads the value queued
	// for it, else the last value read, else on.
	GetMeasurementsEnabled() bool

	// applied at once, without a restart: off stops the measurement API and
	// has the operator withdraw the extender's measurement name, on serves it
	// again. Queued while the device cannot be reached and replayed at the
	// next sync, as the provider extender setting is
	SetMeasurementsEnabled(measurementsEnabled bool)

	// ResetExtenders returns the extender state of the device's network space
	// to a fresh install's (EXTENDER.md E7): everything learned about extenders
	// is cleared and every extender a user added is removed, then the
	// extender network relearns as on a first run. A remote device resets the
	// space of its own process and hands the reset to the device process,
	// queued while that process cannot be reached; the next import of the
	// space carries it there either way. A hosted device ignores it.
	ResetExtenders()

	// GetExtenderStats is the traffic the provider extender role of the
	// process the DEVICE runs in has relayed (EXTENDER.md O2): bytes and
	// reads in each direction, operator-centric, cumulative for the life of
	// the role's server. Nil whenever the role is not running -- unsupported,
	// off, not providing, unable to start -- which is what tells an app there
	// is no series to show. A remote device reads it through the rpc with no
	// cache: nil when the device process is out of contact or too old to
	// answer.
	GetExtenderStats() *ExtenderStats

	// packet stats

	GetPacketStats() *PacketStats

	// rate limited
	AddPacketStatsChangeListener(listener PacketStatsChangeListener) Sub

	// contract stats

	GetEgressContractStats() *ContractStats
	GetEgressContractDetails() *ContractDetailsList

	GetIngressContractStats() *ContractStats
	GetIngressContractDetails() *ContractDetailsList

	// rate limited
	AddEgressContractStatsChangeListener(listener ContractStatsChangeListener) Sub
	// rate limited
	AddEgressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub

	// rate limited
	AddIngressContractStatsChangeListener(listener ContractStatsChangeListener) Sub
	// rate limited
	AddIngressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub

	// provider packet and contract stats. the mirror of the client stats above
	// for the traffic relayed for remote clients. devices without a provider
	// (`AllowProvider`) return nil from the getters and never fire the listeners

	GetProviderPacketStats() *PacketStats

	// rate limited
	AddProviderPacketStatsChangeListener(listener PacketStatsChangeListener) Sub

	GetProviderEgressContractStats() *ContractStats
	GetProviderEgressContractDetails() *ContractDetailsList

	GetProviderIngressContractStats() *ContractStats
	GetProviderIngressContractDetails() *ContractDetailsList

	// rate limited
	AddProviderEgressContractStatsChangeListener(listener ContractStatsChangeListener) Sub
	// rate limited
	AddProviderEgressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub

	// rate limited
	AddProviderIngressContractStatsChangeListener(listener ContractStatsChangeListener) Sub
	// rate limited
	AddProviderIngressContractDetailsChangeListener(listener ContractDetailsChangeListener) Sub

	SetDnsResolverSettings(dnsResolverSettings *DnsResolverSettings)

	GetDnsResolverSettings() *DnsResolverSettings

	AddDnsResolverSettingsChangeListener(listener DnsResolverSettingsChangeListener) Sub

	// GetDnsResolverStatus is the status of the device's dns resolver
	// (dns_resolver_status.go): whether it answers, has failed over to
	// URnetwork's dns or fails closed, the verification of the selected
	// preset, and this connection's blocked-lookups count. Never nil. A
	// remote device reads through to the device process, with the last
	// value cached while it cannot be reached.
	GetDnsResolverStatus() *DnsResolverStatus

	AddDnsResolverStatusChangeListener(listener DnsResolverStatusChangeListener) Sub

	// GetDnsBlockedCount is this connection's count of lookups the selected
	// resolver answered with a recognizable block: a 0.0.0.0 or :: sink, or
	// an NXDOMAIN with a filtering extended dns error. A floor, since blocks
	// answered otherwise are not counted. It starts at zero at each connect
	// and when the selected preset changes, stays on the device, and is never
	// logged, saved or sent anywhere. A remote device reads it through the
	// device rpc, and reads zero while the device cannot be reached.
	GetDnsBlockedCount() int64

	// GetDnsLookups is the device's recent dns lookups and their results,
	// oldest first, inside the block action window's bounds (dns_lookup.go).
	// They stay on the device. A remote device reads through to the device
	// process, with the last window cached while it cannot be reached.
	GetDnsLookups() *DnsLookupWindow

	// once per epoch while lookups arrive, like the block action window
	AddDnsLookupWindowChangeListener(listener DnsLookupWindowChangeListener) Sub

	GetNetworkPeers() *NetworkPeers

	AddNetworkPeersChangeListener(listener NetworkPeersChangeListener) Sub

	// The device role's status, each forwarding role's fields with it (sidecar §18.6's Mirror,
	// device_sidecar_channel.go): read-only, so nothing here lowers a posture.
	GetBridgeStatus() *BridgeStatus

	AddBridgeStatusChangeListener(listener BridgeStatusChangeListener) Sub

	AddWindowStatusChangeListener(listener WindowStatusChangeListener) Sub

	AddJwtRefreshListener(listener JwtRefreshListener) Sub

	AddAuthLogoutListener(listener AuthLogoutListener) Sub

	// Why the server ended this device's sign-in when its AuthLogout fired:
	// AuthLogoutCauseSessionRevoked when the server confirmed the session was
	// revoked (signed out from another device), AuthLogoutCauseNetworkDeleted
	// when it confirmed that the account or the team was deleted, else "". It is
	// set before the listeners run.
	GetAuthLogoutCause() string

	GetWindowStatus() *WindowStatus

	UploadLogs(feedbackId string, callback UploadLogsCallback) error

	// DiagnosticManifestJson returns the device-side state an exported
	// diagnostic bundle records in its manifest: sdk version, client and
	// instance id, network space, and whether connect and provide are on.
	//
	// It is json rather than a struct because on ios it crosses the device
	// rpc, from the network extension that holds the state to the app that
	// writes the zip.
	DiagnosticManifestJson() string

	// FlushGlog flushes the device process's buffered glog output to disk.
	//
	// The exporter can only flush its own process. On ios the device runs in
	// the network extension and the zip is assembled in the app, so without
	// this the extension's last buffered output -- up to 256 KiB, and up to
	// the 30 second flush interval -- is still in the extension's memory when
	// the app reads the files, and the tail describing the failure the user is
	// reporting is simply absent from the bundle.
	FlushGlog()

	// SetLogVerbosity sets the glog verbosity of the device process, which is
	// where the logs worth raising it for are produced.
	//
	// The connect package gates its contract accounting, transport internals
	// and window diagnostics behind V(1) and V(2), so at the default level
	// none of them are written and a log uploaded from a live session is rpc
	// chatter and nothing else. Levels are the sdk-level ones
	// (LogVerbosityDefault, LogVerbosityVerbose, LogVerbosityTrace), clamped,
	// never an error.
	//
	// On ios the device runs in the network extension, a separate process
	// with its own glog state, so raising the level in the app alone does
	// nothing for the logs that matter. DeviceRemote.SetLogVerbosity sets
	// both.
	SetLogVerbosity(level int)

	// GetLogVerbosity returns the verbosity of the process this Device is
	// read from, so a UI can show the level it is offering to change.
	GetLogVerbosity() int

	// SetControlIpFamilyPolicy sets the address family used for control-plane
	// dials -- the api, the platform websocket, and the h3 name path -- in the
	// process this Device runs in, and records it there.
	//
	// One of IpFamilyPolicyAuto, IpFamilyPolicyForce4, IpFamilyPolicyForce6.
	// Anything else is Auto.
	//
	// On ios the tunnel process is the one that dials while the tunnel is up,
	// so DeviceRemote sets BOTH processes -- see its implementation.
	SetControlIpFamilyPolicy(policy int)

	// GetControlIpFamilyPolicy returns the policy in force in the process this
	// Device is answering from. The policy alone, never a learned demotion.
	GetControlIpFamilyPolicy() int

	// GetControlIpFamilyStatus describes any family the DIALING process has
	// demoted after a proven post-connect failure, and is empty when there is
	// none. For a developer ui's detail line: without it, Auto reads
	// identically whether the heuristic has fired or not.
	//
	// The learned memory, never the policy -- the two are separate state and
	// never mix, so a row can still round-trip exactly what was set.
	//
	// This is the one member of the family pair that DeviceRemote cannot
	// answer locally. The policy is set in both processes together, so the
	// local copy is the answer; a demotion is learned independently in
	// whichever process dialed, and on ios that is the network extension
	// whenever the tunnel is up. DeviceRemote therefore asks the device
	// process and falls back to its own ledger, which is the right answer when
	// there is no device process to ask: with the tunnel down, this process is
	// the one dialing.
	GetControlIpFamilyStatus() string

	RefreshToken(attempt int) error

	SetPerformanceProfile(performanceProfile *PerformanceProfile)

	GetPerformanceProfile() *PerformanceProfile

	AddPerformanceProfileChangeListener(listener PerformanceProfileChangeListener) Sub

	// post quantum identity

	// the device provider client's long-lived public identity key.
	// nil when unavailable (no provider)
	GetPublicIdentityKey() []byte

	// the canonical display hash of the public identity key
	// (see `PublicIdentityKeyHash`). "" when unavailable
	GetPublicIdentityKeyHash() string

	// the providers with an established, identity-verified e2e session.
	// empty (never nil) when disconnected
	GetProviderIdentities() *ProviderIdentityList

	AddProviderIdentityChangeListener(listener ProviderIdentityChangeListener) Sub

	// the currently connected (routing-eligible) window providers with their
	// locations, sorted oldest-connected first. empty (never nil) when
	// disconnected. A remote device retains the last readable list while its
	// rpc is down (see `GetRemoteConnected` for the availability signal)
	GetConnectedProviderLocations() *ConnectedProviderLocationList

	AddConnectedProviderLocationChangeListener(listener ConnectedProviderLocationChangeListener) Sub

	// drop this provider (by its egress client id, as reported by
	// `GetConnectedProviderLocations`) from the connection and stop it being
	// re-discovered. The exclusion lasts for the current connection: changing
	// the destination or reconnecting clears it.
	//
	// A connection to fixed destinations only (an explicitly chosen network
	// peer) is not excluded — there would be nothing left to route through —
	// so the provider is dropped and redialed instead
	RemoveConnectedProvider(clientId *Id)
}

// unexported to gomobile
type device interface {
	// monitor for the current connection window
	// the client must get the window monitor each time the connection destination changes
	windowMonitor() windowMonitor
	egressSecurityPolicy() securityPolicy
	ingressSecurityPolicy() securityPolicy
	logger() connect.Logger
}

// deviceLog returns the device's logger, for view controllers and other
// device-attached components, so that they are silenced with the device
// (see `DeviceLocalSettings.DisableLogging`).
func deviceLog(d Device) connect.Logger {
	if dd, ok := d.(device); ok {
		return dd.logger()
	}
	return connect.DefaultLogger()
}

type windowMonitor interface {
	AddMonitorEventCallback(monitorEventCallback connect.MonitorEventFunction) func()
	Events() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent)
}

// windowMonitorWithAvailability is an optional windowMonitor capability: Events
// plus whether the monitor state was actually readable. A remote device cannot
// read the monitor while its rpc is down; consumers that reconcile against
// Events (ConnectGrid) freeze rather than drain when the state is unavailable.
type windowMonitorWithAvailability interface {
	windowMonitor
	EventsWithAvailability() (*connect.WindowExpandEvent, map[connect.Id]*connect.ProviderEvent, bool)
}

// windowMonitorWithProviders is an optional windowMonitor capability: the
// providers of Events alone, without a copy of each window's own state.
type windowMonitorWithProviders interface {
	windowMonitor
	ProviderEvents() map[connect.Id]*connect.ProviderEvent
}

// The providers that monitor's Events answers, for a read that has no use for
// the windows' state: a monitor that can leaves the copies of it out.
func windowMonitorProviderEvents(monitor windowMonitor) map[connect.Id]*connect.ProviderEvent {
	if m, ok := monitor.(windowMonitorWithProviders); ok {
		return m.ProviderEvents()
	}
	_, providerEvents := monitor.Events()
	return providerEvents
}

type securityPolicy interface {
	Stats(reset bool) connect.SecurityPolicyStats
	// ResetStats()
}

// securityPolicyReasons is the optional verdict-reason diagnostic of a
// securityPolicy: per-port counts of the rule that decided each packet. Local
// only; never sent off the device.
type securityPolicyReasons interface {
	Reasons(reset bool) connect.SecurityPolicyReasonStats
}

// connectSecurityPolicyReasons is implemented by the connect clients and
// provider that record verdict reasons.
type connectSecurityPolicyReasons interface {
	SecurityPolicyReasons(reset bool) connect.SecurityPolicyReasonStats
}

// ColorHex is the peer's dot color, the stable per-client color every
// platform derives from the client id.
func (self *NetworkPeer) ColorHex() string {
	if self == nil || self.ClientId == nil {
		return ""
	}
	return GetColorHex(self.ClientId.String())
}

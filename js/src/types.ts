import type { NetworkDeleteResult } from "./generated/openapi";
import type { ApiErrorKind } from "./api_error_kind";
import type { ClientSessionSnapshot, ReferralCodeEntrySnapshot, ReferralSnapshot, SessionSignOutResult, SidecarAccountRowsSnapshot, SidecarDevice, SidecarEvent, SidecarResult, SidecarRevokeItem, SidecarRevokePlan, SidecarSettings, SidecarShellSnapshot, SnNetworkConsentChallengeResult, SnNetworkConsentStatus, SnSetWalletResult } from "./generated/types";
export type { ClientInfo, ClientSessionSnapshot, ClientSessionAction, ClientSessionError, ClientSessionGroup, ReferralCodeEntrySnapshot, ReferralSnapshot, SessionLastUsed, NetworkSessionInfo, NetworkSessionsResult, SessionOperationResult, SidecarAccountRow, SidecarAccountRowsSnapshot, SidecarDevice, SidecarEvent, SidecarResult, SidecarRevokeItem, SidecarRevokePlan, SidecarSettings, SidecarShellSnapshot, SnNetworkConsentChallengeResult, SnNetworkConsentStatus, SnSetWalletResult } from "./generated/types";
import type { SocketDevice } from "./socket";
import type { SubprotocolDevice } from "./subprotocol";
import type { ClientDistribution } from "./client_info";

/**
 * Configuration for proxy behavior
 */
export interface ProxyConfig {
  lockCallerIp?: boolean;
  lockIpList?: string[];
  enableSocks?: boolean;
  enableHttp?: boolean;
  httpRequireAuth?: boolean;
}

/**
 * Proxy authentication credentials
 */
export interface ProxyAuthResult {
  username: string;
  password: string;
}

/**
 * The proxy config reported by the wasm proxy-device binding
 * (`ProxyDevice.getProxyConfigResult()` and the setup callback). This is the
 * camelCase wasm projection (js/main.go jsProxyConfigResult) — the REST
 * /network/auth-client response carries the snake_case generated shape instead.
 */
export interface ProxyConfigResult {
  /** unix epoch milliseconds */
  expirationTime: number;
  keepaliveSeconds: number;
  httpProxyUrl: string;
  socksProxyUrl: string;
  httpProxyAuth: ProxyAuthResult | null;
  socksProxyAuth: ProxyAuthResult | null;
}

/**
 * Device socket methods shared by local/proxy and remote device wrappers.
 */
export interface Device extends SocketDevice {
  /** see LicenseInfo */
  getLicenses(app: LicenseApp): LicenseInfo[];
}

/** the app a license list is for (sdk LicenseApp* constants) */
export type LicenseApp = "android" | "apple" | "windows" | "linux" | "web" | "extension";


/**
 * One component an app includes, and the license and notice that must be
 * published with it (sdk.LicenseInfo, embedded from sdk/license.yml).
 */
export interface LicenseInfo {
  name: string;
  version: string;
  kind: "data" | "software" | "font";
  /** the collector the entry came from: go, maven, swiftpm, npm-web, npm-extension, extra */
  origin: string;
  url: string;
  /** SPDX expression; empty when the text is not a standard license */
  spdx: string;
  /** newline separated */
  copyright: string;
  /** a notice that must be shown verbatim (e.g. the MaxMind attribution); usually empty */
  notice: string;
  text: string;
}

/**
 * Callback invoked when a new device is set up
 */
export type SetupDeviceCallback = (
  device: Device,
  proxyConfigResult: ProxyConfigResult,
) => boolean | void;

/**
 * Proxy device - handles proxy connections
 */
export interface ProxyDevice {
  getDevice(): Device;
  getProxyConfigResult(): ProxyConfigResult | null;
  cancel(): void;
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  isDone(): boolean;
}

/**
 * SDK initialization options
 */
export interface InitOptions {
  wasmUrl?: string;
  wasmExecUrl?: string;
}

/**
 * A connect location: either a specific location id, or best-available.
 */
export interface ConnectLocationSpec {
  connectLocationId?: string;
  bestAvailable?: boolean;
  name?: string;
}

export interface ConnectLocationInfo {
  connectLocationId?: string;
  /** the bare id, exactly one of these is set (a country/region/city, a
   * location group, or a device) */
  locationId?: string;
  locationGroupId?: string;
  clientId?: string;
  bestAvailable?: boolean;
  name: string;
  locationType: string;
  countryCode: string;
  providerCount: number;
  /** the dot color from the sdk palette (hex, no "#"); "" for best available */
  colorHex: string;
}

export interface NetworkPeerInfo {
  clientId?: string;
  provideEnabled: boolean;
  principal: string;
  deviceName: string;
  deviceSpec: string;
  roles: string[];
  /** the stable per-client dot color from the sdk palette (hex, no "#") */
  colorHex: string;
}

export interface NetworkPeersInfo {
  connected: NetworkPeerInfo[];
  disconnectedCount: number;
}

/**
 * One currently connected (routing-eligible) provider and where it is.
 *
 * `clientId` is the provider's EGRESS client id — the id that identifies it to
 * the user, and the one `removeConnectedProvider` takes.
 *
 * The `has*` flags are meaningful state, not just null-guards: `hasLocation` is
 * false for the user's own fixed peers and for restored window identities, and
 * 0,0 is a valid coordinate. Plot `city*` when `hasCityCoordinates`, else
 * `region*` when `hasRegionCoordinates`, else do not plot.
 *
 * `connectedSinceMillis` is an absolute unix-millis stamp taken on the device
 * hosting the connection (0 when unknown); derive the duration locally rather
 * than expecting it to tick.
 */
/** the state of one provider platform transport: connecting | connected |
 * disabled | sleeping (no path of that family) | idle-policy (the control
 * family policy forbids that family) | unknown */
export type ProviderFamilyTransportState =
  | "connecting"
  | "connected"
  | "disabled"
  | "sleeping"
  | "idle-policy"
  | "unknown";

/** the per-family readout of the provider's v4-pinned, v6-pinned and
 * family-agnostic standby platform transports (connect/IPV6.md A4) */
export interface ProviderFamilyTransportStatus {
  hasIpv4: boolean;
  ipv4State: ProviderFamilyTransportState;
  hasIpv6: boolean;
  ipv6State: ProviderFamilyTransportState;
  standbyState: ProviderFamilyTransportState;
  /** true while the standby is released to dial */
  standbyActive: boolean;
}

/** a provider's proven address-family category (connect/IPV6.md) */
export type IpFamily = "dualstack" | "v4-only" | "v6-only";
/** the short display form of IpFamily */
export type IpFamilyLabel = "both" | "v4" | "v6";

export interface ConnectedProviderLocationInfo {
  clientId?: string;
  country: string;
  countryCode: string;
  region: string;
  city: string;
  regionLat: number;
  regionLon: number;
  cityLat: number;
  cityLon: number;
  hasLocation: boolean;
  hasRegionCoordinates: boolean;
  hasCityCoordinates: boolean;
  connectedSinceMillis: number;
  /** the provider's proven address-family category, as on ProviderGridPoint */
  ipFamily: IpFamily;
  /** the short display form of ipFamily: "both", "v4" or "v6" */
  ipFamilyLabel: IpFamilyLabel;
  /** the dot color from the sdk palette (hex, no "#"): the country's when the
   * location is known, else the stable per-client color */
  colorHex: string;
  /** the extenders carrying the connection to this provider right now, in the
   * sdk's order: none over a direct or p2p route, one through an extender,
   * briefly two across a transport migration (connect/EXTENDER.md K9) */
  extenders: ProviderExtenderInfo[];
}

/** One extender on a provider's route (connect/EXTENDER.md K9). */
export interface ProviderExtenderInfo {
  /** the extender's address, which is its id on the provider rows */
  ip: string;
  /** the ring color from the sdk palette (hex, no "#") */
  colorHex: string;
}

/** Listener adders return an unsubscribe function. */
export type Unsubscribe = () => void;

/** The provide mode: 0 none, 1 network, 2 friends and family, 3 public. */
export type ProvideMode = number;

/**
 * The client limit status of the device's platform connection. `status` is
 * "" (no hold) or "client_limit_exceeded": the platform closed the device for
 * its network's concurrent client limit, and the device holds off
 * reconnecting until `retryTime` (unix milliseconds; 0 with no hold).
 * `prompt` is what to offer while held: "upgrade" (UR Pro lifts the limit) or
 * "remove_client" (the plan's most clients are connected: free a slot); ""
 * with no hold. After the user acts on it, `retryClientLimit()` dials again.
 */
export interface ClientLimitStatus {
  status: "" | "client_limit_exceeded";
  retryTime: number;
  prompt: "" | "upgrade" | "remove_client";
}

/**
 * A contract's transfer path. An id the path does not carry is null; an end
 * the device does not know, and the stream of a direct contract, read as the
 * all-zero id.
 */
export interface TransferPath {
  sourceId: string | null;
  destinationId: string | null;
  streamId: string | null;
}

/** One contract of one direction, as the device reports it. */
export interface ContractDetails {
  contractId: string | null;
  contractUsedByteCount: number;
  contractByteCount: number;
  contractBitRate: number;
  contractTransferPath: TransferPath | null;
  /** "open", or "closed" once with the final counts */
  status: "open" | "closed";
}

/**
 * DeviceRemote — the client's handle on a native DeviceLocal. It reaches the
 * device through a device-rpc transport and controls it as an app process
 * controls a local device. Platform remotes use the hosted proxy websocket;
 * extension remotes use the caller's opaque byte transport.
 *
 * Mirrors the bindings in sdk/js/device_remote.go. Hosted-incompatible setters
 * (route local, provide settings, dns resolver settings) are accepted but no-op
 * on the hosted device; the getters and listeners still reflect real device
 * state. A hosted device never dials a server a user names: there is no setter
 * here for a VLESS server, a custom or manual extender or a bootstrap DoH
 * server, and the host refuses them on every path. It keeps the built-in DoH
 * servers and the extenders a signed record verifies.
 */
export interface DeviceRemote extends SocketDevice, SubprotocolDevice {
  // lifecycle
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  cancel(): void;
  getRemoteConnected(): boolean;
  getClientId(): string;
  getInstanceId(): string;
  /** see LicenseInfo */
  getLicenses(app: LicenseApp): LicenseInfo[];
  /** Last explicit RPC sync refusal; empty while pending or after success. */
  getSyncError(): string;
  /** Why the server ended this device's sign-in once its logout fired: see AuthLogoutCause. */
  getAuthLogoutCause(): AuthLogoutCause;
  /** A random tag of 1–3 distinct emoji to prefill the emoji-tag editor with; count 0 or omitted picks the length at random. */
  suggestEmojiTag(count?: number): string;

  // offline / tunnel
  getOffline(): boolean;
  setOffline(offline: boolean): void;
  getVpnInterfaceWhileOffline(): boolean;
  setVpnInterfaceWhileOffline(v: boolean): void;
  getTunnelStarted(): boolean;

  // routing / blocker
  getRouteLocal(): boolean;
  setRouteLocal(v: boolean): void;
  getBlockerEnabled(): boolean;
  setBlockerEnabled(v: boolean): void;

  // provide. The provide getters, the provider getters below and the client
  // limit status read the provider state the device pushes to the remote
  // after every change, so they stay current without a listener.
  getProvidePaused(): boolean;
  setProvidePaused(v: boolean): void;
  addProvidePausedChangeListener(cb: (providePaused: boolean) => void): Unsubscribe;
  getProvideEnabled(): boolean;
  addProvideChangeListener(cb: (provideEnabled: boolean) => void): Unsubscribe;
  /** see ProvideMode */
  getProvideMode(): ProvideMode;
  /** hosted-incompatible: a no-op on a hosted or extension device */
  setProvideMode(provideMode: ProvideMode): void;
  addProvideModeChangeListener(cb: (provideMode: ProvideMode) => void): Unsubscribe;
  /** the per-family readout of the provider's platform transports
   * (connect/IPV6.md A4); every state is "unknown" without a provider */
  getProviderFamilyTransportStatus(): ProviderFamilyTransportStatus | null;
  /** whether the provider has a platform transport with a registered route:
   * the readiness a provider shows as providing (with getProvideEnabled).
   * The last value the device reported while the rpc is down */
  getProviderConnected(): boolean;
  /** see ClientLimitStatus; never null from the device */
  getClientLimitStatus(): ClientLimitStatus;
  addClientLimitStatusChangeListener(cb: (status: ClientLimitStatus) => void): Unsubscribe;
  /** ends the client limit hold once the user acted on its prompt, at most
   * once per retry interval; true when a hold was ended */
  retryClientLimit(): boolean;
  /** ends the client limit hold at once after a change the server confirmed
   * that frees a slot or raises the limit (a removal, a purchase), past the
   * retry backoff, at most once per change retry interval; true when a hold
   * was ended (sdk.Device.RetryClientLimitAfterChange) */
  retryClientLimitAfterChange(): boolean;

  // provider traffic: what the device's provider relayed for clients. null
  // when the device has no provider. Contract rows arrive one per listener
  // call; a closed contract is reported once with status "closed" and its
  // final counts, then leaves the lists.
  /** cumulative for the life of the device; data provided is
   * remoteEgressByteCount + remoteIngressByteCount */
  getProviderPacketStats(): PacketStats | null;
  addProviderPacketStatsChangeListener(cb: (stats: PacketStats | null) => void): Unsubscribe;
  /** the contracts sending to clients (the peer is the path's destinationId) */
  getProviderEgressContractDetails(): ContractDetails[] | null;
  /** the contracts receiving from clients (the peer is the path's sourceId) */
  getProviderIngressContractDetails(): ContractDetails[] | null;
  addProviderEgressContractDetailsChangeListener(cb: (details: ContractDetails) => void): Unsubscribe;
  addProviderIngressContractDetailsChangeListener(cb: (details: ContractDetails) => void): Unsubscribe;

  // connect location / destination
  getConnectLocation(): ConnectLocationInfo | null;
  setConnectLocation(location: ConnectLocationSpec | null): void;
  /**
   * The explicit "connect to this" action. Unlike setConnectLocation, this
   * rebuilds the connection even when the location is already the installed
   * destination — a new multi client and a fresh set of peers — so choosing the
   * location you are already on reconnects instead of doing nothing.
   */
  reconnect(location: ConnectLocationSpec | null): void;
  removeDestination(): void;
  shuffle(): void;
  getConnectEnabled(): boolean;

  // peers
  getNetworkPeers(): NetworkPeersInfo | null;

  // connected provider locations, sorted oldest-connected first. The
  // provider-locations screen renders ProviderLocationsViewController
  // .getProviderLocations() instead, which is the same window in display order;
  // this raw order is what an "oldest connected provider" consumer wants. While
  // the rpc is down the last readable list is retained rather than drained, so
  // pair an empty result with getRemoteConnected before showing "none".
  getConnectedProviderLocations(): ConnectedProviderLocationInfo[];
  // drop a provider and stop it being re-discovered for the rest of this
  // connection. Takes the egress client id
  removeConnectedProvider(clientId: string): void;

  // listeners
  addRemoteChangeListener(cb: (remoteConnected: boolean) => void): Unsubscribe;
  addDeviceRecreatedListener(cb: () => void): Unsubscribe;
  /**
   * Device configuration changed: the device behind this remote may not hold
   * the settings the caller applied to it, so apply your own source of truth
   * again (the connect options, the location, the blocker). Fires after the
   * first sync with a device (treat the first connect as a change), after a
   * sync that reaches a recreated device (a new device generation: the host
   * rebuilt it from the session's provisioning after an idle reap, an egress
   * death or a restart), and after every sync with a device that reports no
   * generation. A reconnect to the same device does not fire. The getters
   * already read the synced device, so write only the values that differ:
   * every setter resyncs, and a device without a generation fires on each
   * sync. Add the listener right after creating the remote. Signal only.
   */
  addDeviceConfigurationChangedListener(cb: () => void): Unsubscribe;
  addConnectChangeListener(cb: (connectEnabled: boolean) => void): Unsubscribe;
  addOfflineChangeListener(
    cb: (offline: boolean, vpnInterfaceWhileOffline: boolean) => void,
  ): Unsubscribe;
  addConnectLocationChangeListener(
    cb: (location: ConnectLocationInfo | null) => void,
  ): Unsubscribe;
  addNetworkPeersChangeListener(cb: (peers: NetworkPeersInfo | null) => void): Unsubscribe;
  /** signal only — re-read getConnectedProviderLocations */
  addConnectedProviderLocationChangeListener(cb: () => void): Unsubscribe;

  // custom DNS resolver settings (over the device-rpc)
  getDnsResolverSettings(): DnsResolverSettings | null;
  setDnsResolverSettings(settings: DnsResolverSettings): void;
  getDefaultDnsResolverSettings(): DnsResolverSettings | null;
  addDnsResolverSettingsChangeListener(
    cb: (settings: DnsResolverSettings | null) => void,
  ): Unsubscribe;
  /** see DnsResolverStatus; never null from the device */
  getDnsResolverStatus(): DnsResolverStatus;
  /** fires on a change of state, verification or selection, not of the count */
  addDnsResolverStatusChangeListener(cb: (status: DnsResolverStatus) => void): Unsubscribe;
  /**
   * this connection's count of lookups the selected resolver answered with a
   * recognizable block; a floor, kept on the device and never sent anywhere.
   * Poll it: it changes without a callback. 0 while the device is unreachable
   */
  getDnsBlockedCount(): number;

  // performance profile (over the device-rpc): the connect options as the
  // native apps write them. The device applies a change to the live
  // connection. null is the sdk's auto profile. A profile whose window size the
  // multi client would refuse (negative, or max below min) is ignored.
  getPerformanceProfile(): PerformanceProfile | null;
  setPerformanceProfile(profile: PerformanceProfile | null): void;
  addPerformanceProfileChangeListener(
    cb: (profile: PerformanceProfile | null) => void,
  ): Unsubscribe;

  // view controllers — the same layer the native app screens use. The caller
  // owns each returned controller and must close() it.
  openConnectViewController(): ConnectViewController;
  /** @deprecated Use the split client/provider methods. */
  openContractDetailsViewController(): ContractDetailsViewController;
  openClientContractDetailsViewController(): ContractDetailsViewController;
  openProviderContractDetailsViewController(): ContractDetailsViewController;
  openContractViewController(): ContractViewController;
  openBlockActionViewController(): BlockActionViewController;
  openPostQuantumIdentityViewController(): PostQuantumIdentityViewController;
  openOptimizeViewController(): OptimizeViewController;
  /**
   * One run tests the connected providers, replaces those that are slow or do
   * not work, and tests the replacements once. It downloads up to 4 MiB
   * through each provider, which counts as the account's data, and ends the
   * connections open over a provider it removes. Returns at once; nothing
   * happens unless getOptimizeStatus().canTap.
   */
  optimize(): void;
  /** see OptimizeStatus; never null from the device */
  getOptimizeStatus(): OptimizeStatus;
  /** a hosted device starts runs by itself only while somebody listens */
  addOptimizeStatusChangeListener(cb: (status: OptimizeStatus) => void): Unsubscribe;
  /**
   * Whether a run starts by itself for each new connection; true until set.
   * Such a run downloads 512 KiB through each provider, at most 10 MiB in all
   * and 50 MiB in a day, and ends no open connection.
   */
  getAutomaticOptimize(): boolean;
  /** kept for the device's life, not longer; false ends an automatic run that goes on */
  setAutomaticOptimize(automaticOptimize: boolean): void;
  openLocationsViewController(): LocationsViewController;
  openDevicesViewController(): DevicesViewController;
  openClientSessionViewController(): ClientSessionViewController;
  /**
   * Supply the client info before connecting or making account requests: the
   * device type, the app's version and, when the build knows it, its
   * distribution. Without one the distribution is unknown.
   */
  setClientInfo(deviceType: string, appVersion: string, distribution?: ClientDistribution): void;
  openPointsLeaderboardViewController(): PointsLeaderboardViewController;
  openPeerViewController(): PeerViewController;
  openProviderLocationsViewController(): ProviderLocationsViewController;
}

// ── view controllers ─────────────────────────────────────────────────────────
// The same layer the native app screens are built on. Opened from a device
// (openConnectViewController / openContractDetailsViewController); the caller
// owns the returned controller and MUST close() it.

/** DISCONNECTED | CONNECTING | DESTINATION_SET | CONNECTED */
export type ConnectionStatus =
  | "DISCONNECTED"
  | "CONNECTING"
  | "DESTINATION_SET"
  | "CONNECTED";

/**
 * Whether the connection shows the location the user selected. The platform
 * answers a city or region with no provider from its region, then its
 * country, and marks the providers it found there; this is the window-level
 * summary of the providers in use. While `match` is not "", say "No providers
 * in <selected location>; showing <name>" ("Also showing <name>" while
 * `mixed`). Exact ("") while disconnected, from each connect until a provider
 * is Added, and from a device or server that predates the marker. It can be a
 * fallback while getConnectionStatus() is still "CONNECTING": a provider
 * carries traffic from the moment it is Added, before the connection reaches
 * its minimum.
 */
export interface LocationMatch {
  /** "" the selected location; "region" or "country" the level shown instead */
  match: "" | "region" | "country";
  /** some providers in use are in the selected location and others are not */
  mixed: boolean;
  /** the region or country shown instead; "" when exact or not sent, then
   * name the selected location's own region or country */
  name: string;
  /** that region or country's location id, when the server sent it */
  locationId?: string;
}

/** InEvaluation | EvaluationFailed | NotAdded | Added | Removed */
export type ProviderState =
  | "InEvaluation"
  | "EvaluationFailed"
  | "NotAdded"
  | "Added"
  | "Removed";

export interface ProviderGridPoint {
  x: number;
  y: number;
  clientId?: string;
  state: ProviderState;
  active: boolean;
  /** absolute time the point is removed */
  endTimeUnixMillis?: number;
  /** relative time until removal — what an exit animation wants */
  endTimeMillisUntil?: number;
  /** the provider's proven address-family category: "dualstack", "v4-only"
   * or "v6-only" (legacy providers read as v4-only) */
  ipFamily: IpFamily;
  /** the short display form of ipFamily: "both", "v4" or "v6" */
  ipFamilyLabel: IpFamilyLabel;
}

export interface ConnectGrid {
  width: number;
  height: number;
  /** the provider window the device is filling toward */
  windowTargetSize: number;
  windowCurrentSize: number;
  points: ProviderGridPoint[];
}

/**
 * ConnectViewController — the connect state machine the app screens render:
 * connection status, selected location, the provider grid, connect/disconnect.
 */
export interface ConnectViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getConnected(): boolean;
  getConnectionStatus(): ConnectionStatus;
  getSelectedLocation(): ConnectLocationInfo | null;
  /** see LocationMatch; never null */
  getLocationMatch(): LocationMatch;
  getGrid(): ConnectGrid | null;

  connect(location: ConnectLocationSpec): void;
  connectBestAvailable(): void;
  disconnect(): void;

  addConnectionStatusListener(cb: () => void): Unsubscribe;
  addSelectedLocationListener(cb: (location: ConnectLocationInfo | null) => void): Unsubscribe;
  /** signal only — re-read getLocationMatch, on every change */
  addLocationMatchListener(cb: () => void): Unsubscribe;
  addGridListener(cb: () => void): Unsubscribe;
}

/** @deprecated Aggregate compatibility projection; use ContractPeerRow. */
export interface ContractClientRow {
  clientId: string;

  contractId: string;
  companionContractId: string;

  contractUsedByteCount: number;
  contractByteCount: number;
  contractBitRate: number;

  companionContractUsedByteCount: number;
  companionContractByteCount: number;
  companionContractBitRate: number;

  pairCount: number;
  /** the client's last contract closed and the row is ejecting */
  closing: boolean;
}

/**
 * One individual contract in a peer row's newest-first direction stack.
 */
export interface ContractEntry {
  contractId: string;
  usedByteCount: number;
  totalByteCount: number;
  bitRate: number;
  hasStream: boolean;
  /** the stream the contract rides, "" for a direct contract. A stream can
   * hide the client's end of the path, which then puts every such contract in
   * the row of the all-zero client id; the stream id still tells them apart */
  streamId: string;
}

/** The runtime row returned by getContractRows(). */
export interface ContractPeerRow {
  clientId: string;
  sendContracts: ContractEntry[];
  receiveContracts: ContractEntry[];
  sendByteCount: number;
  receiveByteCount: number;
  lastActivityMillis: number;
  closing: boolean;
}

/**
 * One client- or provider-feed contract-details controller. It groups
 * individual contracts by peer, owns the closing lifecycle and at-top
 * ordering, and reports rows that exactly match the WASM runtime object.
 */
export interface ContractDetailsViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getContractRows(): ContractPeerRow[];
  setAtTop(atTop: boolean): void;
  pendingCount(): number;

  /** @deprecated Available on the combined compatibility controller. */
  getClientContractRows(): ContractClientRow[];
  /** @deprecated Available on the combined compatibility controller. */
  getProviderContractRows(): ContractClientRow[];

  addContractRowsListener(cb: () => void): Unsubscribe;
}

/** egress/ingress throughput sample */
export interface ThroughputSample {
  egressByteCount: number;
  ingressByteCount: number;
  egressPacketCount: number;
  ingressPacketCount: number;
  egressBitRate: number;
  ingressBitRate: number;
}

/** one throughput time point, split remote/local/block */
export interface ThroughputPoint {
  time: number;
  remote: ThroughputSample | null;
  local: ThroughputSample | null;
  block: ThroughputSample | null;
}

export interface PacketStats {
  remoteEgressByteCount: number;
  remoteIngressByteCount: number;
  localEgressByteCount: number;
  localIngressByteCount: number;
  blockEgressByteCount: number;
  blockIngressByteCount: number;
}

/** Traffic share plus live carrier selection; H1+ retains transportType "h1". */
export interface TransportShare {
  transportType: string;
  h1WebSocketConnectionCount: number;
  h1PlusConnectionCount: number;
  egressByteCount: number;
  ingressByteCount: number;
  egressPacketCount: number;
  ingressPacketCount: number;
  share: number;
  boundary: number;
  percent: number;
  used: boolean;
  enabled: boolean;
}

export interface TransportDistribution {
  shares: TransportShare[];
  byteCount: number;
  active: boolean;
}

/**
 * ContractViewController — throughput over the window, for the client feed and
 * the PROVIDER feed (the account's provider-statistics surface). Listener is
 * signal-only.
 */
export interface ContractViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getThroughputPoints(): ThroughputPoint[];
  getProviderThroughputPoints(): ThroughputPoint[];
  getPacketStats(): PacketStats | null;
  getProviderPacketStats(): PacketStats | null;
  getTransportDistribution(): TransportDistribution | null;
  getProviderTransportDistribution(): TransportDistribution | null;
  getWindowDurationSeconds(): number;
  setWindowDurationSeconds(seconds: number): void;

  addThroughputListener(cb: () => void): Unsubscribe;
}

/** ad/tracker blocking counters over the current window */
export interface BlockStats {
  allowedCount: number;
  blockedCount: number;
}

/** one aggregated routing decision — a cluster of ips/hosts and whether blocked */
export interface BlockAction {
  blockActionId?: string;
  time: number;
  block: boolean;
  local: boolean;
  /** cluster ips/hosts that did NOT match an override (disjoint from matchedIps/matchedHosts) */
  ips: string[];
  hosts: string[];
  /**
   * the exact ips and hosts that matched an override rule, disjoint from
   * ips/hosts so nothing is shown or counted twice (empty when no override
   * matched). The UI renders these distinctly at the front of the row.
   */
  matchedIps: string[];
  matchedHosts: string[];
  /**
   * what decided a blocked or locally routed action: security-encrypted,
   * security-bittorrent, security-port, security-ip, security-smtp, security,
   * blocker or override; "" for ordinary provider-routed traffic
   */
  reason: string;
  /**
   * the URnetwork safety rules decided the action: the row's "Safety rule"
   * chip. Set on the rows the view controller returns.
   */
  safetyRule: boolean;
  /**
   * the row offers "Route locally", a new local split rule with the action's
   * host values: the safety rules blocked it, its reason is one a route-local
   * rule is offered for, no override decided it or matched its hosts, and it
   * has a host value. With the kill switch off, the default, the same traffic
   * is routed locally already, so it is not offered. Set on the rows the view
   * controller returns.
   */
  offersRouteLocal: boolean;
  /** the override that decided the action, when one did; it may have been removed since */
  overrideId?: string;
  /** a block override took part in the decision */
  hasBlockOverride: boolean;
  /** a route override took part in the decision */
  hasRouteOverride: boolean;
  packetCount: number;
  byteCount: number;
}

/**
 * BlockActionViewController — ad/tracker blocking. Live allow/block stats and
 * the recent block-action feed, over a configurable window. Both listeners are
 * signal-only: re-read the getters on notify.
 */
export interface BlockActionViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getBlockStats(): BlockStats | null;
  getBlockActions(): BlockAction[];
  getWindowDurationSeconds(): number;
  setWindowDurationSeconds(seconds: number): void;
  /** the retained block-action feed length cap */
  getMaxBlockActions(): number;
  setMaxBlockActions(maxBlockActions: number): void;

  addBlockActionsListener(cb: () => void): Unsubscribe;
  addBlockActionStatsListener(cb: () => void): Unsubscribe;
}

/**
 * One identity row of the post quantum identity screens, the device's own or a
 * provider's, with the hash in every form the screens show, so every app draws
 * the same grouping rather than its own.
 */
export interface PostQuantumIdentityRow {
  clientId: string;
  /** the long-lived Ed25519 public identity key, which the identicon renders from */
  publicKey: Uint8Array;
  /** the canonical hash of the key, 52 characters: what a copy takes, never a grouped form */
  publicKeyHash: string;
  /** the hash as a row shows it: groups of 4, the first 4 groups, an ellipsis, then the last 2 */
  displayHash: string;
  /** every group of the hash, for a view made to read it out, compare it and screenshot it */
  groupedHash: string;
}

/**
 * PostQuantumIdentityViewController — the device's own identity and the
 * providers with an established, identity-verified e2e session. The listener
 * is signal-only: re-read the rows on notify.
 */
export interface PostQuantumIdentityViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  /** the device's own row; null while the device has no identity key */
  getOwnIdentity(): PostQuantumIdentityRow | null;
  /** the providers' rows, in order; empty when disconnected */
  getProviderIdentityRows(): PostQuantumIdentityRow[];
  addPostQuantumIdentityListener(cb: () => void): Unsubscribe;
}

/** what the device's Optimize does now (sdk OptimizeStatus) */
export interface OptimizeStatus {
  /** false from a device that has no Optimize */
  supported: boolean;
  state: OptimizeSnapshot["state"];
  /** optimize() starts a run now */
  canTap: boolean;
  /** the whole run, 0..1, never back; 0 unless running */
  progress: number;
  /** the run started by itself */
  automatic: boolean;
  /** "" unless done */
  result: OptimizeSnapshot["result"];
  /** the providers the run removed; 0 unless done */
  removedCount: number;
  /** the speed test run the running run's rows belong to; 0 for none */
  testRunId: number;
}

/** what the connect screen's Optimize control draws; the sdk decides all of it */
export interface OptimizeSnapshot {
  /** higher for each change */
  version: number;
  /** false: no control */
  shown: boolean;
  /** `waiting` draws nothing: the automatic run waits for the full window */
  state: "hidden" | "waiting" | "ready" | "running" | "done";
  /** optimize() starts a run now */
  canTap: boolean;
  /** the whole run, 0..1, never back; 0 unless running */
  progress: number;
  /** the run started by itself */
  automatic: boolean;
  /** "" unless done */
  result: "" | "removed" | "none" | "failed";
  /** the providers the run removed; 0 unless done */
  removedCount: number;
  /** the localization key of the control's text (`connect_optimize_removed` is plural on removedCount); "" for none */
  textKey: string;
}

/**
 * OptimizeViewController — the connect screen's Optimize control: one run
 * tests the connected providers and removes the slow ones. The run lives in
 * the device, which also starts one by itself for each new window; a hosted
 * device does so only while a page listens. stop() and close() end no run.
 */
export interface OptimizeViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getSnapshot(): OptimizeSnapshot;
  /** the tap: starts a run while canTap, and returns at once */
  optimize(): void;
  addListener(cb: (snapshot: OptimizeSnapshot) => void): Unsubscribe;
}

/** LOCATIONS_LOADING | LOCATIONS_LOADED | LOCATIONS_ERROR */
export type FilterLocationsState =
  | "LOCATIONS_LOADING"
  | "LOCATIONS_LOADED"
  | "LOCATIONS_ERROR";

/** locations grouped the way the browse screen renders them */
export interface FilteredLocations {
  bestMatches: ConnectLocationInfo[];
  promoted: ConnectLocationInfo[];
  countries: ConnectLocationInfo[];
  regions: ConnectLocationInfo[];
  cities: ConnectLocationInfo[];
  devices: ConnectLocationInfo[];
  /**
   * `regions` and `cities` nested for a search result: each region with the
   * cities in it, in `regions` order, then one group with `region: null`
   * holding the cities whose region is not in the result. Set only when
   * searching (a non-empty filter), like regions and cities; empty otherwise.
   */
  regionGroups: RegionGroupInfo[];
}

/** one region of a search result and the cities in it */
export interface RegionGroupInfo {
  /** null for the cities whose region is not in the result (label it e.g. "Other") */
  region: ConnectLocationInfo | null;
  cities: ConnectLocationInfo[];
}

/**
 * LocationsViewController — the grouped/promoted location browse with a live
 * filter and load state.
 */
export interface LocationsViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getFilteredLocations(): FilteredLocations | null;
  getFilteredLocationState(): FilterLocationsState;
  filterLocations(filter: string): void;
  /**
   * For a controller with no device: whether the profile the page connects
   * with has post-quantum encryption on. While on, only the locations with
   * post-quantum supply are listed; a change asks again with the latest filter.
   */
  setPostQuantumEncryption(postQuantumEncryption: boolean): void;

  addFilteredLocationsListener(
    cb: (locations: FilteredLocations | null, state: FilterLocationsState) => void,
  ): Unsubscribe;
}

/** one client/device on the network, with live connection state */
export interface NetworkClientInfo {
  clientId?: string;
  deviceId?: string;
  deviceName: string;
  deviceSpec: string;
  deviceDescription: string;
  provideMode: number;
  connectionCount: number;
  connected: boolean;
  createTimeUnixMillis?: number;
}

/**
 * DevicesViewController — the network's clients/devices, live. The listener is
 * fired with the current list.
 */
export interface DevicesViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  addNetworkClientsListener(cb: (clients: NetworkClientInfo[]) => void): Unsubscribe;
}

/**
 * PointsLeaderboardRow — one ranked network on the all-time points
 * leaderboard (android/POINTSLEADERBOARD.md), in the server's snake_case with
 * the sdk's preformatted text beside the raw values. `display_name` is the
 * network name, or "" when `anonymous` — render your localized "Anonymous";
 * `emoji_tag` shows either way. Ranks are competition ranks (0 = not ranked).
 */
export interface PointsLeaderboardRow {
  network_id: string;
  network_name?: string;
  emoji_tag?: string;
  anonymous: boolean;
  total_points: number;
  blocks_with_points: number;
  streak: number;
  longest_streak: number;
  rank_points: number;
  rank_blocks: number;
  rank_streak: number;
  display_name?: string;
  total_points_text?: string;
  blocks_with_points_text?: string;
  streak_text?: string;
  longest_streak_text?: string;
  rank_points_text?: string;
  rank_blocks_text?: string;
  rank_streak_text?: string;
}

/** The caller's own row plus its opt-in state. */
export interface PointsLeaderboardMe extends PointsLeaderboardRow {
  points_leaderboard_public: boolean;
}

export type PointsLeaderboardSort = "points" | "blocks" | "streak";

/**
 * EmojiTagValidation — validateEmojiTag's verdict: `normalized` is the tag to
 * send; `reason` is "" | "empty" | "too_many" | "not_emoji" (localize by it,
 * `message` is the English fallback).
 */
export interface EmojiTagValidation {
  ok: boolean;
  count: number;
  normalized: string;
  reason: "" | "empty" | "too_many" | "not_emoji";
  message: string;
}

/** Where a page keeps the shell's one line. Remove it as the person signs out. */
export interface SidecarShellStorage {
  /** the line last set, "" for none */
  get(): string;
  /** "" removes it */
  set(line: string): void;
}

/**
 * SidecarShellViewController — whether the five tabs show (DESIGN-UI.md UI-86),
 * the tabs, and the rows the sidecar adds to Settings. The rule is the same in
 * every app: closed until the server says that the person's network has the
 * sidecar service, and while closed the page keeps the sections it has always
 * had. Keep one for the page, started while it shows; never add a rule.
 */
export interface SidecarShellViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getSnapshot(): SidecarShellSnapshot;
  /** the whole shell, with its version */
  getSnapshotSince(version: number): SidecarShellSnapshot;
  addListener(cb: () => void): Unsubscribe;

  /** asks the server again: at a sign-in, and as the page comes to the front */
  refreshAvailability(): void;
  /** the snapshot is the answer for this sign-in: until then a link to one of the sidecar's pages waits */
  isSettled(): boolean;
}

/**
 * AccountRowsViewController — Account's list with the five tabs (DESIGN-UI.md
 * A1), the same in every app. Render `rows` in order with a space where
 * `group_id` changes, and a row off where `enabled` is false; `page_rows` is the
 * page that the row "account" opens. `start()` as the
 * list appears, `stop()` as it leaves. Never add, hide or order rows yourself.
 */
export interface AccountRowsViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getSnapshot(): SidecarAccountRowsSnapshot;
  /** the whole list, with its version */
  getSnapshotSince(version: number): SidecarAccountRowsSnapshot;
  addListener(cb: () => void): Unsubscribe;

  /** the early access preview: the list is the Leaderboard row alone */
  setPreview(on: boolean): void;
  /** whether the account is offered early access, which shows Beta */
  setBeta(on: boolean): void;
  /** false once another person signed in: close it and open another */
  isCurrent(): boolean;
  /** the id of the row to mark while a page shows, or "" */
  rowForPage(pageId: string): string;
}

/**
 * PointsLeaderboardViewController — the all-time points leaderboard. It owns
 * the sort, the pages and the paging state; render `getRows()` in order and
 * call `loadMore()` when the list nears its end. The listener fires on every
 * state change (a page landed, loading toggled, the sort switched, an error,
 * `me` updated); read the state back through the getters. `refresh()` keeps
 * the rows until the new first page lands. Never sort, rank or page yourself.
 */
export interface PointsLeaderboardViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getSort(): PointsLeaderboardSort;
  setSort(sort: PointsLeaderboardSort): void;
  /** the page after the loaded window (a no-op while loading or at the end) */
  loadMore(): void;
  /** the page before the loaded window (a no-op while loading or at the top) */
  loadMoreBefore(): void;
  refresh(): void;
  /**
   * Jump the loaded window to the page holding this 1-based position of the
   * sort's total order (the scroll indicator's rank): cancels an in-flight
   * page, clears the rows, lands the page as the window; then page backward
   * with loadMoreBefore and forward with loadMore. The server clamps the rank.
   */
  seekToRank(rank: number): void;
  /** drop the window and load the first page again (rows cleared at once) */
  reloadFromTop(): void;

  getRows(): PointsLeaderboardRow[];
  getRowCount(): number;
  isLoading(): boolean;
  isEndReached(): boolean;
  /** ranks above the window remain (the window does not start at 1) */
  hasMoreBefore(): boolean;
  /** ranks below the window remain (the negation of isEndReached) */
  hasMoreAfter(): boolean;
  /** 1-based position of the first / last loaded row, 0 while empty */
  firstLoadedPosition(): number;
  lastLoadedPosition(): number;
  /** the indicator's label parts at a rank among getTotalRanked() */
  getScrollLabel(rank: number): PointsLeaderboardScrollLabelParts;
  getMe(): PointsLeaderboardMe | null;
  getErrorMessage(): string;
  getTotalRanked(): number;
  getLatestEpoch(): number;
  getSnapshotTime(): string | null;

  addPointsLeaderboardListener(cb: () => void): Unsubscribe;
}

/**
 * The tier of a rank among the ranked networks (the scroll indicator's
 * "#1,240 · Top 5%"): a rank is in a tier when it is within the tier's percent
 * of the total, rounded up. The app maps the tier to its localized string.
 */
export const PointsLeaderboardTier = {
  Unknown: 0,
  Top1: 1,
  Top5: 2,
  Top10: 3,
  Top25: 4,
  Top50: 5,
  Rest: 6,
} as const;
export type PointsLeaderboardTier = (typeof PointsLeaderboardTier)[keyof typeof PointsLeaderboardTier];

/** PointsLeaderboardScrollLabel / getScrollLabel: the indicator label parts. */
export interface PointsLeaderboardScrollLabelParts {
  /** the rank, clamped to [1, total] */
  rank: number;
  total: number;
  /** the rank preformatted, "#1240" */
  rank_text: string;
  tier: PointsLeaderboardTier;
  /** 1, 5, 10, 25 or 50; 0 for the rest and the unknown tier */
  tier_percent: number;
}

/** A stretch of consecutive buckets of a ReliabilityChart, by the chart's bucket index. */
export interface ReliabilityChartRun {
  start_index: number;
  /** the bucket after the last */
  end_index: number;
}

/**
 * ReliabilityChartOf / reliabilityChartOf: how a reliability window draws. An
 * excused bucket (a network-wide event that counts against no one) is a gap in
 * every series under a band in the hairline colour, and the legend explains
 * the band. The chart's bucket i is the window's bucket start_index + i.
 */
export interface ReliabilityChart {
  start_index: number;
  bucket_count: number;
  /** the stretches every series draws, each as one line; a stretch of one bucket is a dot */
  draw_runs: ReliabilityChartRun[];
  /** the stretches of excused buckets: a gap under a band */
  excused_runs: ReliabilityChartRun[];
  /** per bucket of the chart: a hover on an excused one explains the band instead of values */
  excused: boolean[];
  /** whether the legend explains the band */
  show_excused_legend: boolean;
}

/**
 * ProviderLocationsViewController — the provider-locations screen's display
 * order, selection and scroll wheel, shared by every URnetwork app so they all
 * read and traverse the globe identically.
 *
 * `getProviderLocations` is the connected providers in DISPLAY ORDER: the ones
 * with coordinates west to east relative to their centroid — so a cluster
 * straddling the antimeridian stays contiguous — then the ones without. It is
 * the list to render, and it is the order `stepSelection` walks; re-read it on
 * the device's connectedProviderLocationsChanged. (The device's own
 * getConnectedProviderLocations is the same window sorted by connected
 * duration.)
 *
 * The wheel is the plottable head of that order, and `stepSelection` CLAMPS at
 * its ends: stepping past the extreme west or east sticks there rather than
 * cycling round the globe.
 *
 * The selection always points at a connected provider: the longest connected
 * one by default, and when the selected provider leaves the window (removed,
 * or rotated out) the NEAREST remaining one. `getSelectedClientId` is "" only
 * when no providers are connected.
 */
export interface ProviderLocationsViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  /** the connected providers in display order (west to east, then unplottable) */
  getProviderLocations(): ConnectedProviderLocationInfo[];
  /** the selected provider's egress client id, "" when none are connected */
  getSelectedClientId(): string;
  /** select explicitly (a dot tap or a list row); "" falls back to the default */
  setSelectedClientId(clientId: string): void;
  /** move `steps` providers along the wheel, positive east, clamped at the ends */
  stepSelection(steps: number): void;
  /** drop the provider, moving the selection to the nearest one if it was selected */
  removeProvider(clientId: string): void;

  addSelectedProviderLocationChangeListener(cb: () => void): Unsubscribe;
}

/**
 * Custom DNS resolver settings — DoH/plain-DNS toggles and the per-family server
 * lists, matching the native DNS editor. `enableFallback` races a handicapped
 * host-network resolver during tunnel startup. `dnsUpgradeMaskAddress` is the
 * plain-DNS stand-in advertised while UpgradeMux intercepts port 53; it is not
 * an upstream resolver.
 */
export interface DnsResolverSettings {
  /**
   * the selection the device derives the lists from: "default" for URnetwork's
   * dns, a preset id, "regional-<cc>", or "" for the explicit lists below
   */
  presetId: string;
  /** a personal preset's configuration id, else "" */
  presetPersonalId: string;
  enableRemoteDoh: boolean;
  enableLocalDoh: boolean;
  enableRemoteDns: boolean;
  enableLocalDns: boolean;
  enableFallback: boolean;
  dnsUpgradeMaskAddress: string;

  remoteDohUrlsIpv4: string[];
  remoteDohUrlsIpv6: string[];
  localDohUrlsIpv4: string[];
  localDohUrlsIpv6: string[];
  remoteDnsIpv4: string[];
  remoteDnsIpv6: string[];
  localDnsIpv4: string[];
  localDnsIpv6: string[];
}

/**
 * The status of the device's dns resolver. `state` is whether the selected
 * resolver answers ("ok"), has failed over to URnetwork's dns ("failedOver"),
 * fails closed ("failing"), or has not answered or failed yet ("unknown").
 * `verification` is what the device found out about the selected preset.
 * `sinceTime` is the unix millisecond time the state last changed, 0 for
 * never; `blockedCount` is this connection's blocked lookups when read.
 */
export interface DnsResolverStatus {
  state: "unknown" | "ok" | "failing" | "failedOver";
  verification: "none" | "confirmed" | "notFiltering" | "rejected" | "malformed" | "unconfirmed";
  presetId: string;
  sinceTime: number;
  blockedCount: number;
}

/** the connection mode: "auto", "quality" (Web) or "speed" (Streaming) */
export type WindowType = "auto" | "quality" | "speed";

/**
 * The provider window size of a quality or speed profile. A window with
 * `windowSizeMin` equal to `windowSizeMax` is a fixed window of that many
 * exits: the apps' Fixed IP is 1..1, which keeps one exit for the session.
 * The other fields default to 0 (use the sdk default).
 */
export interface WindowSizeSettings {
  windowSizeMin: number;
  windowSizeMax: number;
  windowSizeMinP2pOnly?: number;
  windowSizeHardMax?: number;
  windowSizeReconnectScale?: number;
  keepHealthiestCount?: number;
  ulimit?: number;
}

/**
 * The connect options as one profile, the camelCase wasm projection of
 * sdk.PerformanceProfile (js/device_remote.go jsPerformanceProfile) — the REST
 * /network/auth-client `initial_device_state` carries the snake_case generated
 * shape instead. Auto takes no window size. A hosted device forces
 * `allowDirect` off.
 */
export interface PerformanceProfile {
  windowType: WindowType;
  windowSize: WindowSizeSettings | null;
  allowDirect: boolean;
  postQuantumEncryption: boolean;
}

/**
 * Options for building a DeviceRemote against a hosted device.
 *
 * `proxyUrl` is the proxy host's api base (e.g. https://api.<proxyHost>:<port>);
 * the sdk converts it to wss and appends /device-rpc. `signedProxyId` is the
 * device's signed proxy id — the device-rpc credential (NOT a jwt), which the
 * platform returns as `auth_token` from /network/auth-client. `byJwt` is the
 * network member jwt used for the network-space api. `instanceId` must be the
 * hosted DeviceLocal instance returned as `instance_id` by /network/auth-client.
 */
export interface PlatformDeviceRemoteOptions {
  apiUrl: string;
  platformUrl: string;
  byJwt: string;
  proxyUrl: string;
  signedProxyId: string;
  instanceId: string;
}

/** Callbacks consumed by an SDK device-rpc byte transport. */
export interface DeviceRpcTransportCallbacks {
  opened(): void;
  message(frame: Uint8Array): void;
  closed(reason?: string): void;
}

/** One logical connection returned by a device-rpc transport. */
export interface DeviceRpcTransportConnection {
  send(frame: Uint8Array): void;
  close(): void;
}

/**
 * Opaque byte transport used by DeviceRemote. The SDK continues to own RPC
 * framing and all Device behavior; the implementation owns the actual socket.
 */
export interface DeviceRpcTransport {
  open(callbacks: DeviceRpcTransportCallbacks): DeviceRpcTransportConnection;
}

/** Options for the extension-routed DeviceRemote used by ur.io. */
/** api-only LocationsViewController: the same browse controller a device
 * exposes, opened over the network space api for a host with no device yet */
export interface LocationsViewControllerOptions {
  apiUrl: string;
  platformUrl: string;
  byJwt: string;
}

/**
 * PeerViewController — the connectable peers: ONLY the connected peers that
 * provide (the sdk's filter, shared by every app). `getConnectedCount` is all
 * connected peers, providing or not ("N devices online"). The listener
 * delivers the current connectable list.
 */
export interface PeerViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getPeers(): NetworkPeerInfo[];
  getPeerCount(): number;
  getConnectedCount(): number;

  addPeersListener(cb: (peers: NetworkPeerInfo[]) => void): Unsubscribe;
}

/** One subscription the delete-account sheet warns about (AccountDeletionSnapshot.subscriptions). */
export interface AccountDeletionSubscription {
  /** "apple", "google" or "stripe" */
  store: string;
  /** when its current period ends and the store bills again, unix milliseconds; 0 when unknown */
  period_end_time: number;
  /** deleting the account stops it (Google Play, Stripe); false for the App Store, which its customer cancels first */
  deletion_cancels: boolean;
  /** the App Store's or Google Play's page for it; "" for Stripe, whose link cancelPage makes on tap */
  cancel_url: string;
}

/** A Team that the person's deletion would leave with too few admins (AccountDeletionSnapshot.teams). */
export interface AccountDeletionTeam {
  network_id: string;
  /** written by a person: shown as it is */
  name: string;
  /** what to do first: "admins_unsigned" sign the removals that wait, "too_few_admins" make somebody else an Owner or Admin, "log_unread" not known now */
  reason_id: string;
  /** with "admins_unsigned", how many removals wait */
  removal_count: number;
}

/** The delete-account sheet's warning. At most one of checking, check_failed and show_warning is true. */
export interface AccountDeletionSnapshot {
  /** no check has ended yet: the sheet says it is checking and keeps its delete button disabled */
  checking: boolean;
  /** the check failed and none answered: the sheet shows its general caution; refresh() checks again */
  check_failed: boolean;
  /** the sheet shows the warning before the delete confirmation, one entry per subscription */
  show_warning: boolean;
  /** the App Store's first, then Google Play's, then Stripe's */
  subscriptions: AccountDeletionSubscription[];
  /** the Teams that still need the person's signature: the sheet names each before the delete button */
  teams: AccountDeletionTeam[];
  /** whether a Team does couldn't be read: the sheet says that an Owner or Admin of a Team looks there first */
  teams_unread: boolean;
}

/** AccountDeletionViewController — the delete-account sheet's warning about store subscriptions. */
export interface AccountDeletionViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  /** True while this controller belongs to the opening sign-in. */
  current(): boolean;
  getSnapshot(): AccountDeletionSnapshot;
  addAccountDeletionListener(cb: (snapshot: AccountDeletionSnapshot) => void): Unsubscribe;
  /** checks again: when the sheet shows again, and the caution's Try again */
  refresh(): void;
  /** the page that cancels the store's subscription; Stripe's link is made now and expires minutes later, so open it at once. error_id is "failed" when none could be made. */
  cancelPage(store: string): Promise<{ url: string; error_id: string }>;
}

/** An amount of money as the api sends it. */
export interface PlanChangePrice {
  /** millionths of the currency's unit (36.67 is 36670000) */
  amount_micros: number;
  /** ISO 4217, upper case */
  currency: string;
}

/** What the change to yearly screen draws. The amounts and times are null or 0 before the first "ready". */
export interface PlanChangeState {
  /**
   * none: nothing is open. loading: the amounts are being read. load_failed:
   * they could not be read; open() tries again. ready: the amounts are shown,
   * and pay() charges amount_due. paying: the payment is on its way. confirm:
   * the bank asks for a confirmation at confirm_url. changed: the plan is
   * yearly. past_due: the plan's last payment failed. unavailable: there is no
   * monthly card plan to change. After the last three the screen closes and
   * the balance is read again.
   */
  phase: "none" | "loading" | "load_failed" | "ready" | "paying" | "confirm" | "changed" | "past_due" | "unavailable";
  /** what is paid today */
  amount_due: PlanChangePrice | null;
  /** what was taken off for the unused days of the month; null for no line */
  credit: PlanChangePrice | null;
  /** when the year ends and renews, unix milliseconds */
  end_time_millis: number;
  /** what is charged then */
  renew_price: PlanChangePrice | null;
  /** the page of the bank's confirmation, in "confirm" */
  confirm_url: string;
  /** what happened to the last try, a localizations key; "" for nothing to say */
  message_key: string;
}

/** PlanChangeViewController — changes a monthly card plan to yearly; the customer pays the difference now. */
export interface PlanChangeViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. A payment that was sent is not taken back. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getState(): PlanChangeState;
  addPlanChangeListener(cb: (state: PlanChangeState) => void): Unsubscribe;
  /** reads what is to pay today: when the screen opens, and its Try again */
  open(): void;
  /** charges the amount shown; ignored in every phase but "ready", so a double click pays once */
  pay(): void;
}

/** What the question after a free trial that didn't start draws. The keys are localizations keys, "" for no text. */
export interface TrialQuestionState {
  /**
   * none: there is no question. asking: the question is shown, with the pay
   * button and "Not now". answering: the answer is on its way. confirm: the
   * bank asks for a confirmation at confirm_url, and "Not now" takes the yes
   * back. After the others the screen closes: subscribed: the plan is paid
   * for. other_plan: another plan already bills the account, and nothing was
   * charged. closed: there is no plan, and text_key is the notice. checkout: the
   * page opens the yearly plan's card checkout, without its trial with
   * skip_trial.
   */
  phase: "none" | "asking" | "answering" | "confirm" | "subscribed" | "other_plan" | "closed" | "checkout";
  title_key: string;
  /** the question, or what happened to the last try */
  text_key: string;
  /** what is paid when: {first_year_price} is amount_due, {yearly_price} is renew_price */
  terms_key: string;
  /** what a yes charges now, the pay button's {amount} */
  amount_due: PlanChangePrice | null;
  /** what each later year costs */
  renew_price: PlanChangePrice | null;
  /** the second button in "asking", which calls takeOtherWay(); "" for no button */
  other_way_key: string;
  /** the page of the bank's confirmation, in "confirm" */
  confirm_url: string;
  /** in "checkout": pay at once, without the free trial */
  skip_trial: boolean;
}

/** TrialQuestionViewController — asks whether to subscribe now, after a free trial that didn't start. */
export interface TrialQuestionViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. An answer that was sent stays sent. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getState(): TrialQuestionState;
  addTrialQuestionListener(cb: (state: TrialQuestionState) => void): Unsubscribe;
  /** the answer of /subscription/verify-stripe-checkout; false when it has no question to ask, and the page shows its error */
  open(report: object): boolean;
  /** charges the amount shown; ignored in every phase but "asking", so a double click pays once */
  subscribe(): void;
  /** leaves the question for a new checkout (the phase "checkout"); ignored without other_way_key */
  takeOtherWay(): void;
  /** stays without a plan; also when the screen is dismissed without a button */
  notNow(): void;
}

/** AccountPreferencesViewController — the product-updates preference and the epoch earnings email switch. */
export interface AccountPreferencesViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getAllowProductUpdates(): boolean;
  updateAllowProductUpdates(allow: boolean): void;
  addAllowProductUpdatesListener(cb: (allow: boolean) => void): Unsubscribe;

  // the row with the email field for a network with no email login
  // (sdk product_updates_email.go)
  /** what a consent records besides its words: platform ("web"), app version, language */
  setConsentContext(platform: string, appVersion: string, locale: string): void;
  getProductUpdatesView(): ProductUpdatesView;
  /** the last change's refusal (empty, invalid, rate_limited, email_login, failed), "" for none */
  getProductUpdatesError(): string;
  /** the tick on with the typed address and its consent, or off; surface is "settings" or "prompt" */
  updateProductUpdates(checked: boolean, email: string, surface: string): void;
  /** reads the preferences again (a confirmation may have landed) */
  refresh(): void;
  addProductUpdatesViewListener(cb: (view: ProductUpdatesView, errorCode: string) => void): Unsubscribe;

  // the epoch earnings email row beside it (sdk earnings_email.go)
  getEarningsEmailView(): EarningsEmailView;
  /** the last change's refusal (no_email_login, failed), "" for none */
  getEarningsEmailError(): string;
  /** turns the earnings email on or off; one change at a time, and only while the row is drawn */
  updateEarningsEmail(checked: boolean): void;
  addEarningsEmailViewListener(cb: (view: EarningsEmailView, errorCode: string) => void): Unsubscribe;
}

/** the account Settings epoch earnings email row, through sdk EarningsEmailView's Go field names */
export interface EarningsEmailView {
  /** draw the row: the server serves the setting and the network signs in with an email */
  Shown: boolean;
  /** the switch: the earnings email goes to the email login; it moves only with the server's answer */
  Checked: boolean;
  /** a change is on its way; the switch waits */
  Updating: boolean;
}

/** the account Settings product-updates row, through sdk ProductUpdatesView's Go field names */
export interface ProductUpdatesView {
  Checked: boolean;
  /** show the email field and its consent line: the network has no email login */
  ShowsEmail: boolean;
  /** the address on file, "" for none */
  Email: string;
  /** the tick is on and the confirmation email waits for its click */
  PendingConfirmation: boolean;
  Confirmed: boolean;
  /** RFC 3339, "" without a pending confirmation */
  ConfirmSentAt: string;
  PromptEligible: boolean;
}

/** the profile, through the sdk NetworkUser's json tags */
export interface NetworkUserInfo {
  userId?: string;
  user_name: string;
  user_auth?: string;
  verified: boolean;
  auth_type: string;
  network_name: string;
  wallet_address?: string;
  auth_types?: string[];
  /** the email and phone password sign-ins, including ones added after sign-up */
  user_auths?: { user_auth?: string; auth_type: string }[];
}

/**
 * NetworkUserViewController — the profile: fetch, the cached user, rename with
 * success / error / in-flight listeners.
 */
export interface NetworkUserViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  fetchNetworkUser(): void;
  getNetworkUser(): NetworkUserInfo | null;
  updateNetworkUser(networkName: string): void;

  addNetworkUserListener(cb: () => void): Unsubscribe;
  addIsLoadingListener(cb: (loading: boolean) => void): Unsubscribe;
  addNetworkUserUpdateErrorListener(cb: (message: string) => void): Unsubscribe;
  addNetworkUserUpdateSuccessListener(cb: () => void): Unsubscribe;
  addIsUpdatingListener(cb: (updating: boolean) => void): Unsubscribe;
}

/** FeedbackViewController — send feedback (message + star count). */
export interface FeedbackViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  sendFeedback(message: string, starCount: number): void;
  /**
   * The why= of the campaign email's feedback link that opened the form. The
   * next feedback sends it as its email reason (only the emails' reason ids,
   * never free text); a sent feedback clears it, a failed one keeps it.
   */
  setEmailReason(why: string): void;
  /**
   * The page's own log for the next feedback: it answers the masked text, which
   * is what goes, for the person to read first. "" takes it back.
   */
  setLog(text: string): string;
  /** "uploading", then "uploaded", "rate_limited", "failed" or "unconfirmed". */
  addLogListener(cb: (state: string) => void): Unsubscribe;
  addIsSendingFeedbackListener(cb: (sending: boolean) => void): Unsubscribe;
  /** One result per send, delivered before the sending state returns to false. */
  addFeedbackSendErrorListener(cb: (message: string) => void): Unsubscribe;
  addFeedbackSendSuccessListener(cb: () => void): Unsubscribe;
}

/**
 * AccountHost.redeemBalanceCodeOutcome result through its json tags: the
 * sdk's classification of the redeem (BalanceCodeRedeemClassificationFor, the
 * rule every app reads) and the answer it read
 */
export interface BalanceCodeRedeemOutcome {
  /**
   * redeemed: credited now, or a gift this network already holds (a lost
   * answer, a retry), with its year in `pro`.
   * already_redeemed: a data code on this network's list (its data is on the
   * balance), or a redeemed code when the list did not load.
   * redeemed_elsewhere: the server says the code is redeemed and it is not on
   * this network's list: another network holds it (in practice a gift code).
   * own_gift and welcome_offer: a discounted gift pack's year the server
   * refused on the buyer's account or on a welcome-offer account; nothing was
   * used up (owner, 2026-11-30).
   * invalid: refused; the page words it, never with the server's words.
   * unknown: no answer, and not on the list: the redeem may have committed.
   */
  outcome: "redeemed" | "already_redeemed" | "redeemed_elsewhere" | "invalid" | "unknown" | "own_gift" | "welcome_offer";
  /** the data a redeemed data code added, in bytes; 0 otherwise */
  added_byte_count: number;
  transfer_balance?: {
    transfer_balance_id: string;
    start_time: string;
    end_time: string;
    balance_byte_count: number;
  };
  /**
   * a redeemed gift code's year of Pro (the code's kind is pro_gift, and a
   * redeem's transfer_balance carries 0 bytes over the same window): the
   * redeem's, or, for a gift this network already holds, the year its list
   * gives. queued: the year starts after the network's current paid Pro
   * period, at start_time, instead of now. A held gift the list gives no days
   * for has a null start_time.
   */
  pro?: { start_time: string | null; end_time: string; queued: boolean };
  /** the server's rejection, when it answered; code names a refusal the apps word themselves (gift_own_gift, gift_welcome_offer, already_redeemed) */
  error?: { message: string; code?: string };
  /** the redeem call's own failure, when it got no answer; api_error_kind and retry_after_millis are the sdk's reading of it (ApiErrorKind) */
  transport_error?: {
    message: string;
    kind: "http" | "network" | "timeout" | "parse";
    is_timeout: boolean;
    api_error_kind: ApiErrorKind;
    retry_after_millis: number;
  };
}

/** the referral code result through its json tags */
export interface ReferralCodeInfo {
  referral_code?: string;
  total_referrals: number;
  max_referrals: number;
  bonus_per_referral_bytes: number;
  referred_bonus_bytes: number;
  bonus_period_seconds: number;
  error?: { message: string };
}

/** What a link or an unlink of the referral network did. */
export type ReferralNetworkUpdateOutcome = "linked" | "unlinked" | "invalid" | "capped" | "failed";

/**
 * ReferralCodeViewController — the network's referral code and its terms.
 * `getReferralCode` is null until the first fetch lands; the listener carries
 * the code string.
 */
export interface ReferralCodeViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getReferralCode(): ReferralCodeInfo | null;
  addReferralCodeListener(cb: (code: string) => void): Unsubscribe;
  /** A fetch ended without a code; `start()` fetches again. */
  addReferralCodeFetchErrorListener(cb: (message: string) => void): Unsubscribe;

  /**
   * The referral program as the screens draw it: load_state (loading, loaded,
   * failed), the code and the counts, the terms with the display defaults,
   * and the referral network (referral_network_state: loading, none, linked
   * or failed). `start()` polls it every 30 s until `stop()`.
   */
  getSnapshot(): ReferralSnapshot;
  addSnapshotListener(cb: (snapshot: ReferralSnapshot) => void): Unsubscribe;
  /** Try again for the code and the counts: a failure shows loading while it reads. */
  retry(): void;
  /** Looks the referral network up: when its screen opens, and its Try again. */
  refreshReferralNetwork(): void;
  /**
   * Links the referral network whose code it is; false, and no outcome, for
   * an incomplete code or while a change is in flight. The outcome is linked,
   * invalid, capped or failed.
   */
  updateReferralNetwork(code: string, outcome?: (outcome: ReferralNetworkUpdateOutcome) => void): boolean;
  /**
   * Unlinks the referral network while one is linked; false, and no outcome,
   * otherwise. The outcome is unlinked or failed.
   */
  unlinkReferralNetwork(outcome?: (outcome: ReferralNetworkUpdateOutcome) => void): boolean;
  /** The update form's gate: a code of 6 characters once trimmed and upper-cased. */
  referralCodeComplete(code: string): boolean;
}

/**
 * The verdict of the sign-up form's referral code field: unchecked (an empty
 * field, or a code waiting out the check delay), checking, valid, invalid,
 * capped (valid, at its referral cap) or check_failed (the check did not
 * answer: no verdict, so the code still goes with network create).
 */
export type ReferralCodeVerdict = "unchecked" | "checking" | "valid" | "invalid" | "capped" | "check_failed";

/** The sign-up form's referral code field, over the api with no session. */
export interface ReferralCodeEntryOptions {
  apiUrl: string;
  platformUrl: string;
}

/**
 * ReferralCodeEntry — the sign-up form's optional referral code field, one
 * rule for every app: a typed code is trimmed and upper-cased as the server
 * reads it, and checked once left unedited for the check delay; only the
 * latest edit's answer counts. The snapshot's create_code is the code network
 * create carries: the code, unless its check said it is invalid or capped.
 */
export interface ReferralCodeEntry {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  getSnapshot(): ReferralCodeEntrySnapshot;
  /** Each change, coalesced; a listener added later hears only later changes. */
  addListener(cb: (snapshot: ReferralCodeEntrySnapshot) => void): Unsubscribe;
  /** Each edit of the field. */
  setCode(code: string): void;
  /** Checks the code at once (the form's Enter or submit). */
  checkNow(): void;
}

export interface SubscriptionInfo {
  subscription_id?: string;
  store: string;
  plan: string;
}

export type PurchaseConfirmationState =
  | "idle"
  | "waiting_for_confirmation"
  | "confirmed"
  | "confirmation_gave_up";

/** Why a confirmation gave up: the server never reflected the purchase, or it could not be reached. */
export type PurchaseConfirmationGiveUpReason = "not_reflected" | "unreachable";

/**
 * SubscriptionBalanceViewController — balance, plan and the purchase
 * confirmation state machine (background poll, confirmation poll with a
 * budget that pauses while backgrounded, jwt reconciliation). Byte counts
 * are numbers; the platform owns the jwt refresh and calls `jwtRefreshed`.
 */
export interface SubscriptionBalanceViewController {
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;
  start(): void;
  stop(): void;

  getIsPro(): boolean;
  getIsGuest(): boolean;
  getIsLoaded(): boolean;
  getStartBalanceByteCount(): number;
  getAvailableByteCount(): number;
  getPendingByteCount(): number;
  getUsedBalanceByteCount(): number;
  getCurrentSubscription(): SubscriptionInfo | null;
  getSubscriptions(): SubscriptionInfo[];
  getCurrentStore(): string;
  getPurchaseConfirmationState(): PurchaseConfirmationState;
  getConfirmationBudgetRemainingMillis(): number;
  /** Why the confirmation gave up while the state is confirmation_gave_up; "" otherwise. */
  getPurchaseConfirmationGiveUpReason(): PurchaseConfirmationGiveUpReason | "";
  /** The last fetch's error when it failed; "" once a fetch succeeds. */
  getLastFetchError(): string;
  /** The last successful balance response, whole (price tier, offer, experiments); null before one loads. */
  getSubscriptionBalanceResult(): any | null;
  /** The beta snapshot for a program ("sidecar") from the last plan read: view hidden | guest | request | waiting | paused | admitted, the daily admission count, the place in line, the pause and a member's links. After the account host's earlyAccessRequest or earlyAccessLeave resolves without an error, refresh() reads the plan again. */
  getEarlyAccess(program: string): import("./generated/types").EarlyAccessSnapshot;

  refresh(): void;
  setForeground(foreground: boolean): void;
  startPurchaseConfirmation(): void;
  clearPurchaseConfirmation(): void;
  jwtRefreshed(): void;
  /** The store's storefront country sent with every fetch; "" lets the server resolve the tier. */
  setStorefrontCountry(storefrontCountry: string): void;

  getBackgroundPollIntervalMillis(): number;
  setBackgroundPollIntervalMillis(millis: number): void;
  getConfirmationPollIntervalMillis(): number;
  setConfirmationPollIntervalMillis(millis: number): void;
  getConfirmationBudgetMillis(): number;
  setConfirmationBudgetMillis(millis: number): void;

  addSubscriptionBalanceChangeListener(cb: () => void): Unsubscribe;
  addSubscriptionJwtOutOfSyncListener(cb: (serverIsPro: boolean) => void): Unsubscribe;
  addPurchaseConfirmationListener(cb: (state: PurchaseConfirmationState) => void): Unsubscribe;
  /** A fetch failed; the last snapshot stays and `refresh()` fetches again. */
  addSubscriptionBalanceFetchErrorListener(cb: (message: string) => void): Unsubscribe;
}

export interface AccountHostOptions {
  apiUrl: string;
  platformUrl: string;
  byJwt: string;
}

/** What an action or an opener of a sidecar view takes, by the names of its Go parameters in snake_case. */
export type SidecarViewArgs = Record<string, string | number | boolean>;

/** What came of an action: "invalid" for one the view does not have, "failed" for a refusal. Its effect shows in the snapshot. */
export interface SidecarViewAnswer {
  ok: boolean;
  code: "" | "invalid" | "failed";
  value?: string | number | boolean;
}

/**
 * SidecarAccountView — one sidecar screen's shared controller. A snapshot is
 * plain data with a `version`; getSnapshotSince copies out only the rows and
 * texts that changed since the version held, 0 for none.
 */
export interface SidecarAccountView {
  start(): void;
  stop(): void;
  close(): void;
  getSnapshot(): { version: number } & Record<string, any>;
  getSnapshotSince(heldVersion: number): { version: number } & Record<string, any>;
  /** Called at most once a frame; answers how to stop. */
  addListener(changed: () => void): () => void;
  act(action: string, args?: SidecarViewArgs): SidecarViewAnswer;
}

/**
 * AccountHost — the sdk for a signed-in page with no device: the network space
 * api plus the api-only view controllers the account screens are built on.
 * Openers return the same objects a DeviceRemote's openers return. The api
 * methods resolve with the sdk result through its json tags (the API's own
 * snake_case field names) and reject with an Error carrying the sdk message.
 * `close()` releases the host; close the controllers it opened first.
 */
export interface AccountHost {
  /** Installs the sign-in. Another one of the same person in the same network, renewed or made again, leaves the open controllers as they are. */
  setByJwt(byJwt: string): void;
  getByJwt(): string;
  /** Why the server ended the sign-in once a confirmed 401 cleared it: see AuthLogoutCause. setByJwt of a new credential clears it. */
  getAuthLogoutCause(): AuthLogoutCause;
  /** Bounded server revoke attempt, followed by local sign-out; offline is explicitly unconfirmed. */
  signOut(): Promise<SessionSignOutResult>;
  /** Releases ownership once; await to join teardown without blocking browser events. */
  close(): Promise<void>;

  openLocationsViewController(): LocationsViewController;
  openDevicesViewController(): DevicesViewController;
  openClientSessionViewController(): ClientSessionViewController;
  /**
   * Supply the client info before connecting or making account requests: the
   * device type, the app's version and, when the build knows it, its
   * distribution. Without one the distribution is unknown.
   */
  setClientInfo(deviceType: string, appVersion: string, distribution?: ClientDistribution): void;
  openAccountPreferencesViewController(): AccountPreferencesViewController;
  openNetworkUserViewController(): NetworkUserViewController;
  openFeedbackViewController(): FeedbackViewController;
  openReferralCodeViewController(): ReferralCodeViewController;
  openSubscriptionBalanceViewController(): SubscriptionBalanceViewController;
  /** the delete-account sheet's warning about store subscriptions */
  openAccountDeletionViewController(): AccountDeletionViewController;
  /** the screen that changes a monthly card plan to yearly */
  openPlanChangeViewController(): PlanChangeViewController;
  /** the question after a free trial that didn't start */
  openTrialQuestionViewController(): TrialQuestionViewController;
  openPointsLeaderboardViewController(): PointsLeaderboardViewController;
  /** whether the five tabs show, and which; null when storage is left out */
  openSidecarShellViewController(storage: SidecarShellStorage): SidecarShellViewController;
  /** Account's list with the five tabs: its rows, groups and order for ur.io/app */
  openAccountRowsViewController(): AccountRowsViewController;
  /**
   * A sidecar screen's controller that reads through the api alone, by its name
   * in account_views.json, such as "computePlans". Null for a name that this
   * build lacks. Start it when its screen shows, and close it with the screen.
   */
  openSidecarViewController(name: string, args?: SidecarViewArgs): SidecarAccountView | null;

  getNetworkClients(): Promise<any>;
  removeNetworkClient(clientId: string): Promise<any>;
  getNetworkReferralCode(): Promise<ReferralCodeInfo>;
  validateReferralCode(code: string): Promise<any>;
  setNetworkReferral(code: string): Promise<any>;
  getReferralNetwork(): Promise<any>;
  unlinkReferralNetwork(): Promise<any>;
  authCodeCreate(uses: number, durationMinutes: number): Promise<any>;
  /** Delete the signed-in person's own account, preserving their Teams. */
  networkDelete(): Promise<NetworkDeleteResult>;
  /** Delete the confirmed Team as its current Owner. */
  teamDelete(expectedNetworkId: string, expectedNetworkName: string, expectedMemberId: string): Promise<NetworkDeleteResult>;
  getLeaderboard(): Promise<any>;
  /** One page of the all-time points leaderboard (public; the jwt only adds `me`). */
  /** cursor pages either direction (next_cursor / prev_cursor); seekRank (no cursor) opens the page at that position */
  getPointsLeaderboard(sort: PointsLeaderboardSort, cursor?: string, limit?: number, seekRank?: number): Promise<any>;
  /** synchronous: the scroll indicator's label parts at a rank among total ranked */
  pointsLeaderboardScrollLabel(rank: number, total: number): PointsLeaderboardScrollLabelParts;
  setPointsLeaderboardPublic(isPublic: boolean): Promise<any>;
  /** Validate with validateEmojiTag first and send `normalized`; "" clears the tag. */
  setEmojiTag(emojiTag: string): Promise<any>;
  validateEmojiTag(emojiTag: string): EmojiTagValidation;
  /** A random tag of 1–3 distinct emoji to prefill the editor with; count 0 or omitted picks the length at random. */
  suggestEmojiTag(count?: number): string;
  getNetworkLeaderboardRanking(): Promise<any>;
  setNetworkLeaderboardPublic(isPublic: boolean): Promise<any>;
  getNetworkReliability(): Promise<any>;
  /**
   * synchronous: how the reliability_window of a getNetworkReliability answer
   * draws, its newest bucketCount buckets (all when absent or 0); null for a
   * window that does not read. A wasm before it has no such method.
   */
  reliabilityChartOf(window: any, bucketCount?: number): ReliabilityChart | null;
  getNetworkRedeemedBalanceCodes(): Promise<any>;
  redeemBalanceCode(secret: string): Promise<any>;
  /**
   * Redeem and classify. Never rejects for a failed call (it may still have
   * credited the code): outcome "already_redeemed" means the code is in this
   * network's redeemed list, "unknown" that neither the redeem nor the list
   * answered.
   */
  redeemBalanceCodeOutcome(secret: string): Promise<BalanceCodeRedeemOutcome>;
  checkBalanceCode(secret: string): Promise<any>;
  subscriptionBalance(): Promise<any>;
  getNetworkUser(): Promise<any>;

  // ----- onboarding program (mmm/onboarding/PLAN.md) -----
  /** The plan response (SubscriptionBalanceResult) with price_tier, onboarding_offer and experiments; storefontCountry "" when the page has no store. */
  subscriptionBalanceForStorefront(storefrontCountry?: string): Promise<any>;
  /** Issue the welcome offer once (idempotent); surface intro_step | final_screen | account | out_of_data. */
  onboardingOfferIssue(surface?: string, storefrontCountry?: string): Promise<any>;
  /** Send a batch (<= 200) of product events: a json array of {name, at?, props?} checked against the closed schema (rejects on an unknown name/prop). Stamped platform "web" plus the given app version, locale and session. */
  clientEventsSend(eventsJson: string, appVersion?: string, locale?: string, session?: string): Promise<any>;
  /** The closed list of event names a page may send. */
  clientEventNames(): string[];

  // ----- the beta's early access (sdk early_access.go) -----
  /** Put the network on a program's waitlist (POST /early-access/request); resolves with error.code "guest" for a guest account. The state shows at the next plan read. */
  earlyAccessRequest(program: string): Promise<import("./generated/types").EarlyAccessResult>;
  /** Leave a program's waitlist or beta (POST /early-access/leave). Nothing on the device is deleted. */
  earlyAccessLeave(program: string): Promise<import("./generated/types").EarlyAccessResult>;
  /** Prepare an inline Stripe PaymentSheet purchase (plan yearly | monthly). */
  stripePaymentSheet(plan: string, storefrontCountry?: string, stripeVersion?: string, skipTrial?: boolean): Promise<any>;
  /** The caller's tier's Stripe price ids and the welcome coupon when redeemable. */
  stripePrices(storefrontCountry?: string): Promise<any>;
  /** The landing page's attribution call for a campaign token (no auth). */
  onboardingClick(token: string): Promise<any>;
  /** A feedback link token's pre-filled rating/reason (no auth). */
  onboardingFeedbackToken(token: string, rating?: number, reason?: string): Promise<any>;
  /** The per-month sub-line math: yearly / 12 rounded up to the minor unit, saving rounded down, suppressed under one major unit. */
  computePriceEquivalent(yearly: number, monthly: number, minorUnitDigits: number): PriceEquivalent;

  // ----- network payout consent (CONSENT.md) -----
  /** The challenge whose exact `message` the wallet signs. Rejects with an Error whose message starts "network_owner_only: " when this credential is not the network owner's. */
  snNetworkConsentChallenge(coldkeySs58: string): Promise<SnNetworkConsentChallengeResult>;
  /** Submit the signed consent. Another account's signature resolves with error.code "signature_mismatch"; an expired message rejects "challenge_expired: …". */
  snNetworkConsentSubmit(coldkeySs58: string, message: string, signatureHex: string): Promise<SnSetWalletResult>;
  /** The network's newest consent; active is false when none is in force or starts next epoch. */
  snNetworkConsentStatus(): Promise<SnNetworkConsentStatus>;

  // ----- account changes that re-check what they did (sdk api_recheck.go) -----
  /**
   * Ask for the email change to `newEmail`. Never rejects for a failed call:
   * when its answer was lost the sdk reads the waiting change, and `outcome`
   * is "done" when it waits for `newEmail` (go on to the codes; asking again
   * would void them), "not_done", or "outcome_unknown" ("couldn't confirm").
   */
  authEmailChangeAndRecheck(newEmail: string): Promise<AuthEmailChangeRecheck>;
  /**
   * Confirm the waiting change with one or both codes ("" for a code not
   * entered). `newEmail`, the address the change is to, tells a completed
   * change ("done", result.complete) from one that ended ("not_done",
   * result.error.code "no_change").
   */
  authEmailChangeConfirmAndRecheck(currentCode: string, newCode: string, newEmail: string): Promise<AuthEmailChangeConfirmRecheck>;
  /** The account's waiting email change. */
  authEmailChangeStatus(): Promise<any>;
  /** End the waiting email change; its codes stop working. */
  authEmailChangeCancel(): Promise<any>;
  /** Email the code that confirms the payout wallet's disconnect; a new code replaces the last one. */
  snWalletDisconnectCode(): Promise<any>;
  /**
   * Disconnect the payout wallet with the emailed code. Never rejects for a
   * failed call: when its answer was lost the sdk reads the wallets, and
   * `outcome` is "done" when none is left to disconnect.
   */
  snWalletDisconnectAndRecheck(code: string): Promise<SnWalletDisconnectRecheck>;
}

/** What a re-checked account change did (sdk RecheckOutcome*). */
export type RecheckOutcome = "done" | "not_done" | "outcome_unknown";

/** The fields every re-check carries besides its result, through their json tags. */
export interface Recheck<R> {
  outcome: RecheckOutcome;
  /** the server's answer, or what the re-check found; absent when there is neither */
  result?: R;
  /** the call's own failure, absent when the server answered */
  error_kind?: ApiErrorKind;
  /** the wait the server asked for, in milliseconds */
  retry_after_millis?: number;
}

export type AuthEmailChangeRecheck = Recheck<{
  current_email?: string;
  new_email?: string;
  expires_at_millis?: number;
  error?: { code: string; message: string; retry_after_seconds?: number };
}>;

export type AuthEmailChangeConfirmRecheck = Recheck<{
  current_confirmed: boolean;
  new_confirmed: boolean;
  complete: boolean;
  email?: string;
  other_sessions_signed_out?: boolean;
  error?: { code: string; message: string; retry_after_seconds?: number };
}>;

export type SnWalletDisconnectRecheck = Recheck<{
  disconnected: boolean;
  error?: { code: string; message: string; retry_after_seconds?: number };
}>;

export interface PriceEquivalent {
  monthly_equivalent: number;
  monthly_equivalent_minor: number;
  show_equivalent: boolean;
  saving_percent: number;
  yearly_minor: number;
  monthly_minor: number;
}

export interface ExtensionDeviceRemoteOptions {
  apiUrl: string;
  platformUrl: string;
  byJwt: string;
  instanceId: string;
  transport: DeviceRpcTransport;
}

/**
 * Why the server ended a sign-in: "session_revoked" only when it confirmed the
 * session was revoked (show "This session was signed out from another
 * device."), else "" (generic sign-in-required wording).
 */
export type AuthLogoutCause = "session_revoked" | "";

/** Shared SDK session state; no app-owned revoke/retry or logout state machine. */
export interface ClientSessionViewController {
 close(): Promise<void>;
 start(): void;
 stop(): void;
 refresh(): void;
 setVisible(visible: boolean): void;
 setForeground(foreground: boolean): void;
 getSnapshot(): ClientSessionSnapshot;
 revokeSession(sessionId: string): void;
 revokeOtherSessions(): void;
 /** Opens a client group (snapshot `groups[].kind`) to its first page of rows, or closes it. */
 setGroupExpanded(kind: string, expanded: boolean): void;
 /** Another page of rows: a group's kind, or "sign_ins" for the device sign-ins. */
 showMoreSessions(kind: string): void;
 addClientSessionListener(callback: (snapshot: ClientSessionSnapshot) => void): Unsubscribe;
}

/**
 * A port to `ur native-host`, shaped as chrome.runtime.Port from connectNative: the remote sidecar's channel to the
 * desktop's `ur daemon`, which relays status and events alone.
 */
export interface SidecarNativeHostPort {
  postMessage(message: unknown): void;
  disconnect(): void;
  onMessage: { addListener(listener: (message: unknown) => void): void };
  onDisconnect: { addListener(listener: () => void): void };
}

export interface SidecarRemoteOptions {
  port: SidecarNativeHostPort;
  settings?: SidecarSettings;
}

/**
 * The alarms-only extension's sidecar (sidecar §18.5's js row, §18.4): the desktop daemon's state and events, read
 * through `ur native-host`, which relays no call a person must confirm.
 */
export interface Sidecar {
  getState(): string;
  getStateReason(): string;
  getSidecarId(): string | null;
  addEventListener(callback: (event: SidecarEvent) => void): Unsubscribe;
  /** Refused: the daemon unlocks its own keychain. */
  unlock(passphrase: string, callback: (result: SidecarResult) => void): void;
  /** Refused: the daemon takes no app wake token. */
  setPushToken(platform: string, token: string, callback: (result: SidecarResult) => void): void;
  getApprovals(): SidecarApprovals;
  close(): void;
}

/**
 * The extension decides nothing and names and revokes no device: getPending lists nothing, decide and nameDevice answer
 * APPROVAL_NOT_ELIGIBLE, and previewRevokeDevice and revokeDevice answer REVOKE_NOT_CAPABLE (D-SDK-30).
 */
export interface SidecarApprovals {
  getPending(): unknown[];
  addPendingListener(callback: (pending: unknown[]) => void): Unsubscribe;
  decide(approvalId: string, decision: string, callback: (result: SidecarResult) => void): void;
  /** null: unknown, never none. */
  getDevices(): SidecarDevice[] | null;
  nameDevice(sidecarId: string, name: string, callback: (result: SidecarResult) => void): void;
  previewRevokeDevice(sidecarId: string, reason: string, lostAtMillis: number, sinceN: number, callback: (plan: SidecarRevokePlan) => void): void;
  revokeDevice(planId: string, revokeKeys: SidecarRevokeItem[], callback: (result: SidecarResult) => void): void;
}

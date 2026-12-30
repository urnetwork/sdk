//go:build !sidecar_page

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/glog"
)

// a network space is a set of server and app configurations
// sequence of setting up a device:
// 1. network space creates api
// 2. api creates device
// use `UpdateNetworkSpace` to create a new network space

func NormalEnvName(envName string) string {
	switch envName {
	case "":
		return "main"
	default:
		return strings.ToLower(envName)
	}
}

type NetExtender struct {
	Ip     string `json:"ip"`
	Secret string `json:"secret"`
}

type ExportNetworkSpace struct {
	Key    *NetworkSpaceKey    `json:"key,omitempty"`
	Values *NetworkSpaceValues `json:"values,omitempty"`
}

type NetworkSpaceKey struct {
	HostName string `json:"host_name,omitempty"`
	EnvName  string `json:"env_name,omitempty"`
}

func NewNetworkSpaceKey(hostName string, envName string) *NetworkSpaceKey {
	return &NetworkSpaceKey{
		HostName: hostName,
		EnvName:  NormalEnvName(envName),
	}
}

type NetworkSpaceValues struct {
	EnvSecret                string `json:"env_secret,omitempty"`
	Bundled                  bool   `json:"bundled,omitempty"`
	NetExposeServerIps       bool   `json:"net_expose_server_ips,omitempty"`
	NetExposeServerHostNames bool   `json:"net_expose_server_host_names,omitempty"`
	LinkHostName             string `json:"link_host_name,omitempty"`
	MigrationHostName        string `json:"migration_host_name,omitempty"`
	Store                    string `json:"store,omitempty"`
	Wallet                   string `json:"wallet,omitempty"`
	SsoGoogle                bool   `json:"sso_google,omitempty"`

	// Optional absolute service endpoints. When empty, URLs are derived from HostName/EnvName
	// via ServiceUrl, matching main-branch behavior:
	//   api:     https://api.<host>
	//   connect: wss://connect.<host>
	// no trailing slash: api.go builds paths as fmt.Sprintf("%s/path", apiUrl).
	//
	// When set, these overrides are used exactly as provided — the caller is
	// responsible for any EnvSecret query parameter. ServiceUrl's automatic
	// EnvSecret appending does not apply to explicit overrides.
	ApiUrl      string `json:"api_url,omitempty"`
	PlatformUrl string `json:"platform_url,omitempty"`

	// AltUrl overrides where the alt carriers send their packets (EXTENDER.md
	// L3). Empty derives it from the platform url by the label rule, which is
	// what every deployed space uses; only the host and an explicit port are
	// ever read, since a client presents the api or connect name as sni and
	// never an alt name.
	AltUrl string `json:"alt_url,omitempty"`

	// UR protocol chain overrides (vault, coordinator, operator id, rpc)
	SnChain *SnChainSettings `json:"sn_chain,omitempty"`

	// custom extender
	// this overrides any auto discovered extenders
	NetExtender *NetExtender `json:"net_extender,omitempty"`

	// Extender network overrides (EXTENDER.md F1). Empty derives each from
	// HostName/EnvName exactly as ServiceUrl does:
	//   extender dns: extender.<host>
	//   gossip:       wss://gossip.<host>
	// ExtenderRootPublicKeys is the trust anchor before first contact (B4);
	// empty takes the bundled table for the host, and a hello answer replaces
	// whatever is in force.
	ExtenderDnsName        string   `json:"extender_dns_name,omitempty"`
	GossipUrl              string   `json:"gossip_url,omitempty"`
	ExtenderRootPublicKeys []string `json:"extender_root_public_keys,omitempty"`
	// ExtenderHosts are manual bootstrap addresses (K6): hostnames or ip
	// literals, each resolved over DoH at start and re-resolved every 6 hours,
	// never removed by policy. They supplement discovery rather than replacing
	// it -- they union with the dns bootstrap and with everything the feed and
	// the mesh deliver -- which is what separates them from the legacy
	// `NetExtender`, whose single address overrides everything.
	ExtenderHosts []string `json:"extender_hosts,omitempty"`
	// ExtenderSeedMirrors are the https mirrors of the space's authenticated
	// seed bundle (extender_seed_mirrors.go; connect EXTENDER-UPDATE2.md
	// §2.3), each a url and optionally the address that reaches it without
	// dns. Empty takes the bundled table for the host the extender network is
	// keyed by, which is empty until the operator's mirrors exist. A mirror
	// only distributes the signed bundle; it is never a trust anchor. Applied
	// in place, and kept by "Reset extenders": it is a setting, not something
	// the space learned.
	ExtenderSeedMirrors []ExtenderSeedMirrorValue `json:"extender_seed_mirrors,omitempty"`
	// ExtenderResetId is the latest reset of this space's extender state
	// (EXTENDER.md E7), a ULID. `ResetExtenders` sets it with the extender
	// values above cleared, and every process that holds the space resets its
	// directory when the values bring a reset it has not applied yet -- a newer
	// id than its own storage last applied -- so a reset made in the app reaches
	// the tunnel process that imports the space at its next start, whether or
	// not that process could be told at once. Empty is a space never reset.
	ExtenderResetId string `json:"extender_reset_id,omitempty"`
	// ExtenderGatedPreference turns on the gated-preferred extender selection
	// and the gated release fetch together (connect/EXTENDER-UPDATE2.md §1.1):
	// the cohort control, off by default and applied in place
	// (extender_release_space.go). A hosted space never turns it on.
	ExtenderGatedPreference bool `json:"extender_gated_preference,omitempty"`

	// A VLESS server the client strategy also dials through (vless_settings.go).
	// Nil, off or invalid is a space without VLESS. Applied in place like the
	// extender values.
	Vless *VlessSettings `json:"vless,omitempty"`

	// Bootstrap DoH servers for the space's own names (control_doh.go):
	// `https://<ip literal>/<path>` urls of each family, tried ahead of the
	// default DoH servers by the internal DoH resolution and the extender
	// bootstrap. Empty is the defaults alone. Applied in place like the
	// extender values.
	ControlDohUrlsIpv4 []string `json:"control_doh_urls_ipv4,omitempty"`
	ControlDohUrlsIpv6 []string `json:"control_doh_urls_ipv6,omitempty"`

	// The ingress country (control_doh.go): the country the user says they
	// connect from (the "Connection region"), which picks the ingress dns of
	// the space's own names from the per-country recommendations. Empty is
	// undisclosed, the default ingress dns. Local only, never sent to the
	// platform; the egress (tunnel) dns never reads it. Applied in place like
	// the bootstrap DoH servers.
	IngressCountryCode string `json:"ingress_country_code,omitempty"`

	// The network credential is kept for the session only (§18.7's network
	// credential paragraph, D-SDK-11; local_state_seal.go): the space's
	// .auth_state drops its by_jwt once a device client exists, the Api keeps
	// the network credential in memory and renews it there, and after a
	// restart a call that administers the network or the account fails with
	// ErrNetworkCredentialRequired before it is sent, which is the app's cue
	// to sign in again for it. A client token alone keeps the person signed
	// in. False, the default, keeps today's file, so mobile apps and shipped
	// desktops change nothing until a release turns it on; a release that does
	// also mints its device clients AuthNetworkClientArgs.AdminRefused. Read
	// when the space is built.
	SessionOnlyNetworkCredential bool `json:"session_only_network_credential,omitempty"`
}

// The configured manual hosts of a space, trimmed and without the blanks a ui
// text field leaves behind (K6). There is no derived default: empty is a space
// that bootstraps from dns and the network alone.
func ExtenderHosts(values *NetworkSpaceValues) []string {
	extenderHosts := []string{}
	for _, extenderHost := range values.ExtenderHosts {
		if extenderHost = strings.TrimSpace(extenderHost); extenderHost != "" {
			extenderHosts = append(extenderHosts, extenderHost)
		}
	}
	return extenderHosts
}

// The space host a service name is derived under: the migration host while one
// is configured, else the key host. Every derived name follows it, so a
// migration moves the whole namespace at once.
func spaceHostName(key *NetworkSpaceKey, values *NetworkSpaceValues) string {
	if values.MigrationHostName != "" {
		return values.MigrationHostName
	}
	return key.HostName
}

// The host name of one service under a space, with the env prefix rule: a
// non-main env prefixes the service label rather than the host.
func ServiceHostName(key *NetworkSpaceKey, values *NetworkSpaceValues, service string) string {
	hostName := spaceHostName(key, values)
	switch key.EnvName {
	case "main", "":
		return fmt.Sprintf("%s.%s", service, hostName)
	default:
		return fmt.Sprintf("%s-%s.%s", key.EnvName, service, hostName)
	}
}

func ServiceUrl(key *NetworkSpaceKey, values *NetworkSpaceValues, scheme string, service string) string {
	serviceHostName := ServiceHostName(key, values, service)

	serviceUrl := fmt.Sprintf("%s://%s", scheme, serviceHostName)
	if values.EnvSecret != "" {
		serviceUrl = fmt.Sprintf("%s/%s", serviceUrl, values.EnvSecret)
	}

	return serviceUrl
}

// The alt url of one space (EXTENDER.md L3): the configured override, else the
// label rule applied to the platform url (`connect.x` gives `alt.x`). "" when
// there is no `connect` label to replace -- an ip literal, a single label --
// which leaves every alt carrier on the platform host, the behavior of a space
// with no alt deployment.
func spaceAltUrl(values *NetworkSpaceValues, platformUrl string) string {
	if altUrl := strings.TrimSpace(values.AltUrl); altUrl != "" {
		return strings.TrimRight(altUrl, "/")
	}
	return connect.AltUrlFromPlatformUrl(platformUrl)
}

// networkSpaceDohDomains returns every service namespace owned by a network
// space. During a hostname migration both namespaces remain protected because
// persisted URLs and in-flight clients can legitimately use either one.
func networkSpaceDohDomains(key *NetworkSpaceKey, values *NetworkSpaceValues) []string {
	domains := make([]string, 0, 2)
	if hostName := strings.TrimSpace(key.HostName); hostName != "" {
		domains = append(domains, hostName)
	}
	if migrationHostName := strings.TrimSpace(values.MigrationHostName); migrationHostName != "" {
		domains = append(domains, migrationHostName)
	}
	return domains
}

func ConnectLinkUrl(key *NetworkSpaceKey, values *NetworkSpaceValues, target string) string {
	return fmt.Sprintf("%s://%s/c?%s", "https", connectLinkHostName(key, values), target)
}

// The host of the links that open the apps.
func connectLinkHostName(key *NetworkSpaceKey, values *NetworkSpaceValues) string {
	if values.LinkHostName != "" {
		return values.LinkHostName
	}
	return key.HostName
}

type NetworkSpace struct {
	ctx       context.Context
	cancel    context.CancelFunc
	closeOnce sync.Once

	key         NetworkSpaceKey
	values      NetworkSpaceValues
	storagePath string

	apiUrl      string
	platformUrl string
	// where the alt carriers dial (L3), derived from the platform url unless
	// the values override it. Empty keeps every carrier on the platform host.
	altUrl string

	clientStrategy *connect.ClientStrategy
	// clientStrategySettings is what clientStrategy was built from. The
	// provider's family-pinned transports seed their egress strategies from
	// it (connect.NewEgressClientStrategy), so a pinned dial carries the same
	// tls, resolver, logging and proxy configuration as the shared strategy
	// minus the extenders and VLESS servers. A strategy derived from it takes
	// the DoH settings in force instead of the ones here, which a bootstrap
	// DoH change replaces (see derivedClientStrategySettings).
	clientStrategySettings *connect.ClientStrategySettings
	// The strategies that dial as this space does and take its changes
	// (network_space_strategy.go).
	strategyFollowers spaceStrategyFollowers
	asyncLocalState   *AsyncLocalState
	api               *Api
	// the space's dial logger, carried so the manager's one-time control ip
	// family restore lands on the same log as the dials it governs
	log connect.Logger
	// The space a cloud host shares among its hosted devices
	// (NewPlatformNetworkSpace). It refuses every endpoint a user names, which
	// a cloud host must never dial: the VLESS server, the custom extender, the
	// manual extender hosts and imports, the other extender settings, and the
	// bootstrap DoH servers. Its strategy is built refusing them
	// (`DisableVless`, `DisableManualExtenders`, `DisableCustomDohServers`),
	// and their setters save nothing (`hostedIncompatibleGuarded`). Set at
	// construction.
	hostedIncompatible bool

	// The extender directory of this space (EXTENDER.md E1, F1). Nil for a
	// url-only space, which names its endpoints outright and has nothing to
	// discover, and for a space on an extender host, whose strategy reads the
	// host's.
	extenderDirectory *connect.ExtenderDirectory
	// The space whose extender stack this one reads and runs none of its own
	// (NewNetworkSpaceWithUrlsOnExtenderHost), nil for every other space. Set
	// at construction.
	extenderHost *NetworkSpace
	// The dial side of the peer-to-peer webrtc extender carrier (EXTENDER.md
	// S8): the client the device signals its dials through, which opens the
	// directory's webrtc gate while one is set. Nil without a directory, and
	// for a hosted space, whose devices dial no webrtc extender.
	extenderWebRtcDial *connect.WebRtcExtenderDialSignaling
	// The refresh loop that fills the directory (E3). Nil for a space whose
	// host is not a real dns name, which has nothing to resolve or sample.
	extenderNetworkClient *connect.ExtenderNetworkClient
	// The gated release of this space (extender_release_space.go): its fetch,
	// none for a space with no directory and for a hosted one, the ways the
	// fetch regains control reach after the cached open records
	// (extender_control_reach.go), and the account monitor. Ready from
	// construction on.
	extenderRelease extenderReleaseSpace
	// the sender of the camouflage report (extender_camouflage_report.go)
	extenderCamouflageReport extenderCamouflageReportSpace
	// stateLock guards the node, which the provider extender role replaces
	// while the space is running (G2), the extender identity seed of a space
	// that keeps no local state, the extender network client, which a settings
	// change restarts in place (K6), the attestor installed on that client,
	// and the extender, VLESS and bootstrap DoH fields of `values`, which a
	// settings change rewrites. Every other field of `values` is written once
	// at construction.
	stateLock sync.Mutex
	closed    bool
	// Counts the writes of `values`, so a save that computed new values from a
	// copy sees that another save wrote in between (applyInPlaceValues).
	// Guarded by stateLock.
	valuesRevision uint64
	// The post quantum setting of each device of the space, by the device,
	// which the space's key exchange policy follows (key_exchange.go,
	// setDevicePostQuantumEncryption). Guarded by stateLock.
	devicePostQuantumEncryptions map[any]bool
	// The latest extender reset this space has applied (E7), which a values
	// `ExtenderResetId` is compared with: what its storage recorded at
	// construction, empty without one, and every reset applied since.
	appliedExtenderResetId string
	// Orders the restarts of the extender network (restartExtenderNetwork): a
	// settings change and a reset each stop the client and the node and start
	// new ones, and two interleaved would leave a client nobody closes. Taken
	// before the state lock, never inside it.
	extenderRestartLock sync.Mutex
	// The attesting provider of every device that provides in this space, in
	// the order installed, each with the reporter its probes go to
	// (connect/DESIGNNOTES4.md §1, GEOMAP §2.5). Empty while no device in the
	// space provides: a provider installs its pair when its provide mode
	// leaves none and clears it when the mode returns to none or it closes.
	// Every provider attests its own pings (B5): on the space's network client
	// the first attests in the probe pass and every other through the
	// client's paced runner. The space keeps the pairs rather than leaving
	// them on the client alone, because a settings change replaces the client
	// in place (K6) and the replacement must attest exactly as the one it
	// replaced, no more and no less. A space on an extender host keeps them
	// too and attests them where its own path is measured
	// (extenderProbeAttestationPath).
	extenderProbeAttestors []*spaceExtenderProbeAttestor
	// The runner of a space on an extender host whose dial path is not the
	// host's (extenderProbeAttestationPath): it attests the providers of this
	// space over the host's directory through this space's own strategy. Nil
	// until one of them installs, and for every other space.
	extenderProbeAttestation *connect.ExtenderProbeAttestation
	// The extender identity of a space with no local state (B1): the seed an
	// embedder supplied through the device's key material, else one generated
	// at first use. A space with local state keeps `.extender_key` instead,
	// which always wins, and leaves this empty.
	extenderKeySeed []byte
	// The network the provider extender role last ran for (EXTENDER.md C2c),
	// zero before one has. A space with local state presents the key it made
	// for that network when it made one (`.extender_network_keys`), and
	// `.extender_key` otherwise.
	extenderKeyNetworkId connect.Id
	// The file the extender measurement key is kept in for a space with no
	// local state (lag.dev/PLAN.md C4), as an embedder supplied it through the
	// device's key material. Empty for a space with local state, which keeps
	// the key beside `.extender_key`, and for one whose embedder named none,
	// which then serves no measurement name.
	extenderMeasurementKeyFile string
	// The gossip node of the member role (D1, D5). Nil in the feed role, on
	// the js build, and for a space with nothing to join. The provider
	// extender role swaps it for a listening extender node and back (G2).
	extenderNode *spaceExtenderNode
	// closed and replaced whenever the node is swapped, so the status watch
	// re-subscribes to the node it now has
	extenderNodeMonitor           *connect.Monitor
	extenderStatusChangeListeners *connect.CallbackList[ExtenderStatusChangeListener]
	// the calls of extenderStatusChanged that no status handed over answers yet;
	// the one that found none is building
	extenderStatusChangeCount atomic.Int64
	// called after the ingress dns -- the connection region or the bootstrap
	// DoH servers -- changed in place (applyControlDohValues). A DeviceRemote
	// bound to the space hands the change to its device, whose process runs
	// its own copy of the space (device_remote_ingress_dns.go)
	ingressDnsChangeCallbacks *connect.CallbackList[ingressDnsChangeCallback]
	// counts the ingress dns changes, so a callback can tell the newest
	// snapshot from a stale one. Guarded by stateLock
	ingressDnsRevision uint64
	// The seed bootstrap (extender_seed.go), set once at construction under
	// stateLock. Nil for a space that runs none: no directory, or the space a
	// cloud host shares among its hosted devices.
	extenderSeed *spaceExtenderSeed
	// The manager that owns this space, nil for one built directly (a url-only
	// or headless space). It is the only way an extender settings change made
	// from inside the space -- the settings screen and a share import (K6, K7)
	// -- reaches the persisted value set, and it is a back reference only: the
	// space never closes the manager.
	networkSpaceManager *NetworkSpaceManager
	// The start gate of the space's sign-ins (connect_start_gate.go), made
	// with the first ask for it. The extension build has none.
	connectStartGate networkSpaceConnectStartGate
}

// Called by the manager on the space it just built, before the space is
// published, so a settings change from a view controller is persisted.
func (self *NetworkSpace) setNetworkSpaceManager(networkSpaceManager *NetworkSpaceManager) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.networkSpaceManager = networkSpaceManager
}

func (self *NetworkSpace) getNetworkSpaceManager() *NetworkSpaceManager {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.networkSpaceManager
}

// Reports whether a setter of an endpoint a user names must be skipped, which
// the space a cloud host shares among its hosted devices does
// (`hostedIncompatible`). It logs the skip for visibility, as the device's own
// guard does.
func (self *NetworkSpace) hostedIncompatibleGuarded(name string) bool {
	if self.hostedIncompatible {
		self.logger().Infof("[ns]hosted incompatible: %s ignored\n", name)
		return true
	}
	return false
}

// updateInPlaceValues is the one write path for the values a running space
// takes in place: the extender settings (K6, K7), the VLESS server and the
// bootstrap DoH servers. It runs the change through the owning manager, which
// persists the whole value set and routes it back here in place, so the space
// -- and every device and view controller bound to it -- survives the save. A
// space with no manager applies the change to itself; there is nothing to
// persist it to.
//
// Saves can overlap: each writes only what it changes, over what the others
// wrote (applyInPlaceValues). `apply` may run more than once for that.
//
// Returns whether anything changed.
func (self *NetworkSpace) updateInPlaceValues(apply func(values *NetworkSpaceValues)) bool {
	for {
		// A change that resolves to nothing stops here, before the manager
		// (which would keep the space for it too), so it writes and reports
		// nothing.
		previousValues, valuesRevision := self.valuesCopyAndRevision()
		values := previousValues
		apply(&values)
		if !inPlaceValuesChanged(&self.key, &previousValues, &values) {
			return false
		}
		if networkSpaceManager := self.getNetworkSpaceManager(); networkSpaceManager != nil {
			// `apply` runs again there, against the manager's own copy of the
			// values, which is what makes the persisted document and this
			// space agree. Every caller passes a plain setter, so running it
			// twice is the same change twice.
			key := self.key
			return networkSpaceManager.updateNetworkSpace(&key, apply) != nil
		}
		if self.applyInPlaceValues(&values, valuesRevision) {
			return true
		}
	}
}

// Writes the values a running space takes in place, all in one step, and then
// puts each part that changed in force. `values` were made from the space's
// values at `valuesRevision`. When another save wrote the space's values since,
// nothing is written and the answer is false: the caller makes its change
// again, over what that save wrote.
//
// What puts a part in force can take long -- replaced DoH servers join the
// lookups in flight on the old ones -- so it runs after the write with no lock
// held. A save made meanwhile does not wait for it and is not written over
// after it. The DoH servers go first, so an extender network client the
// extender values restart bootstraps over them.
func (self *NetworkSpace) applyInPlaceValues(values *NetworkSpaceValues, valuesRevision uint64) bool {
	putInForces, written := func() ([]func(), bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.valuesRevision != valuesRevision {
			return nil, false
		}
		return []func(){
			self.writeControlDohValuesWithLock(values),
			self.writeVlessValuesWithLock(values),
			self.writeExtenderValuesWithLock(values),
			self.writeExtenderGatedPreferenceWithLock(values),
		}, true
	}()
	for _, putInForce := range putInForces {
		if putInForce != nil {
			putInForce()
		}
	}
	return written
}

// Calls `set` with the space's values, and again while a save beside this one
// changed them, by `changed`, during the call. Of two overlapping saves the
// one that set last therefore set the values the space holds, without waiting
// for the other.
func (self *NetworkSpace) setValuesInForce(
	set func(values *NetworkSpaceValues),
	changed func(previous *NetworkSpaceValues, next *NetworkSpaceValues) bool,
) {
	values := self.valuesCopy()
	for {
		set(&values)
		nextValues := self.valuesCopy()
		if !changed(&values, &nextValues) {
			return
		}
		values = nextValues
	}
}

// Replaces the space's bootstrap DoH servers and the client strategy's DoH
// settings in place: the internal DoH cache is swapped and the extender
// bootstrap queries the new servers from its next pass. Returns whether the
// servers changed.
//
// The ingress dns callbacks run after the swap, outside the space's lock, with
// the snapshot and revision taken with the change: a DeviceRemote bound to the
// space hands the new values to its device (device_remote_ingress_dns.go).
func (self *NetworkSpace) applyControlDohValues(values *NetworkSpaceValues) bool {
	putInForce := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.writeControlDohValuesWithLock(values)
	}()
	if putInForce == nil {
		return false
	}
	putInForce()
	return true
}

// Writes the bootstrap DoH servers of `values`. Returns what puts them in
// force, to call with no lock held, or nil when they are the same.
func (self *NetworkSpace) writeControlDohValuesWithLock(values *NetworkSpaceValues) func() {
	if !controlDohValuesChanged(&self.values, values) {
		return nil
	}
	self.values.ControlDohUrlsIpv4 = slices.Clone(values.ControlDohUrlsIpv4)
	self.values.ControlDohUrlsIpv6 = slices.Clone(values.ControlDohUrlsIpv6)
	self.values.IngressCountryCode = values.IngressCountryCode
	self.valuesRevision += 1
	self.ingressDnsRevision += 1
	if self.closed {
		return func() {}
	}
	ingressDns := newDeviceRemoteIngressDns(&self.values)
	ingressDnsRevision := self.ingressDnsRevision
	return func() {
		self.setValuesInForce(self.setInternalDohSettings, controlDohValuesChanged)
		self.ingressDnsChanged(ingressDns, ingressDnsRevision)
	}
}

// Writes the VLESS settings of `values`. Returns what replaces the VLESS dialer
// of the client strategy and of each that follows it (network_space_strategy.go),
// to call with no lock held, or nil when they are the same.
func (self *NetworkSpace) writeVlessValuesWithLock(values *NetworkSpaceValues) func() {
	if !vlessValuesChanged(&self.values, values) {
		return nil
	}
	self.values.Vless = values.Vless.copy()
	self.valuesRevision += 1
	if self.closed {
		return func() {}
	}
	return func() {
		self.setValuesInForce(func(values *NetworkSpaceValues) {
			self.setVlessConfigs(spaceVlessConfigs(values.Vless))
		}, vlessValuesChanged)
	}
}

// The node this space runs right now, nil when it runs none (D5, G2).
func (self *NetworkSpace) getExtenderNode() *spaceExtenderNode {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.extenderNode
}

// The refresh loop this space runs right now, nil when it runs none (E3). A
// settings change replaces it (K6), so every reader takes it under the lock
// rather than holding the field.
func (self *NetworkSpace) getExtenderNetworkClient() *connect.ExtenderNetworkClient {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.extenderNetworkClient
}

// One attesting provider of a space and where its pings are reported.
type spaceExtenderProbeAttestor struct {
	attestor *connect.ExtenderProbeAttestor
	reporter *connect.ExtenderPingReporter
}

// Where the providers of a space have their probes attested, which is always
// on the dial path of the space itself, since a ping is the claim of the
// provider whose path it measured (GEOMAP §2.5):
//   - a space that runs its own stack attests them on its network client;
//   - a space on an extender host whose dial path is the host's -- the same
//     proxy, or both direct, through the same dialer -- hands them to the
//     host's space, whose network client then attests them beside its own;
//   - a space on an extender host with a path of its own, such as each slot
//     of the sn miner behind its own proxy (connect#227), attests them through
//     a runner of its own (connect.ExtenderProbeAttestation), over the host's
//     directory and its own strategy, so each probe takes the provider's own
//     path. It never rides the host's path, which measures somewhere else.
type spaceExtenderProbeAttestationPath int

const (
	spaceExtenderProbeAttestationOwnClient spaceExtenderProbeAttestationPath = iota
	spaceExtenderProbeAttestationHost
	spaceExtenderProbeAttestationOwnRunner
)

// Where this space's providers attest (spaceExtenderProbeAttestationPath).
// Fixed at construction, since both the host and the strategy settings are.
func (self *NetworkSpace) extenderProbeAttestationPath() spaceExtenderProbeAttestationPath {
	switch {
	case self.extenderHost == nil:
		return spaceExtenderProbeAttestationOwnClient
	case spaceDialPathsMatch(self.clientStrategySettings, self.extenderHost.clientStrategySettings):
		return spaceExtenderProbeAttestationHost
	default:
		return spaceExtenderProbeAttestationOwnRunner
	}
}

// Whether two strategies dial along one path: the same socks proxy -- network,
// address and credentials, since a proxy may pick its exit by the user it
// is given -- or none for both, through the same dialer settings.
func spaceDialPathsMatch(a *connect.ClientStrategySettings, b *connect.ClientStrategySettings) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.DialContextSettings != b.DialContextSettings {
		return false
	}
	aProxy, bProxy := a.ProxySettings, b.ProxySettings
	if aProxy == nil || bProxy == nil {
		return aProxy == nil && bProxy == nil
	}
	if aProxy.Network != bProxy.Network || aProxy.Address != bProxy.Address {
		return false
	}
	if aProxy.Auth == nil || bProxy.Auth == nil {
		return aProxy.Auth == nil && bProxy.Auth == nil
	}
	return aProxy.Auth.User == bProxy.Auth.User && aProxy.Auth.Password == bProxy.Auth.Password
}

// Installs one attesting provider, and the reporter its probes go to, beside
// any already installed: every provider of the space attests (B5), where its
// own path is measured (extenderProbeAttestationPath). On a space that runs its
// own stack the pair goes onto the refresh loop this space runs now and onto
// every replacement a settings change builds (K6), a space with no loop yet
// keeping it for its first. Only a providing device calls this, when its
// provide mode leaves none: a device that does not provide never identifies
// itself to an extender. The client is written under the space lock, which
// orders an install, a clear and a replacement, so none of them can land
// between another's read and its write.
func (self *NetworkSpace) setExtenderProbeAttestor(
	attestor *connect.ExtenderProbeAttestor,
	reporter *connect.ExtenderPingReporter,
) {
	if attestor == nil {
		return
	}
	path := self.extenderProbeAttestationPath()
	probeAttestation := func() *connect.ExtenderProbeAttestation {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closed {
			return nil
		}
		installed := false
		for _, probeAttestor := range self.extenderProbeAttestors {
			if probeAttestor.attestor == attestor {
				probeAttestor.reporter = reporter
				installed = true
			}
		}
		if !installed {
			self.extenderProbeAttestors = append(self.extenderProbeAttestors, &spaceExtenderProbeAttestor{
				attestor: attestor,
				reporter: reporter,
			})
		}
		switch path {
		case spaceExtenderProbeAttestationOwnClient:
			if self.extenderNetworkClient != nil {
				self.extenderNetworkClient.AddProbeAttestor(attestor, reporter)
			}
		case spaceExtenderProbeAttestationOwnRunner:
			if self.extenderProbeAttestation == nil {
				self.extenderProbeAttestation = self.newExtenderProbeAttestationWithLock()
			}
			return self.extenderProbeAttestation
		}
		return nil
	}()
	switch path {
	case spaceExtenderProbeAttestationHost:
		// the host's space keeps the pair, so its replacements attest it too
		self.extenderHost.setExtenderProbeAttestor(attestor, reporter)
	case spaceExtenderProbeAttestationOwnRunner:
		if probeAttestation != nil {
			probeAttestation.Add(attestor, reporter)
		}
	}
}

// The runner of a space on an extender host with a dial path of its own: the
// host's directory, which it only reads, this space's own strategy, and the
// window and pacing this space's network client would have. Nil where this
// space would run no network client -- the switch is off, or it has no
// extender dns name -- since the runner probes extenders as the client does.
func (self *NetworkSpace) newExtenderProbeAttestationWithLock() *connect.ExtenderProbeAttestation {
	values := self.values
	if extenderNetworkClientDisabled.Load() || !extenderNetworkClientRuns(&self.key, &values) {
		return nil
	}
	settings := connect.ExtenderProbeAttestationSettingsFor(spaceExtenderNetworkClientSettings(
		&self.key,
		&values,
		ExtenderRoleFeed,
		self.apiUrl,
		self.log,
	))
	return connect.NewExtenderProbeAttestation(
		self.ctx,
		self.extenderHost.extenderDirectory,
		self.clientStrategy.ConnectSettings(),
		settings,
	)
}

// Clears the attestor a provider installed, when its provide mode returns to
// none or it closes, and only that one: of two devices that share a space,
// the one that stops must not stop the other attesting.
func (self *NetworkSpace) clearExtenderProbeAttestor(attestor *connect.ExtenderProbeAttestor) {
	if attestor == nil {
		return
	}
	path := self.extenderProbeAttestationPath()
	probeAttestation := func() *connect.ExtenderProbeAttestation {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		installed := slices.ContainsFunc(self.extenderProbeAttestors, func(probeAttestor *spaceExtenderProbeAttestor) bool {
			return probeAttestor.attestor == attestor
		})
		if !installed {
			return nil
		}
		self.extenderProbeAttestors = slices.DeleteFunc(slices.Clone(self.extenderProbeAttestors), func(probeAttestor *spaceExtenderProbeAttestor) bool {
			return probeAttestor.attestor == attestor
		})
		if path == spaceExtenderProbeAttestationOwnClient && self.extenderNetworkClient != nil {
			self.extenderNetworkClient.RemoveProbeAttestor(attestor)
		}
		return self.extenderProbeAttestation
	}()
	switch path {
	case spaceExtenderProbeAttestationHost:
		self.extenderHost.clearExtenderProbeAttestor(attestor)
	case spaceExtenderProbeAttestationOwnRunner:
		if probeAttestation != nil {
			probeAttestation.Remove(attestor)
		}
	}
}

// The attesting providers this space keeps, in the order installed.
func (self *NetworkSpace) extenderProbeAttestorsValue() []*spaceExtenderProbeAttestor {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.extenderProbeAttestors)
}

// A copy of this space's values. The extender fields are replaced in place by
// a settings change (K6), so anything that reads them -- and anything that
// exports or persists the whole value -- takes the copy rather than the field.
// The slices are only ever replaced whole, never written through, so sharing
// their backing arrays with the copy is safe.
func (self *NetworkSpace) valuesCopy() NetworkSpaceValues {
	values, _ := self.valuesCopyAndRevision()
	return values
}

// Ends the saves of this space for the one that replaces it, built from the
// values at `valuesRevision`: a save made from this space's values from now on
// is made again on the replacement (applyInPlaceValues). Returns false when a
// save wrote the values since `valuesRevision`, which the replacement would
// lose.
func (self *NetworkSpace) endValues(valuesRevision uint64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.valuesRevision != valuesRevision {
		return false
	}
	self.valuesRevision += 1
	return true
}

// The copy with the revision it was taken at, which a save made from it is
// written against (applyInPlaceValues).
func (self *NetworkSpace) valuesCopyAndRevision() (NetworkSpaceValues, uint64) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.values, self.valuesRevision
}

// The extender identity key seed of this space (B1), created on first use.
// The member node and the provider extender role must present the same
// identity -- the mesh peer id is derived from it and the operator signs
// records for it -- so both take it from here.
//
// A space with local state keeps the identity in `.extender_key` and that
// always wins, but for a network it made a key of its own for (C2c,
// extender_network_key.go): while the provider extender role runs for that
// network, the space presents that key. A space without keeps it in memory,
// seeded by whatever an embedder supplied through the device's key material,
// so a headless host that saves the seed back keeps one identity across
// restarts. A space on an extender host has none.
func (self *NetworkSpace) getOrCreateExtenderKeySeed() ([]byte, error) {
	if self.extenderHost != nil {
		// it runs no node and no extender role, so it has no identity to
		// present, and making one would only hand an embedder a key to keep
		return nil, nil
	}
	if self.asyncLocalState != nil {
		localState := self.asyncLocalState.GetLocalState()
		if networkId := self.currentExtenderKeyNetworkId(); networkId != (connect.Id{}) {
			if seed, _, ok := localState.getExtenderNetworkKeySeed(networkId); ok {
				return seed, nil
			}
		}
		return localState.GetOrCreateExtenderKeySeed()
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if 0 < len(self.extenderKeySeed) {
		return bytes.Clone(self.extenderKeySeed), nil
	}
	extenderKeySeed, err := connect.NewExtenderKeySeed()
	if err != nil {
		return nil, err
	}
	self.extenderKeySeed = extenderKeySeed
	return bytes.Clone(extenderKeySeed), nil
}

// The extender identity key seed, nil when there is none to be had. An install
// that cannot keep an identity still joins the mesh, with an ephemeral one.
func (self *NetworkSpace) extenderIdentityKeySeed() []byte {
	extenderKeySeed, err := self.getOrCreateExtenderKeySeed()
	if err != nil {
		self.logger().Infof("[extender]identity key err = %s\n", err)
		return nil
	}
	return extenderKeySeed
}

// Installs the extender identity an embedder supplied through the device's key
// material (G2, B1). A space that keeps local state has its own `.extender_key`
// and ignores this, so an embedder never overwrites a persisted identity, and
// a space on an extender host, which presents no identity, ignores it too.
//
// A member node the space built before this arrives is rebuilt on the new
// identity, so the space never runs two identities at once.
func (self *NetworkSpace) setExtenderKeySeed(extenderKeySeed []byte) {
	if self.asyncLocalState != nil || self.extenderHost != nil || len(extenderKeySeed) == 0 {
		return
	}
	changed := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if bytes.Equal(self.extenderKeySeed, extenderKeySeed) {
			return false
		}
		self.extenderKeySeed = bytes.Clone(extenderKeySeed)
		return true
	}()
	if changed {
		self.rebuildExtenderMemberNode()
	}
}

// Installs the file an embedder keeps the extender measurement key in (C4). A
// space that keeps local state keeps the key beside its own `.extender_key`
// and ignores this, as a space on an extender host, which runs no role, does.
// A role already running keeps the key it started with until it restarts, as
// it does its identity.
func (self *NetworkSpace) setExtenderMeasurementKeyFile(extenderMeasurementKeyFile string) {
	if self.asyncLocalState != nil || self.extenderHost != nil || extenderMeasurementKeyFile == "" {
		return
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.extenderMeasurementKeyFile = extenderMeasurementKeyFile
}

// The file an embedder supplied for the extender measurement key of a space
// with no local state (C4), "" for none.
func (self *NetworkSpace) suppliedExtenderMeasurementKeyFile() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.extenderMeasurementKeyFile
}

// The file the provider extender role saves its activations in, which the role
// of the next process continues from (connect net_extender_activate_slot.go), ""
// for none. It is kept beside the measurement key: beside `.extender_key` for a
// space with local state, else beside the measurement key file the embedder
// supplied (setExtenderMeasurementKeyFile), which is in the directory the
// embedder keeps the extender's identity in. A space with neither keeps no
// identity across restarts, so it has no activations to continue from either.
func (self *NetworkSpace) extenderActivationsFile() string {
	if self.extenderHost != nil {
		return ""
	}
	if self.asyncLocalState != nil {
		return filepath.Join(self.asyncLocalState.GetLocalState().localStorageDir, extenderActivationsFileName)
	}
	if measurementKeyFile := self.suppliedExtenderMeasurementKeyFile(); measurementKeyFile != "" {
		return filepath.Join(filepath.Dir(measurementKeyFile), extenderActivationsFileName)
	}
	return ""
}

// The space's logger, which a url-only space may have been built without.
func (self *NetworkSpace) logger() connect.Logger {
	if self.log != nil {
		return self.log
	}
	return connect.DefaultLogger()
}

// newNetworkSpaceConnectSettings answers the connect settings of a space built
// from its key and values. Production takes the connect defaults. The sdk test
// binary answers settings that resolve in the process (TestMain): its spaces
// are keyed by test hosts, whose names must reach neither the system resolver
// nor, through the strategy's protected-domain DoH, a public DoH server.
var newNetworkSpaceConnectSettings = connect.DefaultConnectSettings

func newNetworkSpace(
	ctx context.Context,
	key NetworkSpaceKey,
	values NetworkSpaceValues,
	storagePath string,
) *NetworkSpace {
	return newNetworkSpaceWithConnectSettings(ctx, key, values, storagePath, newNetworkSpaceConnectSettings(), false)
}

// Builds a space from its key and values. A hosted-incompatible space is the
// one a cloud host shares among its hosted devices, which refuses VLESS (see
// `NetworkSpace.hostedIncompatible`).
func newNetworkSpaceWithConnectSettings(
	ctx context.Context,
	key NetworkSpaceKey,
	values NetworkSpaceValues,
	storagePath string,
	connectSettings *connect.ConnectSettings,
	hostedIncompatible bool,
) *NetworkSpace {
	return newNetworkSpaceWithConnectSettingsAndApiAlt(ctx, key, values, storagePath, connectSettings, hostedIncompatible, true, nil)
}

// Applies the owning manager's immutable api-alt policy before the strategy
// constructs any dialer. Platform carriers and ordinary dns keep their settings.
// The space's .auth_state follows its values' credential rules, sealed by
// localStateSealer when the manager has one (local_state_seal.go).
func newNetworkSpaceWithConnectSettingsAndApiAlt(
	ctx context.Context,
	key NetworkSpaceKey,
	values NetworkSpaceValues,
	storagePath string,
	connectSettings *connect.ConnectSettings,
	hostedIncompatible bool,
	apiAltEnabled bool,
	localStateSealer LocalStateSealer,
) *NetworkSpace {
	cancelCtx, cancel := context.WithCancel(ctx)

	// Prefer explicit overrides when set; otherwise derive from HostName/EnvName.
	// no trailing slash: api.go builds paths as fmt.Sprintf("%s/path", apiUrl),
	// so a trailing slash here would double up to "//path" and 404 every request.
	apiUrl := strings.TrimRight(values.ApiUrl, "/")
	if apiUrl == "" {
		apiUrl = ServiceUrl(&key, &values, "https", "api")
	}
	platformUrl := strings.TrimRight(values.PlatformUrl, "/")
	if platformUrl == "" {
		platformUrl = ServiceUrl(&key, &values, "wss", "connect")
	}
	altUrl := spaceAltUrl(&values, platformUrl)

	clientStrategySettings := connect.DefaultClientStrategySettings()
	clientStrategySettings.ConnectSettings = *connectSettings
	// the network space logger rides `ConnectSettings.Log`. this silences the
	// shared client strategy, which a per-device `DisableLogging` cannot reach.
	clientStrategySettings.Log = connectSettings.Log
	clientStrategySettings.ExposeServerIps = values.NetExposeServerIps
	clientStrategySettings.ExposeServerHostNames = values.NetExposeServerHostNames
	clientStrategySettings.InternalDohDomains = networkSpaceDohDomains(&key, &values)
	// the space's own api, whose authenticated Date corrects the clock a
	// camouflaged extender hello seals with (EXTENDER-UPDATE2 §3.2)
	clientStrategySettings.PlatformApiHosts = connect.PlatformApiHostNames(
		apiUrl,
		familyServiceUrl(apiUrl, 4),
		familyServiceUrl(apiUrl, 6),
	)
	// the api's alt h3 and alt whodis dialers (L4); empty leaves the strategy
	// with its tcp and extender dialers alone
	if apiAltEnabled {
		clientStrategySettings.AltUrl = altUrl
	} else {
		clientStrategySettings.AltUrl = ""
	}
	// a space that hosts cloud devices names no endpoint of a user's and
	// dials none: it keeps the built-in DoH servers and the extenders a signed
	// record verifies
	if hostedIncompatible {
		values.Vless = nil
		values.NetExtender = nil
		values.ExtenderDnsName = ""
		values.GossipUrl = ""
		values.ExtenderRootPublicKeys = nil
		values.ExtenderHosts = nil
		values.ControlDohUrlsIpv4 = nil
		values.ControlDohUrlsIpv6 = nil
		clientStrategySettings.DisableVless = true
		clientStrategySettings.DisableManualExtenders = true
		clientStrategySettings.DisableCustomDohServers = true
	}
	// the VLESS server, when the space names one that is on and valid
	clientStrategySettings.VlessConfigs = spaceVlessConfigs(values.Vless)
	// the bootstrap DoH servers ahead of the defaults, when the space names any
	clientStrategySettings.DohSettings = spaceControlDohSettings(&values)

	var asyncLocalState *AsyncLocalState
	if storagePath != "" {
		asyncLocalState = newAsyncLocalState(storagePath, newLocalAuthSettings(values.SessionOnlyNetworkCredential, localStateSealer))
	}

	// the directory is built before the strategy so the strategy's extender
	// dialers come from it (E2)
	extenderDirectory := newSpaceExtenderDirectory(cancelCtx, &key, &values, asyncLocalState, clientStrategySettings.Log)
	clientStrategySettings.ExtenderDirectory = extenderDirectory
	// the webrtc carrier's dial side is on the strategy's settings before the
	// strategy copies them (S8); a hosted space dials no webrtc extender
	var extenderWebRtcDial *connect.WebRtcExtenderDialSignaling
	if !hostedIncompatible {
		extenderWebRtcDial = newSpaceExtenderWebRtcDial(
			cancelCtx,
			extenderDirectory,
			&clientStrategySettings.ConnectSettings,
			clientStrategySettings.Log,
		)
	}

	// the space's ECH state, which the strategy's dials to the edge's names
	// read and the edge's responses update (ech.go)
	clientStrategySettings.EchConfigStore = newSpaceEchConfigStore(
		cancelCtx,
		&key,
		&values,
		apiUrl,
		platformUrl,
		asyncLocalState,
		clientStrategySettings.Log,
	)
	// the dials to the platform's own names use a post-quantum key exchange
	// (key_exchange.go), with no fallback to a plain one while post quantum
	// is on: the default's setting until a device of the space has one
	clientStrategySettings.KeyExchangePolicy = newSpaceKeyExchangePolicy(&key, &values, apiUrl, platformUrl)
	clientStrategySettings.KeyExchangePolicy.SetPostQuantumRequired(spaceDefaultPostQuantumEncryption(hostedIncompatible))
	// a PQ-on app checks that they end at a server key the pinned post-quantum
	// roots certified (platform_auth.go), as post quantum is on for the space:
	// the default's setting until a device of the space has one
	clientStrategySettings.PlatformAuthPolicy = newSpacePlatformAuthPolicy(&key, &values, apiUrl, platformUrl, clientStrategySettings.Log)
	clientStrategySettings.PlatformAuthPolicy.SetPostQuantum(spaceDefaultPostQuantumEncryption(hostedIncompatible))

	clientStrategy := connect.NewClientStrategy(cancelCtx, clientStrategySettings)

	if values.NetExtender != nil {
		extenderIpSecrets := map[netip.Addr]string{}
		if ip, err := netip.ParseAddr(values.NetExtender.Ip); err == nil {
			extenderIpSecrets[ip] = values.NetExtender.Secret
		}
		clientStrategy.SetCustomExtenders(extenderIpSecrets)
	}

	api := newApi(cancelCtx, clientStrategy, apiUrl)
	api.linkHostName = connectLinkHostName(&key, &values)
	// the EnvSecret is in the derived service urls' paths, and an explicit url
	// carries its secret where its caller put it: no masked log carries either
	registerLogSecretLiteralsOfUrls(values.EnvSecret, apiUrl, platformUrl, altUrl)

	networkSpace := &NetworkSpace{
		ctx:    cancelCtx,
		cancel: cancel,

		key:         key,
		values:      values,
		storagePath: storagePath,

		apiUrl:      apiUrl,
		platformUrl: platformUrl,
		altUrl:      altUrl,

		clientStrategy:                clientStrategy,
		clientStrategySettings:        clientStrategySettings,
		hostedIncompatible:            hostedIncompatible,
		asyncLocalState:               asyncLocalState,
		api:                           api,
		log:                           clientStrategySettings.ConnectSettings.Log,
		extenderDirectory:             extenderDirectory,
		extenderWebRtcDial:            extenderWebRtcDial,
		extenderNodeMonitor:           connect.NewMonitor(),
		extenderStatusChangeListeners: connect.NewCallbackList[ExtenderStatusChangeListener](),
		ingressDnsChangeCallbacks:     connect.NewCallbackList[ingressDnsChangeCallback](),
	}
	// a reset the values bring that this storage has not applied -- one made
	// in the app, for the space a tunnel process imports -- is applied before
	// the network client and the node read the directory, and before any dial
	// draws from it (E7)
	networkSpace.applyStoredExtenderReset()
	// the role decides what fills the directory: the feed role holds the
	// subscribe stream, the member role runs the node instead (D5)
	role := extenderRole(extenderGossipMode(asyncLocalState))
	networkSpace.extenderNetworkClient = newSpaceExtenderNetworkClient(
		cancelCtx,
		&key,
		&values,
		role,
		clientStrategy,
		extenderDirectory,
		apiUrl,
		clientStrategySettings.Log,
	)
	networkSpace.extenderNode = newSpaceExtenderNode(
		cancelCtx,
		&key,
		&values,
		role,
		extenderDirectory,
		networkSpace.extenderNetworkClient,
		networkSpace.extenderIdentityKeySeed,
		clientStrategySettings,
		clientStrategySettings.Log,
	)
	networkSpace.startExtenderStatusWatch()
	networkSpace.startExtenderRelease()
	networkSpace.startExtenderCamouflageReport()
	networkSpace.startExtenderSeed()
	// the account's sign-in requirement this storage kept from before a
	// restart, reported from the space's start, device or not
	if asyncLocalState != nil {
		api.adoptStoredAccountSignInRequired(asyncLocalState.localState)
		// a seedphrase sign-up whose answer was lost resumes after a restart
		// (api_sign_up_resume.go)
		api.setSignUpStore(asyncLocalState.localState)
		// the other-plan notice the user closed stays closed after a restart
		// (local_state_other_plan.go)
		api.setClosedOtherPlanNoticeStore(asyncLocalState.localState)
		// a payment under way is found again after a restart
		// (local_state_kept_purchases.go)
		api.setKeptPurchaseStore(asyncLocalState.localState.keptPurchases())
	}
	// the account's always use extenders setting is in force on the space's
	// strategy from its start, for the app's own api calls as much as for a
	// device's, and follows the account's writes and sign-out
	networkSpace.followAlwaysUseExtenders()
	return networkSpace
}

// The dial side of the peer-to-peer webrtc extender carrier for a space
// (EXTENDER.md S8): a carrier on connectSettings, which the space's strategy
// is built from, whose resolver signals each dial through the client the
// device sets (setExtenderWebRtcDialClient) to the rendezvous id the
// extender's verified record carries. The signaling opens the directory's
// webrtc gate only while that client is connected, so the carrier is a second path of
// a device with an exchange connection and never its first contact. Nil
// without a directory.
func newSpaceExtenderWebRtcDial(
	ctx context.Context,
	directory *connect.ExtenderDirectory,
	connectSettings *connect.ConnectSettings,
	log connect.Logger,
) *connect.WebRtcExtenderDialSignaling {
	if directory == nil {
		return nil
	}
	signaling := connect.NewWebRtcExtenderDialSignaling(directory)
	connectSettings.WebRtcExtenderCarrier = connect.NewWebRtcExtenderCarrier(
		ctx,
		newSpaceExtenderWebRtcDialSettings(log, mobileRuntime()),
		signaling.Resolve,
	)
	return signaling
}

// The peer connection settings of a space's webrtc extender dials
// (EXTENDER.md S8): the carrier's defaults (connect.
// DefaultWebRtcExtenderSettings) under the space's log, and on a phone the
// mobile policy's bound on their SCTP buffers
// (applyMobileExtenderWebRtcDialSettingsForPlatform).
func newSpaceExtenderWebRtcDialSettings(log connect.Logger, mobile bool) *connect.WebRtcSettings {
	webRtcSettings := connect.DefaultWebRtcExtenderSettings()
	webRtcSettings.Log = log
	applyMobileExtenderWebRtcDialSettingsForPlatform(webRtcSettings, mobile)
	return webRtcSettings
}

// Sets the client this device's webrtc extender dials signal through: its
// provider client, whose exchange connection reaches the extenders' clients
// (EXTENDER.md S8). A space without the dial side ignores it.
func (self *NetworkSpace) setExtenderWebRtcDialClient(manager *connect.WebRtcManager, clientId connect.Id) {
	if self == nil || self.extenderWebRtcDial == nil {
		return
	}
	self.extenderWebRtcDial.SetClient(manager, clientId)
}

// Forgets the client a closing device signaled its webrtc extender dials
// through, unless another device has set its own since.
func (self *NetworkSpace) clearExtenderWebRtcDialClient(manager *connect.WebRtcManager) {
	if self == nil || self.extenderWebRtcDial == nil {
		return
	}
	self.extenderWebRtcDial.ClearClient(manager)
}

// testingExtenderDirectoryBuilt, when set, is called each time a space builds
// the extender directory its stack is rooted at, so a test counts the stacks
// its constructions built. Production never sets it.
var testingExtenderDirectoryBuilt atomic.Pointer[func()]

// The space's extender directory (E1, F1). It persists under the space's own
// storage; without storage it runs in memory, which is what a headless or
// ephemeral host gets.
func newSpaceExtenderDirectory(
	ctx context.Context,
	key *NetworkSpaceKey,
	values *NetworkSpaceValues,
	asyncLocalState *AsyncLocalState,
	log connect.Logger,
) *connect.ExtenderDirectory {
	settings := connect.DefaultExtenderDirectorySettings()
	settings.Log = log
	settings.NetworkHosts = extenderNetworkHosts(key, values)
	// the Id and the ColorHex of the status's rows (GetExtenderStatus)
	settings.PublicKeyText = base58Encode
	settings.IpColorHex = GetExtenderColorHex
	if asyncLocalState != nil {
		settings.Store = newLocalStateExtenderStore(asyncLocalState.GetLocalState())
	}
	directory := connect.NewExtenderDirectory(ctx, settings)
	if rootKeySet := spaceExtenderRootKeySet(key, values); rootKeySet != nil {
		directory.SetRootKeys(rootKeySet)
	}
	if hook := testingExtenderDirectoryBuilt.Load(); hook != nil {
		(*hook)()
	}
	return directory
}

// The trust anchor one space's values resolve to (B4): the configured keys,
// else the bundled table's for the host. Nil when they resolve to no key -- a
// host the table does not name, or keys that do not parse -- which is not an
// anchor: installed, it would refuse every record until the first hello.
func spaceExtenderRootKeySet(key *NetworkSpaceKey, values *NetworkSpaceValues) *connect.ExtenderRootKeySet {
	rootPublicKeyHexes := ExtenderRootPublicKeys(key, values)
	if len(rootPublicKeyHexes) == 0 {
		return nil
	}
	rootKeySet, err := connect.NewExtenderRootKeySetFromHex(rootPublicKeyHexes...)
	if err != nil || rootKeySet.Len() == 0 {
		return nil
	}
	return rootKeySet
}

// extenderNetworkClientDisabled is the process-wide switch for the extender
// network client, on (false) by default. Production never changes it; the sdk
// test binary turns the client off in TestMain so a unit test that constructs
// a production-host space does not resolve or dial anything, and the extender
// tests that need a client turn it back on for their own space.
var extenderNetworkClientDisabled atomic.Bool

// SetExtenderNetworkClientEnabled turns the extender network client on or off
// for every network space built after the call, process-wide, and returns the
// previous setting. It is on by default, and ordinary applications never call
// it. A test host turns it off before it builds a space: a space whose network
// is keyed by a dotted host (or whose api url names one) otherwise starts the
// client, which resolves the space's extender dns name over the public DoH
// servers and the system resolver and reaches the operator's hello and hint.
// Restore the previous value on teardown. Spaces already built are unaffected.
func SetExtenderNetworkClientEnabled(enabled bool) bool {
	return !extenderNetworkClientDisabled.Swap(!enabled)
}

// extenderNetworkClientConfigure, when set, adjusts a space's network client
// settings before the client is built. Production never sets it; the extender
// tests install an in-process resolver and hello through it, so a test that
// needs a live client never resolves or dials anything.
var extenderNetworkClientConfigure func(settings *connect.ExtenderNetworkClientSettings)

// The space's extender network client (E3), or nil when there is nothing for
// it to do. It runs only for a space whose extender dns name is a real dns
// name: a derived name under a single-label host such as `test` or `custom`
// resolves to nothing, and a client there would be a failure loop on every
// launch.
func newSpaceExtenderNetworkClient(
	ctx context.Context,
	key *NetworkSpaceKey,
	values *NetworkSpaceValues,
	role string,
	clientStrategy *connect.ClientStrategy,
	directory *connect.ExtenderDirectory,
	apiUrl string,
	log connect.Logger,
) *connect.ExtenderNetworkClient {
	if extenderNetworkClientDisabled.Load() || !extenderNetworkClientRuns(key, values) {
		return nil
	}
	return connect.NewExtenderNetworkClient(
		ctx,
		clientStrategy,
		directory,
		spaceExtenderNetworkClientSettings(key, values, role, apiUrl, log),
	)
}

// The settings of one space's network client (E3, D5).
func spaceExtenderNetworkClientSettings(
	key *NetworkSpaceKey,
	values *NetworkSpaceValues,
	role string,
	apiUrl string,
	log connect.Logger,
) *connect.ExtenderNetworkClientSettings {
	settings := connect.DefaultExtenderNetworkClientSettings()
	settings.Log = log
	settings.ExtenderDnsName = ExtenderDnsName(key, values)
	settings.ApiUrl = apiUrl
	// every app takes the one-shot sample at start; only the feed role keeps
	// the subscribe stream open, because the member role hears the same
	// records from the mesh instead (D5)
	settings.Subscribe = role == ExtenderRoleFeed
	settings.ManualHosts = ExtenderHosts(values)
	if extenderNetworkClientConfigure != nil {
		extenderNetworkClientConfigure(settings)
	}
	return settings
}

// Reports whether a space has an extender dns name worth resolving (F1): both
// the derived name and the host its network is keyed by must be real dns
// names.
func extenderNetworkClientRuns(key *NetworkSpaceKey, values *NetworkSpaceValues) bool {
	return isDottedHostName(ExtenderDnsName(key, values)) &&
		extenderNetworkHostName(key, values) != ""
}

// writeExtenderValuesWithLock replaces this space's extender values in place
// and returns what restarts what they configure (K6), to call with no lock
// held, or nil when nothing changed: the directory's trust anchor, the legacy
// custom extender, the refresh loop and the gossip node. Everything else the
// space owns -- its api, its client strategy, its local state and the
// directory itself -- keeps running, so a device bound to this space and the
// view controller that saved from it are still valid afterwards. That is the
// whole reason the extender settings are applied here rather than by rebuilding
// the space the way every other value change is.
//
// Values that bring a reset this space has not applied (E7) reset the
// directory in the same restart, between the old client and node stopping and
// the new ones starting; the other values are taken as they come, since a host
// added after the reset belongs to the space after it.
//
// The mirrors of the seed bundle are extender values too, but nothing is
// built from them: a change of the mirrors alone restarts nothing, and the
// seed bootstrap fetches from the new ones at its next pass.
//
// Values outside the extender set are ignored: only a rebuilt space may change
// those.
func (self *NetworkSpace) writeExtenderValuesWithLock(values *NetworkSpaceValues) func() {
	if !extenderValuesChanged(&self.key, &self.values, values) {
		return nil
	}
	restart := extenderNetworkValuesChanged(&self.key, &self.values, values)
	mirrorsChanged := extenderSeedMirrorValuesChanged(&self.key, &self.values, values)
	self.values.NetExtender = values.NetExtender
	self.values.ExtenderDnsName = values.ExtenderDnsName
	self.values.GossipUrl = values.GossipUrl
	self.values.ExtenderRootPublicKeys = slices.Clone(values.ExtenderRootPublicKeys)
	self.values.ExtenderHosts = slices.Clone(values.ExtenderHosts)
	self.values.ExtenderSeedMirrors = slices.Clone(values.ExtenderSeedMirrors)
	self.values.ExtenderResetId = values.ExtenderResetId
	self.valuesRevision += 1
	resetId := ""
	if extenderResetIdNewer(values.ExtenderResetId, self.appliedExtenderResetId) {
		// claimed here, in the scope that read it, so of two applies of
		// one reset only one resets
		resetId = values.ExtenderResetId
		self.appliedExtenderResetId = resetId
		// a claimed reset is applied by the restart, or not at all
		restart = true
	}
	if self.closed {
		return func() {}
	}
	return func() {
		if restart {
			self.restartExtenderNetwork(resetId)
		}
		if mirrorsChanged {
			self.extenderSeedMirrorsChanged()
		}
	}
}

// Applies the extender values in force to everything they configure (K6):
// the directory's trust anchor, the legacy custom extender, the refresh loop
// and the gossip node. One restart runs at a time (extenderRestartLock).
//
// A `resetId` resets the directory (E7). The node and the client are stopped
// and joined first, so nothing they learned lands after the reset; the
// directory is reset to the anchor the values resolve to -- the bundled
// table's once the user's keys are cleared, or none, which waits for the first
// hello -- and the reset is recorded beside it, after the directory's own
// write, so a process that ends in between resets again rather than not at
// all. The custom extenders are set after the reset, which drops every
// extender dialer drawn from the old directory. The new client reads hello
// and bootstraps as on a first run, and the node comes back in the role it
// was in.
func (self *NetworkSpace) restartExtenderNetwork(resetId string) {
	self.extenderRestartLock.Lock()
	defer self.extenderRestartLock.Unlock()

	current := self.valuesCopy()
	rootKeySet := spaceExtenderRootKeySet(&self.key, &current)
	// Outside a reset the anchor is replaced only by a set that resolves to a
	// key. An empty or unparseable one is not an anchor: installing it would
	// refuse every record until the next hello, so what is in force is left
	// alone.
	if resetId == "" && self.extenderDirectory != nil && rootKeySet != nil {
		self.extenderDirectory.SetRootKeys(rootKeySet)
		// a seed floor whose bundle the new anchor no longer verifies was set
		// by authority the space no longer grants, and is dropped now
		self.revalidateExtenderSeed()
	}
	// the node watches the client for the operator address, so it is rebuilt
	// on the replacement rather than left watching a closed one; for a reset
	// it stops first, since it writes the directory too
	restartNode := self.rebuildExtenderNode
	if resetId != "" {
		restartNode = self.stopExtenderNode()
	}

	if self.extenderDirectory != nil {
		previousNetworkClient := func() *connect.ExtenderNetworkClient {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			previousNetworkClient := self.extenderNetworkClient
			self.extenderNetworkClient = nil
			return previousNetworkClient
		}()
		if previousNetworkClient != nil {
			previousNetworkClient.Close()
		}
		if resetId != "" {
			// the seed bootstrap applies to the directory and writes the seed
			// store, so it is held between passes until both are reset, as
			// the client and the node are stopped first: nothing a pass read
			// before the reset lands after it
			resumeExtenderSeed := self.suspendExtenderSeed()
			self.extenderDirectory.Reset(rootKeySet)
			self.resetExtenderSeed()
			resumeExtenderSeed()
		}
	}
	if resetId != "" && self.asyncLocalState != nil {
		if err := self.asyncLocalState.GetLocalState().setExtenderResetId(resetId); err != nil {
			self.logger().Infof("[extender]reset id err = %s\n", err)
		}
	}

	// the legacy single extender overrides discovery outright, so a cleared
	// one has to clear the strategy rather than leave the last address in force
	extenderIpSecrets := map[netip.Addr]string{}
	if current.NetExtender != nil {
		if ip, err := netip.ParseAddr(current.NetExtender.Ip); err == nil {
			extenderIpSecrets[ip] = current.NetExtender.Secret
		}
	}
	self.setCustomExtenders(extenderIpSecrets)

	if self.extenderDirectory != nil {
		role := extenderRole(extenderGossipMode(self.asyncLocalState))
		networkClient := newSpaceExtenderNetworkClient(
			self.ctx,
			&self.key,
			&current,
			role,
			self.clientStrategy,
			self.extenderDirectory,
			self.apiUrl,
			self.logger(),
		)
		installed := func() bool {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.closed {
				return false
			}
			self.extenderNetworkClient = networkClient
			// the replacement attests exactly as the client it replaced did,
			// every provider in the same order, in the same scope, so a
			// provider's close cannot land in between
			if networkClient != nil {
				for _, probeAttestor := range self.extenderProbeAttestors {
					networkClient.AddProbeAttestor(probeAttestor.attestor, probeAttestor.reporter)
				}
			}
			return true
		}()
		if !installed && networkClient != nil {
			networkClient.Close()
		}
	}
	restartNode()
	// the status watch waits on this monitor for the node swap; the client
	// swap is the same kind of edge and the js build rebuilds no node at all,
	// so it is published here too
	self.extenderNodeMonitor.NotifyAll()
	self.extenderStatusChanged()
}

// Reports whether two value sets differ in any extender value a running space
// takes in place: what the extender network is built from
// (extenderNetworkValuesChanged), or the mirrors of its seed bundle, which the
// seed bootstrap reads at its next pass and which restart nothing.
func extenderValuesChanged(
	key *NetworkSpaceKey,
	previous *NetworkSpaceValues,
	next *NetworkSpaceValues,
) bool {
	return extenderNetworkValuesChanged(key, previous, next) ||
		extenderSeedMirrorValuesChanged(key, previous, next)
}

// Reports whether two value sets differ in anything the extender network is
// built from (K6): the dns name, the gossip url, the root keys, the manual
// hosts, the legacy custom extender and the latest reset (E7). The comparison
// is of the EFFECTIVE values, so an edit that only adds whitespace, or that
// spells out the derived default a blank field already means, restarts
// nothing.
func extenderNetworkValuesChanged(
	key *NetworkSpaceKey,
	previous *NetworkSpaceValues,
	next *NetworkSpaceValues,
) bool {
	switch {
	case ExtenderDnsName(key, previous) != ExtenderDnsName(key, next):
		return true
	case GossipUrl(key, previous) != GossipUrl(key, next):
		return true
	case !slices.Equal(ExtenderRootPublicKeys(key, previous), ExtenderRootPublicKeys(key, next)):
		return true
	case !slices.Equal(ExtenderHosts(previous), ExtenderHosts(next)):
		return true
	case previous.ExtenderResetId != next.ExtenderResetId:
		return true
	}
	return !netExtenderEqual(previous.NetExtender, next.NetExtender)
}

func netExtenderEqual(previous *NetExtender, next *NetExtender) bool {
	if previous == nil || next == nil {
		return previous == next
	}
	return *previous == *next
}

// The host one space's extender network is keyed by (B2, F1): the space host
// when it is a real dns name, else the network host under the configured api
// url, which is what a url-only space has in place of a host name. It names
// the gossip topic, gates which records the directory accepts, and selects the
// bundled root keys. Empty when neither is a real dns name -- a `test` or
// `custom` space with no url, or a url that names an ip literal -- and the
// space then runs no extender network at all.
func extenderNetworkHostName(key *NetworkSpaceKey, values *NetworkSpaceValues) string {
	hostName := spaceHostName(key, values)
	if !isDottedHostName(hostName) {
		hostName = ""
		if apiHostName, err := connect.ExtenderApiHostName(values.ApiUrl); err == nil {
			hostName = connect.ExtenderNetworkHostName(apiHostName)
		}
	}
	if !isDottedHostName(hostName) {
		return ""
	}
	return hostName
}

// The hosts whose records one space's directory accepts (B2): its own
// namespaces, plus the host its extender network is keyed by, which is the
// derived one for a url-only space and already among them otherwise.
func extenderNetworkHosts(key *NetworkSpaceKey, values *NetworkSpaceValues) []string {
	networkHosts := networkSpaceDohDomains(key, values)
	networkHostName := extenderNetworkHostName(key, values)
	if networkHostName != "" && !slices.Contains(networkHosts, networkHostName) {
		networkHosts = append(networkHosts, networkHostName)
	}
	return networkHosts
}

// Reports whether a name is a dns name with at least two labels, which is what
// separates a real space host from the single-label `test` and `custom` hosts
// the tests and the url-only spaces use.
func isDottedHostName(hostName string) bool {
	hostName = strings.TrimSuffix(strings.TrimSpace(hostName), ".")
	if hostName == "" || net.ParseIP(hostName) != nil {
		return false
	}
	labels := strings.Split(hostName, ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels {
		if label == "" {
			return false
		}
		for _, c := range label {
			switch {
			case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9', c == '-', c == '_':
			default:
				return false
			}
		}
	}
	return true
}

// The space a cloud host (server/proxy) shares among its hosted devices. It
// refuses every endpoint a user names, which a cloud host must never dial:
// the space never dials a VLESS server, a custom or manual extender or a
// bootstrap DoH server of a user's, and the setters of those settings save
// nothing (`NetworkSpace.hostedIncompatible`). Each hosted device's own
// strategy refuses them too (newHostedClientStrategy).
//
//gomobile:noexport
func NewPlatformNetworkSpace(
	ctx context.Context,
	env string,
	host string,
	connectSettings *connect.ConnectSettings,
) *NetworkSpace {
	key := NetworkSpaceKey{
		EnvName:  env,
		HostName: host,
	}
	values := NetworkSpaceValues{
		NetExposeServerIps:       true,
		NetExposeServerHostNames: true,
	}
	return newNetworkSpaceWithConnectSettings(ctx, key, values, "", connectSettings, true)
}

// newHostedClientStrategy gives one hosted DeviceLocal its own control-plane
// dial pacing, internal DoH cache and concurrency slots. Its parent context
// is the NetworkSpace, not the device's data-plane context: the device cancels
// data flow before generated clients finish their final contract retirement.
// DeviceLocal explicitly closes this private strategy after those joins. It
// reuses only immutable settings and the shared read-only extender directory.
//
// The strategy refuses every endpoint a user names, whatever path it arrives
// by, because each is dialed from the host and a cloud host must never dial a
// server a user names: VLESS servers (`DisableVless`), extenders configured by
// hand (`DisableManualExtenders`: the configured and custom extenders, and the
// manual addresses of the directory that no signed record verifies) and DoH
// servers other than the built-in ones (`DisableCustomDohServers`). None of
// the space's settings of these reach a hosted device, and nothing can add
// one to it later. What it keeps is built in: the default DoH servers, and the
// extenders the shared directory learned that a signed record verifies.
func (self *NetworkSpace) newHostedClientStrategy(dnsMemoryTarget *connect.MemoryTarget) *connect.ClientStrategy {
	settings := *self.derivedClientStrategySettings()
	settings.VlessConfigs = nil
	settings.DisableVless = true
	settings.ExtenderConfigs = nil
	settings.DisableManualExtenders = true
	// the built-in DoH servers, never the space's bootstrap ones, on a fresh
	// value that takes the device's own memory target
	dohSettings := spaceControlDohSettings(&NetworkSpaceValues{})
	dohSettings.MemoryTarget = dnsMemoryTarget
	settings.DohSettings = dohSettings
	settings.DisableCustomDohServers = true
	return connect.NewClientStrategy(self.ctx, &settings)
}

// The settings a strategy derived from the space's is built from: a hosted
// device's private strategy and a provider's egress ones. They are what the
// space's strategy was built from, with the DoH settings that strategy has in
// force now, which a bootstrap DoH change replaces in place.
func (self *NetworkSpace) derivedClientStrategySettings() *connect.ClientStrategySettings {
	settings := *self.clientStrategySettings
	settings.DohSettings = self.clientStrategy.DohSettings()
	return &settings
}

// The space's egress when it is a proxy, such as a proxy slot of the sn miner
// (connect#227): the proxy, and the dial seam the space was built with beside
// it, nil when it has none. Nil, nil for a space whose egress is this host,
// which is every app's. Everything a device in a proxied space sends leaves
// through the proxy (owner 2026-11-18, "route through the proxy"): its
// platform transports, its exit's tcp, and udp only through the seam's packet
// endpoint; it opens no p2p stream and never runs the provider extender role.
// A nil space has no proxy.
func (self *NetworkSpace) egressProxy() (*connect.ProxySettings, *connect.DialContextSettings) {
	if self == nil || self.clientStrategySettings == nil || self.clientStrategySettings.ProxySettings == nil {
		return nil, nil
	}
	return self.clientStrategySettings.ProxySettings, self.clientStrategySettings.DialContextSettings
}

// Testing_NewNetworkSpaceWithUrls builds a NetworkSpace that targets explicit
// api and platform urls instead of deriving them from a host/env via ServiceUrl.
// This lets integration tests point the SDK at local servers, e.g.
// apiUrl="https://127.0.0.1:8083" and platformUrl="wss://127.0.0.1:8080".
//
// Only the "normal" dialer is enabled (no resilient tls fragmentation/reorder)
// to keep the loopback tls handshake deterministic. Pair this with a
// connectSettings whose TlsConfig has InsecureSkipVerify=true so the SDK accepts
// the local self-signed certificates (every dialer honors ConnectSettings.TlsConfig).
//
//gomobile:noexport
func Testing_NewNetworkSpaceWithUrls(
	ctx context.Context,
	apiUrl string,
	platformUrl string,
	connectSettings *connect.ConnectSettings,
) *NetworkSpace {
	clientStrategySettings := connect.DefaultClientStrategySettings()
	clientStrategySettings.ConnectSettings = *connectSettings
	clientStrategySettings.Log = connectSettings.Log
	clientStrategySettings.ExposeServerIps = true
	clientStrategySettings.ExposeServerHostNames = true
	// only the direct tls dialer; the resilient dialers fragment/reorder the tls
	// ClientHello, which is unnecessary (and an extra failure mode) on loopback
	clientStrategySettings.EnableNormal = true
	clientStrategySettings.EnableResilient = false

	return NewNetworkSpaceWithUrls(ctx, apiUrl, platformUrl, clientStrategySettings)
}

// NewNetworkSpaceWithUrls creates a production, storage-less NetworkSpace for
// explicit API/connect URLs and a full client-strategy configuration. It is
// the server/headless counterpart to NewPlatformNetworkSpace: callers can
// retain proxy, TLS, resolver, timeout, and logging settings while using SDK
// DeviceLocal and the API-owned JWT refresh lifecycle.
//
//gomobile:noexport
func NewNetworkSpaceWithUrls(
	ctx context.Context,
	apiUrl string,
	platformUrl string,
	clientStrategySettings *connect.ClientStrategySettings,
) *NetworkSpace {
	return newNetworkSpaceWithUrls(ctx, apiUrl, platformUrl, clientStrategySettings, nil)
}

// NewNetworkSpaceWithUrlsOnExtenderHost builds a url-only space as
// NewNetworkSpaceWithUrls does, except that it runs no extender stack of its
// own and reads the one `extenderHost` runs (connect/EXTENDER.md E1-E3, D1).
// It builds no directory, network client, gossip node, release fetch,
// camouflage or block report, seed bootstrap or webrtc dial side. Its strategy
// draws its extenders from the host's directory and only reads it (connect
// `ClientStrategySettings.ExtenderDirectoryReadOnly`): the outcomes of its own
// dials stay with it, since they are evidence of its own path, which may be a
// proxy the host does not dial through. A device in the space presents no
// extender identity, and the provider extender role does not run there: those
// are the host's. Its providers attest their own probes on their own path
// (extenderProbeAttestationPath): on the host's network client when the two
// spaces dial alike, else through a paced runner of this space over the
// host's directory.
//
// For a process that runs many providers on one host, each through its own
// proxy, such as the sn miner's slots, so the process runs one extender stack
// instead of one per provider (connect#227). The host is a space of this
// process built by NewNetworkSpaceWithUrls for the same network, and it must
// outlive every space built on it. With no host, a closed one, or one that
// runs no stack of its own for this space's network, the space runs its own
// stack, as NewNetworkSpaceWithUrls builds it.
//
//gomobile:noexport
func NewNetworkSpaceWithUrlsOnExtenderHost(
	ctx context.Context,
	apiUrl string,
	platformUrl string,
	clientStrategySettings *connect.ClientStrategySettings,
	extenderHost *NetworkSpace,
) *NetworkSpace {
	return newNetworkSpaceWithUrls(ctx, apiUrl, platformUrl, clientStrategySettings, extenderHost)
}

// The space whose extender stack a space built on this one reads, for the
// extender network `networkHost`: this space, or the host it reads itself,
// when that one runs its own stack for that network and is open. Nil
// otherwise, and for a nil space.
func (self *NetworkSpace) extenderStackHost(networkHost string) *NetworkSpace {
	if self == nil {
		return nil
	}
	host := self
	if self.extenderHost != nil {
		host = self.extenderHost
	}
	if host.extenderDirectory == nil || host.hostedIncompatible {
		return nil
	}
	values := host.valuesCopy()
	if extenderNetworkHostName(&host.key, &values) != networkHost {
		return nil
	}
	host.stateLock.Lock()
	defer host.stateLock.Unlock()
	if host.closed {
		return nil
	}
	return host
}

// What the extender directory this space reads holds, counted by the directory
// itself (connect ExtenderDirectory.HeldByteCount): the space's own, or its
// extender host's. The directory is the space's, which exists before any
// device and can be shared by several, so no device's ledger is charged for
// it; each open device on the space reports it (DeviceLocal.MemoryUsed), as it
// does the process's pools. Zero without a directory; a closed one counts
// little but itself. It takes no lock.
func (self *NetworkSpace) extenderDirectoryByteCount() int64 {
	if self == nil {
		return 0
	}
	if self.extenderHost != nil {
		return self.extenderHost.extenderDirectoryByteCount()
	}
	if self.extenderDirectory == nil {
		return 0
	}
	return self.extenderDirectory.HeldByteCount()
}

// Whether this space reads another space's extender stack and runs none of
// its own (NewNetworkSpaceWithUrlsOnExtenderHost).
func (self *NetworkSpace) readsExtenderHost() bool {
	return self != nil && self.extenderHost != nil
}

// The url-only space of NewNetworkSpaceWithUrls, on the extender stack of
// `extenderHost` when that one can host it (extenderStackHost).
func newNetworkSpaceWithUrls(
	ctx context.Context,
	apiUrl string,
	platformUrl string,
	clientStrategySettings *connect.ClientStrategySettings,
	extenderHost *NetworkSpace,
) *NetworkSpace {
	cancelCtx, cancel := context.WithCancel(ctx)
	if clientStrategySettings == nil {
		clientStrategySettings = connect.DefaultClientStrategySettings()
	}

	key := NetworkSpaceKey{
		HostName: "custom",
		EnvName:  "custom",
	}
	values := NetworkSpaceValues{
		ApiUrl:                   strings.TrimRight(apiUrl, "/"),
		PlatformUrl:              strings.TrimRight(platformUrl, "/"),
		NetExposeServerIps:       clientStrategySettings.ExposeServerIps,
		NetExposeServerHostNames: clientStrategySettings.ExposeServerHostNames,
	}
	log := clientStrategySettings.Log
	if log == nil {
		log = connect.DefaultLogger()
	}

	// A url-only space whose api url names a real host discovers like any
	// other space (F1): the names its extender network is keyed by come from
	// the api url rather than from a host name, and the root keys come from
	// the bundled table for the host so derived. An api url that names an ip
	// literal or a single label derives none of them and keeps nothing, which
	// is what a loopback test server is. The alt url follows the same rule off
	// the platform url (L3), so such a space reaches alt like a stored one.
	//
	// The directory is built before the strategy so the strategy's extender
	// dialers come from it (E2). The settings are copied first: installing
	// anything into the caller's own settings would reach every other space
	// built from the same value.
	//
	// A space on an extender host builds no directory: its strategy reads the
	// host's.
	altUrl := spaceAltUrl(&values, values.PlatformUrl)
	var extenderDirectory *connect.ExtenderDirectory
	var sharedExtenderHost *NetworkSpace
	if networkHost := extenderNetworkHostName(&key, &values); networkHost != "" {
		sharedExtenderHost = extenderHost.extenderStackHost(networkHost)
		if sharedExtenderHost == nil {
			extenderDirectory = newSpaceExtenderDirectory(cancelCtx, &key, &values, nil, log)
		}
	}
	copiedSettings := *clientStrategySettings
	// the space's own api, whose authenticated Date corrects the clock a
	// camouflaged extender hello seals with (EXTENDER-UPDATE2 §3.2)
	copiedSettings.PlatformApiHosts = connect.PlatformApiHostNames(
		values.ApiUrl,
		familyServiceUrl(values.ApiUrl, 4),
		familyServiceUrl(values.ApiUrl, 6),
	)
	if extenderDirectory != nil {
		// the space's own directory, which its strategy reports to
		copiedSettings.ExtenderDirectory = extenderDirectory
		copiedSettings.ExtenderDirectoryReadOnly = false
	} else if sharedExtenderHost != nil {
		copiedSettings.ExtenderDirectory = sharedExtenderHost.extenderDirectory
		copiedSettings.ExtenderDirectoryReadOnly = true
	}
	// the webrtc carrier's dial side, on the copy the strategy is built from
	// (S8)
	extenderWebRtcDial := newSpaceExtenderWebRtcDial(cancelCtx, extenderDirectory, &copiedSettings.ConnectSettings, log)
	if altUrl != "" {
		copiedSettings.AltUrl = altUrl
	}
	clientStrategySettings = &copiedSettings

	clientStrategy := connect.NewClientStrategy(cancelCtx, clientStrategySettings)
	api := newApi(cancelCtx, clientStrategy, values.ApiUrl)
	api.linkHostName = connectLinkHostName(&key, &values)
	// an explicit url carries its secret where its caller put it, in the path
	// or the query: no masked log carries it
	registerLogSecretLiteralsOfUrls(values.EnvSecret, values.ApiUrl, values.PlatformUrl, altUrl)

	networkSpace := &NetworkSpace{
		ctx:    cancelCtx,
		cancel: cancel,

		key:         key,
		values:      values,
		storagePath: "",

		apiUrl:      values.ApiUrl,
		platformUrl: values.PlatformUrl,
		altUrl:      altUrl,

		clientStrategy:                clientStrategy,
		clientStrategySettings:        clientStrategySettings,
		asyncLocalState:               nil,
		api:                           api,
		log:                           log,
		extenderDirectory:             extenderDirectory,
		extenderWebRtcDial:            extenderWebRtcDial,
		extenderHost:                  sharedExtenderHost,
		extenderNodeMonitor:           connect.NewMonitor(),
		extenderStatusChangeListeners: connect.NewCallbackList[ExtenderStatusChangeListener](),
		ingressDnsChangeCallbacks:     connect.NewCallbackList[ingressDnsChangeCallback](),
	}
	if extenderDirectory != nil {
		role := extenderRole(extenderGossipMode(nil))
		networkSpace.extenderNetworkClient = newSpaceExtenderNetworkClient(
			cancelCtx,
			&key,
			&values,
			role,
			clientStrategy,
			extenderDirectory,
			values.ApiUrl,
			log,
		)
		networkSpace.extenderNode = newSpaceExtenderNode(
			cancelCtx,
			&key,
			&values,
			role,
			extenderDirectory,
			networkSpace.extenderNetworkClient,
			networkSpace.extenderIdentityKeySeed,
			clientStrategySettings,
			log,
		)
		networkSpace.startExtenderStatusWatch()
		networkSpace.startExtenderRelease()
		networkSpace.startExtenderCamouflageReport()
		networkSpace.startExtenderSeed()
	}
	return networkSpace
}

// NewUrlsNetworkSpace builds a storage-less NetworkSpace targeting explicit api
// and platform urls. Used by JS/wasm DeviceRemote constructors; their selected
// rpc dialer (direct browser websocket or extension byte transport) is supplied
// separately. The NetworkSpace mainly carries API state and a fallback client
// strategy, which extension-backed remotes explicitly disable.
func NewUrlsNetworkSpace(apiUrl string, platformUrl string) *NetworkSpace {
	return Testing_NewNetworkSpaceWithUrls(
		context.Background(),
		apiUrl,
		platformUrl,
		connect.DefaultConnectSettings(),
	)
}

func (self *NetworkSpace) GetKey() *NetworkSpaceKey {
	// make a copy
	key := self.key
	return &key
}

// Compares native lifecycle identity across mobile wrappers. Equal keys or
// values do not make a rebuilt space the owner of an older callback.
func (self *NetworkSpace) Same(other *NetworkSpace) bool {
	return self == other
}

func (self *NetworkSpace) ServiceUrl(scheme string, service string) string {
	return ServiceUrl(&self.key, &self.values, scheme, service)
}

func (self *NetworkSpace) ConnectLinkUrl(target string) string {
	return ConnectLinkUrl(&self.key, &self.values, target)
}

func (self *NetworkSpace) GetHostName() string {
	return self.key.HostName
}

func (self *NetworkSpace) GetEnvName() string {
	return self.key.EnvName
}

func (self *NetworkSpace) GetEnvSecret() string {
	return self.values.EnvSecret
}

func (self *NetworkSpace) GetBundled() bool {
	return self.values.Bundled
}

func (self *NetworkSpace) GetNetExposeServerIps() bool {
	return self.values.NetExposeServerIps
}

func (self *NetworkSpace) GetNetExposeServerHostNames() bool {
	return self.values.NetExposeServerHostNames
}

func (self *NetworkSpace) GetLinkHostName() string {
	return self.values.LinkHostName
}

func (self *NetworkSpace) GetMigrationHostName() string {
	return self.values.MigrationHostName
}

func (self *NetworkSpace) GetStore() string {
	return self.values.Store
}

func (self *NetworkSpace) GetWallet() string {
	return self.values.Wallet
}

func (self *NetworkSpace) GetNetExtender() *NetExtender {
	values := self.valuesCopy()
	return values.NetExtender
}

// The resolved extender dns name (F1): the configured override, else
// `extender.<host>` under the env prefix rule.
func (self *NetworkSpace) GetExtenderDnsName() string {
	values := self.valuesCopy()
	return ExtenderDnsName(&self.key, &values)
}

// The resolved gossip url (F1): the configured override, else
// `wss://gossip.<host>` under the env prefix rule.
func (self *NetworkSpace) GetGossipUrl() string {
	values := self.valuesCopy()
	return GossipUrl(&self.key, &values)
}

// The resolved extender root public keys (F1, B4): the configured override,
// else the bundled table for this host.
func (self *NetworkSpace) GetExtenderRootPublicKeys() *StringList {
	values := self.valuesCopy()
	rootPublicKeys := NewStringList()
	rootPublicKeys.addAll(ExtenderRootPublicKeys(&self.key, &values)...)
	return rootPublicKeys
}

// The manually configured bootstrap hosts of this space (K6), empty when the
// space bootstraps from dns and the network alone.
func (self *NetworkSpace) GetExtenderHosts() *StringList {
	values := self.valuesCopy()
	extenderHosts := NewStringList()
	extenderHosts.addAll(ExtenderHosts(&values)...)
	return extenderHosts
}

// The resolved extender dns name of a space. A url-only space has no host name
// to derive a service label under, so its names come from the configured api
// url by connect's shared label rule instead (F1) -- the same rule connectctl's
// standalone extender derives its names with, so both key one network the same
// way. Empty when neither derives a name, and the space then resolves nothing.
func ExtenderDnsName(key *NetworkSpaceKey, values *NetworkSpaceValues) string {
	if extenderDnsName := strings.TrimSpace(values.ExtenderDnsName); extenderDnsName != "" {
		return extenderDnsName
	}
	if isDottedHostName(spaceHostName(key, values)) {
		return ServiceHostName(key, values, "extender")
	}
	return connect.ExtenderServiceHostName(values.ApiUrl, "extender")
}

// The resolved gossip url of a space (F1). The env prefix rule applies, but
// never the env secret path: the url becomes a multiaddr, which carries no
// path, and the gossip service has none.
func GossipUrl(key *NetworkSpaceKey, values *NetworkSpaceValues) string {
	if gossipUrl := strings.TrimSpace(values.GossipUrl); gossipUrl != "" {
		return strings.TrimRight(gossipUrl, "/")
	}
	if isDottedHostName(spaceHostName(key, values)) {
		return fmt.Sprintf("wss://%s", ServiceHostName(key, values, "gossip"))
	}
	// a url-only space names its gossip service under the api url, exactly as
	// it names its extender dns (F1)
	gossipHostName := connect.ExtenderServiceHostName(values.ApiUrl, "gossip")
	if gossipHostName == "" {
		return ""
	}
	return fmt.Sprintf("wss://%s", gossipHostName)
}

// The operator patterns this space's extender may forward to (A5, G2): the
// space host and one wildcard level under it, for the key host, the migration
// host and the host the extender network is keyed by, so a space mid migration
// forwards to both namespaces exactly as its own clients reach both, and a
// url-only space forwards to the space under its api url.
func (self *NetworkSpace) extenderAllowedHosts() []string {
	allowedHosts := []string{}
	// the derived host is the api host's space for a url-only space, and one
	// of the two namespaces otherwise, where it dedupes away
	hostNames := []string{
		self.key.HostName,
		self.values.MigrationHostName,
		extenderNetworkHostName(&self.key, &self.values),
	}
	for _, hostName := range hostNames {
		hostName = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostName), "."))
		if hostName == "" {
			continue
		}
		for _, allowedHost := range []string{hostName, "*." + hostName} {
			if !slices.Contains(allowedHosts, allowedHost) {
				allowedHosts = append(allowedHosts, allowedHost)
			}
		}
	}
	return allowedHosts
}

// The resolved extender root public keys of a space.
func ExtenderRootPublicKeys(key *NetworkSpaceKey, values *NetworkSpaceValues) []string {
	rootPublicKeys := []string{}
	for _, rootPublicKey := range values.ExtenderRootPublicKeys {
		if rootPublicKey = strings.TrimSpace(rootPublicKey); rootPublicKey != "" {
			rootPublicKeys = append(rootPublicKeys, rootPublicKey)
		}
	}
	if 0 < len(rootPublicKeys) {
		return rootPublicKeys
	}
	return bundledExtenderRootPublicKeys(extenderNetworkHostName(key, values))
}

func (self *NetworkSpace) GetSsoGoogle() bool {
	return self.values.SsoGoogle
}

func (self *NetworkSpace) GetAsyncLocalState() *AsyncLocalState {
	return self.asyncLocalState
}

func (self *NetworkSpace) GetConfiguredApiUrl() string {
	return self.values.ApiUrl
}

func (self *NetworkSpace) GetConfiguredPlatformUrl() string {
	return self.values.PlatformUrl
}

func (self *NetworkSpace) GetApiUrl() string {
	return self.apiUrl
}

func (self *NetworkSpace) GetPlatformUrl() string {
	return self.platformUrl
}

// The alt url of this space (L3): where the H3, whodis and pump carriers send
// their packets, while the sni, the certificate and the H1 websocket stay on
// the api and connect names. Empty for a space with no alt deployment, which
// keeps every carrier on the platform host.
func (self *NetworkSpace) GetAltUrl() string {
	return self.altUrl
}

// Reports whether this space's api strategy was given an alt endpoint.
// This does not describe platform, peer, or ordinary dns transport policy.
func (self *NetworkSpace) GetApiAltEnabled() bool {
	return self.clientStrategySettings.AltUrl != ""
}

// The family-pinned service urls (IPV6.md A9). The platform runs the
// provider's two family-pinned transports against connect-v4 and connect-v6
// (see connect.HeaderIpFamily); the api forms exist for diagnostics. Derived
// from the resolved urls by inserting the suffix on the service label, so
// `wss://connect.bringyour.com/secret` becomes
// `wss://connect-v4.bringyour.com/secret` and `g2-connect` becomes
// `g2-connect-v4`. Empty when the url has no dotted hostname to suffix — an
// ip literal, `localhost`, or a label that already carries a family suffix —
// in which case the pinned transports are disabled (HasPlatformFamilyUrls).

func (self *NetworkSpace) GetPlatformUrlV4() string {
	return familyServiceUrl(self.platformUrl, 4)
}

func (self *NetworkSpace) GetPlatformUrlV6() string {
	return familyServiceUrl(self.platformUrl, 6)
}

func (self *NetworkSpace) GetApiUrlV4() string {
	return familyServiceUrl(self.apiUrl, 4)
}

func (self *NetworkSpace) GetApiUrlV6() string {
	return familyServiceUrl(self.apiUrl, 6)
}

// The family-pinned alt urls, which pair with the family platform urls: the
// v4-pinned provider transport sends its packets to alt-v4 (L3). Empty when
// the alt url has no label to suffix, in which case every pinned transport
// takes the family-agnostic alt url unchanged.
func (self *NetworkSpace) GetAltUrlV4() string {
	return familyServiceUrl(self.altUrl, 4)
}

func (self *NetworkSpace) GetAltUrlV6() string {
	return familyServiceUrl(self.altUrl, 6)
}

// HasPlatformFamilyUrls reports whether both family-pinned platform urls
// derive, which is the precondition for running the pinned transports.
func (self *NetworkSpace) HasPlatformFamilyUrls() bool {
	return self.GetPlatformUrlV4() != "" && self.GetPlatformUrlV6() != ""
}

// familyServiceUrl derives the family-pinned form of a resolved service url
// for ip version 4 or 6, or "" when there is no service label to suffix. The
// scheme, port and path (the env secret) are preserved verbatim.
func familyServiceUrl(serviceUrl string, ipVersion int) string {
	if ipVersion != 4 && ipVersion != 6 {
		return ""
	}
	serviceUrl = strings.TrimSpace(serviceUrl)
	if serviceUrl == "" {
		return ""
	}
	parsedUrl, err := url.Parse(serviceUrl)
	if err != nil || parsedUrl.Host == "" {
		return ""
	}
	hostName := parsedUrl.Hostname()
	if net.ParseIP(hostName) != nil {
		// an ip literal has no label to suffix
		return ""
	}
	label, domain, ok := strings.Cut(hostName, ".")
	if !ok || label == "" || domain == "" {
		return ""
	}
	if strings.HasSuffix(label, "-v4") || strings.HasSuffix(label, "-v6") {
		// already family-pinned by the operator: not a dual-stack space
		return ""
	}
	familyHostName := fmt.Sprintf("%s-v%d.%s", label, ipVersion, domain)
	if port := parsedUrl.Port(); port != "" {
		parsedUrl.Host = net.JoinHostPort(familyHostName, port)
	} else {
		parsedUrl.Host = familyHostName
	}
	return parsedUrl.String()
}

func (self *NetworkSpace) GetApi() *Api {
	return self.api
}

// SetControlIpFamilyPolicy sets the control-plane address family policy for
// this process and records it, so a relaunch comes back up under it.
//
// The entry point a developer ui uses when there is no Device -- signed out,
// or with the tunnel down. With a Device, use Device.SetControlIpFamilyPolicy
// instead: on ios that also carries the policy into the packet tunnel
// extension, which is the process that dials while the tunnel is up.
func (self *NetworkSpace) SetControlIpFamilyPolicy(policy int) {
	clamped := clampIpFamilyPolicy(policy)
	SetControlIpFamilyPolicy(clamped)
	if self.asyncLocalState != nil {
		self.asyncLocalState.serialAsync(func() error {
			return self.asyncLocalState.GetLocalState().SetControlIpFamilyPolicy(clamped)
		})
	}
}

// restoreControlIpFamilyPolicy applies this space's persisted control-plane ip
// family policy to this process, and reports whether there was one to apply.
//
// Only the manager calls this, and only once per manager (see
// `NetworkSpaceManager.restoreControlIpFamilyPolicyOnce`): the policy is
// process-global while the persisted copy is per-space, so restoring from
// every constructed space would let whichever space happened to be built last
// decide what the process dials under.
//
// The bool is what the manager's guard is spent on. A space with no local
// storage, or one that has never had a policy written, changes nothing here --
// and a guard spent on it would be a guard the space that DOES have a policy
// never gets.
func (self *NetworkSpace) restoreControlIpFamilyPolicy() bool {
	if self.asyncLocalState == nil {
		return false
	}
	_, applied := applyPersistedControlIpFamilyPolicy(self.asyncLocalState.GetLocalState(), self.log)
	return applied
}

func (self *NetworkSpace) close() {
	self.closeOnce.Do(func() {
		self.cancel()
		// a connect waiting on the balance ends before the api its read uses
		self.connectStartGate.close()
		_ = self.api.CloseAndWait(context.Background())
		// the network client is joined before the directory it writes into,
		// and both before the local state the directory saves through. It is
		// taken under the lock because a settings change replaces it in place
		// (K6); `closed` below then keeps a racing change from installing a
		// replacement after this one is joined.
		// `closed` is set in the SAME scope the client is taken from: a
		// settings change that read it as open would otherwise install a
		// replacement into a space nothing will ever close again
		extenderNetworkClient := func() *connect.ExtenderNetworkClient {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.closed = true
			extenderNetworkClient := self.extenderNetworkClient
			self.extenderNetworkClient = nil
			return extenderNetworkClient
		}()
		if extenderNetworkClient != nil {
			extenderNetworkClient.Close()
		}
		// the runner of a space on a host reads the host's directory and dials
		// through this space's strategy, so it is joined before the strategy
		// closes
		probeAttestation := func() *connect.ExtenderProbeAttestation {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			probeAttestation := self.extenderProbeAttestation
			self.extenderProbeAttestation = nil
			return probeAttestation
		}()
		if probeAttestation != nil {
			probeAttestation.Close()
		}
		// the node writes into the directory too, so it is joined before it.
		// Taking it out under the lock keeps a concurrent role swap from
		// installing a node after this one is closed.
		extenderNode := func() *spaceExtenderNode {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			extenderNode := self.extenderNode
			self.extenderNode = nil
			return extenderNode
		}()
		extenderNode.Close()
		// the camouflage report reads the release fetch's identity
		self.closeExtenderCamouflageReport()
		// the release fetch writes into the directory too
		self.closeExtenderRelease()
		// the seed bootstrap applies to the directory and writes its store, so
		// it is joined before both close
		self.closeExtenderSeed()
		// the strategy dials through the carrier, which the context above
		// already ends; closing it joins a dial in flight and releases its
		// peer connection factory
		if carrier := self.clientStrategySettings.ConnectSettings.WebRtcExtenderCarrier; carrier != nil && self.extenderWebRtcDial != nil {
			carrier.Close()
		}
		if self.extenderDirectory != nil {
			self.extenderDirectory.Close()
		}
		if self.asyncLocalState != nil {
			_ = self.asyncLocalState.CloseAndWait(context.Background())
		}
		self.clientStrategy.Close()
	})
}

// Releases the API, local-state worker, and shared client strategy owned by an
// explicitly constructed headless network space. Manager-owned spaces are
// closed by their manager.
//
//gomobile:noexport
func (self *NetworkSpace) Close() {
	self.close()
}

func (self *NetworkSpace) ToJson() (string, error) {
	values := self.valuesCopy()
	exportNetworkSpace := &ExportNetworkSpace{
		Key:    &self.key,
		Values: &values,
	}
	networkSpaceJsonBytes, err := json.Marshal(exportNetworkSpace)
	if err != nil {
		return "", err
	}
	return string(networkSpaceJsonBytes), nil
}

// Sets the values of a space (NetworkSpaceManager.UpdateNetworkSpace). Update
// can be called more than once for one update, each time with the values to
// change, so it only sets them.
type NetworkSpaceUpdate interface {
	Update(values *NetworkSpaceValues)
}

type NetworkSpacesChangeListener interface {
	NetworkSpacesChanged()
}

type ActiveNetworkSpaceChangeListener interface {
	ActiveNetworkSpaceChanged(networkSpace *NetworkSpace)
}

type networkSpaceManagerState struct {
	NetworkSpaces []*networkSpaceState `json:"network_spaces"`
	Active        *NetworkSpaceKey     `json:"active,omitempty"`
}

type networkSpaceState struct {
	Key    NetworkSpaceKey    `json:"key"`
	Values NetworkSpaceValues `json:"values"`
}

type NetworkSpaceManager struct {
	ctx    context.Context
	cancel context.CancelFunc

	storagePath string
	// Immutable for this manager, including restored and replacement spaces.
	// It is never persisted or shared with another manager.
	apiAltDisabled bool
	// The app's sealer of every space's .auth_state (local_state_seal.go), nil
	// for the 0600 files. Immutable, and never persisted.
	localStateSealer LocalStateSealer

	stateLock          sync.Mutex
	networkSpaces      map[NetworkSpaceKey]*NetworkSpace
	activeNetworkSpace *NetworkSpace
	closed             bool

	// The closes of the spaces an update replaced (closeReplacedNetworkSpace),
	// which Close joins.
	replacedNetworkSpaceCloses sync.WaitGroup

	networkSpacesChangeListeners      *connect.CallbackList[NetworkSpacesChangeListener]
	activeNetworkSpaceChangeListeners *connect.CallbackList[ActiveNetworkSpaceChangeListener]

	// the control ip family policy is restored from ONE space, ONCE per
	// manager. See restoreControlIpFamilyPolicyOnce.
	//
	// Its own lock, not stateLock: `load` and `updateNetworkSpace` both call
	// the restore while holding stateLock, and sync.Mutex is not reentrant.
	controlIpFamilyPolicyRestoreLock sync.Mutex
	controlIpFamilyPolicyRestored    bool
}

// restoreControlIpFamilyPolicyOnce applies networkSpace's persisted
// control-plane ip family policy to this process, at most once per manager.
//
// Two properties this has to hold, and neither survives restoring at
// NetworkSpace construction:
//
//   - the ACTIVE space wins. The runtime policy is process-global while the
//     persisted copy lives under each space's own local storage. `load`
//     constructs every stored space before it selects the active one, so a
//     per-construction restore hands the process whichever space came last in
//     the stored slice. With a second api host configured alongside the
//     production one that is routinely the wrong space.
//   - a runtime set is not undone. `updateNetworkSpace` runs on every launch
//     and every space import, and builds a space for any change, so a
//     per-construction restore re-imposes the persisted value over one an embedder had just set
//     through `SetControlIpFamilyPolicy`, with nothing in the logs to say why.
//
// Called with the space this manager is bound to: the active one wherever
// there is a selection, and otherwise the space just created or imported. The
// second case is the ios packet tunnel extension, which imports its space and
// never selects an active one -- gating purely on the active space would leave
// the extension dialing under Auto until the app's device rpc reached it.
//
// The guard is spent only when a policy was ACTUALLY applied. A space with
// nothing persisted applies nothing, so letting it spend the guard would let
// it decide the process's policy by silence: with a second api host
// configured alongside the production one, the bundled space with no policy is
// routinely the first one the restore sees, and it would leave the space that
// does have one unable to restore it for the rest of the session.
//
// Once a policy IS applied the guard is closed for good, which is the half
// this must not lose: `updateNetworkSpace` runs on every launch and every
// space import, and a second apply there would re-impose the
// persisted value over one an embedder had just set through
// `SetControlIpFamilyPolicy`.
func (self *NetworkSpaceManager) restoreControlIpFamilyPolicyOnce(networkSpace *NetworkSpace) {
	if networkSpace == nil {
		return
	}

	self.controlIpFamilyPolicyRestoreLock.Lock()
	defer self.controlIpFamilyPolicyRestoreLock.Unlock()

	if self.controlIpFamilyPolicyRestored {
		return
	}
	self.controlIpFamilyPolicyRestored = networkSpace.restoreControlIpFamilyPolicy()
}

func NewNetworkSpaceManagerNoStorage() *NetworkSpaceManager {
	return NewNetworkSpaceManager("")
}

func NewNetworkSpaceManager(storagePath string) *NetworkSpaceManager {
	return NewNetworkSpaceManagerWithApiAlt(storagePath, true)
}

// Constructs all spaces with an owner-scoped api-alt policy. False omits only
// api alt-h3/whodis dialers; platform endpoints, ordinary dns and stored values
// remain unchanged. Existing constructors retain the enabled default.
func NewNetworkSpaceManagerWithApiAlt(storagePath string, apiAltEnabled bool) *NetworkSpaceManager {
	return newNetworkSpaceManagerWithContextAndApiAlt(context.Background(), storagePath, apiAltEnabled)
}

// Constructs all spaces with each one's .auth_state sealed under a key in the
// app's OS keystore (§18.7, D-SDK-11; local_state_seal.go), so a same-user
// agent that reads the file reads no credential. Every process that opens the
// same storage needs a sealer over the same keystore: a sealed file opens
// under no other, and a process with none refuses it rather than reading
// anything. A nil sealer is NewNetworkSpaceManagerWithApiAlt.
func NewNetworkSpaceManagerWithLocalStateSealer(storagePath string, apiAltEnabled bool, sealer LocalStateSealer) *NetworkSpaceManager {
	return newNetworkSpaceManagerWithContextAndOptions(context.Background(), storagePath, apiAltEnabled, sealer)
}

// Keeps the production default for context-owned callers.
func newNetworkSpaceManagerWithContext(ctx context.Context, storagePath string) *NetworkSpaceManager {
	return newNetworkSpaceManagerWithContextAndApiAlt(ctx, storagePath, true)
}

func newNetworkSpaceManagerWithContextAndApiAlt(ctx context.Context, storagePath string, apiAltEnabled bool) *NetworkSpaceManager {
	return newNetworkSpaceManagerWithContextAndOptions(ctx, storagePath, apiAltEnabled, nil)
}

// Copies policy, and the sealer, before loading even the first persisted space.
func newNetworkSpaceManagerWithContextAndOptions(ctx context.Context, storagePath string, apiAltEnabled bool, localStateSealer LocalStateSealer) *NetworkSpaceManager {
	cancelCtx, cancel := context.WithCancel(ctx)

	networkSpaceManager := &NetworkSpaceManager{
		ctx:                               cancelCtx,
		cancel:                            cancel,
		storagePath:                       storagePath,
		apiAltDisabled:                    !apiAltEnabled,
		localStateSealer:                  localStateSealer,
		networkSpaces:                     map[NetworkSpaceKey]*NetworkSpace{},
		activeNetworkSpace:                nil,
		networkSpacesChangeListeners:      connect.NewCallbackList[NetworkSpacesChangeListener](),
		activeNetworkSpaceChangeListeners: connect.NewCallbackList[ActiveNetworkSpaceChangeListener](),
	}
	networkSpaceManager.load()
	if localStateSealer != nil {
		// the spaces in use were sealed as they were read
		networkSpaceManager.endUnusedSignIns()
	}
	return networkSpaceManager
}

// Every restore, update, migration and failed-migration reopen uses the same
// immutable policy before constructing the space's strategy.
func (self *NetworkSpaceManager) newNetworkSpace(key NetworkSpaceKey, values NetworkSpaceValues, storagePath string) *NetworkSpace {
	return newNetworkSpaceWithConnectSettingsAndApiAlt(self.ctx, key, values, storagePath, newNetworkSpaceConnectSettings(), false, !self.apiAltDisabled, self.localStateSealer)
}

func (self *NetworkSpaceManager) store() error {
	if self.storagePath == "" {
		return nil
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	networkSpaceStates := []*networkSpaceState{}
	for key, networkSpace := range self.networkSpaces {
		networkSpaceState := &networkSpaceState{
			Key:    key,
			Values: networkSpace.valuesCopy(),
		}
		networkSpaceStates = append(networkSpaceStates, networkSpaceState)
	}

	var activeKey *NetworkSpaceKey
	if self.activeNetworkSpace != nil {
		activeKey = &self.activeNetworkSpace.key
	}

	networkSpaceManagerState := &networkSpaceManagerState{
		NetworkSpaces: networkSpaceStates,
		Active:        activeKey,
	}

	networkSpaceManagerStateBytes, err := json.Marshal(networkSpaceManagerState)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(self.storagePath, ".network_spaces"), networkSpaceManagerStateBytes, LocalStorageFilePermissions)
}

func (self *NetworkSpaceManager) load() error {
	if self.storagePath == "" {
		return nil
	}

	networkSpaceManagerStateBytes, err := os.ReadFile(filepath.Join(self.storagePath, ".network_spaces"))
	if err != nil {
		return err
	}
	var storedState networkSpaceManagerState
	if err := json.Unmarshal(networkSpaceManagerStateBytes, &storedState); err != nil {
		return err
	}

	replacementNetworkSpaces := map[NetworkSpaceKey]*NetworkSpace{}
	replacedNetworkSpaces := []*NetworkSpace{}
	for _, networkSpaceState := range storedState.NetworkSpaces {
		replacement := self.newNetworkSpace(
			networkSpaceState.Key,
			networkSpaceState.Values,
			self.envStoragePath(&networkSpaceState.Key),
		)
		replacement.setNetworkSpaceManager(self)
		if replaced := replacementNetworkSpaces[networkSpaceState.Key]; replaced != nil {
			replacedNetworkSpaces = append(replacedNetworkSpaces, replaced)
		}
		replacementNetworkSpaces[networkSpaceState.Key] = replacement
	}
	var replacementActiveNetworkSpace *NetworkSpace
	if storedState.Active != nil {
		replacementActiveNetworkSpace = replacementNetworkSpaces[*storedState.Active]
	}

	previousNetworkSpaces := func() []*NetworkSpace {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		previous := slices.Collect(maps.Values(self.networkSpaces))
		self.networkSpaces = replacementNetworkSpaces
		self.activeNetworkSpace = replacementActiveNetworkSpace

		// AFTER the selection above, and still inside the manager constructor:
		// no listener can be registered yet and no Device exists, so nothing
		// has been able to make an api request. That is the whole point of
		// restoring here rather than at Device construction -- on a relaunch
		// the login call is the first request out, and for the user this
		// setting exists for it is the call that hangs.
		self.restoreControlIpFamilyPolicyOnce(self.activeNetworkSpace)

		return previous
	}()
	for _, networkSpace := range append(previousNetworkSpaces, replacedNetworkSpaces...) {
		networkSpace.close()
	}

	self.activeNetworkSpaceChanged(self.GetActiveNetworkSpace())
	return nil
}

// envStoragePathFor is the storage directory for key, computed without
// touching the disk. `envStoragePath` is the variant that materializes it.
func (self *NetworkSpaceManager) envStoragePathFor(key *NetworkSpaceKey) string {
	if self.storagePath == "" {
		return ""
	}
	// include host so multiple network servers can coexist without sharing auth state
	safeHost := strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(key.HostName)
	if safeHost == "" || safeHost == "." || safeHost == ".." {
		safeHost = "default"
	}
	safeEnv := strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(key.EnvName)
	if safeEnv == "" || safeEnv == "." || safeEnv == ".." {
		safeEnv = "default"
	}
	return filepath.Join(self.storagePath, "network_spaces", safeHost, safeEnv)
}

func (self *NetworkSpaceManager) envStoragePath(key *NetworkSpaceKey) string {
	if self.storagePath == "" {
		return ""
	}
	envStoragePath := self.envStoragePathFor(key)
	safeEnv := filepath.Base(envStoragePath)

	// Best-effort migration: before host-scoped storage existed, state lived at
	// `network_spaces/<env>` (no host segment). If an install still has state
	// there and nothing has been written to the new host-scoped path yet, move
	// it over so upgrading users aren't silently signed out. This only ever
	// fires once - after the first successful rename, the legacy path no
	// longer exists for any subsequent host to (incorrectly) inherit.
	if _, err := os.Stat(envStoragePath); os.IsNotExist(err) {
		legacyEnvStoragePath := filepath.Join(self.storagePath, "network_spaces", safeEnv)
		if legacyInfo, err := os.Stat(legacyEnvStoragePath); err == nil && legacyInfo.IsDir() {
			if err := os.MkdirAll(filepath.Dir(envStoragePath), LocalStorageDirectoryPermissions); err == nil {
				// ignore errors - this is best-effort, and the normal
				// MkdirAll below still guarantees envStoragePath exists
				_ = os.Rename(legacyEnvStoragePath, envStoragePath)
			}
		}
	}

	if err := os.MkdirAll(envStoragePath, LocalStorageDirectoryPermissions); err != nil {
		panic(err)
	}
	return envStoragePath
}

func (self *NetworkSpaceManager) AddNetworkSpacesChangeListener(listener NetworkSpacesChangeListener) Sub {
	callbackId := self.networkSpacesChangeListeners.Add(listener)
	return newSub(func() {
		self.networkSpacesChangeListeners.Remove(callbackId)
	})
}

func (self *NetworkSpaceManager) networkSpacesChanged() {
	for _, listener := range self.networkSpacesChangeListeners.Get() {
		connect.HandleError(func() {
			listener.NetworkSpacesChanged()
		})
	}
}

func (self *NetworkSpaceManager) AddActiveNetworkSpaceChangeListener(listener ActiveNetworkSpaceChangeListener) Sub {
	callbackId := self.activeNetworkSpaceChangeListeners.Add(listener)
	return newSub(func() {
		self.activeNetworkSpaceChangeListeners.Remove(callbackId)
	})
}

func (self *NetworkSpaceManager) activeNetworkSpaceChanged(networkSpace *NetworkSpace) {
	for _, listener := range self.activeNetworkSpaceChangeListeners.Get() {
		connect.HandleError(func() {
			listener.ActiveNetworkSpaceChanged(networkSpace)
		})
	}
}

func (self *NetworkSpaceManager) GetActiveNetworkSpace() *NetworkSpace {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.activeNetworkSpace
}

func (self *NetworkSpaceManager) SetActiveNetworkSpace(networkSpace *NetworkSpace) {
	set := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed {
			return
		}
		if self.activeNetworkSpace == networkSpace {
			return
		}

		if networkSpace != nil {
			currentNetworkSpace, ok := self.networkSpaces[networkSpace.key]
			if !ok || currentNetworkSpace != networkSpace {
				return
			}
		}

		self.activeNetworkSpace = networkSpace
		set = true
	}()
	if set {
		// the first selection is a restore point too: a fresh install, or one
		// whose `.network_spaces` was unreadable, has no active space when the
		// manager is built and gets one here, still before any api request.
		// It is also the point an in-session space switch reaches, so a space
		// whose policy has never been restored still gets to restore it.
		// The once guard is what keeps a re-selection made AFTER a policy was
		// applied from re-imposing a persisted one over one set at runtime.
		self.restoreControlIpFamilyPolicyOnce(self.GetActiveNetworkSpace())
		self.store()
		self.activeNetworkSpaceChanged(self.GetActiveNetworkSpace())
	}
}

func (self *NetworkSpaceManager) GetNetworkSpaces() *NetworkSpaceList {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	networkSpaceList := NewNetworkSpaceList()
	for _, networkSpace := range self.networkSpaces {
		networkSpaceList.Add(networkSpace)
	}
	return networkSpaceList
}

func (self *NetworkSpaceManager) GetNetworkSpace(key *NetworkSpaceKey) *NetworkSpace {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	return self.networkSpaces[*key]
}

func (self *NetworkSpaceManager) UpdateNetworkSpace(key *NetworkSpaceKey, callback NetworkSpaceUpdate) *NetworkSpace {
	return self.updateNetworkSpace(key, callback.Update)
}

// UpdateNetworkSpaceValues sets the network space for key to values and returns
// it. Unlike UpdateNetworkSpace, it takes the values directly instead of via a
// mutation callback, so it maps cleanly across the c abi where callback
// arguments cannot be mutated in place (the cgo desktop SDK). A nil values
// leaves the existing values unchanged.
func (self *NetworkSpaceManager) UpdateNetworkSpaceValues(key *NetworkSpaceKey, values *NetworkSpaceValues) *NetworkSpace {
	return self.updateNetworkSpace(key, func(v *NetworkSpaceValues) {
		if values != nil {
			*v = *values
		}
	})
}

// Reports whether a value change is confined to the values a running space
// takes in place -- the extender values (K6), the VLESS server and the
// bootstrap DoH servers -- and changes one of them. Everything else is
// compared as a whole, so a value added to `NetworkSpaceValues` later is
// covered by the rebuild until it is deliberately named here.
//
// A change that alters nothing at all is NOT this case: `updateNetworkSpace`
// keeps the space for it before it asks (`networkSpaceValuesEqual`).
func onlyInPlaceValuesChanged(
	key *NetworkSpaceKey,
	previous *NetworkSpaceValues,
	next *NetworkSpaceValues,
) bool {
	withoutInPlaceValues := func(values *NetworkSpaceValues) NetworkSpaceValues {
		other := *values
		other.NetExtender = nil
		other.ExtenderDnsName = ""
		other.GossipUrl = ""
		other.ExtenderRootPublicKeys = nil
		other.ExtenderHosts = nil
		other.ExtenderSeedMirrors = nil
		other.ExtenderResetId = ""
		other.Vless = nil
		other.ControlDohUrlsIpv4 = nil
		other.ControlDohUrlsIpv6 = nil
		other.IngressCountryCode = ""
		other.ExtenderGatedPreference = false
		return other
	}
	if !reflect.DeepEqual(withoutInPlaceValues(previous), withoutInPlaceValues(next)) {
		return false
	}
	return inPlaceValuesChanged(key, previous, next)
}

// Reports whether any value a running space takes in place differs.
func inPlaceValuesChanged(
	key *NetworkSpaceKey,
	previous *NetworkSpaceValues,
	next *NetworkSpaceValues,
) bool {
	return extenderValuesChanged(key, previous, next) ||
		vlessValuesChanged(previous, next) ||
		controlDohValuesChanged(previous, next) ||
		extenderGatedPreferenceValuesChanged(previous, next)
}

// A copy of values that shares nothing with them: the pointer values and the
// slices are copied too. A value added to `NetworkSpaceValues` that holds a
// pointer, slice or map is added here (TestNetworkSpaceValuesDeepCopySharesNothing).
func networkSpaceValuesDeepCopy(values *NetworkSpaceValues) NetworkSpaceValues {
	c := *values
	c.SnChain = values.SnChain.Copy()
	if values.NetExtender != nil {
		netExtender := *values.NetExtender
		c.NetExtender = &netExtender
	}
	c.ExtenderRootPublicKeys = slices.Clone(values.ExtenderRootPublicKeys)
	c.ExtenderHosts = slices.Clone(values.ExtenderHosts)
	c.ExtenderSeedMirrors = slices.Clone(values.ExtenderSeedMirrors)
	if values.Vless != nil {
		vless := *values.Vless
		c.Vless = &vless
	}
	c.ControlDohUrlsIpv4 = slices.Clone(values.ControlDohUrlsIpv4)
	c.ControlDohUrlsIpv6 = slices.Clone(values.ControlDohUrlsIpv6)
	return c
}

// Whether two value sets are the same document as the manager stores them
// (`store`). The space the manager holds was built from that document, so a
// value set equal to its own builds the same space again. Two sets that store
// differently, or that fail to encode, are not equal.
func networkSpaceValuesEqual(a *NetworkSpaceValues, b *NetworkSpaceValues) bool {
	aBytes, aErr := json.Marshal(a)
	bBytes, bErr := json.Marshal(b)
	return aErr == nil && bErr == nil && bytes.Equal(aBytes, bBytes)
}

// Sets the values of the space under key through callback, and returns the
// space that holds them.
//
// An update that leaves the stored values as they are returns the space the
// manager holds, untouched. Each app refreshes its bundled space at launch with
// its build's values, which rarely change (Android's and Apple's
// `UpdateNetworkSpace`, Windows' and Linux's `UpdateNetworkSpaceValues`), on
// the thread that starts it; on Android a boot broadcast waits for that
// thread. The update rebuilt the space whatever the values, so every launch
// built a second space beside the one the manager had just loaded -- its
// strategy, directory, local state and extender workers -- and closed the
// first. Play Android vitals (12-10 to 12-16, crash cause A20) had that thread
// inside updateNetworkSpace, parked while the Go collector and the new space's
// key work ran, when the boot broadcast was declared not responding.
//
// A change confined to the in-place values is applied to the running space;
// any other change builds a new space generation, which replaces the one the
// manager holds. An in-place change that overlaps another one runs callback
// again over the values the other wrote, so neither loses its own. So does a
// change whose new space was built while the values were saved over.
func (self *NetworkSpaceManager) updateNetworkSpace(key *NetworkSpaceKey, callback func(values *NetworkSpaceValues)) *NetworkSpace {
	var existingNetworkSpace *NetworkSpace
	var previousValues NetworkSpaceValues
	var valuesRevision uint64

	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if networkSpace, ok := self.networkSpaces[*key]; ok {
			existingNetworkSpace = networkSpace
			previousValues, valuesRevision = networkSpace.valuesCopyAndRevision()
		}
	}()

	// the callback writes to its own copy: a write through one of its pointers
	// or into one of its slices must not reach the running space's values, and
	// must read as a change below
	copyValues := networkSpaceValuesDeepCopy(&previousValues)
	callback(&copyValues)

	if existingNetworkSpace != nil && networkSpaceValuesEqual(&previousValues, &copyValues) {
		kept := false
		closed := false
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()

			if self.closed {
				closed = true
				return
			}
			// replaced since it was read: the change is made again over the
			// replacement, at the install below
			if self.networkSpaces[*key] != existingNetworkSpace {
				return
			}
			kept = true
			// the same guard a rebuild spends, for the same reason: a manager
			// with no active space -- the ios packet tunnel extension, which
			// imports its space -- restores its policy from the space it is
			// given
			if self.activeNetworkSpace == nil {
				self.restoreControlIpFamilyPolicyOnce(existingNetworkSpace)
			}
		}()
		if closed {
			return nil
		}
		if kept {
			return existingNetworkSpace
		}
	}

	// A change confined to the in-place values -- the extender values, which
	// restart the space's network client and node (K6), the VLESS server,
	// which replaces a strategy dialer, and the bootstrap DoH servers, which
	// replace the strategy's DoH cache -- is applied in place rather than by
	// rebuilding the space. The settings screens save while a device is bound
	// to the space and while the view controller that saved holds it, and a
	// rebuild would hand both a closed space. Every other change keeps the
	// rebuild below, which is what a changed api host or env secret needs.
	if existingNetworkSpace != nil && onlyInPlaceValuesChanged(key, &previousValues, &copyValues) {
		if !existingNetworkSpace.applyInPlaceValues(&copyValues, valuesRevision) {
			// another save wrote the values since they were read: the change
			// is made again, over what that save wrote
			return self.updateNetworkSpace(key, callback)
		}
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			// the same guard the rebuild below spends, for the same reason:
			// a manager with no active space -- the ios packet tunnel
			// extension -- restores its policy from the space it is given
			if self.activeNetworkSpace == nil {
				self.restoreControlIpFamilyPolicyOnce(existingNetworkSpace)
			}
		}()
		self.store()
		self.networkSpacesChanged()
		return self.GetNetworkSpace(key)
	}

	// a reset the new values bring is applied to the space they replace first
	// (EXTENDER.md E7): both directories use one store, and the one closing
	// last must not write back what the reset cleared
	if existingNetworkSpace != nil {
		existingNetworkSpace.applyExtenderResetForRebuild(copyValues.ExtenderResetId)
	}
	copyNetworkSpace := self.newNetworkSpace(*key, copyValues, self.envStoragePath(key))
	copyNetworkSpace.setNetworkSpaceManager(self)
	activeSet := false
	installed := false
	savedOver := false
	var previousNetworkSpace *NetworkSpace
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed {
			return
		}
		if self.networkSpaces[*key] != existingNetworkSpace ||
			existingNetworkSpace != nil && !existingNetworkSpace.endValues(valuesRevision) {
			savedOver = true
			return
		}
		if networkSpace, ok := self.networkSpaces[*key]; ok {
			previousNetworkSpace = networkSpace
			if self.activeNetworkSpace == networkSpace {
				self.activeNetworkSpace = copyNetworkSpace
				activeSet = true
			}
			// counted while the manager is open, so Close joins its close
			self.replacedNetworkSpaceCloses.Add(1)
		}
		self.networkSpaces[*key] = copyNetworkSpace
		installed = true

		// only when this manager has no active space at all -- the ios packet
		// tunnel extension, which imports its space and never selects one, and
		// the app path where `.network_spaces` was missing or unreadable and
		// the bundled space is created right here. With an active space
		// selected the restore has already run against it and the once guard
		// makes this a no-op, which is what stops every launch and every
		// space import from re-imposing a persisted policy.
		if self.activeNetworkSpace == nil {
			self.restoreControlIpFamilyPolicyOnce(copyNetworkSpace)
		}
	}()
	if savedOver {
		// the new space misses what was saved while it was built. A reset
		// saved then is applied to it too before it closes, for the reason
		// above, and the change is made again over what was saved.
		if networkSpace := self.GetNetworkSpace(key); networkSpace != nil {
			copyNetworkSpace.applyExtenderResetForRebuild(networkSpace.GetExtenderResetId())
		}
		copyNetworkSpace.close()
		return self.updateNetworkSpace(key, callback)
	}
	if !installed {
		copyNetworkSpace.close()
		return nil
	}
	if previousNetworkSpace != nil {
		self.closeReplacedNetworkSpace(previousNetworkSpace)
	}
	if copyValues.SessionOnlyNetworkCredential {
		self.endUnusedSignIns()
	}
	self.store()
	self.networkSpacesChanged()
	if activeSet {
		self.activeNetworkSpaceChanged(self.GetActiveNetworkSpace())
	}
	return self.GetNetworkSpace(key)
}

// Closes a space an update replaced, on the manager's own goroutine, which
// the caller counted in replacedNetworkSpaceCloses. The space is out of the
// manager by now, and its context ends here, so nothing new starts in it. Its
// close joins its network workers and flushes its local state, which can wait
// on a dead path or slow storage, and each app updates its bundled space at
// launch on the thread that starts it: Play Android vitals (28 days to 12-01)
// had the Android main thread inside updateNetworkSpace in Application.onCreate
// when the system declared it not responding. Close joins the close, so the
// manager still releases everything it owned before it returns.
func (self *NetworkSpaceManager) closeReplacedNetworkSpace(networkSpace *NetworkSpace) {
	networkSpace.cancel()
	go connect.HandleError(func() {
		defer self.replacedNetworkSpaceCloses.Done()
		networkSpace.close()
	})
}

func (self *NetworkSpaceManager) RemoveNetworkSpace(networkSpace *NetworkSpace) bool {
	changed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		// cannot remove active or bundled
		if self.activeNetworkSpace == networkSpace || networkSpace.values.Bundled {
			return
		}

		currentNetworkSpace, ok := self.networkSpaces[networkSpace.key]
		if !ok || currentNetworkSpace != networkSpace {
			return
		}

		delete(self.networkSpaces, networkSpace.key)
		changed = true
	}()

	if changed {
		networkSpace.close()
		self.store()
		self.networkSpacesChanged()
	}
	return changed
}

// MigrateNetworkSpace moves the space stored under fromKey to toKey, keeping
// its values, its local state, and its active selection: the env storage
// directory is renamed from the fromKey path to the toKey path, the fromKey
// entry in the persisted space list is replaced by a toKey entry with the same
// values, and the active space is re-pointed when it was fromKey. A
// MigrationHostName equal to the new key's host is cleared, since that
// migration is complete. No other space (a custom server, for example) is
// touched.
//
// Returns true when the space was moved. Returns false, having changed
// nothing, when no space is stored under fromKey, when a space already exists
// under toKey, when the keys are equal, or when the toKey storage directory
// already holds state on disk without a space record (it is not overwritten;
// the stored space keeps its fromKey). A second call after a successful move
// finds fromKey missing and returns false, so the call is idempotent and safe
// on every launch.
//
// Contract for embedders: call this at startup BEFORE creating or binding the
// bundled space (before `UpdateNetworkSpace`, `SetActiveNetworkSpace`, and
// any Device construction) and do not keep a NetworkSpace obtained before the
// call. The fromKey space object is closed and replaced by a new object for
// toKey; listeners added before the call are told through
// NetworkSpacesChanged and, when it was active, ActiveNetworkSpaceChanged with
// the new object, and `GetNetworkSpace(toKey)` / `GetActiveNetworkSpace`
// return it afterwards.
func (self *NetworkSpaceManager) MigrateNetworkSpace(fromKey *NetworkSpaceKey, toKey *NetworkSpaceKey) bool {
	if fromKey == nil || toKey == nil || *fromKey == *toKey {
		return false
	}

	var fromNetworkSpace *NetworkSpace
	var values NetworkSpaceValues
	wasActive := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed {
			return
		}
		if _, ok := self.networkSpaces[*toKey]; ok {
			return
		}
		networkSpace, ok := self.networkSpaces[*fromKey]
		if !ok {
			return
		}
		fromNetworkSpace = networkSpace
		values = networkSpace.valuesCopy()
		wasActive = self.activeNetworkSpace == networkSpace
	}()
	if fromNetworkSpace == nil {
		return false
	}

	if values.MigrationHostName == toKey.HostName {
		values.MigrationHostName = ""
	}

	if self.storagePath != "" {
		fromStoragePath := self.envStoragePathFor(fromKey)
		toStoragePath := self.envStoragePathFor(toKey)
		// a destination directory with no space record is not overwritten.
		// An empty one is just a leftover of path materialization and is
		// replaced; anything else is state that is not ours to lose.
		if entries, err := os.ReadDir(toStoragePath); err == nil {
			if 0 < len(entries) {
				glog.Infof("[nsm]migrate %s/%s -> %s/%s skipped: destination storage already exists", fromKey.HostName, fromKey.EnvName, toKey.HostName, toKey.EnvName)
				return false
			}
			if err := os.Remove(toStoragePath); err != nil {
				glog.Infof("[nsm]migrate %s/%s -> %s/%s skipped: %s", fromKey.HostName, fromKey.EnvName, toKey.HostName, toKey.EnvName, err)
				return false
			}
		} else if !os.IsNotExist(err) {
			glog.Infof("[nsm]migrate %s/%s -> %s/%s skipped: %s", fromKey.HostName, fromKey.EnvName, toKey.HostName, toKey.EnvName, err)
			return false
		}

		// the source space is joined before its directory moves, so pending
		// local state writes land in the directory that is renamed
		fromNetworkSpace.close()

		if _, err := os.Stat(fromStoragePath); err == nil {
			if err := os.MkdirAll(filepath.Dir(toStoragePath), LocalStorageDirectoryPermissions); err != nil {
				glog.Infof("[nsm]migrate %s/%s -> %s/%s failed: %s", fromKey.HostName, fromKey.EnvName, toKey.HostName, toKey.EnvName, err)
				self.restoreNetworkSpace(fromKey, fromNetworkSpace, wasActive)
				return false
			}
			if err := os.Rename(fromStoragePath, toStoragePath); err != nil {
				glog.Infof("[nsm]migrate %s/%s -> %s/%s failed: %s", fromKey.HostName, fromKey.EnvName, toKey.HostName, toKey.EnvName, err)
				self.restoreNetworkSpace(fromKey, fromNetworkSpace, wasActive)
				return false
			}
		}
	} else {
		fromNetworkSpace.close()
	}

	toNetworkSpace := self.newNetworkSpace(*toKey, values, self.envStoragePath(toKey))
	toNetworkSpace.setNetworkSpaceManager(self)
	installed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed {
			return
		}
		if self.networkSpaces[*fromKey] == fromNetworkSpace {
			delete(self.networkSpaces, *fromKey)
		}
		self.networkSpaces[*toKey] = toNetworkSpace
		if wasActive {
			self.activeNetworkSpace = toNetworkSpace
		}
		installed = true
	}()
	if !installed {
		toNetworkSpace.close()
		return false
	}
	self.store()
	self.networkSpacesChanged()
	if wasActive {
		self.activeNetworkSpaceChanged(self.GetActiveNetworkSpace())
	}
	return true
}

// restoreNetworkSpace puts a fresh space for key, carrying the values of the
// closed space it replaces, back where a failed migration left a closed one.
func (self *NetworkSpaceManager) restoreNetworkSpace(key *NetworkSpaceKey, closedNetworkSpace *NetworkSpace, active bool) {
	replacement := self.newNetworkSpace(*key, closedNetworkSpace.valuesCopy(), self.envStoragePath(key))
	replacement.setNetworkSpaceManager(self)
	installed := false
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed || self.networkSpaces[*key] != closedNetworkSpace {
			return
		}
		self.networkSpaces[*key] = replacement
		if active {
			self.activeNetworkSpace = replacement
		}
		installed = true
	}()
	if !installed {
		replacement.close()
		return
	}
	if active {
		self.activeNetworkSpaceChanged(self.GetActiveNetworkSpace())
	}
}

func (self *NetworkSpaceManager) Close() {
	self.cancel()
	networkSpaces := func() []*NetworkSpace {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if self.closed {
			return nil
		}
		self.closed = true
		networkSpaces := slices.Collect(maps.Values(self.networkSpaces))
		self.networkSpaces = map[NetworkSpaceKey]*NetworkSpace{}
		self.activeNetworkSpace = nil
		return networkSpaces
	}()
	for _, networkSpace := range networkSpaces {
		networkSpace.close()
	}
	// and the spaces updates replaced, whose closes may still run
	self.replacedNetworkSpaceCloses.Wait()
}

func (self *NetworkSpaceManager) ImportNetworkSpaceFromJson(networkSpaceJson string) (*NetworkSpace, error) {
	exportNetworkSpace := ExportNetworkSpace{}
	err := json.Unmarshal([]byte(networkSpaceJson), &exportNetworkSpace)
	if err != nil {
		return nil, err
	}
	networkSpace := self.updateNetworkSpace(exportNetworkSpace.Key, func(values *NetworkSpaceValues) {
		*values = *exportNetworkSpace.Values
	})
	return networkSpace, nil
}

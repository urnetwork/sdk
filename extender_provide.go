//go:build !sidecar_page

package sdk

import (
	"net"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/urnetwork/connect"
)

// extender_provide.go — the provider extender surface (EXTENDER.md F3, G1).
//
// The role itself is compiled for desktop only (`device_local_extender_native.
// go`), so everything an app can call lives here, on every platform: the
// setting, the status and its change listener. A build that carries no role
// reports a disabled status rather than nothing, so a ui never has to branch
// on the platform.
//
// The setting is persisted per network space as `.provide_extender`, beside
// the other dot files; a space that keeps no local state leaves it with the
// device for the device's life. Until the user sets it, the device default
// applies (DeviceLocalSettings.DefaultProvideExtender), which is on (G1).

// At most one status callback per second (F3), which is the epoch the space's
// extender status already uses.
const extenderProvideStatusEpoch = 1 * time.Second

// extenderProvideRoleEnabled is a process-wide switch for the provider
// extender role, exactly as the network client's and the member node's are.
// Production never changes it; the sdk test binary turns it off in TestMain so
// every test that turns providing on does not bind the carrier ports, and the
// provider extender tests turn it back on for their own device.
var extenderProvideRoleEnabled = true

// The states an app renders, derived once here so every app shows one rule
// (N3). Exported as plain strings, which is what gomobile, the cgo abi and the
// js types all carry; the apps map them to their own color and localized text.
const (
	// The setting is off.
	ExtenderProvideStateOff = "off"
	// The setting is on but the device is not providing.
	ExtenderProvideStateNotProviding = "not_providing"
	// The role runs and there is no outcome yet: the carriers are binding, or
	// the first activation is in flight.
	ExtenderProvideStateSettingUp = "setting_up"
	// At least one family is activated.
	ExtenderProvideStateActive = "active"
	// Revoked, no carrier bound, or the last activation failed or was refused
	// with no family active. `ErrorCase` names which, and `Reason` carries the
	// raw text.
	ExtenderProvideStateError = "error"
)

// The cases of the error state, so an app picks its label without re-deriving
// the rule (N3, N5). Set only while the state is error, empty in every other
// state.
const (
	// The operator revoked this extender's key. There is no reason text.
	ExtenderProvideErrorRevoked = "revoked"
	// The role was asked to run and could not start in this space.
	ExtenderProvideErrorStart = "start"
	// The role is off because tcp 443, the one port an extender requires,
	// could not be bound: another process holds it, such as another provider
	// process of this host, or the host refuses the bind. The role binds no
	// other carrier and tries the port again every few minutes (EXTENDER.md
	// G2). The reason is the bind error.
	ExtenderProvideErrorTcpUnavailable = "tcp_unavailable"
	// No carrier bound, the tcp carrier was lost and is being bound again, or the
	// role failed and is being replaced (EXTENDER.md G2). The reason says which.
	ExtenderProvideErrorListen = "listen"
	// The last activation failed and no family is active.
	ExtenderProvideErrorActivationFailed = "activation_failed"
	// The operator refused the last activation and no family is active.
	ExtenderProvideErrorActivationRefused = "activation_refused"
	// The operator refused the last activation because its required test of the
	// tcp carrier found no answer (EXTENDER.md C2a), and no family is active: the
	// internet can't reach this device on its tcp port. The reason is the operator's.
	ExtenderProvideErrorActivationUnreachable = "activation_unreachable"
)

// The provider extender state as the apps render it (F3). Every field is a
// gomobile-bindable value: the times are unix milliseconds, and the per-carrier
// bind failures are one string rather than a bound map.
type ExtenderProvideStatus struct {
	// True in a process built with the role (G1): a desktop or connectctl
	// binary. An ios, android or js build answers false, and so does a device
	// process too old to report the status at all, so an app hides the row
	// rather than drawing a dead toggle (N1, N2).
	Supported bool
	// The state an app renders, one of the ExtenderProvideState values above,
	// derived once from the fields below plus the setting and whether the
	// device is providing (N3).
	State string
	// Which error the state is, one of the ExtenderProvideError values above.
	// Empty in every state but error; in active, `Reason` alone carries the
	// other family's failure.
	ErrorCase string
	// The raw error text behind the state, empty when it has none. The app
	// prefixes the localized case label (N3, N5).
	Reason string
	// True while the role is running: this build carries it, the setting is on,
	// the device is providing, and the role holds tcp 443 (TcpUnavailableError)
	// or serves the webrtc carrier in its stead (WebRtcCarrier).
	Enabled bool
	// Why the role could not start while it was asked to: the space has no
	// extender directory or no identity. Empty while the role runs or was not
	// asked to.
	StartError string
	// The tcp 443 bind error while the role is off for want of that port, the
	// one an extender requires (G2): another process holds it or the host
	// refuses the bind. The role binds no other carrier, runs no node and
	// activates nothing, ListenError names the tcp carrier, and the bind is
	// tried again every few minutes, the role starting the moment it holds the
	// port. On a host with several provider processes the first to take the
	// port serves the extender and the others report this. Empty while the role
	// holds the port or is not asked to run -- and empty while the role runs on
	// the webrtc carrier without the port (G2, C2a), when the tcp bind failure
	// is in ListenError like any other carrier's.
	TcpUnavailableError string
	// True while a required carrier is serving (G2, C2a): the tcp carrier, or
	// the peer-to-peer webrtc carrier of a role without tcp 443. A role that
	// lost it reports false, with what ended it in ListenError and no family
	// activated, while it binds the port again.
	Listening bool
	// True while the role serves the peer-to-peer webrtc carrier
	// (connect/EXTENDER.md S, S8): the device setting is on
	// (DeviceLocalSettings.ProvideExtenderWebRtc) and the device has a client
	// to signal through, so the operator and the clients reach this extender
	// without a public tcp port.
	WebRtcCarrier bool
	// The carriers that failed to bind or were lost, as "<carrier>: <error>"
	// joined by "; ". Empty when every configured carrier is serving.
	ListenError string
	ActivatedV4 bool
	ActivatedV6 bool
	// The addresses the operator published for this extender, empty when the
	// family is not activated.
	Ipv4 string
	Ipv6 string
	// Unix milliseconds of the last completed activation attempt of either
	// family, 0 when there has been none.
	LastActivationTime int64
	// Why the last attempt failed, empty when it succeeded.
	LastActivationError string
	// True when LastActivationError is the operator's refusal (an answer with
	// activated false) rather than a request that failed. It rides beside the
	// error in every state: in error it picks the refused case, and in active
	// it says whether the other family's text is a refusal (N2, N3).
	LastActivationRefused bool
	// Unix milliseconds of when this extender's key was first seen revoked in
	// the directory, 0 while it is not revoked.
	RevokedTime int64
	// The dns carrier ports that bound, ascending and comma separated (L2):
	// "4053" on every app, "53,4053" on a device that opts in to 53
	// (DeviceLocalSettings.ProvideExtenderDnsPrivilegedPort, the sn miner)
	// and took it. A client tries both ports whichever this lists. Empty when
	// the dns carrier is not listening.
	DnsPorts string
	// The pings this extender made of the other extenders in its directory,
	// one per peer address family, for the life of the role (GEOMAP §2.1), and
	// what the peers answered: co-signed, refused with a reason, or no verdict
	// at all. A ping the peer made no nonce for, or that reached no carrier of
	// it, counts toward the pings alone, so the three need not add up to it.
	PeerPingCount         int
	PeerPingCosignedCount int
	PeerPingRejectedCount int
	PeerPingUnknownCount  int
	// Unix milliseconds of when the last peer ping completed, 0 before the
	// first.
	LastPeerPingTime int64
	// The actions this extender's admission limits answered 429 (A12), by
	// the limit: the distinct subnets of the whole extender, and one
	// subnet's own actions. Read at each status change rather than waking
	// one, since a flood would otherwise be a callback per refused
	// connection.
	LimitedBySubnetsCount int
	LimitedBySourceCount  int
	// The router port mapping of the role (connect EXTENDER.md S10), one of the
	// ExtenderPortMapping values below; empty while the role is not running.
	PortMapping string
	// How the router mapped: "pcp", "nat-pmp" or "upnp". Empty while nothing
	// is mapped.
	PortMappingMethod string
	// The router's own external address as the router said it, empty when it
	// did not say.
	PortMappingExternalIp string
	// The external port the router forwards to each carrier, which the
	// activation offers in place of the bound port: tcp 443, udp 443 and udp
	// 4053, each 0 while the router does not forward it.
	PortMappingTcpPort int
	PortMappingUdpPort int
	PortMappingDnsPort int
	// Why nothing is mapped, or why a udp carrier is not, in the router's
	// words where it gave some; empty otherwise. For the log and diagnostics
	// only: the router's words can name its own or the gateway's address, so
	// an app shows PortMapping and the two texts below instead.
	PortMappingError string
	// The method as an app names it, "PCP", "NAT-PMP" or "UPnP", the same in
	// every language. Empty while nothing is mapped.
	PortMappingMethodName string
	// What the router forwards, the same in every language for an app to put
	// in its own sentence: each carrier the router forwards, "TCP 443, UDP
	// 443, UDP 4053", with an external port other than the bound one shown as
	// "TCP 40443→443". Empty while nothing is mapped.
	PortMappingPorts string
	// Connections open over every carrier right now.
	ConnectionCount int
}

// The states of the router port mapping in the status (connect EXTENDER.md S10),
// as plain strings for every binding.
const (
	// The setting is off: the role asks the router for nothing.
	ExtenderPortMappingOff = "off"
	// This device has a public ipv4 address, so there is nothing to map.
	ExtenderPortMappingNotNeeded = "not_needed"
	// The router's first answer is awaited.
	ExtenderPortMappingMapping = "mapping"
	// The router forwards the tcp carrier, and the udp carriers its ports
	// name.
	ExtenderPortMappingMapped = "mapped"
	// Nothing is mapped. PortMappingError says why, and the role asks the
	// router again on a backoff of five minutes to an hour.
	ExtenderPortMappingFailed = "failed"
)

type ExtenderProvideStatusChangeListener interface {
	ExtenderProvideStatusChanged(status *ExtenderProvideStatus)
}

// ExtenderStats is the traffic the provider extender role has relayed, summed
// over every carrier and cumulative for the life of the role's server (O1,
// O2), the extender counterpart of a device's PacketStats. Operator-centric:
// ingress is what moved from a client toward the operator (into the network)
// and egress what moved back toward the client. A read is one chunk the relay
// moved on one side; a byte stream has no packet boundary in userspace, so the
// extender chart says reads where the provider chart says packets. The role
// that stops and starts again reports a fresh server's counters from zero.
// Every field is a gomobile-bindable value.
type ExtenderStats struct {
	IngressByteCount int64
	IngressReadCount int64
	EgressByteCount  int64
	EgressReadCount  int64
}

// The part of the status that changes on an event rather than continuously.
// Comparable, so it rides a MonitorValue and a watcher is woken only on an
// actual change; the connection count is deliberately outside it, since it
// moves with every relayed connection and no ui wants a callback per
// connection.
type extenderProvideState struct {
	Enabled               bool
	Listening             bool
	ListenError           string
	TcpUnavailableError   string
	WebRtcCarrier         bool
	ActivatedV4           bool
	ActivatedV6           bool
	Ipv4                  string
	Ipv6                  string
	LastActivationTime    int64
	LastActivationError   string
	LastActivationRefused bool
	RevokedTime           int64
	DnsPorts              string
	PeerPingCount         int
	PeerPingCosignedCount int
	PeerPingRejectedCount int
	PeerPingUnknownCount  int
	LastPeerPingTime      int64
	LimitedBySubnetsCount int
	LimitedBySourceCount  int
	PortMapping           string
	PortMappingMethod     string
	PortMappingExternalIp string
	PortMappingTcpPort    int
	PortMappingUdpPort    int
	PortMappingDnsPort    int
	PortMappingError      string
	PortMappingMethodName string
	PortMappingPorts      string
}

func (self extenderProvideState) status(connectionCount int) *ExtenderProvideStatus {
	return &ExtenderProvideStatus{
		PortMapping:           self.PortMapping,
		PortMappingMethod:     self.PortMappingMethod,
		PortMappingExternalIp: self.PortMappingExternalIp,
		PortMappingTcpPort:    self.PortMappingTcpPort,
		PortMappingUdpPort:    self.PortMappingUdpPort,
		PortMappingDnsPort:    self.PortMappingDnsPort,
		PortMappingError:      self.PortMappingError,
		PortMappingMethodName: self.PortMappingMethodName,
		PortMappingPorts:      self.PortMappingPorts,
		Enabled:               self.Enabled,
		Listening:             self.Listening,
		ListenError:           self.ListenError,
		TcpUnavailableError:   self.TcpUnavailableError,
		WebRtcCarrier:         self.WebRtcCarrier,
		ActivatedV4:           self.ActivatedV4,
		ActivatedV6:           self.ActivatedV6,
		Ipv4:                  self.Ipv4,
		Ipv6:                  self.Ipv6,
		LastActivationTime:    self.LastActivationTime,
		LastActivationError:   self.LastActivationError,
		LastActivationRefused: self.LastActivationRefused,
		RevokedTime:           self.RevokedTime,
		DnsPorts:              self.DnsPorts,
		PeerPingCount:         self.PeerPingCount,
		PeerPingCosignedCount: self.PeerPingCosignedCount,
		PeerPingRejectedCount: self.PeerPingRejectedCount,
		PeerPingUnknownCount:  self.PeerPingUnknownCount,
		LastPeerPingTime:      self.LastPeerPingTime,
		LimitedBySubnetsCount: self.LimitedBySubnetsCount,
		LimitedBySourceCount:  self.LimitedBySourceCount,
		ConnectionCount:       connectionCount,
	}
}

// The status of a device that runs no role: this build has none, the setting
// is off, or the device is not providing. The state of N3 is stamped on by the
// device that reports it, which is the only thing that knows the setting.
func disabledExtenderProvideStatus() *ExtenderProvideStatus {
	return &ExtenderProvideStatus{}
}

// The status of a device that cannot describe the role at all (N2): a build
// that carries none, a device process out of contact, or one too old to answer
// the read. Off rather than nothing, so an app that draws the row anyway
// renders a state; N1 hides it while Supported is false.
func unsupportedExtenderProvideStatus() *ExtenderProvideStatus {
	return &ExtenderProvideStatus{State: ExtenderProvideStateOff}
}

// A copy of one status. Every field is a plain value, so the cached last value
// of the rpc reader is handed out as a copy rather than as the cache itself.
func cloneExtenderProvideStatus(status *ExtenderProvideStatus) *ExtenderProvideStatus {
	if status == nil {
		return nil
	}
	copied := *status
	return &copied
}

// The one rule every app renders (N3), derived from the role's own fields plus
// the two halves of the condition that starts it: the user's setting, and
// whether the device would run the role if the setting allowed it. Tested in
// this order, the first match winning:
//
//   - off: the setting is off (or this build carries no role at all).
//   - not_providing: the setting is on and the device is not providing --
//     provide mode none, the embedder's switch off, or a hosted device.
//   - error, start: the role was asked to run and could not start in this
//     space. A role that never started has no revocation, family or bind to
//     report, and an outcome exists, so it is not setting up.
//   - error, tcp_unavailable: the role is off because tcp 443, the one port
//     an extender requires, could not be bound, and it retries the port. It
//     has no revocation, family or other carrier to report either.
//   - error, revoked: the operator revoked this extender's key. The case is
//     the whole message, so there is no reason text.
//   - active: at least one family is activated, with the other family's last
//     error beside it when that family failed, else nothing.
//   - error, listen: no carrier bound, and the bind failures say why.
//   - error, activation: the last activation failed or was refused and no
//     family is active. This stands through the activator's backoff, since an
//     outcome exists; yellow is only ever the time before the first outcome.
//   - setting_up: anything else, which is the role running with no outcome
//     yet -- the carriers binding, or the first activation in flight.
//
// It answers the state, the error case (empty outside the error state) and
// the reason. Pure: everything it reads is an argument, so the table test of
// N6 is the whole rule.
func extenderProvideStateRule(
	status *ExtenderProvideStatus,
	provideExtender bool,
	providing bool,
) (state string, errorCase string, reason string) {
	switch {
	case status == nil || !status.Supported:
		// this process carries no role, so there is nothing to be setting up
		return ExtenderProvideStateOff, "", ""
	case !provideExtender:
		return ExtenderProvideStateOff, "", ""
	case !providing:
		return ExtenderProvideStateNotProviding, "", ""
	case !status.Enabled && status.StartError != "":
		return ExtenderProvideStateError, ExtenderProvideErrorStart, status.StartError
	case status.TcpUnavailableError != "":
		return ExtenderProvideStateError, ExtenderProvideErrorTcpUnavailable, status.TcpUnavailableError
	case status.RevokedTime != 0:
		return ExtenderProvideStateError, ExtenderProvideErrorRevoked, ""
	case status.ActivatedV4 || status.ActivatedV6:
		// a family that succeeds clears its own error, so an error that still
		// stands here belongs to the family that did not activate (F3)
		return ExtenderProvideStateActive, "", status.LastActivationError
	case !status.Listening && status.ListenError != "":
		// a role whose carriers are still binding is not listening either, but
		// has no failure yet, and falls through to setting_up
		return ExtenderProvideStateError, ExtenderProvideErrorListen, status.ListenError
	case status.LastActivationTime != 0 && status.LastActivationError != "":
		return ExtenderProvideStateError,
			extenderProvideActivationErrorCase(status),
			status.LastActivationError
	default:
		return ExtenderProvideStateSettingUp, "", ""
	}
}

// Whether a standing activation error is the operator's refusal or a failed
// request (N3, N5): the activator records which on the family whose error the
// status reports, and this is the one place the rule reads it.
func extenderProvideActivationErrorCase(status *ExtenderProvideStatus) string {
	if status.LastActivationRefused {
		// the operator's words for its required tcp test (server
		// extenderProbeStepRun.refusal); the answer has no code for it
		if strings.HasPrefix(status.LastActivationError, "the tcp carrier did not answer") ||
			strings.HasPrefix(status.LastActivationError, "the tcp carrier failed") {
			return ExtenderProvideErrorActivationUnreachable
		}
		return ExtenderProvideErrorActivationRefused
	}
	return ExtenderProvideErrorActivationFailed
}

// The status as an app reads it: this build's Supported, and the state of N3
// derived from the setting and the providing state. Applied by whatever
// reports the status, since the role itself knows neither.
func (self *ExtenderProvideStatus) withState(
	provideExtender bool,
	providing bool,
) *ExtenderProvideStatus {
	self.Supported = extenderProvideSupported
	self.State, self.ErrorCase, self.Reason = extenderProvideStateRule(
		self,
		provideExtender,
		providing,
	)
	return self
}

// The spread of the wait before a role asks to be replaced (G2), so a fleet that
// lost its listeners together does not start over together. A replacement that did
// not last doubles it to the max, which is what keeps a role that ends at once from
// being rebuilt in a loop.
const extenderProvideRestartMinJitter = 5 * time.Minute
const extenderProvideRestartMaxJitter = 1 * time.Hour

// The least of that wait, under the spread: no role is replaced at once, however it
// ended, so one that fails as it starts is never rebuilt as fast as it can fail.
const extenderProvideRestartFloor = 1 * time.Minute

// How long a role must have run for its replacement to start the spread over.
const extenderProvideRestartStableTimeout = 1 * time.Hour

// The control of the relay's forward sockets, stream and datagram (G2): the
// provider dial control, which refuses an address a destination name resolved
// to that is not public or is this host's own (connect
// docs/IP_SECURITY.md §2.2.4), and then the strategy's own control, if any,
// so no other control touches a refused socket.
func extenderForwardDialControl(
	next func(network string, address string, c syscall.RawConn) error,
) func(network string, address string, c syscall.RawConn) error {
	return func(network string, address string, c syscall.RawConn) error {
		if err := connect.ProviderDialControl(network, address, c); err != nil {
			return err
		}
		if next != nil {
			return next(network, address, c)
		}
		return nil
	}
}

// What one extender role is built from (G2, G3). The provider fills it from
// the network space and the device's own egress; a test replaces the ports,
// the listen seams and the operator urls through
// `DeviceLocalSettings.providerExtenderSettings`.
type deviceLocalExtenderSettings struct {
	Log connect.Logger

	// The space this extender belongs to. Its directory holds the records, its
	// node becomes the extender node, and its local state holds the identity
	// key (B1, G2).
	NetworkSpace *NetworkSpace

	// The operator patterns this extender may forward to (A5): `<host>` and
	// `*.<host>` of the space host and the migration host.
	AllowedHosts []string
	// When set, replaces the bundled lists in the whitelist (A5, A10). Nil
	// takes connect.AllSpoofDomains(), the production global list and every
	// country list.
	SpoofDomains []string

	// The identity this extender is activated under (B1), the space's
	// persisted `.extender_key` seed.
	IdentityKeySeed []byte

	// The carrier ports (A1). Tests bind ephemeral ports through them.
	TcpPort int
	UdpPort int
	DnsPort int
	// The dns carrier's tld this extender advertises; the carrier decodes it
	// and both well-known tlds (connect.ExtenderDnsTlds). Empty advertises
	// connect.DefaultDnsTld.
	DnsTld string
	// DnsPrivilegedPort also binds the dns carrier on 53 beside DnsPort (L2).
	// The provider fills it from the device setting
	// (DeviceLocalSettings.ProvideExtenderDnsPrivilegedPort), off on every app
	// and on in the sn miner. A failed 53 bind leaves the carrier on DnsPort.
	DnsPrivilegedPort bool
	// PortMapping asks the router to forward the carriers that bound to this
	// device (connect EXTENDER.md S10). The provider fills it from the device's
	// setting (DeviceLocal.GetProvideExtenderPortMapping), off on every app
	// until its user turns it on and on in the sn miner.
	PortMapping bool
	// When set, replaces the probe of whether this device has a public ipv4
	// address, which needs no mapping (connect.FamilyPublic). Tests pin it.
	PortMappingPublicAddress func() bool
	// The longest the first activation waits for the router's first answer.
	// Zero takes extenderPortMapWaitTimeout.
	PortMapWaitTimeout time.Duration
	// When set, replaces time.After as the wait between attempts to bind tcp
	// 443 while another process holds it (G2). Tests fire the retry through
	// it, and hold the role without a sleep.
	TcpRetryAfter func(wait time.Duration) <-chan time.Time

	// WebRtcCarrier serves the peer-to-peer webrtc carrier beside the socket
	// carriers (connect/EXTENDER.md S, S8; C2a): the role answers the offers
	// that reach this device's client through the exchange signaling, and the
	// activation offers the carrier. With it the role runs without tcp 443,
	// which is then one more bind failure in the status rather than the role
	// being off (G2); without it, or without a signaling manager, tcp 443
	// stays the one port the role requires. The provider fills it from the
	// device setting (DeviceLocalSettings.ProvideExtenderWebRtc), on by
	// default.
	WebRtcCarrier bool
	// SignalingManager, when set, answers the manager of the client this
	// device signals through, which is where the carrier's offers arrive and
	// the client the operator names in the record as the rendezvous. Nil, or a
	// nil answer, is a device with no signaling path, on which the carrier is
	// unavailable whatever WebRtcCarrier says.
	SignalingManager func() *connect.WebRtcManager
	// The peer connection settings of the carrier. Nil takes
	// connect.DefaultWebRtcExtenderSettings.
	WebRtcSettings *connect.WebRtcSettings

	// Asks the provider to replace this role with a new one, which is how a role
	// whose server ended, or whose tcp carrier stayed lost, comes back (G2). The
	// provider fills it. Nil leaves the role reporting what happened.
	Restart func(role *deviceLocalExtender)
	// Asks the provider to replace this role with one on a key of the network's
	// own, which is what a role whose key the operator refused as another
	// network's asks for (C2c). The provider fills it. Nil leaves the refusal in
	// the status.
	RenewKey func(role *deviceLocalExtender)
	// The spread of the wait before this role asks to be replaced, doubling
	// with each replacement that did not last (deviceLocalProvider.restartExtender).
	// Zero takes extenderProvideRestartMinJitter.
	RestartJitter time.Duration
	// When set, replaces time.After as the wait before this role asks to be
	// replaced. Tests fire it, and see the wait the role asked for.
	RestartAfter func(wait time.Duration) <-chan time.Time
	// What the activation of the role this one replaces handed over (G2), so its
	// holds and its status outlive the role. Nil starts as a new process does.
	ActivatorState *connect.ExtenderActivatorState
	// The file the activation saves to for the next process, and which the first
	// role of a process continues from (connect net_extender_activate_slot.go): a
	// family the operator still holds a record for is posted at the identity's slot
	// rather than at once, so a fleet that restarts together does not post together.
	// Empty saves nothing.
	ActivationsFile string
	// Whether this role continues from ActivationsFile. Only the first role of a
	// process does: every later one replaces a role (ActivatorState), or was asked
	// for by a change of the user's or a new key, and posts at once.
	ContinueFromSavedActivations bool
	// ConfigureActivator, when set, adjusts the activation loop's settings before
	// it is built. Tests pin when a post goes through it.
	ConfigureActivator func(settings *connect.ExtenderActivatorSettings)

	// The admission limits of this extender (EXTENDER.md A12), each a rate
	// per minute: the distinct source subnets it admits, and the actions of
	// one subnet. Zero takes the connect default; a negative value disables
	// the limit.
	AdmissionSubnetsPerMinute          int
	AdmissionActionsPerSubnetPerMinute int
	// Source prefixes exempt from both limits: the fronts of an NLayer hop,
	// which rate-limit their own clients (A12). Empty exempts nothing.
	AdmissionUnlimitedSources []netip.Prefix

	// The most peers the role's pinger pings, and the most active records the
	// space's directory keeps while the role runs (GEOMAP §2.1, D26). Zero
	// takes the connect default; a negative value is unbounded.
	PeerSampleSize       int
	MaxActiveRecordCount int

	// The family api urls the activation is posted to, and the plain api url
	// for an operator that has neither (C2, G3).
	ApiUrlV4 string
	ApiUrlV6 string
	ApiUrl   string
	// The api url whose `/hello` reports the caller address this extender is
	// published under (G3).
	HelloUrl string
	// The client jwt, read at each activation so a refresh is picked up.
	ByJwt func() string
	// What the operator said of that token, which every loop of the role that posts
	// with it shares (connect.ExtenderTokenRefusal): once the operator refuses it, as
	// it does when the network removes this client, none posts with it again. The
	// provider fills it with the one its own ping reports use, so it outlives a role
	// that is replaced. Nil leaves each loop its own.
	TokenRefusal *connect.ExtenderTokenRefusal

	// The strategy configuration every activation is posted through. The role
	// builds a direct-only strategy from it: an activation that crossed an
	// extender would tell the operator that extender's address (C2).
	ClientStrategySettings *connect.ClientStrategySettings
	// The forward dial of the relay (G2): the device's egress-aware dial, so
	// the relay never enters the device's own tunnel. The extender narrows it
	// by the client's family itself (A7). The provider gives its sockets the
	// forward's dial control (extenderForwardDialControl).
	DialContext connect.DialContextFunction
	// The udp dial of the datagram relay (A7), under the same control and
	// through the same resolver as DialContext. Nil keeps the server's own
	// dialer.
	DialPacketContext connect.DialContextFunction

	// Listen and ListenPacket, when set, bind the carriers. Tests bind
	// ephemeral loopback sockets through them.
	Listen       func(network string, address string) (net.Listener, error)
	ListenPacket func(network string, address string) (net.PacketConn, error)

	// The activation cadences (G3). Zero takes the design defaults.
	ActivateTimeout     time.Duration
	AddressCheckTimeout time.Duration
	MinBackoff          time.Duration
	MaxBackoff          time.Duration
	RequestTimeout      time.Duration

	// Now and IpVersionSupported, when set, replace the clock and the host
	// family probe of the activation loop and of the peer pinger. Tests pin
	// both.
	Now                func() time.Time
	IpVersionSupported func(ipVersion int) bool

	// ConfigurePeerPinger and ConfigurePingReporter, when set, adjust the
	// settings of the peer pinger and of the reporter its pings go to before
	// either is built (GEOMAP §2.1, §2.5). Tests pin the schedule, replace the
	// ping and post every report at once through them; production takes the
	// connect defaults.
	ConfigurePeerPinger   func(settings *connect.ExtenderPeerPingerSettings)
	ConfigurePingReporter func(settings *connect.ExtenderPingReporterSettings)

	// Whether the role serves the lag.dev measurement API (lag.dev/PLAN.md
	// C4): the device's measurements setting, read as the role starts; a
	// change while it runs reaches it through setMeasurementsEnabled. Nil
	// serves it.
	MeasurementsEnabled func() bool
	// How long the measurements setting must stay off before the activation
	// tells the operator, which withdraws the measurement name (C4, C9). Zero
	// takes extenderMeasurementOptOutHold. Tests shorten it.
	MeasurementOptOutHold time.Duration
	// The least time between two log lines of one kind of forward dial
	// failure, the stream forward's or the datagram relay's (A7). Zero takes
	// extenderForwardDialErrorLogInterval; a negative value logs every
	// failure.
	ForwardDialErrorLogInterval time.Duration

	// The tcp carrier camouflage of this extender (EXTENDER.md P7, phase 14c;
	// EXTENDER-UPDATE2 §3), the settings `connectctl extender` takes as flags.
	// Off: the provider fills none of them, so a provider extender serves and
	// activates as it always has, and only `providerExtenderSettings` turns it
	// on. CamouflageSplice is the initial posture, off for Phase A, on for
	// Phase B once this extender's records have settled, and means nothing
	// without CamouflageEnabled. CamouflageRevalidationInterval is how often the
	// borrowed names are verified again, zero for the connect default.
	CamouflageEnabled              bool
	CamouflageSplice               bool
	CamouflageRevalidationInterval time.Duration
}

// The bound dns ports of one extender as one string (F3, L2), ascending.
// Empty when the dns carrier is not listening.
func extenderDnsPortsText(dnsPorts []int) string {
	parts := []string{}
	for _, dnsPort := range dnsPorts {
		parts = append(parts, strconv.Itoa(dnsPort))
	}
	return strings.Join(parts, ",")
}

// The bind failures of one extender as one string (F3), in carrier order so
// the text is stable across reads.
func extenderListenErrorText(carrierErrs map[string]error) string {
	if len(carrierErrs) == 0 {
		return ""
	}
	parts := []string{}
	for _, carrier := range []string{
		connect.ExtenderCarrierTcp,
		connect.ExtenderCarrierQuic,
		connect.ExtenderCarrierDns,
	} {
		if err, ok := carrierErrs[carrier]; ok && err != nil {
			parts = append(parts, carrier+": "+err.Error())
		}
	}
	return strings.Join(parts, "; ")
}

// The provider extender setting of this device (F3): the value the space's
// local state stores; else, on a space that keeps no local state, the value
// SetProvideExtender set for the life of this device; else the device default,
// DeviceLocalSettings.DefaultProvideExtender. The embedder's switch is not part
// of the setting: with ProvideExtenderEnabled off the role never runs, whatever
// this reads (G1), and the status reports not_providing.
func (self *DeviceLocal) GetProvideExtender() bool {
	if asyncLocalState := self.networkSpaceAsyncLocalState(); asyncLocalState != nil {
		if provideExtender, stored := asyncLocalState.GetLocalState().getStoredProvideExtender(); stored {
			return provideExtender
		}
		return self.settings.DefaultProvideExtender
	}
	provideExtender, set := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.provideExtender, self.provideExtenderSet
	}()
	if set {
		return provideExtender
	}
	return self.settings.DefaultProvideExtender
}

// Sets the provider extender setting and applies it at once (F3, G2): stored
// in the space's local state, which keeps it across restarts, or held by this
// device for its life on a space that keeps no local state. Turning it off
// stops the extender server, the activation loop and the extender node
// together; turning it on starts them again while the device is providing. A
// hosted device never runs the role (G1), so the setter is guarded there as
// SetProvideMode is.
func (self *DeviceLocal) SetProvideExtender(provideExtender bool) {
	if self.hostedIncompatibleGuarded("SetProvideExtender") {
		return
	}
	if asyncLocalState := self.networkSpaceAsyncLocalState(); asyncLocalState != nil {
		if err := asyncLocalState.GetLocalState().SetProvideExtender(provideExtender); err != nil {
			self.log.Infof("[device]provide extender err = %s\n", err)
		}
	} else {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.provideExtender = provideExtender
			self.provideExtenderSet = true
		}()
	}
	self.log.Infof("[device]provide extender = %t\n", provideExtender)
	self.updateExtenderProvide()
}

// The router port mapping setting of this device (connect EXTENDER.md S10):
// whether the provider extender role asks the router, by PCP, NAT-PMP or UPnP,
// to forward its own ports -- tcp 443, udp 443 and udp 4053 -- to this device,
// which opens those ports on the router. The value the space's local state
// stores; else, on a space that keeps no local state, the value
// SetProvideExtenderPortMapping set for the life of this device; else the
// device default, DeviceLocalSettings.DefaultProvideExtenderPortMapping, off on
// every app and on in the sn miner (owner, 2026-11-11).
func (self *DeviceLocal) GetProvideExtenderPortMapping() bool {
	if asyncLocalState := self.networkSpaceAsyncLocalState(); asyncLocalState != nil {
		if portMapping, stored := asyncLocalState.GetLocalState().getStoredProvideExtenderPortMapping(); stored {
			return portMapping
		}
		return self.settings.DefaultProvideExtenderPortMapping
	}
	portMapping, set := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.provideExtenderPortMapping, self.provideExtenderPortMappingSet
	}()
	if set {
		return portMapping
	}
	return self.settings.DefaultProvideExtenderPortMapping
}

// Sets the router port mapping setting and applies it at once (S10): stored in
// the space's local state, which keeps it across restarts, or held by this
// device for its life on a space that keeps no local state. A running role is
// replaced by one that maps or does not, so turning the setting off removes
// what the router forwards to this device. A hosted device never runs the role
// (G1), so the setter is guarded there as SetProvideExtender is.
func (self *DeviceLocal) SetProvideExtenderPortMapping(portMapping bool) {
	if self.hostedIncompatibleGuarded("SetProvideExtenderPortMapping") {
		return
	}
	if asyncLocalState := self.networkSpaceAsyncLocalState(); asyncLocalState != nil {
		if err := asyncLocalState.GetLocalState().setProvideExtenderPortMapping(portMapping); err != nil {
			self.log.Infof("[device]provide extender port mapping err = %s\n", err)
		}
	} else {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.provideExtenderPortMapping = portMapping
			self.provideExtenderPortMappingSet = true
		}()
	}
	self.log.Infof("[device]provide extender port mapping = %t\n", portMapping)
	self.stateLock.Lock()
	provider := self.provider
	self.stateLock.Unlock()
	if provider != nil {
		provider.setExtenderPortMapping(portMapping)
	}
	self.extenderProvideMonitor.NotifyAll()
}

// The lag.dev measurements setting of this device (lag.dev/PLAN.md C4,
// decision 18): whether the provider extender role serves the measurement API,
// on until the owner opts out. The value the space's local state stores; else,
// on a space that keeps no local state, the value SetMeasurementsEnabled set
// for the life of this device; else on.
func (self *DeviceLocal) GetMeasurementsEnabled() bool {
	if asyncLocalState := self.networkSpaceAsyncLocalState(); asyncLocalState != nil {
		return asyncLocalState.GetLocalState().GetMeasurementsEnabled()
	}
	measurementsEnabled, set := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.measurementsEnabled, self.measurementsEnabledSet
	}()
	if set {
		return measurementsEnabled
	}
	return true
}

// Sets the measurements setting and applies it at once, without a restart
// (lag.dev/PLAN.md C4): stored in the space's local state, which keeps it
// across restarts and a sign-out, or held by this device for its life on a
// space that keeps no local state. Off stops the measurement API and closes
// its open sessions, and an activation asked for at once tells the operator,
// which withdraws the measurement name (C9); on serves it again, asking for
// its certificate anew. The extender role itself is the provider extender
// setting's. A hosted device never runs the role (G1), so the setter is
// guarded there as SetProvideExtender is.
func (self *DeviceLocal) SetMeasurementsEnabled(measurementsEnabled bool) {
	if self.hostedIncompatibleGuarded("SetMeasurementsEnabled") {
		return
	}
	if asyncLocalState := self.networkSpaceAsyncLocalState(); asyncLocalState != nil {
		if err := asyncLocalState.GetLocalState().SetMeasurementsEnabled(measurementsEnabled); err != nil {
			self.log.Infof("[device]measurements enabled err = %s\n", err)
		}
	} else {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.measurementsEnabled = measurementsEnabled
			self.measurementsEnabledSet = true
		}()
	}
	self.log.Infof("[device]measurements enabled = %t\n", measurementsEnabled)
	self.stateLock.Lock()
	provider := self.provider
	self.stateLock.Unlock()
	if provider != nil {
		provider.applyExtenderMeasurementsEnabled()
	}
}

// The provider extender status (F3). A device that runs no role reports a
// disabled status rather than nil, so a caller never has to branch. The state
// and reason of N3 are derived here, so every consumer -- this device, the rpc
// and every app behind it -- renders the same rule (N2).
func (self *DeviceLocal) GetExtenderProvideStatus() *ExtenderProvideStatus {
	self.stateLock.Lock()
	provider := self.provider
	closed := self.closed
	self.stateLock.Unlock()
	status := disabledExtenderProvideStatus()
	if !closed && provider != nil {
		status = provider.extenderProvideStatus()
	}
	return status.withState(self.GetProvideExtender(), self.extenderProvideProviding())
}

// The relayed traffic of the provider extender role (O2), nil whenever the
// role is not running: this build carries none, the setting is off, the device
// is not providing (or is hosted, or the embedder's switch is off), the role
// could not start in this space (the status carries why), or the device is
// closed. Nil is what tells an app there is no series to show; the role's
// status reports the same fact as Enabled.
func (self *DeviceLocal) GetExtenderStats() *ExtenderStats {
	self.stateLock.Lock()
	provider := self.provider
	closed := self.closed
	self.stateLock.Unlock()
	if closed || provider == nil {
		return nil
	}
	return provider.extenderStats()
}

// Whether this device would run the role if the setting allowed it (G1, G2):
// it is providing, the embedder's switch is on, it is not hosted -- a hosted
// device's space is shared across unrelated customers and it cannot provide at
// all -- and its space's egress is not a proxy. The role binds its carriers and
// forwards from this host, so in a space whose every other egress leaves
// through a proxy it would show this host's address beside the proxy's: a
// proxied space never takes the role (owner 2026-11-18, connect#227). The
// setting is the other half of the same condition, and N3's first two states
// are exactly these two halves.
func (self *DeviceLocal) extenderProvideProviding() bool {
	self.stateLock.Lock()
	closed := self.closed
	self.stateLock.Unlock()
	proxySettings, _ := self.networkSpace.egressProxy()
	return !closed &&
		!self.settings.HostedIncompatible &&
		proxySettings == nil &&
		self.settings.ProvideExtenderEnabled &&
		self.GetProvideEnabled()
}

// AddExtenderProvideStatusChangeListener subscribes to the provider extender
// status. The callbacks are coalesced to at most one per second by the watch
// below, which is what keeps a burst of activation and directory changes from
// becoming a burst of ui work (F3).
func (self *DeviceLocal) AddExtenderProvideStatusChangeListener(
	listener ExtenderProvideStatusChangeListener,
) Sub {
	callbackId := self.extenderProvideStatusChangeListeners.Add(listener)
	return newSub(func() {
		self.extenderProvideStatusChangeListeners.Remove(callbackId)
	})
}

// The status is built only for a listener.
func (self *DeviceLocal) extenderProvideStatusChanged() {
	listeners := self.extenderProvideStatusChangeListeners.Get()
	if len(listeners) == 0 {
		return
	}
	status := self.GetExtenderProvideStatus()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.ExtenderProvideStatusChanged(status)
		})
	}
}

// Starts or stops the extender role for the current provide state and setting
// (G2). Called after every provide change and after the setting changes, never
// with the device lock held.
//
// The wanted state is read, handed to the provider, and read again until it
// stands. A change that lands between one call's read and its hand-over runs
// its own call, which can hand its newer state over first; the older call then
// finds the state moved and hands the newer one over again, rather than
// leaving its own in force. The provider takes one hand-over at a time, so the
// state handed over last is the state wanted last, without a lock held across
// the read and the hand-over.
func (self *DeviceLocal) updateExtenderProvide() {
	self.stateLock.Lock()
	provider := self.provider
	self.stateLock.Unlock()
	if provider != nil {
		// the embedder's switch and the user's setting must both allow it (G1,
		// F3). A hosted device never runs it: its space is shared across
		// unrelated customers, and an extender published for this host would
		// name the proxy host's own address. That device cannot provide
		// either, so this is defense in depth beside the hosted provide guard.
		// The same two halves are what N3's off and not_providing states
		// report.
		wanted := func() bool {
			return self.extenderProvideProviding() && self.GetProvideExtender()
		}
		enabled := wanted()
		for {
			if hook := self.settings.testingBeforeExtenderProvideApply; hook != nil {
				hook(enabled)
			}
			provider.setExtenderEnabled(enabled)
			current := wanted()
			if current == enabled {
				break
			}
			enabled = current
		}
	}
	// the watch is woken whether or not there is a provider: the state of N3
	// follows the setting and the provide state, so a device with no provider
	// still moves between off and not_providing (N2, N3)
	self.extenderProvideMonitor.NotifyAll()
}

// watchExtenderProvideStatus emits at most one status per epoch, carrying the
// complete state (F3).
//
// It waits for a change, sleeps the epoch so a burst collapses, and only then
// re-arms and reads. Arming before the epoch would leave the next round
// already triggered by the same burst the snapshot already carries. See
// NetworkSpace.watchExtenderStatus for the same shape.
//
// deviceUpdate is the device's wake, armed by the constructor before this
// goroutine starts. Armed here instead, a change landing before the goroutine's
// first statement would close a channel nobody held yet, and a device with no
// role, which nothing else wakes, would never push it (N2).
func (self *DeviceLocal) watchExtenderProvideStatus(deviceUpdate chan struct{}) {
	roleUpdate := self.extenderProvideStatusUpdate()
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-deviceUpdate:
		case <-roleUpdate:
		}
		select {
		case <-self.ctx.Done():
			return
		case <-time.After(extenderProvideStatusEpoch):
		}
		deviceUpdate = self.extenderProvideMonitor.NotifyChannel()
		roleUpdate = self.extenderProvideStatusUpdate()
		// contain a panic to the tick: a failed emit must never end the watch,
		// which would silently stop every provider extender update
		connect.HandleError(self.extenderProvideStatusChanged)
	}
}

// A channel armed at the instant of the read, so the watch is woken when the
// running role's status changes. A device with no role waits on nil, which
// never fires; the device's own monitor carries the start.
func (self *DeviceLocal) extenderProvideStatusUpdate() chan struct{} {
	self.stateLock.Lock()
	provider := self.provider
	self.stateLock.Unlock()
	if provider == nil {
		return nil
	}
	return provider.extenderStatusUpdate()
}

// The local state of this device's space, nil when the space keeps none.
func (self *DeviceLocal) networkSpaceAsyncLocalState() *AsyncLocalState {
	if self.networkSpace == nil {
		return nil
	}
	return self.networkSpace.asyncLocalState
}

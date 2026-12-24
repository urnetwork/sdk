//go:build !ios_extension && !js

// A public name's sign-in (DESIGN-UI.md's BR5; DESIGN.md §13.7, §13.10; owner decisions 811 to 813; the TLS-SIGNIN
// plan's T11 and section 5): TlsSignIn(), made once per Sidecar, over the core's sign-in operations on the local
// backend (the root's tls_publish_rules.go: TlsSignInState, SetTlsRoutes and SetTlsInvites, and tls_publish_refile.go:
// RefileTls and TlsChargesEnded) and over ur daemon's tls.sign_in_state, tls.set_routes, tls.set_invites,
// tls.set_sign_in and tls.charges_ended on the remote one (daemon_tls.go), the operations `ur bridge public-tls` runs,
// so a desktop app shows what its daemon keeps. Every structure is JSON text.
//
//	State()                        the network's public names as last read, at once and never waiting on the core:
//	                               may_edit_rules, whether this device may set routes and invites, as the device of
//	                               an Owner, an Admin or a Network admin (§7.9), role_refused where it may not since
//	                               its member has another role, and endpoints, each with its name (tls/<port>/<host>),
//	                               host, port, url, published (this device publishes it), granted and agreed (the
//	                               network's rules grant it, every grant alike), audience, app_mode, open_routes,
//	                               visitor_pays, charges_pending (visitors' paying was turned off here, and what they
//	                               agreed to pay has not ended yet), expires_ms, and its routes ([{prefix, mode}],
//	                               "/" required where the table sets none) and invites as this device compiled them.
//	                               A read that failed lists no endpoints and carries unavailable's code and message
//	Refresh()                      reads the names again in the background; the listeners hear a change
//	AddListener(listener)          OnTlsSignInChanged once a read differs from the one before: after Refresh, an
//	                               action, a change of network, and every RefreshInterval while a listener is held;
//	                               on a Go thread
//	SetRoutes(name, routesJson)    the endpoint's whole route table, [{"prefix", "mode"}] with mode required,
//	                               optional or public, which this device's config writer saves in the tls block
//	SetInvites(name, emailsJson)   the endpoint's whole invite list, ["<email>"], saved the same way
//	SetSignIn(name, audience, visitorsPay)
//	                               re-files this device's publish of name with a new audience and visitors-pay mode
//	                               (BR5; QD-1867), open routes where the name's route table opens one under an
//	                               audience that signs visitors in: approval_pending with the approval id while `ur
//	                               approve` waits, then, the same call made again once approved, {"ok": true,
//	                               "sign_in": "saved", "charges_ended"?}. Turning visitors' paying off from ask or
//	                               required ends every visitor's charge at the endpoint at api (QD-1868) with the
//	                               person's network credential that Connected apps holds (its SetApi), and answers
//	                               charges_ended once api has. Until then it answers charges_pending and goes on
//	                               asking api by itself, at growing intervals, as long as the Sidecar runs and the
//	                               name's charges_pending stands; the same call again asks at once
//
// The writes are the person's confirmed act in the app's UI (D-CORE-13): the local core gets SidecarActConfirmed, and
// the daemon the Confirm call sent confirmed. Each acts only on a name the latest read lists for the network the
// Sidecar acts on now, and names that network: the daemon's calls in their params, and the local core's as
// SetTlsRoutes' and SetTlsInvites' network, which the core saves in alone, refusing before the save where it is
// enrolled elsewhere by then (the root's ErrTlsSignInWrongNetwork). So neither saves in a network the person did not
// see; a change of network after the save answers wrong_network as well, the save having been made in the network
// named. An action answers {"ok": true, "rules": "saved" or "unchanged", "grant_needed"?} or {"ok": false, "code",
// "message"}, the code one of:
//
//	request            the call's arguments do not parse
//	invalid            a name, route or invite the tls block refuses (the core's ErrTlsSignInRulesInvalid)
//	not_config_writer  this device is no config writer: nothing was saved, and an admin's device sets the rules;
//	                   until then the front serves every route required
//	role               the person's role may not change the access policy, which the rules are part of: nothing was
//	                   saved, and an Owner, an Admin or a Network admin sets them
//	stale              no read of the current network's names stands: the network changed, or none was read yet
//	unknown_name       the latest read lists no such name
//	not_publisher      SetSignIn on a name this device does not publish
//	approval_pending   SetSignIn's re-file waits for a person's approval, named by approval_id: nothing changed yet,
//	                   and the name serves on under its grant; the same call again once approved carries on
//	refused            SetSignIn on a publication no re-file takes: under a standing grant, raw, or one whose grant
//	                   is not its exact live grant (another grant or publisher of the name), or a requests rule that
//	                   no longer takes it; nothing was filed
//	charges_pending    SetSignIn turned visitors' paying off, and api has not ended the endpoint's charges yet: no
//	                   network credential (Connected apps' SetApi), one of another network, or api did not answer;
//	                   it goes on asking api by itself, and the same call again asks at once
//	wrong_network      the network changed while the call ran, before the save (the core's or the daemon's
//	                   refusal: nothing was saved) or after it, or the daemon acts on no network of that id
//	unsupported        the daemon predates these methods
//	unavailable        no verified config to read, no core or daemon, a failed save, or an answer that does not
//	                   parse
//	closed             the Sidecar closed; a write the close ended may still have saved
//
// grant_needed says the routes open a route the name's grant carries no open_routes for, so the front serves every
// route required until a sign-in change of the name asks for it. A write answers once the core or the daemon has,
// and the names are read again. The state and the answers carry names, routes and invites, never a token, a grant's
// bytes or a key; an answer's message is the sdk's own, never an error's text; and nothing here logs a name, an
// invite, an email or an address (I-7, I-13). The screens are the UI developer's (QD-1481). Safe for concurrent use.

package sdk

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Hears a changed sign-in state on a Go thread. A listener may close its own subscription. A listener that also has
// TlsSignInListenerDetached() hears that once, when its subscription retires: no change is admitted after it, though
// one admitted before may still be running.
type SidecarTlsSignInListener interface {
	OnTlsSignInChanged()
}

// The read and write bound, and the cadence while the screen holds a listener.
type sidecarTlsSignInSettings struct {
	// The bound on one read or write of the core or the daemon.
	CallTimeout time.Duration
	// How often the names are read again while a listener is held, which is how another device's change of the rules
	// or of a publish shows; non-positive reads only on Refresh, an action and a change of network.
	RefreshInterval time.Duration
	// How long an Off cutover asks api again, and how often, while api still answers that the endpoint asks visitors to
	// pay: its copy of the network's settings comes a moment after this device's. A non-positive wait asks once.
	ChargesEndWait     time.Duration
	ChargesEndInterval time.Duration
	// How long after SetSignIn answered charges_pending api is asked again in the background, and the bound that this
	// wait doubles up to.
	ChargesLeftInterval    time.Duration
	ChargesLeftMaxInterval time.Duration
}

// The screen's normal call bound and refresh cadence, Connected apps' own.
func defaultSidecarTlsSignInSettings() sidecarTlsSignInSettings {
	return sidecarTlsSignInSettings{
		CallTimeout:            30 * time.Second,
		RefreshInterval:        time.Minute,
		ChargesEndWait:         15 * time.Second,
		ChargesEndInterval:     time.Second,
		ChargesLeftInterval:    15 * time.Second,
		ChargesLeftMaxInterval: 5 * time.Minute,
	}
}

// The codes of the file header's list.
const (
	sidecarTlsSignInCodeRequest         = "request"
	sidecarTlsSignInCodeInvalid         = "invalid"
	sidecarTlsSignInCodeNotConfigWriter = "not_config_writer"
	sidecarTlsSignInCodeRole            = "role"
	sidecarTlsSignInCodeStale           = "stale"
	sidecarTlsSignInCodeUnknownName     = "unknown_name"
	sidecarTlsSignInCodeNotPublisher    = "not_publisher"
	sidecarTlsSignInCodeApprovalPending = "approval_pending"
	sidecarTlsSignInCodeRefused         = "refused"
	sidecarTlsSignInCodeChargesPending  = "charges_pending"
	sidecarTlsSignInCodeWrongNetwork    = "wrong_network"
	sidecarTlsSignInCodeUnsupported     = "unsupported"
	sidecarTlsSignInCodeUnavailable     = "unavailable"
	sidecarTlsSignInCodeClosed          = "closed"
)

// The daemon's sign-in methods, as daemon_tls.go names them. That file builds on the desktop legs alone, so the sdk
// keeps its own copies, which TestSidecarTlsSignInRemoteMethodsMatchTheDaemon holds to its source.
const (
	sidecarControlMethodTlsSignInState  = "tls.sign_in_state"
	sidecarControlMethodTlsSetRoutes    = "tls.set_routes"
	sidecarControlMethodTlsSetInvites   = "tls.set_invites"
	sidecarControlMethodTlsSetSignIn    = "tls.set_sign_in"
	sidecarControlMethodTlsChargesEnded = "tls.charges_ended"
)

// SetSignIn's answer once its re-file is current: the sign-in fields are saved in the grant.
const sidecarTlsSignInSaved = "saved"

// api's route that ends an endpoint's visitor charges at an Off cutover (QD-1868).
const apiEndpointChargesEndPath = "/oauth/endpoint-charges-end"

// The daemon's code for a method whose handler failed, its message the handler's error (the root's DaemonRpcFailed).
const sidecarControlCodeFailed = -32002

// tls.sign_in_state's params, as DaemonTlsSignInStateParams writes them; the daemon reads params strictly.
type sidecarControlTlsSignInStateParams struct {
	Network string `json:"network,omitempty"`
}

// tls.set_routes's params, as DaemonTlsSetRoutesParams writes them.
type sidecarControlTlsSetRoutesParams struct {
	Network string                   `json:"network,omitempty"`
	Name    string                   `json:"name"`
	Routes  []sidecar.TlsSignInRoute `json:"routes"`
}

// tls.set_invites's params, as DaemonTlsSetInvitesParams writes them.
type sidecarControlTlsSetInvitesParams struct {
	Network string   `json:"network,omitempty"`
	Name    string   `json:"name"`
	Invites []string `json:"invites"`
}

// tls.set_sign_in's params, as DaemonTlsSetSignInParams writes them.
type sidecarControlTlsSetSignInParams struct {
	Network     string `json:"network,omitempty"`
	Name        string `json:"name"`
	Audience    string `json:"audience"`
	VisitorPays string `json:"visitor_pays,omitempty"`
	OpenRoutes  bool   `json:"open_routes,omitempty"`
}

// tls.set_sign_in's reply, as DaemonTlsSetSignInReply writes it, of its publish only what SetSignIn reads.
type sidecarControlTlsSetSignInReply struct {
	ApprovalId *sidecar.Id `json:"approval_id,omitempty"`
	Publish    *struct {
		ServerNames []string `json:"server_names"`
		GrantId     string   `json:"grant_id"`
	} `json:"publish,omitempty"`
	Port         int  `json:"port,omitempty"`
	ChargesToEnd bool `json:"charges_to_end,omitempty"`
}

// tls.charges_ended's params, as DaemonTlsChargesEndedParams writes them.
type sidecarControlTlsChargesEndedParams struct {
	Network string `json:"network,omitempty"`
	Name    string `json:"name"`
	GrantId string `json:"grant_id"`
}

// What a re-file came to, as SetSignIn reads either backend's answer: the approval it waits on, or the publication's
// grant in hex, its server names and port, and whether its charges are to end at api.
type sidecarTlsSignInRefile struct {
	approvalId   string
	grantId      string
	serverNames  []string
	port         int
	chargesToEnd bool
}

// The charges that a change of a name left for api to end. Immutable.
type sidecarTlsSignInCharges struct {
	scope    sidecarTlsSignInScope
	endpoint *sidecar.TlsSignInEndpoint
	refile   *sidecarTlsSignInRefile
	// what the change was made with, nil for none: a screen lets go of it as the change answers
	api *Api
}

// POST /oauth/endpoint-charges-end's body and answer (server oauth/charge_grant.go).
type apiEndpointChargesEndArgs struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type apiEndpointChargesEndResult struct {
	GrantIds []string `json:"grant_ids"`
}

var (
	// What the core answers once its Sidecar is gone.
	errSidecarTlsSignInNoCore = errors.New("tls sign-in: this Sidecar has no core, local or remote")
	// A read whose answer is not the state the wire promises.
	errSidecarTlsSignInAnswer = errors.New("tls sign-in: the answer was invalid")
	// Arguments that are not one JSON value of the shape the call takes.
	errSidecarTlsSignInRequest = errors.New("tls sign-in: the request is malformed")
)

// What the controller reads and writes: the local core, the daemon, or a test's. network is the network the call acts
// on as the scope read it: the daemon's calls and the local core's writes name it, and the local core's read takes the
// network the core acts on, the one the scope read, a read crossed by a change of network being thrown away.
type sidecarTlsSignInCore interface {
	// The network's names with their grants and rules.
	state(ctx context.Context, network string) (*sidecar.TlsSignInState, error)
	// Sets name's whole route table, the person having confirmed it in the app's UI.
	setRoutes(ctx context.Context, network string, name string, routes []sidecar.TlsSignInRoute) (*sidecar.TlsSignInRulesResult, error)
	// Sets name's whole invite list, the same way.
	setInvites(ctx context.Context, network string, name string, invites []string) (*sidecar.TlsSignInRulesResult, error)
	// Re-files this device's own publish of endpoint with the sign-in fields, the person having confirmed it.
	setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error)
	// Records that api ended the endpoint's charges under grantId, in hex.
	chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error
}

// The sign-in core and the network reader of a Sidecar's backends: the local core's, the daemon's, or none once it
// closed. Called with the Sidecar's stateLock held, so it reads the fields directly.
func sidecarTlsSignInCoreOfWithLock(self *Sidecar) (sidecarTlsSignInCore, func() (string, uint64)) {
	switch {
	case self.closed:
	case self.local != nil:
		return &sidecarTlsSignInLocalCore{local: self.local}, sidecarConnectedAppsLocalNetwork(self.local)
	case self.remote != nil:
		return &sidecarTlsSignInRemoteCore{remote: self.remote}, sidecarTlsSignInRemoteNetwork(self.remote)
	}
	return &sidecarTlsSignInNoCore{}, func() (string, uint64) { return "", 0 }
}

// The local core's side: its sign-in operations, each write the person's confirmed act (D-CORE-13).
type sidecarTlsSignInLocalCore struct {
	local *sidecar.Sidecar
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInLocalCore) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	return self.local.TlsSignInState()
}

// See sidecarTlsSignInCore: in network alone, so a core enrolled elsewhere by the save saves nothing.
func (self *sidecarTlsSignInLocalCore) setRoutes(ctx context.Context, network string, name string, routes []sidecar.TlsSignInRoute) (*sidecar.TlsSignInRulesResult, error) {
	networkId, err := sidecarTlsSignInLocalNetworkId(network)
	if err != nil {
		return nil, err
	}
	return self.local.SetTlsRoutes(ctx, networkId, name, routes, sidecar.SidecarActConfirmed)
}

// See sidecarTlsSignInCore: in network alone, as setRoutes.
func (self *sidecarTlsSignInLocalCore) setInvites(ctx context.Context, network string, name string, invites []string) (*sidecar.TlsSignInRulesResult, error) {
	networkId, err := sidecarTlsSignInLocalNetworkId(network)
	if err != nil {
		return nil, err
	}
	return self.local.SetTlsInvites(ctx, networkId, name, invites, sidecar.SidecarActConfirmed)
}

// See sidecarTlsSignInCore: RefileTls, a pending approval answered as its id.
func (self *sidecarTlsSignInLocalCore) setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error) {
	if _, err := sidecarTlsSignInLocalNetworkId(network); err != nil {
		return nil, err
	}
	result, err := self.local.RefileTls(ctx, &sidecar.TlsRefileSettings{
		Host: endpoint.Host, Port: endpoint.Port, Audience: audience, VisitorPays: visitorPays, OpenRoutes: openRoutes,
	})
	pending := &sidecar.ApprovalPendingError{}
	if errors.As(err, &pending) {
		return &sidecarTlsSignInRefile{approvalId: pending.ApprovalId.String()}, nil
	}
	if err != nil {
		return nil, err
	}
	return &sidecarTlsSignInRefile{
		grantId: hex.EncodeToString(result.Publish.GrantId), serverNames: slices.Clone(result.Publish.ServerNames),
		port: result.Port, chargesToEnd: result.ChargesToEnd,
	}, nil
}

// See sidecarTlsSignInCore: TlsChargesEnded.
func (self *sidecarTlsSignInLocalCore) chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error {
	decoded, err := hex.DecodeString(grantId)
	if err != nil {
		return errSidecarTlsSignInAnswer
	}
	return self.local.TlsChargesEnded(endpoint.Host, endpoint.Port, decoded)
}

// The network a local write names: the one the scope read, which the core saves in alone. A scope that read none
// names no network to save in, the core's refusal.
func sidecarTlsSignInLocalNetworkId(network string) (sidecar.Id, error) {
	networkId, err := sidecar.ParseId(network)
	if err != nil {
		return sidecar.Id{}, sidecar.ErrTlsSignInWrongNetwork
	}
	return networkId, nil
}

// The daemon's side: its tls methods on the network the call names, the writes sent confirmed.
type sidecarTlsSignInRemoteCore struct {
	remote sidecarBackend
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInRemoteCore) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	reply := &sidecar.TlsSignInState{}
	params := &sidecarControlTlsSignInStateParams{Network: network}
	if err := self.remote.call(ctx, sidecarControlMethodTlsSignInState, params, false, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) setRoutes(ctx context.Context, network string, name string, routes []sidecar.TlsSignInRoute) (*sidecar.TlsSignInRulesResult, error) {
	reply := &sidecar.TlsSignInRulesResult{}
	params := &sidecarControlTlsSetRoutesParams{Network: network, Name: name, Routes: routes}
	if err := self.remote.call(ctx, sidecarControlMethodTlsSetRoutes, params, true, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) setInvites(ctx context.Context, network string, name string, invites []string) (*sidecar.TlsSignInRulesResult, error) {
	reply := &sidecar.TlsSignInRulesResult{}
	params := &sidecarControlTlsSetInvitesParams{Network: network, Name: name, Invites: invites}
	if err := self.remote.call(ctx, sidecarControlMethodTlsSetInvites, params, true, reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed. A reply naming neither an approval nor a publication
// is no answer.
func (self *sidecarTlsSignInRemoteCore) setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error) {
	reply := &sidecarControlTlsSetSignInReply{}
	params := &sidecarControlTlsSetSignInParams{Network: network, Name: endpoint.Name, Audience: audience, VisitorPays: visitorPays, OpenRoutes: openRoutes}
	if err := self.remote.call(ctx, sidecarControlMethodTlsSetSignIn, params, true, reply); err != nil {
		return nil, err
	}
	switch {
	case reply.ApprovalId != nil:
		return &sidecarTlsSignInRefile{approvalId: reply.ApprovalId.String()}, nil
	case reply.Publish == nil || reply.Publish.GrantId == "" || reply.Port <= 0:
		return nil, errSidecarTlsSignInAnswer
	}
	return &sidecarTlsSignInRefile{
		grantId: reply.Publish.GrantId, serverNames: slices.Clone(reply.Publish.ServerNames), port: reply.Port,
		chargesToEnd: reply.ChargesToEnd,
	}, nil
}

// See sidecarTlsSignInCore: the Confirm method, sent confirmed.
func (self *sidecarTlsSignInRemoteCore) chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error {
	params := &sidecarControlTlsChargesEndedParams{Network: network, Name: endpoint.Name, GrantId: grantId}
	return self.remote.call(ctx, sidecarControlMethodTlsChargesEnded, params, true, &struct{}{})
}

// A closed Sidecar's side: it reads and writes nothing.
type sidecarTlsSignInNoCore struct{}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInNoCore) state(ctx context.Context, network string) (*sidecar.TlsSignInState, error) {
	return nil, errSidecarTlsSignInNoCore
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInNoCore) setRoutes(ctx context.Context, network string, name string, routes []sidecar.TlsSignInRoute) (*sidecar.TlsSignInRulesResult, error) {
	return nil, errSidecarTlsSignInNoCore
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInNoCore) setInvites(ctx context.Context, network string, name string, invites []string) (*sidecar.TlsSignInRulesResult, error) {
	return nil, errSidecarTlsSignInNoCore
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInNoCore) setSignIn(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, audience string, visitorPays string, openRoutes bool) (*sidecarTlsSignInRefile, error) {
	return nil, errSidecarTlsSignInNoCore
}

// See sidecarTlsSignInCore.
func (self *sidecarTlsSignInNoCore) chargesEnded(ctx context.Context, network string, endpoint *sidecar.TlsSignInEndpoint, grantId string) error {
	return errSidecarTlsSignInNoCore
}

// The paired network the daemon's calls name, its revision moving each time the pairing names another. Sampled under
// the controller's stateLock, as the local reader is.
func sidecarTlsSignInRemoteNetwork(remote sidecarBackend) func() (string, uint64) {
	var selected string
	var revision uint64
	return func() (string, uint64) {
		if current := sidecarSupportNetwork(remote); current != selected {
			selected = current
			revision++
		}
		return selected, revision
	}
}

// The network a read or an action runs under, the revision moving each time it changes.
type sidecarTlsSignInScope struct {
	networkId       string
	networkRevision uint64
}

// What a read or an action captured as it began.
type sidecarTlsSignInCall struct {
	scope        sidecarTlsSignInScope
	readRevision uint64
}

// State as the app reads it: the core's sign-in state, as tls.sign_in_state also answers it, and why it is absent.
type sidecarTlsSignInState struct {
	MayEditRules bool                         `json:"may_edit_rules"`
	RoleRefused  bool                         `json:"role_refused,omitempty"`
	Endpoints    []*sidecar.TlsSignInEndpoint `json:"endpoints"`
	Unavailable  *sidecarTlsSignInUnavailable `json:"unavailable,omitempty"`
}

// Why the names are absent.
type sidecarTlsSignInUnavailable struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

const sidecarTlsSignInEmptyStateJson = `{"may_edit_rules":false,"endpoints":[]}`

// A state with no names.
func sidecarTlsSignInEmptyState() *sidecarTlsSignInState {
	return &sidecarTlsSignInState{Endpoints: []*sidecar.TlsSignInEndpoint{}}
}

// An action's answer (the file header's).
type sidecarTlsSignInAnswer struct {
	Ok          bool   `json:"ok"`
	Rules       string `json:"rules,omitempty"`
	GrantNeeded bool   `json:"grant_needed,omitempty"`
	// SetSignIn's: saved once the re-file is current, and charges_ended once api ended the endpoint's charges at an
	// Off cutover; approval_id with approval_pending
	SignIn       string `json:"sign_in,omitempty"`
	ChargesEnded bool   `json:"charges_ended,omitempty"`
	ApprovalId   string `json:"approval_id,omitempty"`
	Code         string `json:"code,omitempty"`
	Message      string `json:"message,omitempty"`
}

// The view controller of a Sidecar's public names' sign-in (the file header's).
type SidecarTlsSignIn struct {
	ctx      context.Context
	cancel   context.CancelFunc
	core     sidecarTlsSignInCore
	settings sidecarTlsSignInSettings
	after    func(time.Duration) <-chan time.Time
	wake     chan struct{}
	changed  chan struct{}

	closeOnce sync.Once

	stateLock sync.Mutex
	owner     *Sidecar
	network   func() (string, uint64)
	// moves at each write, so a read that crossed one publishes nothing
	readRevision uint64
	stateScope   sidecarTlsSignInScope
	state        *sidecarTlsSignInState
	stateJson    string
	// state is a read that succeeded under stateScope, which an action checks its name against
	stateRead bool
	listeners map[*sidecarTlsSignInListen]struct{}
	// by name, each with one worker that asks api again (endChargesLeft)
	chargesLeft map[string]*sidecarTlsSignInCharges

	removeLocalWatch func()
}

// One subscription. Two registrations of one listener close independently.
type sidecarTlsSignInListen struct {
	listener SidecarTlsSignInListener
	retired  atomic.Bool
}

// Stops admission and lets an owning adapter, as the C exports' is, begin releasing what it holds.
func (self *sidecarTlsSignInListen) retire() {
	if self.retired.Swap(true) {
		return
	}
	if owner, ok := self.listener.(interface{ TlsSignInListenerDetached() }); ok {
		connect.HandleError(owner.TlsSignInListenerDetached)
	}
}

// The public names' sign-in controller for this Sidecar. The same handle is returned after Close.
func (self *Sidecar) TlsSignIn() *SidecarTlsSignIn {
	tlsSignIn, _ := traceWithReturn(func() *SidecarTlsSignIn {
		tlsSignIn, local := func() (*SidecarTlsSignIn, *sidecar.Sidecar) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.tlsSignIn != nil {
				return self.tlsSignIn, nil
			}
			core, network := sidecarTlsSignInCoreOfWithLock(self)
			tlsSignIn := newSidecarTlsSignIn(self.ctx, self, core, network, defaultSidecarTlsSignInSettings())
			self.tlsSignIn = tlsSignIn
			if self.closed {
				tlsSignIn.cancel()
				return tlsSignIn, nil
			}
			return tlsSignIn, self.local
		}()
		if local != nil {
			tlsSignIn.watchLocalSelection(local)
		}
		return tlsSignIn
	})
	return tlsSignIn
}

// Reads the network again at each core state event, so an enrollment clears the former network's names at once.
func (self *SidecarTlsSignIn) watchLocalSelection(local *sidecar.Sidecar) {
	wake := make(chan struct{}, 1)
	remove := local.AddEventCallback(func(event sidecar.SidecarEvent) {
		if event.Kind == sidecar.SidecarEventState {
			select {
			case wake <- struct{}{}:
			default:
			}
		}
	})
	attached := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closedWithLock() {
			return false
		}
		self.removeLocalWatch = remove
		return true
	}()
	if !attached {
		remove()
		return
	}
	go connect.HandleError(func() {
		// subscribed before the first read, so an enrollment during attachment is seen
		for {
			self.refreshScope(false)
			select {
			case <-self.ctx.Done():
				return
			case <-wake:
			}
		}
	})
}

// Starts the view's workers. network reads the selected network and its revision without a call.
func newSidecarTlsSignIn(ctx context.Context, owner *Sidecar, core sidecarTlsSignInCore, network func() (string, uint64),
	settings sidecarTlsSignInSettings) *SidecarTlsSignIn {
	return newSidecarTlsSignInWith(ctx, owner, core, network, settings, time.After)
}

// Lets tests drive the listener refresh cadence.
func newSidecarTlsSignInWith(ctx context.Context, owner *Sidecar, core sidecarTlsSignInCore, network func() (string, uint64),
	settings sidecarTlsSignInSettings, after func(time.Duration) <-chan time.Time) *SidecarTlsSignIn {
	ctx, cancel := context.WithCancel(ctx)
	tlsSignIn := &SidecarTlsSignIn{
		ctx: ctx, cancel: cancel, core: core, settings: settings, after: after,
		wake: make(chan struct{}, 1), changed: make(chan struct{}, 1),
		owner: owner, network: network, state: sidecarTlsSignInEmptyState(), stateJson: sidecarTlsSignInEmptyStateJson,
		listeners: map[*sidecarTlsSignInListen]struct{}{}, chargesLeft: map[string]*sidecarTlsSignInCharges{},
	}
	go connect.HandleError(func() {
		defer tlsSignIn.close()
		tlsSignIn.run()
	})
	go connect.HandleError(tlsSignIn.notify)
	return tlsSignIn
}

// Ends the view, its reads and its listeners.
func (self *SidecarTlsSignIn) close() {
	var listens []*sidecarTlsSignInListen
	self.closeOnce.Do(func() {
		self.cancel()
		removeLocalWatch := func() func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			removeLocalWatch := self.removeLocalWatch
			self.removeLocalWatch = nil
			self.owner = nil
			self.network = nil
			self.stateScope = sidecarTlsSignInScope{}
			self.state, self.stateJson, self.stateRead = sidecarTlsSignInEmptyState(), sidecarTlsSignInEmptyStateJson, false
			for listen := range self.listeners {
				listens = append(listens, listen)
			}
			clear(self.listeners)
			clear(self.chargesLeft)
			return removeLocalWatch
		}()
		if removeLocalWatch != nil {
			removeLocalWatch()
		}
	})
	for _, listen := range listens {
		listen.retire()
	}
}

// Whether the view or its Sidecar closed. The view takes its stateLock before the Sidecar's, which Sidecar.Close and
// TlsSignIn release before they reach the view.
func (self *SidecarTlsSignIn) closedWithLock() bool {
	if self.ctx.Err() != nil {
		return true
	}
	if owner := self.owner; owner != nil {
		owner.stateLock.Lock()
		closed := owner.closed
		owner.stateLock.Unlock()
		if closed {
			return true
		}
	}
	return self.ctx.Err() != nil
}

// The network the Sidecar acts on now, with stateLock held.
func (self *SidecarTlsSignIn) scopeWithLock() sidecarTlsSignInScope {
	if self.network == nil {
		return sidecarTlsSignInScope{}
	}
	networkId, networkRevision := self.network()
	return sidecarTlsSignInScope{networkId: networkId, networkRevision: networkRevision}
}

// Keeps a changed state and wakes the listeners' worker. The caller holds stateLock.
func (self *SidecarTlsSignIn) setStateWithLock(scope sidecarTlsSignInScope, state *sidecarTlsSignInState, read bool) {
	stateJson := sidecarTlsSignInEmptyStateJson
	if encoded, err := json.Marshal(state); err == nil {
		stateJson = string(encoded)
	} else {
		state, read = sidecarTlsSignInEmptyState(), false
	}
	// a first read that lists no name says something too: that there is none
	changed := self.stateScope != scope || self.stateJson != stateJson || self.stateRead != read
	self.stateScope, self.state, self.stateJson, self.stateRead = scope, state, stateJson, read
	if changed {
		select {
		case self.changed <- struct{}{}:
		default:
		}
	}
}

// Wakes the read worker without waiting for a read in flight.
func (self *SidecarTlsSignIn) queueRefresh() {
	select {
	case self.wake <- struct{}{}:
	default:
	}
}

// The latest sign-in state as JSON (the file header's State). A change of network not read yet answers no names and
// asks for a read.
func (self *SidecarTlsSignIn) State() (string, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closedWithLock() {
		return sidecarTlsSignInEmptyStateJson, nil
	}
	if self.scopeWithLock() != self.stateScope {
		self.queueRefresh()
		return sidecarTlsSignInEmptyStateJson, nil
	}
	return self.stateJson, nil
}

// Asks the worker for a read, clearing the names first where the network changed.
func (self *SidecarTlsSignIn) Refresh() {
	self.refreshScope(true)
}

// Clears the names when the network changed and asks for a read then, or always with force.
func (self *SidecarTlsSignIn) refreshScope(force bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closedWithLock() {
		return
	}
	if scope := self.scopeWithLock(); scope != self.stateScope {
		self.setStateWithLock(scope, sidecarTlsSignInEmptyState(), false)
		force = true
	}
	if force {
		self.queueRefresh()
	}
}

// Listens for changes and asks for a read. Closing the subscription retires it at once.
func (self *SidecarTlsSignIn) AddListener(listener SidecarTlsSignInListener) Sub {
	listen := &sidecarTlsSignInListen{listener: listener}
	added := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if listener == nil || self.closedWithLock() {
			return false
		}
		self.listeners[listen] = struct{}{}
		return true
	}()
	if !added {
		listen.retire()
		return newSub(func() {})
	}
	self.Refresh()
	return newSub(func() {
		listen.retire()
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.listeners, listen)
	})
}

// Whether a screen still holds a listener.
func (self *SidecarTlsSignIn) listening() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < len(self.listeners)
}

// Reads once per wake, and on the cadence while a screen holds a listener.
func (self *SidecarTlsSignIn) run() {
	for self.ctx.Err() == nil {
		var tick <-chan time.Time
		if 0 < self.settings.RefreshInterval && self.listening() {
			tick = self.after(self.settings.RefreshInterval)
		}
		select {
		case <-self.ctx.Done():
			return
		case <-self.wake:
		case <-tick:
			if !self.listening() {
				continue
			}
		}
		self.refresh()
	}
}

// What a read or an action runs under: the network now and the read revision; false once closed. A change of network
// found here clears the former network's names first.
func (self *SidecarTlsSignIn) capture() (sidecarTlsSignInCall, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closedWithLock() {
		return sidecarTlsSignInCall{}, false
	}
	scope := self.scopeWithLock()
	if scope != self.stateScope {
		self.setStateWithLock(scope, sidecarTlsSignInEmptyState(), false)
	}
	return sidecarTlsSignInCall{scope: scope, readRevision: self.readRevision}, true
}

// Reads the names and keeps them if neither a change of network nor a write crossed the read.
func (self *SidecarTlsSignIn) refresh() {
	call, live := self.capture()
	if !live {
		return
	}
	read, err := func() (*sidecar.TlsSignInState, error) {
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
		defer cancel()
		return self.core.state(ctx, call.scope.networkId)
	}()
	var state *sidecarTlsSignInState
	if err == nil {
		var valid bool
		if state, valid = sidecarTlsSignInStateOf(read); !valid {
			err = errSidecarTlsSignInAnswer
		}
	}
	if err != nil {
		code, message := sidecarTlsSignInRefusalOf(err)
		state = sidecarTlsSignInEmptyState()
		state.Unavailable = &sidecarTlsSignInUnavailable{Code: code, Message: message}
	}
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closedWithLock() {
			return
		}
		if self.readRevision != call.readRevision || self.scopeWithLock() != call.scope {
			// a write or a change of network crossed the read: the read this asks for carries it
			self.queueRefresh()
			return
		}
		self.setStateWithLock(call.scope, state, err == nil)
	}()
}

// Tells the listeners of the newest state on this worker's Go thread, never while a read waits on the core.
func (self *SidecarTlsSignIn) notify() {
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.changed:
		}
		scope, listens := func() (sidecarTlsSignInScope, []*sidecarTlsSignInListen) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			listens := make([]*sidecarTlsSignInListen, 0, len(self.listeners))
			for listen := range self.listeners {
				listens = append(listens, listen)
			}
			return self.stateScope, listens
		}()
		for _, listen := range listens {
			admitted := func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				_, present := self.listeners[listen]
				// closed first, as it may wait on the Sidecar's lock, and the network sampled after
				return present && !self.closedWithLock() && self.scopeWithLock() == scope
			}()
			if admitted && !listen.retired.Load() {
				connect.HandleError(listen.listener.OnTlsSignInChanged)
			}
		}
	}
}

// The state a read answered, checked as the wire promises: endpoints listed, each named tls/<port>/<host> after its
// own host and port; false otherwise. The endpoints are copies, an absent route or invite list read as empty.
func sidecarTlsSignInStateOf(read *sidecar.TlsSignInState) (*sidecarTlsSignInState, bool) {
	if read == nil || read.Endpoints == nil {
		return nil, false
	}
	state := &sidecarTlsSignInState{MayEditRules: read.MayEditRules, RoleRefused: read.RoleRefused && !read.MayEditRules, Endpoints: make([]*sidecar.TlsSignInEndpoint, 0, len(read.Endpoints))}
	for _, endpoint := range read.Endpoints {
		if endpoint == nil || endpoint.Host == "" || endpoint.Port <= 0 ||
			endpoint.Name != "tls/"+strconv.Itoa(endpoint.Port)+"/"+endpoint.Host {
			return nil, false
		}
		copied := *endpoint
		copied.Routes = append([]sidecar.TlsSignInRoute{}, endpoint.Routes...)
		copied.Invites = append([]string{}, endpoint.Invites...)
		state.Endpoints = append(state.Endpoints, &copied)
	}
	return state, true
}

// The code and message of a failed read or write: the core's errors by identity, and the daemon's by its JSON-RPC
// code and, for a failed handler, its error's text, which is the core's. The messages are the sdk's own, so no name,
// route, invite or address an error's text held reaches the app (I-13).
func sidecarTlsSignInRefusalOf(err error) (string, string) {
	var refusal *sidecarControlError
	if errors.As(err, &refusal) {
		switch refusal.Code {
		case sidecarControlCodeMethodNotFound:
			return sidecarTlsSignInCodeUnsupported, "This ur daemon predates public name sign-in."
		case sidecarControlCodeFailedPrecondition:
			return sidecarTlsSignInCodeWrongNetwork, "The ur daemon acts on no such network."
		case sidecarControlCodeInvalidParams:
			return sidecarTlsSignInCodeRequest, "The ur daemon refused the request."
		case sidecarControlCodeFailed:
			switch {
			case strings.HasPrefix(refusal.Message, sidecar.ErrTlsSignInRulesInvalid.Error()),
				strings.HasPrefix(refusal.Message, sidecar.ErrTlsPublishInvalid.Error()):
				return sidecarTlsSignInCodeInvalid, "These routes, invites or sign-in settings cannot be saved."
			case strings.HasPrefix(refusal.Message, sidecar.ErrTlsPublishAbsent.Error()):
				return sidecarTlsSignInCodeNotPublisher, "This device does not publish this name. Change its sign-in on the device that does."
			case strings.HasPrefix(refusal.Message, sidecar.ErrTlsRefileRefused.Error()):
				return sidecarTlsSignInCodeRefused, "This name's sign-in cannot be changed here: publish it again with the new settings."
			}
		}
		return sidecarTlsSignInCodeUnavailable, "The ur daemon could not read or change the public names."
	}
	switch {
	case errors.Is(err, sidecar.ErrTlsSignInRulesInvalid):
		return sidecarTlsSignInCodeInvalid, "These routes or invites cannot be saved."
	case errors.Is(err, sidecar.ErrTlsSignInWrongNetwork):
		return sidecarTlsSignInCodeWrongNetwork, "The network changed before the change was saved, so nothing was saved. Read the public names again."
	case errors.Is(err, errSidecarRemoteClosed):
		return sidecarTlsSignInCodeClosed, "The Sidecar closed."
	case errors.Is(err, sidecar.ErrTlsPublishInvalid):
		return sidecarTlsSignInCodeInvalid, "These sign-in settings cannot be saved."
	case errors.Is(err, sidecar.ErrTlsPublishAbsent):
		return sidecarTlsSignInCodeNotPublisher, "This device does not publish this name. Change its sign-in on the device that does."
	case errors.Is(err, sidecar.ErrTlsRefileRefused):
		return sidecarTlsSignInCodeRefused, "This name's sign-in cannot be changed here: publish it again with the new settings."
	case errors.Is(err, sidecar.ErrTlsPublishUnavailable):
		return sidecarTlsSignInCodeUnavailable, "There is no verified config to read the public names from yet."
	case errors.Is(err, errSidecarTlsSignInAnswer):
		return sidecarTlsSignInCodeUnavailable, "The answer was invalid."
	}
	return sidecarTlsSignInCodeUnavailable, "The public names could not be read or changed."
}

// A refusal's answer.
func sidecarTlsSignInRefusal(code string, message string) *sidecarTlsSignInAnswer {
	return &sidecarTlsSignInAnswer{Code: code, Message: message}
}

// An answer as the JSON the screen reads.
func sidecarTlsSignInJson(answer *sidecarTlsSignInAnswer) (string, error) {
	encoded, err := json.Marshal(answer)
	return string(encoded), err
}

// text into value, refusing a field value does not name and anything after the one JSON value.
func sidecarTlsSignInDecodeStrict(text string, value any) error {
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return errSidecarTlsSignInRequest
	}
	return nil
}

// What an action on name runs under and the endpoint the latest read lists under that name, or the action's refusal:
// closed, no name, no read of the current network's names (stale), or a name that read does not list (unknown_name).
func (self *SidecarTlsSignIn) admit(name string) (sidecarTlsSignInCall, *sidecar.TlsSignInEndpoint, *sidecarTlsSignInAnswer) {
	if name == "" {
		return sidecarTlsSignInCall{}, nil, sidecarTlsSignInRefusal(sidecarTlsSignInCodeRequest, "Name a public name.")
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.closedWithLock() {
		return sidecarTlsSignInCall{}, nil, sidecarTlsSignInRefusal(sidecarTlsSignInCodeClosed, "The Sidecar closed.")
	}
	scope := self.scopeWithLock()
	if scope != self.stateScope || !self.stateRead {
		self.queueRefresh()
		return sidecarTlsSignInCall{}, nil, sidecarTlsSignInRefusal(sidecarTlsSignInCodeStale,
			"The public names were not read for this network yet. Read them again.")
	}
	index := slices.IndexFunc(self.state.Endpoints, func(endpoint *sidecar.TlsSignInEndpoint) bool {
		return endpoint.Name == name
	})
	if index < 0 {
		return sidecarTlsSignInCall{}, nil, sidecarTlsSignInRefusal(sidecarTlsSignInCodeUnknownName, "This network lists no such public name.")
	}
	return sidecarTlsSignInCall{scope: scope, readRevision: self.readRevision}, self.state.Endpoints[index], nil
}

// Runs a rules write the person confirmed on name, a name the latest read of the current network lists, and reads the
// names again. The answer is the write's, or closed or wrong_network where the Sidecar closed or the network changed
// while it ran.
func (self *SidecarTlsSignIn) write(name string, run func(ctx context.Context, network string) (*sidecar.TlsSignInRulesResult, error)) (string, error) {
	call, _, refusal := self.admit(name)
	if refusal != nil {
		return sidecarTlsSignInJson(refusal)
	}
	result, err := func() (*sidecar.TlsSignInRulesResult, error) {
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
		defer cancel()
		return run(ctx, call.scope.networkId)
	}()
	// whatever the write came to, a read that crossed it publishes nothing, and a new read runs
	closed, moved := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readRevision++
		self.queueRefresh()
		if self.closedWithLock() {
			return true, false
		}
		return false, self.scopeWithLock() != call.scope
	}()
	switch {
	case closed:
		return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeClosed, "The Sidecar closed."))
	case err != nil:
		return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInRefusalOf(err)))
	case moved:
		return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeWrongNetwork,
			"The network changed during the change. Read the public names again."))
	case result == nil:
		return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeUnavailable, "The answer was invalid."))
	}
	switch result.Rules {
	case sidecar.TlsSignInRulesSaved, sidecar.TlsSignInRulesUnchanged:
		return sidecarTlsSignInJson(&sidecarTlsSignInAnswer{Ok: true, Rules: result.Rules, GrantNeeded: result.GrantNeeded})
	case sidecar.TlsSignInRulesNotConfigWriter:
		if result.RoleRefused {
			return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeRole,
				"Your role can't change the access policy. Ask an Owner, an Admin or a Network admin."))
		}
		return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeNotConfigWriter,
			"This device is not a config writer: an admin's device sets the rules, and until then every route stays required."))
	}
	return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeUnavailable, "The answer was invalid."))
}

// Sets name's whole route table (the file header's SetRoutes). routesJson is [{"prefix", "mode"}].
func (self *SidecarTlsSignIn) SetRoutes(name string, routesJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var routes []sidecar.TlsSignInRoute
		if err := sidecarTlsSignInDecodeStrict(routesJson, &routes); err != nil || routes == nil {
			return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeRequest, "The routes are not a list of prefixes and modes."))
		}
		return self.write(name, func(ctx context.Context, network string) (*sidecar.TlsSignInRulesResult, error) {
			return self.core.setRoutes(ctx, network, name, routes)
		})
	})
}

// Sets name's whole invite list (the file header's SetInvites). emailsJson is ["<email>"].
func (self *SidecarTlsSignIn) SetInvites(name string, emailsJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		var invites []string
		if err := sidecarTlsSignInDecodeStrict(emailsJson, &invites); err != nil || invites == nil {
			return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeRequest, "The invites are not a list of email addresses."))
		}
		return self.write(name, func(ctx context.Context, network string) (*sidecar.TlsSignInRulesResult, error) {
			return self.core.setInvites(ctx, network, name, invites)
		})
	})
}

// Re-files this device's publish of name with audience and visitorsPay (the file header's SetSignIn): the re-file's
// approval, its successor saved, and at an Off cutover the endpoint's charges ended at api.
func (self *SidecarTlsSignIn) SetSignIn(name string, audience string, visitorsPay string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		audiences := []string{
			sidecar.TlsPublishAudienceMembers, sidecar.TlsPublishAudienceMembersDevice, sidecar.TlsPublishAudienceLink,
			sidecar.TlsPublishAudiencePublic, sidecar.TlsPublishAudienceAccounts, sidecar.TlsPublishAudienceInvited,
		}
		visitorsPays := []string{sidecar.TlsPublishVisitorPaysOff, sidecar.TlsPublishVisitorPaysAsk, sidecar.TlsPublishVisitorPaysRequired}
		if !slices.Contains(audiences, audience) || !slices.Contains(visitorsPays, visitorsPay) {
			return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeRequest, "Name an audience and a visitors-pay mode."))
		}
		call, endpoint, refusal := self.admit(name)
		if refusal != nil {
			return sidecarTlsSignInJson(refusal)
		}
		if !endpoint.Published {
			return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeNotPublisher,
				"This device does not publish this name. Change its sign-in on the device that does."))
		}
		// the grant opens routes where the name's table makes one optional or public under an audience that signs
		// visitors in (section 5: SetRoutes answers grant_needed, and SetSignIn files it)
		openRoutes := false
		if audience != sidecar.TlsPublishAudienceLink && audience != sidecar.TlsPublishAudiencePublic {
			openRoutes = slices.ContainsFunc(endpoint.Routes, func(route sidecar.TlsSignInRoute) bool {
				return route.Mode != sidecar.AclTlsRouteModeRequired.String()
			})
		}
		ctx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
		defer cancel()
		refile, err := self.core.setSignIn(ctx, call.scope.networkId, endpoint, audience, visitorsPay, openRoutes)
		if answer := self.afterWrite(call, err); answer != nil {
			return sidecarTlsSignInJson(answer)
		}
		switch {
		case refile == nil:
			return sidecarTlsSignInJson(sidecarTlsSignInRefusal(sidecarTlsSignInCodeUnavailable, "The answer was invalid."))
		case refile.approvalId != "":
			return sidecarTlsSignInJson(&sidecarTlsSignInAnswer{Code: sidecarTlsSignInCodeApprovalPending, ApprovalId: refile.approvalId,
				Message: "The change waits for approval: approve it with ur approve on an approving device, then change it again here."})
		case !refile.chargesToEnd:
			return sidecarTlsSignInJson(&sidecarTlsSignInAnswer{Ok: true, SignIn: sidecarTlsSignInSaved})
		}
		// off: api ends every visitor's charge at the endpoint, and only then is it effective (QD-1868)
		session := self.chargeSession()
		left := &sidecarTlsSignInCharges{scope: call.scope, endpoint: endpoint, refile: refile}
		if session != nil {
			left.api = session.api
		}
		if refusal := self.endCharges(ctx, session, call.scope.networkId, refile, self.settings.ChargesEndWait); refusal != nil {
			self.leaveCharges(name, left)
			return sidecarTlsSignInJson(refusal)
		}
		err = self.core.chargesEnded(ctx, call.scope.networkId, endpoint, refile.grantId)
		if err != nil {
			self.leaveCharges(name, left)
		}
		if answer := self.afterWrite(call, err); answer != nil {
			return sidecarTlsSignInJson(answer)
		}
		return sidecarTlsSignInJson(&sidecarTlsSignInAnswer{Ok: true, SignIn: sidecarTlsSignInSaved, ChargesEnded: true})
	})
}

// After a write under call: a new read runs and a read that crossed the write publishes nothing. The write's refusal,
// closed where the Sidecar closed, or wrong_network where the network changed; nil where it stands.
func (self *SidecarTlsSignIn) afterWrite(call sidecarTlsSignInCall, err error) *sidecarTlsSignInAnswer {
	closed, moved := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readRevision++
		self.queueRefresh()
		if self.closedWithLock() {
			return true, false
		}
		return false, self.scopeWithLock() != call.scope
	}()
	switch {
	case closed:
		return sidecarTlsSignInRefusal(sidecarTlsSignInCodeClosed, "The Sidecar closed.")
	case err != nil:
		return sidecarTlsSignInRefusal(sidecarTlsSignInRefusalOf(err))
	case moved:
		return sidecarTlsSignInRefusal(sidecarTlsSignInCodeWrongNetwork, "The network changed during the change. Read the public names again.")
	}
	return nil
}

// The person's network sign-in that the Sidecar's Connected apps holds (its SetApi), which BR5's Off cutover ends the
// endpoint's charges with: BR5 takes no credential of its own (the plan's section 5). nil for none.
func (self *SidecarTlsSignIn) chargeSession() *apiTeamMemberSession {
	self.stateLock.Lock()
	owner := self.owner
	self.stateLock.Unlock()
	if owner == nil {
		return nil
	}
	owner.stateLock.Lock()
	apps := owner.connectedApps
	owner.stateLock.Unlock()
	if apps == nil {
		return nil
	}
	apps.stateLock.Lock()
	api := apps.api
	apps.stateLock.Unlock()
	if api == nil {
		return nil
	}
	return api.captureTeamMemberSession()
}

// Whether api refused the end because its copy of the network's settings still has the endpoint asking visitors to pay.
func apiStillAsksVisitors(err error) bool {
	var status *connect.HttpStatusError
	return errors.As(err, &status) && status.StatusCode == http.StatusConflict
}

// Waits until api may be asked again, false once ctx ended.
func (self *SidecarTlsSignIn) waitChargesEnd(ctx context.Context) bool {
	if ctx.Err() != nil {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-self.after(self.settings.ChargesEndInterval):
		return true
	}
}

// Leaves the charges of name to its worker, which it starts where none runs.
func (self *SidecarTlsSignIn) leaveCharges(name string, left *sidecarTlsSignInCharges) {
	started := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.closedWithLock() {
			return true
		}
		_, started := self.chargesLeft[name]
		self.chargesLeft[name] = left
		return started
	}()
	if !started {
		go connect.HandleError(func() {
			self.endChargesLeft(name)
		})
	}
}

// Asks api again to end the charges that a change of name left, at growing intervals, until none are left, whoever
// ended them, or the network changed.
func (self *SidecarTlsSignIn) endChargesLeft(name string) {
	interval := self.settings.ChargesLeftInterval
	for {
		select {
		case <-self.ctx.Done():
			return
		case <-self.after(interval):
		}
		interval = min(2*interval, self.settings.ChargesLeftMaxInterval)
		left := func() *sidecarTlsSignInCharges {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			left := self.chargesLeft[name]
			if left == nil || self.closedWithLock() || self.scopeWithLock() != left.scope {
				delete(self.chargesLeft, name)
				return nil
			}
			return left
		}()
		if left == nil || self.endChargesOnce(name, left) && self.dropCharges(name, left) {
			return
		}
	}
}

// Whether left is still the newest of name, which then has none left. A change made meanwhile left newer ones.
func (self *SidecarTlsSignIn) dropCharges(name string, left *sidecarTlsSignInCharges) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.chargesLeft[name] != left {
		return false
	}
	delete(self.chargesLeft, name)
	return true
}

// One more try to end what is left of name's charges, true once none are.
func (self *SidecarTlsSignIn) endChargesOnce(name string, left *sidecarTlsSignInCharges) bool {
	ctx, cancel := context.WithTimeout(self.ctx, self.settings.CallTimeout)
	defer cancel()
	read, err := self.core.state(ctx, left.scope.networkId)
	if err != nil || read == nil {
		return false
	}
	if !slices.ContainsFunc(read.Endpoints, func(endpoint *sidecar.TlsSignInEndpoint) bool {
		return endpoint != nil && endpoint.Name == name && endpoint.ChargesPending
	}) {
		// ended by another call, or the name is unpublished, or visitors are asked to pay again
		self.Refresh()
		return true
	}
	session := self.chargeSession()
	if session == nil && left.api != nil {
		session = left.api.captureTeamMemberSession()
	}
	if self.endCharges(ctx, session, left.scope.networkId, left.refile, 0) != nil {
		return false
	}
	err = self.core.chargesEnded(ctx, left.scope.networkId, left.endpoint, left.refile.grantId)
	self.afterWrite(sidecarTlsSignInCall{scope: left.scope}, err)
	return err == nil
}

// Ends every visitor's charge at the endpoint, each server name of refile on its port, at api under session, the
// person's network sign-in, for networkId (QD-1868): nil once api answered for each, else charges_pending. It asks
// again for up to wait while api's copy of the settings still asks visitors to pay.
func (self *SidecarTlsSignIn) endCharges(ctx context.Context, session *apiTeamMemberSession, networkId string, refile *sidecarTlsSignInRefile, wait time.Duration) *sidecarTlsSignInAnswer {
	pending := func(message string) *sidecarTlsSignInAnswer {
		return sidecarTlsSignInRefusal(sidecarTlsSignInCodeChargesPending, message)
	}
	if session == nil {
		return pending("Visitors pay nothing for new connections now. Sign in under Connected apps, then change it again here to end the charges visitors already agreed to.")
	}
	claims, valid := unverifiedCredentialClaims(session.target.byJwt)
	credentialNetworkId, _ := claims["network_id"].(string)
	if !valid || claims["client_id"] != nil || credentialNetworkId == "" || !strings.EqualFold(credentialNetworkId, networkId) {
		return pending("The sign-in under Connected apps is not this network's own. Sign in to this network, then change it again here.")
	}
	if len(refile.serverNames) == 0 || refile.port <= 0 {
		return pending("The name's endpoint could not be read. Change it again here.")
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for _, host := range refile.serverNames {
		body, err := json.Marshal(&apiEndpointChargesEndArgs{Host: host, Port: refile.port})
		if err != nil {
			return pending("The charges could not be ended yet. Change it again here.")
		}
		response, err := session.send(ctx, session.api.apiUrl+apiEndpointChargesEndPath, body)
		for apiStillAsksVisitors(err) && self.waitChargesEnd(waitCtx) {
			response, err = session.send(ctx, session.api.apiUrl+apiEndpointChargesEndPath, body)
		}
		var result apiEndpointChargesEndResult
		if err != nil || json.Unmarshal(response, &result) != nil || result.GrantIds == nil {
			return pending("The charges could not be ended yet. Change it again here.")
		}
	}
	return nil
}

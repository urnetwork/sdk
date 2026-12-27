//go:build !ios_extension && !js

// The person's acts on their connected services from the apps (DESIGN-COMPUTE §15.3, §25.5, §25.6, §25.7;
// CONN-M13-10), beside List and Services (sidecar_connections.go), over the local core in process:
//
//	Connect(json, listener)  a new connection, json {"service", "features", "label", "egress", "app_link"}: the
//	                         sign-in begun at once (Connector.Begin), an error naming its code where the core refuses
//	                         (disclosure_required among them, whose text the app shows and acknowledges first, then
//	                         asks again); then the sign-in's page run through the app's browser seam (SetConnectHost)
//	                         and the listener told once how it ended. Features none named are every feature the
//	                         network's policy lists for the service. app_link: an Android app's Auth Tab holds the
//	                         verified App Link of oauth.ur.io, so the redirect is the definition's App Link; absent or
//	                         false, its private-use scheme (§25.5's Android row, Q-CONN-6). A service whose Android
//	                         client has no page, Google's, signs in through the host's Authorize instead
//	AddFeature(label, feature, listener)
//	                         one more feature of the connection labeled label, by the same sign-in
//	UseHere(label, listener) the connection another platform made, made usable on this device by its own sign-in (§25.7)
//	ToReplace()              the connections a revoked device could read (§25.7's A lost device), a JSON array: each one's
//	                         label, service and account, the device lost, whether its tokens were written anew since, and
//	                         the pages where the person removes the app first at a provider that ends no single token
//	Replace(label, listener) the connection signed in again as the same account once everything a lost device held of it is
//	                         ended (§25.7's A lost device), from any of the person's devices whichever made it (QD-1659):
//	                         every token ended at the provider before the page opens (not_revoked where one could not be,
//	                         no page opened then), or, at a provider that ends no single token, the pages where the person
//	                         removes the app first, in the page's request
//	DismissReplace(label)    the person's answer that the connection need not be replaced: it leaves ToReplace here
//	Disconnect(label)        the connection's tokens ended, the calendar links that name it removed with its repo
//	                         (§25.6): what ur disconnect does once the person confirmed it, here confirmed in the app's
//	                         UI; not_revoked where a token could not be ended, nothing removed
//	LeavePlan()              what the person's own Leave would end (§25.7's Leave and removal row, §30.6), JSON {"plans",
//	                         "connections", "links"}: every plan login and every connection as its Disconnect would go, and
//	                         the calendar links whose app passwords the person revokes at their providers. The screen shows
//	                         all of it before it asks
//	Leave(planJson, anyway)  the person's own Leave, confirmed in the app's UI: ends exactly what planJson, LeavePlan's
//	                         answer as the screen showed it, lists; refused as changed, with nothing ended, where a
//	                         connection, a login or a link stands that it does not list. JSON {"connections", "plans",
//	                         "links"} of what came of each; {"refusal": {"code": "not_revoked" | "no_copy"}, "left": {...}}
//	                         where a login was not ended, for the screen to ask again with anyway or to name the device
//	                         that can. It ends the person's logins and no membership: an Admin removes a member (DESIGN F9)
//	Answer(requestId, json)  the person's answer to an agent's connection_request card (the core's oauth_request.go),
//	                         json {"answer": "connected" | "declined" | "disclosure_required", "label"}: connected names
//	                         the member's connection that now holds what the card asked, which the core holds it to;
//	                         ErrConnectionRequestNotFound where no card waits under the id
//
// The browser seam is the one the app sets with Sidecar.SetConnectHost (sidecar_compute_host.go): its Open runs a
// sign-in's page, on requestJson {"url", "redirect_uri", "expires_at_ms", "pages"}, answering the callback its session captured,
// once ("" on a desktop, whose loopback takes the redirect; an error where the person left); its Authorize is Android's
// AuthorizationClient, on {"service", "client_id", "account", "scopes", "interactive"}, answering {"access_token",
// "expires_in_seconds", "scopes"} or {"error": "consent_required" | "account_missing" | "declined"}, which this file's
// hand-off (sidecarConnectHostAdapter) installs as the core's ConnectAuthorizer; with "revoke": true beside the account and
// scopes it runs AuthorizationClient's revokeAccess() instead (Disconnect and Replace), answering {} once the account's grant
// is ended.
//
// Each act is the person's in the app's UI (D-CORE-13), filed with the core as their confirmed act. The listener hears
// the end once, as JSON: {"connection": {...}, "features_off": [...]} where the sign-in connected, else {"refusal":
// {"code", ...}}, the daemon's shapes (oauth_daemon.go), so an app reads one shape from either. An app on a desktop's
// daemon hands each act to the daemon as the person's confirmed one (sidecar_connections_remote.go): the daemon runs the
// sign-in and its loopback takes the redirect, and the app's Open only opens the page; an act refused before its page was
// sent is the act's error, as in process. A reading
// for Disconnect: the plan is read and carried out in one call, so the links removed are those standing then, which
// the app's screen lists beside the connection. Safe for concurrent use.

package sdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

var (
	// No browser seam to run a sign-in's page in: the app sets one with SetConnectHost first.
	errSidecarConnectNoHost = errors.New("connections: no browser seam: the app sets one with SetConnectHost")
	// The request's JSON does not read.
	errSidecarConnectRequest = errors.New("connections: the request does not read")
	// The browser seam answered no callback: the person left the sign-in.
	errSidecarConnectLeft = fmt.Errorf("%w: the sign-in's page was left", sidecar.ErrConnectDeclined)
)

// What a sign-in tells the app, once, when it ends (see the file header).
type SidecarConnectListener interface {
	ConnectEnded(resultJson string)
}

// What a sign-in's page is opened on.
type sidecarConnectOpen struct {
	Url         string `json:"url"`
	RedirectUri string `json:"redirect_uri"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
	// Replace, at a provider that ends no single token: where the person removes the app before they sign in here.
	Pages []*sidecar.ServiceRevocationPage `json:"pages,omitempty"`
}

// Connect's json.
type sidecarConnectRequest struct {
	Service  string                   `json:"service"`
	Features []string                 `json:"features,omitempty"`
	Label    string                   `json:"label,omitempty"`
	Egress   sidecar.AclComputeEgress `json:"egress,omitempty"`
	AppLink  bool                     `json:"app_link,omitempty"`
}

func init() {
	sidecarConnectHostAdapter = adaptSidecarConnectHost
}

// CONN-M13-10's hand-off of the app's browser seam to the local core (sidecar_compute_host.go): its Authorize installed
// as the core's ConnectAuthorizer, nil taking the core's away. A core without the connect component has nothing to
// take it, and refuses every sign-in as it would. The core asks Open nothing: the acts below run the sign-in's page
// through the host themselves.
func adaptSidecarConnectHost(local *sidecar.Sidecar, host SidecarConnectHost) {
	var authorizer sidecar.ConnectAuthorizer
	if host != nil {
		authorizer = &sidecarConnectAuthorizer{host: host}
	}
	local.InstallConnectAuthorizer(authorizer)
}

// The browser seam the app set; nil for none.
func (self *SidecarConnections) host() SidecarConnectHost {
	if self.owner == nil {
		return nil
	}
	host, _, _ := self.owner.computeHosts()
	return host
}

// Google's AuthorizationClient behind the app's host (sidecar.ConnectAuthorizer).
type sidecarConnectAuthorizer struct {
	host SidecarConnectHost
}

// What the host's Authorize answers.
type sidecarConnectAuthorized struct {
	AccessToken      string   `json:"access_token"`
	ExpiresInSeconds int64    `json:"expires_in_seconds"`
	Scopes           []string `json:"scopes"`
	Error            string   `json:"error"`
}

// See sidecar.ConnectAuthorizer: the request as JSON to the host, its answer read back strictly; the token's bytes
// handed to the core, which holds them for one call.
func (self *sidecarConnectAuthorizer) Authorize(ctx context.Context, request *sidecar.ConnectAuthorizeRequest) (*sidecar.ConnectAuthorization, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(map[string]any{
		"service":     request.Service,
		"client_id":   request.ClientId,
		"account":     request.Account,
		"scopes":      request.Scopes,
		"interactive": request.Interactive,
	})
	if err != nil {
		return nil, err
	}
	answer, err := self.host.Authorize(string(encoded))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", sidecar.ErrConnectDeclined, err)
	}
	authorized := &sidecarConnectAuthorized{}
	decoder := json.NewDecoder(bytes.NewReader([]byte(answer)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(authorized); err != nil {
		return nil, fmt.Errorf("%w: the host's answer does not read", sidecar.ErrConnectDeclined)
	}
	switch authorized.Error {
	case "":
	case "consent_required":
		return nil, sidecar.ErrConnectConsentRequired
	case "account_missing":
		return nil, sidecar.ErrConnectAccountMissing
	default:
		return nil, sidecar.ErrConnectDeclined
	}
	if authorized.AccessToken == "" || authorized.ExpiresInSeconds < 0 {
		return nil, fmt.Errorf("%w: the host answered no token", sidecar.ErrConnectDeclined)
	}
	return &sidecar.ConnectAuthorization{
		AccessToken: []byte(authorized.AccessToken),
		ExpiresIn:   time.Duration(authorized.ExpiresInSeconds) * time.Second,
		Scopes:      authorized.Scopes,
	}, nil
}

// See sidecar.ConnectAccessRevoker: revokeAccess() behind the host's Authorize, asked with "revoke" (see the file header).
// A phone that holds no such account answers account_missing, which the core reads as nothing to end here.
func (self *sidecarConnectAuthorizer) RevokeAccess(ctx context.Context, request *sidecar.ConnectRevokeAccessRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	encoded, err := json.Marshal(map[string]any{
		"service":   request.Service,
		"client_id": request.ClientId,
		"account":   request.Account,
		"scopes":    request.Scopes,
		"revoke":    true,
	})
	if err != nil {
		return err
	}
	answer, err := self.host.Authorize(string(encoded))
	if err != nil {
		return fmt.Errorf("%w: %w", sidecar.ErrConnectDeclined, err)
	}
	revoked := &struct {
		Error string `json:"error"`
	}{}
	decoder := json.NewDecoder(bytes.NewReader([]byte(answer)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(revoked); err != nil {
		return fmt.Errorf("%w: the host's answer does not read", sidecar.ErrConnectDeclined)
	}
	switch revoked.Error {
	case "":
		return nil
	case "account_missing":
		return sidecar.ErrConnectAccountMissing
	}
	return sidecar.ErrConnectDeclined
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarConnections) ctx() context.Context {
	if self.args != nil && self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// The local core, or the error that stands for it: ErrSidecarComputeNotBuilt without one, ErrSidecarClosed once its
// owner closed (as List's read checks it).
func (self *SidecarConnections) local() (*sidecar.Sidecar, error) {
	if self.args == nil || self.args.local == nil {
		return nil, ErrSidecarComputeNotBuilt
	}
	if self.owner != nil {
		self.owner.stateLock.Lock()
		closed := self.owner.closed
		self.owner.stateLock.Unlock()
		if err := sidecarConnectionsReadError(self.ctx(), closed); err != nil {
			return nil, err
		}
	}
	return self.args.local, nil
}

// The local core and the browser seam a sign-in runs through, refused before anything is read where either is missing.
func (self *SidecarConnections) signIn() (*sidecar.Sidecar, SidecarConnectHost, error) {
	local, err := self.local()
	if err != nil {
		return nil, nil, err
	}
	host := self.host()
	if host == nil {
		return nil, nil, errSidecarConnectNoHost
	}
	return local, host, nil
}

// A new connection's args for request, features the ones asked: the person's confirmed act, the private-use scheme
// unless the app's Auth Tab holds the verified App Link.
func sidecarConnectNewArgs(request *sidecarConnectRequest, features []string) *sidecar.ConnectArgs {
	return &sidecar.ConnectArgs{Origin: sidecar.SidecarActConfirmed, Purpose: sidecar.ConnectPurposeNew, ServiceId: request.Service,
		Features: features, Label: request.Label, Egress: request.Egress, AndroidScheme: !request.AppLink}
}

// Connect's json, refused where it does not read or names no service.
func readSidecarConnectRequest(requestJson string) (*sidecarConnectRequest, error) {
	request := &sidecarConnectRequest{}
	decoder := json.NewDecoder(bytes.NewReader([]byte(requestJson)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(request); err != nil || request.Service == "" {
		return nil, errSidecarConnectRequest
	}
	return request, nil
}

// A new connection, the person's act in the app (see the file header).
func (self *SidecarConnections) Connect(requestJson string, listener SidecarConnectListener) error {
	return traceWithError(func() error {
		if remote := self.remote(); remote != nil {
			return self.connectRemote(remote, requestJson, listener)
		}
		local, host, err := self.signIn()
		if err != nil {
			return err
		}
		request, err := readSidecarConnectRequest(requestJson)
		if err != nil {
			return err
		}
		features := request.Features
		if len(features) == 0 {
			services, err := sidecar.SettledConnectionRead(self.ctx(), local, local.ConnectionServices)
			if err != nil {
				return err
			}
			for _, service := range services {
				if service.Id != request.Service {
					continue
				}
				for _, feature := range service.Features {
					features = append(features, feature.Name)
				}
			}
		}
		return self.begin(local, host, sidecarConnectNewArgs(request, features), listener)
	})
}

// One more feature of the connection labeled label, the person's act in the app.
func (self *SidecarConnections) AddFeature(label string, feature string, listener SidecarConnectListener) error {
	return traceWithError(func() error {
		if remote := self.remote(); remote != nil {
			return self.signInRemote(remote, sidecar.DaemonMethodConnectionsConnect, &sidecar.DaemonConnectionConnectParams{
				Network: sidecarSupportNetwork(remote), Purpose: sidecar.ConnectPurposeAddFeature, Label: label, Features: []string{feature}}, listener)
		}
		local, host, err := self.signIn()
		if err != nil {
			return err
		}
		view, err := sidecarConnectionView(self.ctx(), local, label)
		if err != nil {
			return err
		}
		return self.begin(local, host, &sidecar.ConnectArgs{Origin: sidecar.SidecarActConfirmed, Purpose: sidecar.ConnectPurposeAddFeature,
			RepoId: view.RepoId, Features: []string{feature}}, listener)
	})
}

// The connection labeled label made usable on this device, the person's act in the app (§25.7).
func (self *SidecarConnections) UseHere(label string, listener SidecarConnectListener) error {
	return traceWithError(func() error {
		if remote := self.remote(); remote != nil {
			return self.signInRemote(remote, sidecar.DaemonMethodConnectionsConnect, &sidecar.DaemonConnectionConnectParams{
				Network: sidecarSupportNetwork(remote), Purpose: sidecar.ConnectPurposeUseHere, Label: label}, listener)
		}
		local, host, err := self.signIn()
		if err != nil {
			return err
		}
		view, err := sidecarConnectionView(self.ctx(), local, label)
		if err != nil {
			return err
		}
		return self.begin(local, host, &sidecar.ConnectArgs{Origin: sidecar.SidecarActConfirmed, Purpose: sidecar.ConnectPurposeUseHere,
			RepoId: view.RepoId, Label: label}, listener)
	})
}

// The connection labeled label replaced, the person's act in the app (see the file header).
func (self *SidecarConnections) Replace(label string, listener SidecarConnectListener) error {
	return traceWithError(func() error {
		if remote := self.remote(); remote != nil {
			return self.signInRemote(remote, sidecar.DaemonMethodConnectionsConnect, &sidecar.DaemonConnectionConnectParams{
				Network: sidecarSupportNetwork(remote), Purpose: sidecar.ConnectPurposeReplace, Label: label}, listener)
		}
		local, host, err := self.signIn()
		if err != nil {
			return err
		}
		ctx := self.ctx()
		view, err := sidecarConnectionView(ctx, local, label)
		if err != nil {
			return err
		}
		replace, err := local.ConnectionReplace()
		if err != nil {
			return err
		}
		replacing, err := replace.Begin(ctx, &sidecar.ConnectionReplaceArgs{Origin: sidecar.SidecarActConfirmed, RepoId: view.RepoId,
			AndroidScheme: true})
		if err != nil {
			return err
		}
		self.run(local, listener, func(view func(label string) (*sidecar.ConnectionView, error)) (*sidecar.DaemonConnectionConnected, error) {
			if replacing.Flow == nil {
				// an Android phone's Google connection, usable again already
				return sidecarConnectShown(label, nil, view), nil
			}
			return sidecarConnectRun(ctx, replacing.Flow, replacing.Pages, host, view)
		})
		return nil
	})
}

// The connections a revoked device could read, as the app offers to replace them (see the file header).
func (self *SidecarConnections) ToReplace() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if remote := self.remote(); remote != nil {
			views, err := sidecarConnectionReplacesListed(self.ctx(), remote)
			if err != nil {
				return "", err
			}
			offers := make([]*sidecar.ConnectionReplaceOffer, 0, len(views))
			for _, view := range views {
				offers = append(offers, sidecarConnectionOfferOf(view))
			}
			data, err := json.Marshal(offers)
			return string(data), err
		}
		local, err := self.local()
		if err != nil {
			return "", err
		}
		replace, err := local.ConnectionReplace()
		if err != nil {
			return "", err
		}
		offers, err := sidecar.SettledConnectionRead(self.ctx(), local, replace.Offers)
		if err != nil {
			return "", err
		}
		data, err := json.Marshal(offers)
		return string(data), err
	})
}

// The connections among what a daemon says a removed device could still sign in to; its calendars are the page's alone.
func sidecarConnectionReplacesListed(ctx context.Context, remote sidecarBackend) ([]*sidecar.ConnectionReplaceView, error) {
	views := []*sidecar.ConnectionReplaceView{}
	refusal, err := sidecarConnectionsCallInto(ctx, remote, sidecar.DaemonMethodConnectionsReplaceLs,
		&sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)}, false, &views)
	if err != nil {
		return nil, err
	}
	if refusal != nil {
		return nil, sidecarConnectionsRefused(refusal)
	}
	return slices.DeleteFunc(views, func(view *sidecar.ConnectionReplaceView) bool {
		return view == nil || view.Kind != sidecar.ReplaceKindConnection
	}), nil
}

// view as the core in process offers it.
func sidecarConnectionOfferOf(view *sidecar.ConnectionReplaceView) *sidecar.ConnectionReplaceOffer {
	offer := &sidecar.ConnectionReplaceOffer{
		ConnectionToReplace: sidecar.ConnectionToReplace{
			RepoId: view.RepoId, Label: view.Label, Service: view.Service, Account: view.Account, Reason: sidecar.ConnectionReplaceReason(view.Reason),
		},
		SidecarId: view.SidecarId, Compromise: view.Compromise, AtMs: view.AtMs, Renewed: view.Renewed, KeepsOld: view.KeepsOld,
		ServiceName: view.ServiceName, Here: view.Here,
	}
	if view.Page != "" {
		offer.Pages = []*sidecar.ServiceRevocationPage{{Url: view.Page}}
	}
	return offer
}

// The person's answer that the connection labeled label need not be replaced (see the file header).
func (self *SidecarConnections) DismissReplace(label string) error {
	return traceWithError(func() error {
		if remote := self.remote(); remote != nil {
			views, err := sidecarConnectionReplacesListed(self.ctx(), remote)
			if err != nil {
				return err
			}
			index := slices.IndexFunc(views, func(view *sidecar.ConnectionReplaceView) bool { return view.Label == label })
			if index < 0 {
				return sidecar.ErrConnectionNotFound
			}
			return actRemoteSidecarConnections(self.ctx(), remote, sidecar.DaemonMethodConnectionsReplaceDismiss,
				&sidecar.DaemonConnectionReplaceDismissParams{Network: sidecarSupportNetwork(remote), RepoId: views[index].RepoId}, &struct{}{})
		}
		local, err := self.local()
		if err != nil {
			return err
		}
		ctx := self.ctx()
		view, err := sidecarConnectionView(ctx, local, label)
		if err != nil {
			return err
		}
		replace, err := local.ConnectionReplace()
		if err != nil {
			return err
		}
		return replace.Dismiss(ctx, sidecar.SidecarActConfirmed, view.RepoId)
	})
}

// The member's connection labeled label, read again while only what the read rests on moved.
func sidecarConnectionView(ctx context.Context, local *sidecar.Sidecar, label string) (*sidecar.ConnectionView, error) {
	return sidecar.SettledConnectionRead(ctx, local, func(ctx context.Context) (*sidecar.ConnectionView, error) {
		return local.ConnectionViewByLabel(ctx, label)
	})
}

// Begins args's sign-in, refused at once as the core refuses it, then runs it through the host on its own goroutine,
// the listener told once how it ended.
func (self *SidecarConnections) begin(local *sidecar.Sidecar, host SidecarConnectHost, args *sidecar.ConnectArgs, listener SidecarConnectListener) error {
	connector, err := local.Connector()
	if err != nil {
		return err
	}
	ctx := self.ctx()
	flow, err := connector.Begin(ctx, args)
	if errors.Is(err, sidecar.ErrConnectAuthorizationClient) {
		return self.authorize(local, connector, args, listener)
	}
	if err != nil {
		return err
	}
	self.run(local, listener, func(view func(label string) (*sidecar.ConnectionView, error)) (*sidecar.DaemonConnectionConnected, error) {
		return sidecarConnectRun(ctx, flow, nil, host, view)
	})
	return nil
}

// Runs a sign-in to its end on its own goroutine, handing it the consenting member's view of a connection by its label,
// and tells the listener once how it ended.
func (self *SidecarConnections) run(local *sidecar.Sidecar, listener SidecarConnectListener,
	signIn func(view func(label string) (*sidecar.ConnectionView, error)) (*sidecar.DaemonConnectionConnected, error)) {
	go func() {
		connected, err := signIn(func(label string) (*sidecar.ConnectionView, error) {
			return sidecarConnectionView(self.ctx(), local, label)
		})
		if listener != nil {
			listener.ConnectEnded(sidecarConnectReply(connected, err))
		}
	}()
}

// args's sign-in where this phone's client has no page (§25.5's Android row): the host's AuthorizationClient, on its own
// goroutine since the person may be reading its consent. A feature is not added this way, and is refused.
func (self *SidecarConnections) authorize(local *sidecar.Sidecar, connector *sidecar.Connector, args *sidecar.ConnectArgs, listener SidecarConnectListener) error {
	ctx := self.ctx()
	switch args.Purpose {
	case sidecar.ConnectPurposeNew:
		self.run(local, listener, func(view func(label string) (*sidecar.ConnectionView, error)) (*sidecar.DaemonConnectionConnected, error) {
			result, err := connector.ConnectAndroid(ctx, &sidecar.ConnectAndroidArgs{Origin: args.Origin, Service: args.ServiceId,
				Features: args.Features, Label: args.Label, Egress: args.Egress})
			if err != nil {
				return nil, err
			}
			return sidecarConnectShown(result.Entry.Connection.Label, result.FeaturesOff, view), nil
		})
		return nil
	case sidecar.ConnectPurposeUseHere:
		client, err := local.ConnectionClient()
		if err != nil {
			return err
		}
		self.run(local, listener, func(view func(label string) (*sidecar.ConnectionView, error)) (*sidecar.DaemonConnectionConnected, error) {
			if _, err := client.UseHere(ctx, &sidecar.ConnectionUseHereArgs{Origin: args.Origin, RepoId: args.RepoId}); err != nil {
				return nil, err
			}
			return sidecarConnectShown(args.Label, nil, view), nil
		})
		return nil
	}
	return sidecar.ErrConnectAuthorizationClient
}

// What the app is told of a connection that stands: its view where it reads, and the features left off.
func sidecarConnectShown(label string, featuresOff []string, view func(label string) (*sidecar.ConnectionView, error)) *sidecar.DaemonConnectionConnected {
	connected := &sidecar.DaemonConnectionConnected{FeaturesOff: append([]string{}, featuresOff...)}
	if view != nil {
		if shown, err := view(label); err == nil {
			connected.Connection = shown
		}
	}
	return connected
}

// A sign-in as the SDK runs it: *sidecar.ConnectFlow, or a test's.
type sidecarConnectFlow interface {
	AuthorizationUrl() string
	RedirectUri() string
	Request() *sidecar.ConnectRequest
	Loopback() *sidecar.ConnectLoopback
	Wait(ctx context.Context) (*sidecar.ConnectResult, error)
	Complete(ctx context.Context, redirectUrl string) (*sidecar.ConnectResult, error)
	Close()
}

// Runs flow's page through host once: on a desktop the loopback takes the redirect and host only opens the page; else
// the callback host's session captured completes the flow, once. pages are where the person removes the app first, for a
// Replace. The connection it made is read back as the consenting member's view (view).
func sidecarConnectRun(ctx context.Context, flow sidecarConnectFlow, pages []*sidecar.ServiceRevocationPage, host SidecarConnectHost, view func(label string) (*sidecar.ConnectionView, error)) (*sidecar.DaemonConnectionConnected, error) {
	defer flow.Close()
	open := &sidecarConnectOpen{Url: flow.AuthorizationUrl(), RedirectUri: flow.RedirectUri(), Pages: pages}
	if request := flow.Request(); request != nil {
		open.ExpiresAtMs = request.ExpiresAt().UnixMilli()
	}
	encoded, err := json.Marshal(open)
	if err != nil {
		return nil, err
	}
	var result *sidecar.ConnectResult
	if flow.Loopback() != nil {
		if _, err := host.Open(string(encoded)); err != nil {
			return nil, errSidecarConnectLeft
		}
		result, err = flow.Wait(ctx)
	} else {
		callback, openErr := host.Open(string(encoded))
		if openErr != nil || callback == "" {
			return nil, errSidecarConnectLeft
		}
		if _, parseErr := url.Parse(callback); parseErr != nil {
			return nil, sidecar.ErrConnectRedirect
		}
		result, err = flow.Complete(ctx, callback)
	}
	if err != nil {
		return nil, err
	}
	if result.Entry == nil || result.Entry.Connection == nil {
		return sidecarConnectShown("", result.FeaturesOff, nil), nil
	}
	return sidecarConnectShown(result.Entry.Connection.Label, result.FeaturesOff, view), nil
}

// The listener's JSON for an end: the connection, or the refusal (see the file header).
func sidecarConnectReply(connected *sidecar.DaemonConnectionConnected, err error) string {
	var value any = connected
	if err != nil {
		reply := sidecar.NewDaemonConnectionRefusalReply(err)
		if reply == nil {
			reply = &sidecar.DaemonConnectionRefusalReply{Refusal: &sidecar.DaemonConnectionRefusal{Code: sidecar.DaemonConnectionCodeUnavailable}}
		}
		value = reply
	}
	data, marshalErr := json.Marshal(value)
	if marshalErr != nil {
		return `{"refusal":{"code":"unavailable"}}`
	}
	return string(data)
}

// The connection labeled label disconnected, the person's act in the app (see the file header).
func (self *SidecarConnections) Disconnect(label string) error {
	return traceWithError(func() error {
		if remote := self.remote(); remote != nil {
			return self.disconnectRemote(remote, label)
		}
		local, err := self.local()
		if err != nil {
			return err
		}
		ctx := self.ctx()
		view, err := sidecarConnectionView(ctx, local, label)
		if err != nil {
			return err
		}
		disconnect, err := local.ConnectionDisconnect()
		if err != nil {
			return err
		}
		plan, err := disconnect.Plan(ctx, view.RepoId)
		if err != nil {
			return err
		}
		linkRepoIds := []sidecar.Id{}
		for _, link := range plan.Links {
			linkRepoIds = append(linkRepoIds, link.RepoId)
		}
		_, err = disconnect.Disconnect(ctx, &sidecar.ConnectionDisconnectRunArgs{Origin: sidecar.SidecarActConfirmed, RepoId: view.RepoId,
			LinkRepoIds: linkRepoIds})
		return err
	})
}

// What the person's own Leave would end now, for the screen to show before it asks (see the file header).
func (self *SidecarConnections) LeavePlan() (string, error) {
	return traceWithReturnError(func() (string, error) {
		plan := &sidecar.ConnectionLeavePlan{}
		if remote := self.remote(); remote != nil {
			if refusal, err := sidecarConnectionsCallInto(self.ctx(), remote, sidecar.DaemonMethodConnectionsLeavePlan,
				&sidecar.DaemonConnectionsParams{Network: sidecarSupportNetwork(remote)}, false, plan); err != nil {
				return "", err
			} else if refusal != nil {
				return "", sidecarConnectionsRefused(refusal)
			}
		} else {
			local, err := self.local()
			if err != nil {
				return "", err
			}
			leave, err := local.ConnectionLeave()
			if err != nil {
				return "", err
			}
			if plan, err = sidecar.SettledConnectionRead(self.ctx(), local, leave.Plan); err != nil {
				return "", err
			}
		}
		data, err := json.Marshal(plan)
		return string(data), err
	})
}

// The person's own Leave of what planJson lists, their act in the app (see the file header).
func (self *SidecarConnections) Leave(planJson string, anyway bool) (string, error) {
	return traceWithReturnError(func() (string, error) {
		plan := &sidecar.ConnectionLeavePlan{}
		if err := json.Unmarshal([]byte(planJson), plan); err != nil || plan.Connections == nil {
			return "", errSidecarConnectRequest
		}
		left := &sidecar.ConnectionLeaving{}
		var refusal *sidecar.DaemonConnectionRefusalReply
		if remote := self.remote(); remote != nil {
			var err error
			if refusal, err = sidecarConnectionsCallApart(self.ctx(), remote, sidecar.DaemonMethodConnectionsLeave, &sidecar.DaemonConnectionLeaveParams{
				Network: sidecarSupportNetwork(remote), RepoIds: plan.RepoIds(), LinkRepoIds: plan.LinkRepoIds(), Anyway: anyway}, left); err != nil {
				return "", err
			}
		} else {
			local, err := self.local()
			if err != nil {
				return "", err
			}
			leave, err := local.ConnectionLeave()
			if err != nil {
				return "", err
			}
			left, err = leave.Leave(self.ctx(), &sidecar.ConnectionLeaveArgs{Origin: sidecar.SidecarActConfirmed, RepoIds: plan.RepoIds(),
				LinkRepoIds: plan.LinkRepoIds(), Anyway: anyway})
			if err != nil {
				if refusal = sidecar.NewDaemonConnectionRefusalReply(err); refusal == nil {
					return "", err
				}
				refusal.Left = left
			}
		}
		var reply any = left
		if refusal != nil {
			if refusal.Left == nil {
				return "", sidecarConnectionsRefused(refusal)
			}
			reply = refusal
		}
		if self.owner != nil {
			// a login that ended leaves the plans' screen too
			self.owner.Plans().completed(nil)
		}
		data, err := json.Marshal(reply)
		return string(data), err
	})
}

// The daemon behind a remote backend, nil where the core runs in process.
func (self *SidecarConnections) remote() sidecarBackend {
	if self.args == nil || self.args.local != nil {
		return nil
	}
	return self.args.remote
}

// A refusal with nothing done, by the code the daemon and the core name it by.
type sidecarConnectionsRefusalError struct {
	code string
	// the core's error of the same refusal, nil where the code names more than one
	cause error
}

// Names the code alone.
func (self *sidecarConnectionsRefusalError) Error() string {
	return "connections: refused: " + self.code
}

// The core's error an act in process answers for the same refusal.
func (self *sidecarConnectionsRefusalError) Unwrap() error {
	return self.cause
}

// One connections method through remote: a refusal's reply, else the answer into result.
func sidecarConnectionsCallInto(ctx context.Context, remote sidecarBackend, method string, params any, confirmed bool, result any) (*sidecar.DaemonConnectionRefusalReply, error) {
	return sidecarConnectionsCallBy(ctx, remote.call, method, params, confirmed, result)
}

// sidecarConnectionsCallInto by call, a session's.
func sidecarConnectionsCallBy(ctx context.Context, call sidecarControlCall, method string, params any, confirmed bool, result any) (*sidecar.DaemonConnectionRefusalReply, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	raw := json.RawMessage{}
	if err := call(ctx, method, params, confirmed, &raw); err != nil {
		return nil, err
	}
	return readSidecarConnectionsReply(raw, result)
}

// A connections method's reply: a refusal, else the answer into result.
func readSidecarConnectionsReply(raw json.RawMessage, result any) (*sidecar.DaemonConnectionRefusalReply, error) {
	refusal := &sidecar.DaemonConnectionRefusalReply{}
	if json.Unmarshal(raw, refusal) == nil && refusal.Refusal != nil && refusal.Refusal.Code != "" {
		return refusal, nil
	}
	return nil, json.Unmarshal(raw, result)
}

// The person's answer to an agent's connection_request card, their act in the app (see the file header).
func (self *SidecarConnections) Answer(requestId string, answerJson string) error {
	return traceWithError(func() error {
		answer := &sidecar.ConnectionRequestAnswer{}
		decoder := json.NewDecoder(bytes.NewReader([]byte(answerJson)))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(answer); err != nil || requestId == "" {
			return errSidecarConnectRequest
		}
		if remote := self.remote(); remote != nil {
			refusal, err := sidecarConnectionsCallInto(self.ctx(), remote, sidecar.DaemonMethodConnectionsAnswer, &sidecar.DaemonConnectionAnswerParams{
				Network: sidecarSupportNetwork(remote), RequestId: requestId, Answer: *answer}, true, &sidecar.DaemonConnectionAnswered{})
			switch {
			case err != nil:
				return err
			case refusal == nil:
				return nil
			case refusal.Refusal.Code == sidecar.DaemonConnectionCodeNotFound:
				return sidecar.ErrConnectionRequestNotFound
			}
			return &sidecarConnectionsRefusalError{code: refusal.Refusal.Code}
		}
		local, err := self.local()
		if err != nil {
			return err
		}
		component, err := local.ServiceComponent()
		if err != nil {
			return err
		}
		return component.AnswerConnectionRequest(self.ctx(), sidecar.SidecarActConfirmed, requestId, answer)
	})
}

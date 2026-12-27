//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_connections_view_source.go -- Connected services over one Sidecar, on
// its core or its daemon.
//
// Over a daemon a sign-in is the daemon's: it makes the request, keeps its
// verifier, state and nonce, takes the redirect on its own loopback port and saves
// the connection. This app names the member it is signed in as, opens the page it
// is sent (Sidecar.SetPageOpener) and waits on a session of the sign-in's own, whose
// end is the sign-in's. No code or token comes here.
//
// On an Android phone Google has no page to open: its account picker answers, in
// the app's Authorize (Connector.ConnectAndroid, ConnectionClient.UseHere).

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync/atomic"

	"github.com/urnetwork/sidecar"
)

type sidecarConnectionsCoreSource struct {
	owner *Sidecar
	// who is signed in to this app, zero while nobody is
	memberId sidecar.Id
}

// Opens Connected services for the member signed in to api. It shows nothing
// once they are not.
func (self *Sidecar) OpenConnectionsViewController(api *Api) *SidecarConnectionsViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarConnectionsViewController(
		self.Support().ctx(),
		member,
		self.connectionsSourceOf(member),
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// The connected services of member.
func (self *Sidecar) connectionsSourceOf(member sidecarViewMember) sidecarConnectionsViewSource {
	return &sidecarConnectionsCoreSource{owner: self, memberId: sidecarViewMemberId(member)}
}

// One connection method of the daemon: its answer, or its refusal as the error.
func sidecarConnectionsCall[T any](ctx context.Context, remote sidecarBackend, method string, confirmed bool, paramsOf func(network string) any) (T, error) {
	var answer T
	data, err := sidecarDaemonCall[json.RawMessage](ctx, remote, method, confirmed, paramsOf)
	if err != nil {
		return answer, err
	}
	return answer, sidecarConnectionsAnswer(*data, &answer)
}

// Reads data into answer, or answers the refusal it is.
func sidecarConnectionsAnswer(data json.RawMessage, answer any) error {
	refusal := &sidecar.DaemonConnectionRefusalReply{}
	// an answer that is a list does not read as one
	if json.Unmarshal(data, refusal) == nil && refusal.Refusal != nil {
		return &sidecarConnectionRefusal{refusal}
	}
	return json.Unmarshal(data, answer)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) connections(ctx context.Context) ([]*sidecarConnection, error) {
	var views []*sidecar.ConnectionView
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		views, err = core.ConnectionViews(ctx)
	case remote != nil:
		views, err = sidecarConnectionsCall[[]*sidecar.ConnectionView](ctx, remote, sidecar.DaemonMethodConnectionsLs, false, func(network string) any {
			return &sidecar.DaemonConnectionsParams{Network: network}
		})
	default:
		err = errSidecarViewUnavailable
	}
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectionsOf(views), nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) services(ctx context.Context) ([]*SidecarConnectService, error) {
	var listed []*sidecar.ConnectionServiceWithDisclosure
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		listed, err = core.ConnectionServicesWithDisclosures(ctx, self.owner.disclosureMemoryOf().localeNow())
	case remote != nil:
		listed, err = sidecarConnectionsRemoteShown(ctx, remote, self.owner.disclosureMemoryOf().localeNow())
	default:
		err = errSidecarViewUnavailable
	}
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectServicesOf(listed), nil
}

// What removed devices could still sign in to. A daemon from before it lists
// nothing, which is not known and so not empty.
func (self *Sidecar) connectionReplaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	var views []*sidecar.ConnectionReplaceView
	var err error
	switch core, remote := self.viewBackends(); {
	case core != nil:
		views, err = core.ConnectionReplaceViews(ctx)
	case remote != nil:
		views, err = sidecarConnectionsCall[[]*sidecar.ConnectionReplaceView](ctx, remote, sidecar.DaemonMethodConnectionsReplaceLs, false, func(network string) any {
			return &sidecar.DaemonConnectionsParams{Network: network}
		})
		if errors.Is(sidecarRemoteError(err), errSidecarRemoteNoMethod) {
			err = errSidecarViewUnavailable
		}
	default:
		err = errSidecarViewUnavailable
	}
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectionReplacesOf(views), nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) replaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	return self.owner.connectionReplaces(ctx)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) followReplaces(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarReplacesHears(changed)).Close)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) dismissReplace(ctx context.Context, key string) (*sidecarConnectionEnd, error) {
	repoId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		err = core.DismissConnectionReplace(ctx, sidecar.SidecarActConfirmed, repoId)
	case remote != nil:
		_, err = sidecarConnectionsCall[struct{}](ctx, remote, sidecar.DaemonMethodConnectionsReplaceDismiss, true, func(network string) any {
			return &sidecar.DaemonConnectionReplaceDismissParams{Network: network, RepoId: repoId}
		})
	default:
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeUnavailable}, nil
	}
	if err != nil {
		return sidecarConnectionRefused(err)
	}
	return &sidecarConnectionEnd{}, nil
}

// The services with their disclosures' words, over a daemon; from one that has no
// such method, without them.
func sidecarConnectionsRemoteShown(ctx context.Context, remote sidecarBackend, locale string) ([]*sidecar.ConnectionServiceWithDisclosure, error) {
	listed, err := sidecarDaemonCall[[]*sidecar.ConnectionServiceWithDisclosure](ctx, remote, sidecar.DaemonMethodConnectionsServicesShown, false, func(network string) any {
		return &sidecar.DaemonConnectionServicesShownParams{Network: network, Locale: locale}
	})
	if err == nil {
		return *listed, nil
	}
	if !errors.Is(sidecarRemoteError(err), errSidecarRemoteNoMethod) {
		return nil, sidecarRemoteKnown(err, sidecarConnectionsReadErrors...)
	}
	return sidecarConnectionsCall[[]*sidecar.ConnectionServiceWithDisclosure](ctx, remote, sidecar.DaemonMethodConnectionsServices, false, func(network string) any {
		return &sidecar.DaemonConnectionsParams{Network: network}
	})
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) connects() bool {
	core, remote := self.owner.viewBackends()
	if core == nil {
		return remote != nil && self.owner.pageOpenerNow() != nil
	}
	host, _, _ := self.owner.computeHosts()
	return host != nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	core, remote := self.owner.viewBackends()
	if opener := self.owner.pageOpenerNow(); core == nil && remote != nil && opener != nil {
		return self.signInRemote(ctx, remote, opener, ask)
	}
	host, _, _ := self.owner.computeHosts()
	if core == nil || host == nil {
		return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorNoBrowser}, nil
	}
	ended, err := self.signInWith(ctx, core, host, ask)
	if err == nil {
		return ended, nil
	}
	return sidecarConnectionRefused(err)
}

// Has the daemon run ask's sign-in, whose page opener opens. It ends with ctx.
func (self *sidecarConnectionsCoreSource) signInRemote(ctx context.Context, remote sidecarBackend, opener SidecarPageOpener, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	if self.memberId == (sidecar.Id{}) {
		return &sidecarConnectionEnd{refusalId: SidecarErrorOtherMember}, nil
	}
	params := &sidecar.DaemonConnectionConnectParams{
		Network:          sidecarBackendNetwork(remote),
		Purpose:          sidecar.ConnectPurpose(ask.actId),
		ExpectedMemberId: &self.memberId,
		Features:         ask.featureIds,
	}
	if ask.actId == SidecarConnectionActConnect {
		params.Service = ask.serviceId
	} else {
		repoId, err := sidecar.ParseId(ask.key)
		if err != nil {
			return nil, err
		}
		params.RepoId = &repoId
	}
	ctx, leave := context.WithCancel(ctx)
	defer leave()
	// a person's time, up to the sign-in's ten minutes: the app's own calls go on meanwhile
	session := newSidecarRemoteSession(remote)
	defer session.close()
	paged, refused, oldEnded := atomic.Bool{}, atomic.Bool{}, atomic.Bool{}
	var answer json.RawMessage
	err := session.callNotified(ctx, sidecar.DaemonMethodConnectionsConnect, params, true, &answer, func(method string, params json.RawMessage) {
		if method != sidecar.DaemonNotifyConnectionsConnectBrowser {
			return
		}
		page := &sidecar.DaemonConnectionBrowser{}
		read := json.Unmarshal(params, page) == nil
		if read && page.OldEnded {
			oldEnded.Store(true)
		}
		if !read || !sidecarPageAddress(page.Url) || paged.Load() {
			// not a page to send anybody to: the sign-in ends here
			refused.Store(true)
			leave()
			return
		}
		paged.Store(true)
		open := func() bool { return opener.OpenPage(page.Url) }
		ask.paged(open, open())
	})
	ended, err := sidecarSignInAnswered(ask, answer, err, paged.Load(), refused.Load())
	if oldEnded.Load() {
		return sidecarOldSignInsEnded(ended, err), nil
	}
	return ended, err
}

// How ask's sign-in ended by the daemon's answer, or by the call's err: paged once it
// gave a page, refused where that was none to open.
func sidecarSignInAnswered(ask *sidecarSignInAsk, answer json.RawMessage, err error, paged bool, refused bool) (*sidecarConnectionEnd, error) {
	if err == nil {
		connected := &sidecar.DaemonConnectionConnected{}
		if err = sidecarConnectionsAnswer(answer, connected); err == nil {
			return &sidecarConnectionEnd{featuresOff: len(connected.FeaturesOff) != 0}, nil
		}
		return sidecarConnectionRefused(err)
	}
	var refusal *sidecarControlError
	switch {
	case refused:
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeRefused}, nil
	case errors.Is(err, errSidecarRemoteNoMethod), sidecarRemoteParamUnknown(err):
		return &sidecarConnectionEnd{refusalId: SidecarErrorUnsupported}, nil
	case errors.As(err, &refusal) && !sidecarRemoteUnanswered(err):
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeRefused}, nil
	case !paged && (!ask.endsOld() || errors.Is(err, errSidecarRemoteNotSent)):
		// nobody signed in anywhere yet, so nothing was made; a replacement that ur was
		// asked for may have ended the old sign-ins
		return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable}, nil
	}
	return nil, err
}

func (self *sidecarConnectionsCoreSource) signInWith(ctx context.Context, core *sidecar.Sidecar, host SidecarConnectHost, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	connector, err := core.Connector()
	if err != nil {
		return nil, err
	}
	args := &sidecar.ConnectArgs{
		Origin:        sidecar.SidecarActConfirmed,
		Purpose:       sidecar.ConnectPurpose(ask.actId),
		Features:      ask.featureIds,
		AndroidScheme: !ask.appLink,
	}
	if ask.actId == SidecarConnectionActConnect {
		args.ServiceId = ask.serviceId
	} else if args.RepoId, err = sidecar.ParseId(ask.key); err != nil {
		return nil, err
	}
	if args.Purpose == sidecar.ConnectPurposeReplace {
		return self.replaceWith(ctx, core, host, ask, args)
	}
	flow, err := connector.Begin(ctx, args)
	if err != nil {
		if errors.Is(err, sidecar.ErrConnectRefused) {
			if ended, pickErr := self.pickAccount(ctx, core, connector, args); !errors.Is(pickErr, errSidecarConnectNoPicker) {
				return ended, pickErr
			}
		}
		return nil, err
	}
	connected, err := sidecarConnectRun(ctx, flow, nil, host, nil)
	if err != nil {
		return nil, err
	}
	return &sidecarConnectionEnd{featuresOff: len(connected.FeaturesOff) != 0}, nil
}

// Ends the old sign-ins of ask's connection on core and signs in again, on an
// Android phone's Google connection by its account picker.
func (self *sidecarConnectionsCoreSource) replaceWith(ctx context.Context, core *sidecar.Sidecar, host SidecarConnectHost, ask *sidecarSignInAsk, args *sidecar.ConnectArgs) (*sidecarConnectionEnd, error) {
	replace, err := core.ConnectionReplace()
	if err != nil {
		return nil, err
	}
	replaceArgs := &sidecar.ConnectionReplaceArgs{Origin: args.Origin, RepoId: args.RepoId, AndroidScheme: args.AndroidScheme}
	if self.memberId != (sidecar.Id{}) {
		replaceArgs.MemberId = &self.memberId
	}
	replacing, err := replace.Begin(ctx, replaceArgs)
	return sidecarReplaceEnded(replacing, err, func(flow *sidecar.ConnectFlow) (*sidecar.DaemonConnectionConnected, error) {
		return sidecarConnectRun(ctx, flow, replacing.Pages, host, nil)
	})
}

// How a replacement ended that the core began as replacing, or did not for err: with
// the old sign-ins ended or not, whatever became of the new one, which signIn runs
// where it has a page.
func sidecarReplaceEnded(replacing *sidecar.ConnectionReplacing, err error, signIn func(flow *sidecar.ConnectFlow) (*sidecar.DaemonConnectionConnected, error)) (*sidecarConnectionEnd, error) {
	if err != nil {
		if ended, err := sidecarConnectionRefused(err); err == nil {
			return ended, nil
		}
		// it says where an old sign-in ended, so none did
		return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable}, nil
	}
	ended, err := func() (*sidecarConnectionEnd, error) {
		if replacing.Flow == nil {
			if !replacing.Usable {
				return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorDeclined}, nil
			}
			return &sidecarConnectionEnd{}, nil
		}
		connected, err := signIn(replacing.Flow)
		if err != nil {
			return sidecarConnectionRefused(err)
		}
		return &sidecarConnectionEnd{featuresOff: len(connected.FeaturesOff) != 0}, nil
	}()
	if replacing.Ended {
		return sidecarOldSignInsEnded(ended, err), nil
	}
	return ended, err
}

// How a sign-in ended whose old sign-ins had: ended with that said, and an err that
// says no more than that it failed as unavailable.
func sidecarOldSignInsEnded(ended *sidecarConnectionEnd, err error) *sidecarConnectionEnd {
	if err != nil {
		ended = &sidecarConnectionEnd{refusalId: SidecarConnectionErrorUnavailable}
	}
	ended.oldEnded = true
	return ended
}

// This sign-in is not one an account picker answers.
var errSidecarConnectNoPicker = errors.New("connections: no account picker signs in to this")

// Signs in with an Android phone's account picker, where the service has no page
// to open.
func (self *sidecarConnectionsCoreSource) pickAccount(ctx context.Context, core *sidecar.Sidecar, connector *sidecar.Connector, args *sidecar.ConnectArgs) (*sidecarConnectionEnd, error) {
	if hostClass := self.owner.hostClass; hostClass == nil || hostClass.name != SidecarHostClassAndroid {
		return nil, errSidecarConnectNoPicker
	}
	switch args.Purpose {
	case sidecar.ConnectPurposeNew:
		result, err := connector.ConnectAndroid(ctx, &sidecar.ConnectAndroidArgs{Origin: args.Origin, Service: args.ServiceId, Features: args.Features})
		if err != nil {
			return nil, err
		}
		return &sidecarConnectionEnd{featuresOff: len(result.FeaturesOff) != 0}, nil
	case sidecar.ConnectPurposeUseHere:
		client, err := core.ConnectionClient()
		if err != nil {
			return nil, err
		}
		here, err := client.UseHere(ctx, &sidecar.ConnectionUseHereArgs{Origin: args.Origin, RepoId: args.RepoId})
		if err != nil {
			return nil, err
		}
		if here.Flow != nil {
			// it has a page, and was refused for something else
			here.Flow.Close()
			return nil, errSidecarConnectNoPicker
		}
		return &sidecarConnectionEnd{}, nil
	}
	return nil, errSidecarConnectNoPicker
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) plan(ctx context.Context, row *SidecarConnectionRow) (*sidecarConnectionPlan, error) {
	var plan *sidecar.ConnectionDisconnectPlan
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		return sidecarConnectionPlanOn(ctx, core, row.Key)
	case remote != nil:
		plan, err = sidecarConnectionsCall[*sidecar.ConnectionDisconnectPlan](ctx, remote, sidecar.DaemonMethodConnectionsDisconnectPlan, false, func(network string) any {
			return &sidecar.DaemonConnectionLabelParams{Network: network, Label: row.Label}
		})
	default:
		err = errSidecarViewUnavailable
	}
	if err != nil {
		return nil, err
	}
	return sidecarConnectionPlanOf(plan, row.Key)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) disconnect(ctx context.Context, plan *sidecarConnectionPlan, anyway bool) (*sidecarConnectionEnd, error) {
	repoId, linkRepoIds, err := plan.repoIds()
	if err != nil {
		return nil, err
	}
	var disconnected *sidecar.ConnectionDisconnected
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		disconnected, err = sidecarConnectionDisconnectOn(ctx, core, repoId, linkRepoIds, anyway)
	case remote != nil:
		disconnected, err = sidecarConnectionsCall[*sidecar.ConnectionDisconnected](ctx, remote, sidecar.DaemonMethodConnectionsDisconnect, true, func(network string) any {
			return &sidecar.DaemonConnectionDisconnectParams{Network: network, RepoId: repoId, LinkRepoIds: slices.Clone(linkRepoIds), Anyway: anyway}
		})
	default:
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeUnavailable}, nil
	}
	return sidecarConnectionEnded(disconnected, err)
}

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
	source := &sidecarConnectionsCoreSource{owner: self}
	if signedIn, ok := member.(*sidecarViewSignedIn); ok {
		source.memberId = signedIn.person.memberId
	}
	return newSidecarConnectionsViewController(
		self.Support().ctx(),
		member,
		source,
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// A refusal of a connection method, the daemon's as the core's.
type sidecarConnectionRefusal struct {
	*sidecar.DaemonConnectionRefusalReply
}

func (self *sidecarConnectionRefusal) Error() string {
	return self.Refusal.Code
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

// err's refusal, nil for none.
func sidecarConnectionRefusalOf(err error) *sidecar.DaemonConnectionRefusalReply {
	var refused *sidecarConnectionRefusal
	if errors.As(err, &refused) {
		return refused.DaemonConnectionRefusalReply
	}
	return sidecar.NewDaemonConnectionRefusalReply(err)
}

// A read's error as the page shows it.
func sidecarConnectionsReadErr(err error) error {
	refusal := sidecarConnectionRefusalOf(err)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrSidecarComputeNotBuilt):
		return errSidecarViewUnavailable
	case refusal == nil:
		return err
	case refusal.Refusal.Code == sidecar.DaemonConnectionCodeUnavailable, refusal.Refusal.Code == sidecar.DaemonConnectionCodeNotEnrolled:
		return &sidecarReadError{state: SidecarReadUnavailable, id: refusal.Refusal.Code}
	}
	return &sidecarReadError{id: refusal.Refusal.Code}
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

func sidecarConnectionsOf(views []*sidecar.ConnectionView) []*sidecarConnection {
	connections := []*sidecarConnection{}
	for _, view := range views {
		if view == nil || view.RepoId == (sidecar.Id{}) {
			continue
		}
		connection := &sidecarConnection{row: SidecarConnectionRow{
			Key:               view.RepoId.String(),
			Label:             sidecarShownName(view.Label),
			ServiceId:         view.Service,
			AccountName:       sidecarShownName(view.Account),
			StateId:           string(view.State),
			ReasonId:          string(view.Reason),
			Direct:            view.Egress == sidecar.AclComputeEgressDirect,
			ConnectedAtMillis: view.ConnectedAtMs,
			RefreshedAtMillis: view.RefreshedAtMs,
		}}
		for _, feature := range view.Features {
			connection.features = append(connection.features, SidecarConnectionFeature{Id: feature.Name, On: feature.On})
		}
		connections = append(connections, connection)
	}
	return connections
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

// The services with what a person needs to choose one: its name and the words of
// at least one feature.
func sidecarConnectServicesOf(listed []*sidecar.ConnectionServiceWithDisclosure) []*SidecarConnectService {
	services := []*SidecarConnectService{}
	for _, service := range listed {
		if service == nil || service.ServiceListedService == nil || service.Id == "" || service.Name == "" || sidecarConnectServiceOf(services, service.Id) != nil {
			continue
		}
		shown := &SidecarConnectService{
			Id:           service.Id,
			Name:         sidecarShownName(service.Name),
			Features:     NewSidecarConnectionFeatureList(),
			Summary:      sidecarShownText(service.Disclosure.Summary),
			DisclosureId: service.Disclosure.Id,
		}
		for _, feature := range service.Features {
			if feature != nil && feature.Name != "" && feature.Words != "" {
				shown.Features.Add(&SidecarConnectionFeature{Id: feature.Name, Words: sidecarShownName(feature.Words)})
			}
		}
		if shown.Features.Len() != 0 {
			services = append(services, shown)
		}
	}
	return services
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
	paged, refused := atomic.Bool{}, atomic.Bool{}
	var answer json.RawMessage
	err := session.callNotified(ctx, sidecar.DaemonMethodConnectionsConnect, params, true, &answer, func(method string, params json.RawMessage) {
		if method != sidecar.DaemonNotifyConnectionsConnectBrowser {
			return
		}
		page := &sidecar.DaemonConnectionBrowser{}
		if json.Unmarshal(params, page) != nil || !sidecarPageAddress(page.Url) || paged.Load() {
			// not a page to send anybody to: the sign-in ends here
			refused.Store(true)
			leave()
			return
		}
		paged.Store(true)
		open := func() bool { return opener.OpenPage(page.Url) }
		ask.paged(open, open())
	})
	if err == nil {
		connected := &sidecar.DaemonConnectionConnected{}
		if err = sidecarConnectionsAnswer(answer, connected); err == nil {
			return &sidecarConnectionEnd{featuresOff: len(connected.FeaturesOff) != 0}, nil
		}
		return sidecarConnectionRefused(err)
	}
	var refusal *sidecarControlError
	switch {
	case refused.Load():
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeRefused}, nil
	case errors.Is(err, errSidecarRemoteNoMethod), sidecarRemoteParamUnknown(err):
		return &sidecarConnectionEnd{refusalId: SidecarErrorUnsupported}, nil
	case errors.As(err, &refusal) && !sidecarRemoteUnanswered(err):
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeRefused}, nil
	case !paged.Load():
		// nobody signed in anywhere yet, so nothing was made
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
	flow, err := connector.Begin(ctx, args)
	if err != nil {
		if errors.Is(err, sidecar.ErrConnectRefused) {
			if ended, pickErr := self.pickAccount(ctx, core, connector, args); !errors.Is(pickErr, errSidecarConnectNoPicker) {
				return ended, pickErr
			}
		}
		return nil, err
	}
	connected, err := sidecarConnectRun(ctx, flow, host, nil)
	if err != nil {
		return nil, err
	}
	return &sidecarConnectionEnd{featuresOff: len(connected.FeaturesOff) != 0}, nil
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

// How an act that was refused ended; the error where that is not known.
func sidecarConnectionRefused(err error) (*sidecarConnectionEnd, error) {
	reply := sidecarConnectionRefusalOf(err)
	if reply == nil {
		return nil, err
	}
	refusal := reply.Refusal
	ended := &sidecarConnectionEnd{refusalId: refusal.Code, text: refusal.Message, disclosureId: refusal.Disclosure}
	if reply.Disconnected != nil {
		ended.providerPageUrl = sidecarProviderPageOf(reply.Disconnected.Pages)
	}
	return ended, nil
}

// Where the person ends the app at a provider that keeps something, "" for none.
func sidecarProviderPageOf(pages []*sidecar.ServiceRevocationPage) string {
	for _, page := range pages {
		if page != nil && page.Url != "" {
			return page.Url
		}
	}
	return ""
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) plan(ctx context.Context, row *SidecarConnectionRow) (*sidecarConnectionPlan, error) {
	var plan *sidecar.ConnectionDisconnectPlan
	var err error
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		var repoId sidecar.Id
		if repoId, err = sidecar.ParseId(row.Key); err != nil {
			return nil, err
		}
		var disconnect *sidecar.ConnectionDisconnect
		if disconnect, err = core.ConnectionDisconnect(); err != nil {
			return nil, err
		}
		plan, err = disconnect.Plan(ctx, repoId)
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

// The daemon's plan is asked by label: one of another connection is none.
func sidecarConnectionPlanOf(plan *sidecar.ConnectionDisconnectPlan, key string) (*sidecarConnectionPlan, error) {
	if plan == nil || plan.RepoId.String() != key {
		return nil, errors.New("connections: the plan is another connection's")
	}
	read := &sidecarConnectionPlan{key: key}
	for _, link := range plan.Links {
		if link != nil {
			read.calendarNames = append(read.calendarNames, sidecarShownName(link.Label))
			read.calendarIds = append(read.calendarIds, link.RepoId.String())
		}
	}
	return read, nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) disconnect(ctx context.Context, plan *sidecarConnectionPlan, anyway bool) (*sidecarConnectionEnd, error) {
	repoId, err := sidecar.ParseId(plan.key)
	if err != nil {
		return nil, err
	}
	linkRepoIds := []sidecar.Id{}
	for _, calendarId := range plan.calendarIds {
		linkRepoId, err := sidecar.ParseId(calendarId)
		if err != nil {
			return nil, err
		}
		linkRepoIds = append(linkRepoIds, linkRepoId)
	}
	var disconnected *sidecar.ConnectionDisconnected
	switch core, remote := self.owner.viewBackends(); {
	case core != nil:
		var disconnect *sidecar.ConnectionDisconnect
		if disconnect, err = core.ConnectionDisconnect(); err == nil {
			disconnected, err = disconnect.Disconnect(ctx, &sidecar.ConnectionDisconnectRunArgs{
				Origin: sidecar.SidecarActConfirmed, RepoId: repoId, LinkRepoIds: linkRepoIds, Anyway: anyway,
			})
		}
	case remote != nil:
		disconnected, err = sidecarConnectionsCall[*sidecar.ConnectionDisconnected](ctx, remote, sidecar.DaemonMethodConnectionsDisconnect, true, func(network string) any {
			return &sidecar.DaemonConnectionDisconnectParams{Network: network, RepoId: repoId, LinkRepoIds: slices.Clone(linkRepoIds), Anyway: anyway}
		})
	default:
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeUnavailable}, nil
	}
	ended := &sidecarConnectionEnd{}
	if err != nil {
		if ended, err = sidecarConnectionRefused(err); err != nil {
			return nil, err
		}
	}
	if disconnected != nil {
		ended.providerPageUrl = sidecarProviderPageOf(disconnected.Pages)
	}
	return ended, nil
}

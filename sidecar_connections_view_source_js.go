//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_connections_view_source_js.go -- Connected services on ur.io, over the core of the page's Worker: what the
// person connected anywhere, signing in to a service, and the end of a connection. The service's page is a link that the
// person opens. The service sends that tab back to the key origin, which hands the answer to this Worker alone
// (sidecar.ur.io's v1/cloud-return.js), and the core has the person confirm the account before it saves anything (sidecar's
// oauth_page_sign_in.go). A token this browser holds no copy of is not ended at the provider from here: the connection is
// off for every device at once, and the page says that and offers to go on.

import (
	"context"
	"slices"

	"github.com/urnetwork/sidecar"
)

// See sidecarConnectionsViewSource.
type sidecarConnectionsPageSource struct {
	owner *Sidecar
}

// Opens Connected services for the member the Worker's core is enrolled as. It shows nothing once they are not.
func (self *Sidecar) OpenConnectionsViewController(api *Api) *SidecarConnectionsViewController {
	member := newSidecarViewMember(self, api)
	return newSidecarConnectionsViewController(
		self.ctx,
		member,
		self.connectionsSourceOf(member),
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// The connected services of member.
func (self *Sidecar) connectionsSourceOf(member sidecarViewMember) sidecarConnectionsViewSource {
	return &sidecarConnectionsPageSource{owner: self}
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) connections(ctx context.Context) ([]*sidecarConnection, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	views, err := sidecar.SettledConnectionRead(ctx, core, core.ConnectionViews)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectionsOf(views), nil
}

// See sidecarConnectionsViewSource. Every service the network allows, which names the connections; those that have no
// client for ur.io begin elsewhere.
func (self *sidecarConnectionsPageSource) services(ctx context.Context) ([]*SidecarConnectService, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	anywhere, err := sidecar.SettledConnectionRead(ctx, core, core.ConnectionServicesAnywhere)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	here, err := sidecar.SettledConnectionRead(ctx, core, func(ctx context.Context) ([]*sidecar.ConnectionServiceWithDisclosure, error) {
		return core.ConnectionServicesWithDisclosures(ctx, self.owner.disclosureMemoryOf().localeNow())
	})
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	services := sidecarConnectServicesOf(here)
	named := make([]*sidecar.ConnectionServiceWithDisclosure, 0, len(anywhere))
	for _, service := range anywhere {
		if service != nil && sidecarConnectServiceOf(services, service.Id) == nil {
			named = append(named, &sidecar.ConnectionServiceWithDisclosure{ServiceListedService: service})
		}
	}
	for _, service := range sidecarConnectServicesOf(named) {
		service.elsewhere = true
		services = append(services, service)
	}
	return services, nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) listenServices(changed func()) Sub {
	return self.owner.AddEventListener(sidecarServicesHears(changed))
}

// What removed devices could still sign in to.
func (self *Sidecar) connectionReplaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	core, _ := self.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	views, err := sidecar.SettledConnectionRead(ctx, core, core.ConnectionReplaceViews)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	here, err := sidecar.SettledConnectionRead(ctx, core, core.ConnectionServices)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	replaces := sidecarConnectionReplacesOf(views)
	for _, replace := range replaces {
		// one that signs in elsewhere is replaced there
		replace.CanReplace = replace.CanReplace && slices.ContainsFunc(here, func(service *sidecar.ServiceListedService) bool {
			return service != nil && service.Id == replace.ServiceId
		})
	}
	return replaces, nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) replaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	return self.owner.connectionReplaces(ctx)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) followReplaces(ctx context.Context, changed func()) {
	context.AfterFunc(ctx, self.owner.AddEventListener(sidecarReplacesHears(changed)).Close)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) dismissReplace(ctx context.Context, key string) (*sidecarConnectionEnd, error) {
	repoId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	core, _ := self.owner.viewBackends()
	if core == nil {
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeUnavailable}, nil
	}
	if err := core.DismissConnectionReplace(ctx, sidecar.SidecarActConfirmed, repoId); err != nil {
		return sidecarConnectionRefused(err)
	}
	return &sidecarConnectionEnd{}, nil
}

// See sidecarConnectionsViewSource. The Worker has a way back for the answer.
func (self *sidecarConnectionsPageSource) connects() bool {
	return self.owner.cloudSignIns.wayBack() != nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	core, _ := self.owner.viewBackends()
	returned := self.owner.cloudSignIns.wayBack()
	if core == nil || returned == nil {
		return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorNoBrowser}, nil
	}
	ended, err := self.signInOn(ctx, core, returned, ask)
	if err == nil {
		return ended, nil
	}
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return &sidecarConnectionEnd{refusalId: reason}, nil
	}
	return sidecarConnectionRefused(err)
}

func (self *sidecarConnectionsPageSource) signInOn(ctx context.Context, core *sidecar.Sidecar, returned SidecarPageCloudReturn, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	args := &sidecar.ConnectArgs{Origin: sidecar.SidecarActConfirmed, Purpose: sidecar.ConnectPurpose(ask.actId), Features: ask.featureIds}
	if ask.actId == SidecarConnectionActConnect {
		args.ServiceId = ask.serviceId
	} else {
		repoId, err := sidecar.ParseId(ask.key)
		if err != nil {
			return nil, err
		}
		args.RepoId = repoId
	}
	run := func(flow *sidecar.ConnectFlow) (*sidecar.DaemonConnectionConnected, error) {
		return sidecarConnectionPaged(ctx, flow, returned, ask.linked)
	}
	if args.Purpose == sidecar.ConnectPurposeReplace {
		replace, err := core.ConnectionReplace()
		if err != nil {
			return nil, err
		}
		replacing, err := replace.Begin(ctx, &sidecar.ConnectionReplaceArgs{Origin: args.Origin, RepoId: args.RepoId})
		return sidecarReplaceEnded(replacing, err, run)
	}
	connector, err := core.Connector()
	if err != nil {
		return nil, err
	}
	flow, err := connector.Begin(ctx, args)
	if err != nil {
		return nil, err
	}
	connected, err := run(flow)
	if err != nil {
		return nil, err
	}
	return &sidecarConnectionEnd{featuresOff: len(connected.FeaturesOff) != 0}, nil
}

// Runs flow by its page's address, which linked hears, until the tab that the service sent back hands in the answer. It
// ends with ctx and at the sign-in's lapse.
func sidecarConnectionPaged(ctx context.Context, flow *sidecar.ConnectFlow, returned SidecarPageCloudReturn, linked func(address string)) (*sidecar.DaemonConnectionConnected, error) {
	defer flow.Close()
	waitCtx, end := context.WithDeadline(ctx, flow.Request().ExpiresAt())
	defer end()
	answers := make(chan string, 1)
	stop := returned(flow.Request().State(), func(address string) {
		select {
		case answers <- address:
		default:
		}
	})
	defer stop()
	linked(flow.AuthorizationUrl())
	defer linked("")
	select {
	case address := <-answers:
		// the link is spent, and the person's yes is asked next
		linked("")
		result, err := flow.Complete(ctx, address)
		if err != nil {
			return nil, err
		}
		return &sidecar.DaemonConnectionConnected{FeaturesOff: append([]string{}, result.FeaturesOff...)}, nil
	case <-waitCtx.Done():
		return nil, errSidecarConnectLeft
	}
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) plan(ctx context.Context, row *SidecarConnectionRow) (*sidecarConnectionPlan, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	return sidecarConnectionPlanOn(ctx, core, row.Key)
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) disconnect(ctx context.Context, plan *sidecarConnectionPlan, anyway bool) (*sidecarConnectionEnd, error) {
	repoId, linkRepoIds, err := plan.repoIds()
	if err != nil {
		return nil, err
	}
	core, _ := self.owner.viewBackends()
	if core == nil {
		return &sidecarConnectionEnd{refusalId: sidecar.DaemonConnectionCodeUnavailable}, nil
	}
	return sidecarConnectionEnded(sidecarConnectionDisconnectOn(ctx, core, repoId, linkRepoIds, anyway))
}

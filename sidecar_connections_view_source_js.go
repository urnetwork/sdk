//go:build !ios_extension && js && sidecar_page

package sdk

// sidecar_connections_view_source_js.go -- Connected services on ur.io, over the core of the page's Worker: what the
// person connected in an app or by ur, and its end. A sign-in is not run here, so connects answers no and the page says
// where to connect. A token this browser holds no copy of is not ended at the provider from here: the connection is off
// for every device at once, and the page says that and offers to go on.

import (
	"context"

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
	views, err := core.ConnectionViews(ctx)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectionsOf(views), nil
}

// See sidecarConnectionsViewSource. Every service the network allows, which names the connections.
func (self *sidecarConnectionsPageSource) services(ctx context.Context) ([]*SidecarConnectService, error) {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	listed, err := core.ConnectionServicesAnywhere(ctx)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	named := make([]*sidecar.ConnectionServiceWithDisclosure, 0, len(listed))
	for _, service := range listed {
		named = append(named, &sidecar.ConnectionServiceWithDisclosure{ServiceListedService: service})
	}
	return sidecarConnectServicesOf(named), nil
}

// What removed devices could still sign in to.
func (self *Sidecar) connectionReplaces(ctx context.Context) ([]*SidecarConnectionReplace, error) {
	core, _ := self.viewBackends()
	if core == nil {
		return nil, errSidecarViewUnavailable
	}
	views, err := core.ConnectionReplaceViews(ctx)
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectionReplacesOf(views), nil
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

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) connects() bool {
	return false
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsPageSource) signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	return &sidecarConnectionEnd{refusalId: SidecarConnectionErrorNoBrowser}, nil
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

//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_connections_view_source.go -- Connected services over one Sidecar, on
// its core or its daemon.
//
// A sign-in runs in this app alone: the daemon sends the page to open as a
// notification, which the sdk's control session does not carry, so over a daemon
// connects answers no and the person runs ur connect. The rest is the same on
// both.
//
// On an Android phone Google has no page to open: its account picker answers, in
// the app's Authorize (Connector.ConnectAndroid, ConnectionClient.UseHere).

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/urnetwork/sidecar"
)

type sidecarConnectionsCoreSource struct {
	owner *Sidecar
}

// Opens Connected services for the member signed in to api. It shows nothing
// once they are not.
func (self *Sidecar) OpenConnectionsViewController(api *Api) *SidecarConnectionsViewController {
	return newSidecarConnectionsViewController(
		self.Support().ctx(),
		newSidecarViewMember(self, api),
		&sidecarConnectionsCoreSource{owner: self},
		defaultSidecarViewSettings(),
		defaultSidecarListSettings(),
	)
}

// One connection method of the daemon: its answer, or its refusal as the error.
func sidecarConnectionsCall[T any](ctx context.Context, remote sidecarBackend, method string, confirmed bool, paramsOf func(network string) any) (T, error) {
	var answer T
	data, err := sidecarDaemonCall[json.RawMessage](ctx, remote, method, confirmed, paramsOf)
	if err != nil {
		return answer, err
	}
	refusal := &sidecar.DaemonConnectionRefusalReply{}
	// an answer that is a list does not read as one
	if json.Unmarshal(*data, refusal) == nil && refusal.Refusal != nil {
		return answer, &sidecarConnectionRefusal{refusal}
	}
	return answer, json.Unmarshal(*data, &answer)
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
		// the daemon lists them without their disclosures' words
		listed, err = sidecarConnectionsCall[[]*sidecar.ConnectionServiceWithDisclosure](ctx, remote, sidecar.DaemonMethodConnectionsServices, false, func(network string) any {
			return &sidecar.DaemonConnectionsParams{Network: network}
		})
	default:
		err = errSidecarViewUnavailable
	}
	if err != nil {
		return nil, sidecarConnectionsReadErr(err)
	}
	return sidecarConnectServicesOf(listed), nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) connects() bool {
	core, _ := self.owner.viewBackends()
	if core == nil {
		return false
	}
	host, _, _ := self.owner.computeHosts()
	return host != nil
}

// See sidecarConnectionsViewSource.
func (self *sidecarConnectionsCoreSource) signIn(ctx context.Context, ask *sidecarSignInAsk) (*sidecarConnectionEnd, error) {
	core, _ := self.owner.viewBackends()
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

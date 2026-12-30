//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_connections_view_read.go -- what the core says of the person's connections and of an end of one, as Connected
// services shows it on an app's device and on ur.io's page.

import (
	"context"
	"errors"
	"fmt"

	"github.com/urnetwork/sidecar"
)

// The browser seam answered no callback: the person left the sign-in.
var errSidecarConnectLeft = fmt.Errorf("%w: the sign-in's page was left", sidecar.ErrConnectDeclined)

// The Sidecar's events, as a page hears that a newer signed list of services is here.
type sidecarServicesHears func()

func (self sidecarServicesHears) SidecarEventReceived(event *SidecarEvent) {
	if event != nil && event.Kind == string(sidecar.SidecarEventComputePolicyChanged) {
		self()
	}
}

// A refusal of a connection method, the daemon's as the core's.
type sidecarConnectionRefusal struct {
	*sidecar.DaemonConnectionRefusalReply
}

func (self *sidecarConnectionRefusal) Error() string {
	return self.Refusal.Code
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
		return &sidecarReadError{state: SidecarReadUnavailable, id: refusal.Refusal.Code, cause: err}
	}
	return &sidecarReadError{id: refusal.Refusal.Code, cause: err}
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

// How an act that was refused ended; the error where that is not known.
func sidecarConnectionRefused(err error) (*sidecarConnectionEnd, error) {
	reply := sidecarConnectionRefusalOf(err)
	if reply == nil {
		return nil, err
	}
	refusal := reply.Refusal
	ended := &sidecarConnectionEnd{refusalId: refusal.Code, text: refusal.Message, disclosureId: refusal.Disclosure, oldEnded: reply.OldEnded}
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

// What Disconnect ends, read from core.
func sidecarConnectionPlanOn(ctx context.Context, core *sidecar.Sidecar, key string) (*sidecarConnectionPlan, error) {
	repoId, err := sidecar.ParseId(key)
	if err != nil {
		return nil, err
	}
	disconnect, err := core.ConnectionDisconnect()
	if err != nil {
		return nil, err
	}
	plan, err := disconnect.Plan(ctx, repoId)
	if err != nil {
		return nil, err
	}
	return sidecarConnectionPlanOf(plan, key)
}

// The connection and the calendars that the person was shown to end with it.
func (self *sidecarConnectionPlan) repoIds() (repoId sidecar.Id, linkRepoIds []sidecar.Id, err error) {
	if repoId, err = sidecar.ParseId(self.key); err != nil {
		return sidecar.Id{}, nil, err
	}
	linkRepoIds = []sidecar.Id{}
	for _, calendarId := range self.calendarIds {
		linkRepoId, err := sidecar.ParseId(calendarId)
		if err != nil {
			return sidecar.Id{}, nil, err
		}
		linkRepoIds = append(linkRepoIds, linkRepoId)
	}
	return repoId, linkRepoIds, nil
}

// Ends a connection on core, the person's own confirmed act.
func sidecarConnectionDisconnectOn(ctx context.Context, core *sidecar.Sidecar, repoId sidecar.Id, linkRepoIds []sidecar.Id, anyway bool) (*sidecar.ConnectionDisconnected, error) {
	disconnect, err := core.ConnectionDisconnect()
	if err != nil {
		return nil, err
	}
	return disconnect.Disconnect(ctx, &sidecar.ConnectionDisconnectRunArgs{
		Origin: sidecar.SidecarActConfirmed, RepoId: repoId, LinkRepoIds: linkRepoIds, Anyway: anyway,
	})
}

// How a disconnection ended; the error where that is not known.
func sidecarConnectionEnded(disconnected *sidecar.ConnectionDisconnected, err error) (*sidecarConnectionEnd, error) {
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

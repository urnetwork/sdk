//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_requests_connect.go -- an agent's request to connect a service (the core's oauth_request.go), as the
// run's other requests are told. The person connects it on the page of the connections, and their sign-in there answers
// the request; Cancel declines it.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/urnetwork/sidecar"
)

// What an agent asks the person to connect (SidecarRunRequest.Connect).
type SidecarRunRequestService struct {
	// as SidecarConnectionsViewController's ChooseAsked takes them
	ServiceId  string `json:"service_id"`
	FeatureIds string `json:"feature_ids"`

	ServiceName string `json:"service_name"`
	// the person's connection that the features join, on whose own page they are added; "" for a new one
	Connection string `json:"connection"`
	// what the agent wants it for, each On
	Features *SidecarConnectionFeatureList `json:"features"`
	// the agent's own words, shown as such
	AgentReason string `json:"agent_reason"`
	// the run has read text that others wrote
	Tainted bool `json:"tainted"`
}

// nil for a card that doesn't read.
func sidecarRunRequestServiceOf(encoded json.RawMessage) *SidecarRunRequestService {
	card := &sidecar.ConnectionRequestCard{}
	if json.Unmarshal(encoded, card) != nil || card.Service == "" {
		return nil
	}
	asked := &SidecarRunRequestService{
		ServiceId:   card.Service,
		ServiceName: sidecarAskedLine(card.Name),
		Connection:  sidecarAskedLine(card.Connection),
		Features:    NewSidecarConnectionFeatureList(),
		AgentReason: sidecarAskedLine(card.Reason),
		Tainted:     card.Tainted,
	}
	if asked.ServiceName == "" {
		asked.ServiceName = asked.ServiceId
	}
	featureIds := []string{}
	for _, feature := range card.Features {
		if feature != nil {
			featureIds = append(featureIds, feature.Name)
			asked.Features.Add(&SidecarConnectionFeature{Id: feature.Name, Words: sidecarAskedLine(feature.Words), On: true})
		}
	}
	asked.FeatureIds = strings.Join(featureIds, " ")
	return asked
}

const sidecarConnectionDeclined = `{"answer":"` + string(sidecar.ConnectionRequestDeclined) + `"}`

// Tells the agent that the person won't connect what request id asks for.
func (self *sidecarRunRequestsHarnessSource) declineConnection(ctx context.Context, id string) error {
	if self.answerConnection == nil {
		return errors.New("no connections here")
	}
	err := self.answerConnection(id, sidecarConnectionDeclined)
	if errors.Is(err, sidecar.ErrConnectionRequestNotFound) {
		// answered or lapsed since: its close is on the way
		return nil
	}
	return err
}

// Opens the service that an agent asked for with what it asked for chosen, before or after the services are read. The
// person sees it, changes it and connects it themselves. featureIds is SidecarRunRequestService.FeatureIds.
func (self *SidecarConnectionsViewController) ChooseAsked(serviceId string, featureIds string) {
	self.do(func() {
		self.change(func(state *sidecarConnectionsViewState) {
			if serviceId == "" || state.actId != SidecarConnectionActNone {
				return
			}
			state.serviceId, state.chosenFeatureIds, state.isAsked = serviceId, strings.Fields(featureIds), true
			state.fitAsked()
			state.dropNotice()
		})
	})
}

// Keeps of an asked service what can be connected here, once the services are read.
func (self *sidecarConnectionsViewState) fitAsked() {
	if !self.isAsked || self.services == nil {
		return
	}
	self.isAsked = false
	service := sidecarConnectServiceOf(self.services, self.serviceId)
	if service == nil || service.elsewhere {
		self.serviceId, self.chosenFeatureIds = "", nil
		return
	}
	chosen := slices.DeleteFunc(slices.Clone(self.chosenFeatureIds), func(id string) bool {
		return !slices.ContainsFunc(service.Features.getAll(), func(feature *SidecarConnectionFeature) bool { return feature.Id == id })
	})
	slices.Sort(chosen)
	if chosen = slices.Compact(chosen); len(chosen) == 0 {
		chosen = nil
	}
	self.chosenFeatureIds = chosen
}

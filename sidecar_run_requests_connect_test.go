//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// An agent's request to connect a service says the service, what it wants it for and why, and only Cancel answers it here.
func TestSidecarRunRequestSaysWhatToConnect(t *testing.T) {
	card, err := json.Marshal(&sidecar.ConnectionRequestCard{
		Kind: "request", RequestId: "1", Service: "google", Name: "Goo\u202egle", Reason: "to add the dentist", Tainted: true,
		Features: []*sidecar.ConnectionRequestFeature{{Name: "calendar", Words: "Read and change your calendars"}, {Name: "mail"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{Id: "1", Method: sidecar.HarnessUiConnect, Title: "Connect Google", Connect: card})
	shown := (&sidecarRunRequestsState{}).shown(&sidecarRunRequestEntry{request: asked})
	connect.AssertEqual(t, []any{shown.Kind, shown.CanAnswer, shown.CanCancel}, []any{SidecarRunRequestConnect, false, true})
	service := shown.Connect
	connect.AssertEqual(t, []string{service.ServiceId, service.ServiceName, service.FeatureIds, service.AgentReason, service.Connection},
		[]string{"google", sidecarAskedLine("Goo\u202egle"), "calendar mail", "to add the dentist", ""})
	connect.AssertEqual(t, service.Tainted, true)
	connect.AssertEqual(t, service.Features.Len(), 2)
	connect.AssertEqual(t, service.Features.Get(0).Words, "Read and change your calendars")

	// a card that doesn't read is still a request
	for _, encoded := range []string{"", "null", "{}", "[]"} {
		asked := sidecarRunRequestAskedOf(&sidecar.HarnessUiRequest{Id: "1", Method: sidecar.HarnessUiConnect, Title: "Connect", Connect: json.RawMessage(encoded)})
		connect.AssertEqual(t, asked.connect == nil, true)
	}
}

// Declining goes to the connections, never to the run's own dialogs, which hold none by its id.
func TestSidecarRunRequestDeclinesAConnection(t *testing.T) {
	for _, answered := range []error{nil, sidecar.ErrConnectionRequestNotFound, errSidecarConnectRequest} {
		told := []string{}
		source := &sidecarRunRequestsHarnessSource{
			harness: func() (sidecarRunHarness, error) {
				t.Error("the run was asked")
				return nil, errSidecarConnectRequest
			},
			answerConnection: func(requestId string, answerJson string) error {
				told = append(told, requestId, answerJson)
				return answered
			},
		}
		err := source.answer(context.Background(), "1", &sidecarRunRequestAnswer{canceled: true, declinesConnection: true})
		connect.AssertEqual(t, told, []string{"1", `{"answer":"declined"}`})
		connect.AssertEqual(t, err != nil, answered == errSidecarConnectRequest)
	}
}

// What an agent asked for opens with that chosen, and with nothing that the service doesn't have. The person connects it.
func TestSidecarConnectionsChooseAsked(t *testing.T) {
	testConnectionsPageShown(t, func(t *testing.T, page *testConnectionsPage) {
		page.ChooseAsked("one", "files nothing files")
		snapshot := page.settled()
		connect.AssertEqual(t, snapshot.Service.Id, "one")
		on := []string{}
		for _, feature := range snapshot.Service.Features.getAll() {
			if feature.On {
				on = append(on, feature.Id)
			}
		}
		connect.AssertEqual(t, on, []string{"files"})
		connect.AssertEqual(t, len(page.source.acts), 0)
		page.ChooseAsked("nowhere", "files")
		connect.AssertEqual(t, page.settled().Service == nil, true)
	})

	// before the services are read it waits for them
	state := &sidecarConnectionsViewState{serviceId: "one", chosenFeatureIds: []string{"mail"}, isAsked: true}
	state.fitAsked()
	connect.AssertEqual(t, []any{state.serviceId, state.isAsked}, []any{"one", true})
	state.services = []*SidecarConnectService{}
	state.fitAsked()
	connect.AssertEqual(t, []any{state.serviceId, state.isAsked, len(state.chosenFeatureIds)}, []any{"", false, 0})
}

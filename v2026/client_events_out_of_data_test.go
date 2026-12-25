package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The out-of-data upsell and the data and plan alerts: each constructor makes
// exactly its name with only its props, within the closed schema the server
// mirrors (server model/onboarding_event_schema.go: plan free|pro, offer
// welcome|trial|data, both required), and the web's json path takes it.
func TestOutOfDataUpsellEvents(t *testing.T) {
	for _, c := range []struct {
		event *ClientEvent
		name  string
		props string
	}{
		{event: NewAlertDataLowShownEvent(), name: "alert.data_low.shown", props: `{}`},
		{event: NewAlertProEndingShownEvent(), name: "alert.pro_ending.shown", props: `{}`},
		{event: NewUpsellOutOfDataShownEvent(UpsellPlanFree, UpsellOfferWelcome), name: "upsell.out_of_data.shown", props: `{"offer":"welcome","plan":"free"}`},
		{event: NewUpsellOutOfDataShownEvent(UpsellPlanFree, UpsellOfferTrial), name: "upsell.out_of_data.shown", props: `{"offer":"trial","plan":"free"}`},
		{event: NewUpsellOutOfDataShownEvent(UpsellPlanPro, UpsellOfferData), name: "upsell.out_of_data.shown", props: `{"offer":"data","plan":"pro"}`},
		{event: NewUpsellOutOfDataTappedEvent(UpsellPlanFree, UpsellOfferWelcome), name: "upsell.out_of_data.tapped", props: `{"offer":"welcome","plan":"free"}`},
		{event: NewUpsellOutOfDataTappedEvent(UpsellPlanPro, UpsellOfferData), name: "upsell.out_of_data.tapped", props: `{"offer":"data","plan":"pro"}`},
		// the apps' own literals, with stray space
		{event: NewUpsellOutOfDataTappedEvent(" free", "trial "), name: "upsell.out_of_data.tapped", props: `{"offer":"trial","plan":"free"}`},
	} {
		if c.event == nil {
			t.Fatalf("%s %s: no event", c.name, c.props)
		}
		connect.AssertEqual(t, c.name, c.event.Name)
		connect.AssertEqual(t, true, c.event.At != "")
		connect.AssertEqual(t, c.props, c.event.PropsJson())
		connect.AssertEqual(t, nil, checkClientEvent(c.event))

		wire, err := json.Marshal([]*ClientEvent{c.event})
		connect.AssertEqual(t, nil, err)
		parsed, err := ParseClientEventsJson(string(wire))
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, 1, parsed.Len())
		connect.AssertEqual(t, c.name, parsed.Get(0).Name)
		connect.AssertEqual(t, c.props, parsed.Get(0).PropsJson())
	}

	// both props are required by the server, from its closed sets: an event
	// it would refuse is not made
	for _, c := range []struct {
		plan  string
		offer string
	}{
		{plan: "", offer: UpsellOfferTrial},
		{plan: UpsellPlanFree, offer: ""},
		{plan: "supporter", offer: UpsellOfferData},
		{plan: "Pro", offer: UpsellOfferData},
		{plan: UpsellPlanFree, offer: "packs"},
	} {
		connect.AssertEqual(t, true, NewUpsellOutOfDataShownEvent(c.plan, c.offer) == nil)
		connect.AssertEqual(t, true, NewUpsellOutOfDataTappedEvent(c.plan, c.offer) == nil)
	}

	// the queue takes no nil event
	q := newClientEventQueue(t.Context(), (&fakeEventSender{}).send, func() bool { return false }, nil, "", EventPlatformAndroid, "1.0", "en", clientEventFlushInterval)
	defer q.Close()
	q.Add(NewUpsellOutOfDataShownEvent("", ""))
	connect.AssertEqual(t, 0, q.PendingCount())
	q.Add(NewAlertDataLowShownEvent())
	connect.AssertEqual(t, 1, q.PendingCount())

	// the alerts take no props
	_, err := ParseClientEventsJson(`[{"name": "alert.data_low.shown", "props": {"plan": "free"}}]`)
	connect.AssertEqual(t, true, err != nil)
	// and the upsell events only theirs
	_, err = ParseClientEventsJson(`[{"name": "upsell.out_of_data.shown", "props": {"plan": "free", "offer": "trial", "surface": "out_of_data"}}]`)
	connect.AssertEqual(t, true, err != nil)
}

// The offer issue's out-of-data surface is the server's
// (OnboardingOfferSurfaceOutOfData), and it goes out on the wire as given.
func TestOfferSurfaceOutOfData(t *testing.T) {
	connect.AssertEqual(t, "out_of_data", OfferSurfaceOutOfData)
	wire, err := json.Marshal(&OnboardingOfferIssueArgs{Surface: OfferSurfaceOutOfData})
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, `{"surface":"out_of_data"}`, string(wire))
}

package sdk

import (
	"encoding/json"
	"testing"

	"github.com/urnetwork/connect/v2026"
)

// The welcome offer decision every app's onboarding makes: shown where the
// platform can show it, unless the in-app offer experiment holds the network
// out; an unassigned network (no experiment on the surface) is shown it.
func TestWelcomeOfferShows(t *testing.T) {
	for _, c := range []struct {
		variant   string
		available bool
		shows     bool
	}{
		{variant: "control", available: true, shows: true},
		{variant: ExperimentVariantHoldout, available: true, shows: false},
		{variant: "", available: true, shows: true},
		{variant: "control", available: false, shows: false},
		{variant: ExperimentVariantHoldout, available: false, shows: false},
		{variant: "", available: false, shows: false},
	} {
		if shows := WelcomeOfferShows(c.variant, c.available); shows != c.shows {
			t.Errorf("variant %q available %t: shows %t, want %t", c.variant, c.available, shows, c.shows)
		}
	}
}

// The decision's event is sent in every arm with the decision as its shows
// prop, so the holdout counts where it would have seen the offer; a client
// that cannot show the offer in any arm sends none. Its props are within the
// closed schema the server mirrors, and the web's json path takes it.
func TestNewOfferScreenEligibleEvent(t *testing.T) {
	connect.AssertEqual(t, true, NewOfferScreenEligibleEvent(OfferSurfaceIntroStep, "offer_screen_test", "control", false) == nil)

	for _, c := range []struct {
		experiment string
		variant    string
		props      string
	}{
		{experiment: "offer_screen_test", variant: "control", props: `{"experiment":"offer_screen_test","shows":true,"surface":"intro_step","variant":"control"}`},
		{experiment: "offer_screen_test", variant: ExperimentVariantHoldout, props: `{"experiment":"offer_screen_test","shows":false,"surface":"intro_step","variant":"holdout"}`},
		// no experiment runs on the surface: shown, nothing to stamp
		{experiment: "", variant: "", props: `{"shows":true,"surface":"intro_step"}`},
	} {
		event := NewOfferScreenEligibleEvent(OfferSurfaceIntroStep, c.experiment, c.variant, true)
		if event == nil {
			t.Fatalf("variant %q: no event", c.variant)
		}
		connect.AssertEqual(t, EventOfferScreenEligible, event.Name)
		connect.AssertEqual(t, true, event.At != "")
		connect.AssertEqual(t, c.props, event.PropsJson())
		connect.AssertEqual(t, nil, checkClientEvent(event))

		wire, err := json.Marshal([]*ClientEvent{event})
		connect.AssertEqual(t, nil, err)
		parsed, err := ParseClientEventsJson(string(wire))
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, 1, parsed.Len())
		connect.AssertEqual(t, c.props, parsed.Get(0).PropsJson())
	}
}

package sdk

// The onboarding's in-app welcome offer decision, and its exposure event
// (offer.screen.eligible).
//
// Every app's onboarding decides once, where the flow starts and the plan
// response has arrived, whether this run shows the welcome offer: the intro
// plan step's welcome price and the final offer page. WelcomeOfferShows is
// that decision, the same in every app: the platform can show the offer to
// this account at all (`available`: a store that can sell Pro here, the
// assignment an App Store build waits for, a flow that is not resuming after a
// checkout), and the network is not held out by the in-app offer experiment
// (the plan response's arm on ExperimentSurfaceOfferInApp).
//
// The in-app offer experiments counted every network they were assigned as
// exposed, including the networks whose app could never show the screen (the
// App Store build in users' hands, hosted-proxy API accounts), in both arms.
// NewOfferScreenEligibleEvent records the decision in every arm, the holdout
// where it would have seen the offer, so a readout can count only the networks
// that reached it (the server rollup's "<experiment>@exposed" rows). An app
// sends it at the decision, for OfferSurfaceIntroStep, once the arm is known,
// whatever the arm; the server keeps the first per network and surface.

// EventOfferScreenEligible is the decision's event name.
const EventOfferScreenEligible = "offer.screen.eligible"

// WelcomeOfferShows reports whether this client shows the in-app welcome
// offer. `variant` is the plan response's arm on ExperimentSurfaceOfferInApp,
// "" when no experiment runs on it: the offer is the product and the holdout
// the exception, so an unassigned network is shown it. `available` is false
// where the platform cannot show this account the offer whatever the arm.
func WelcomeOfferShows(variant string, available bool) bool {
	return available && variant != ExperimentVariantHoldout
}

// NewOfferScreenEligibleEvent: the onboarding reached its welcome offer
// decision for `surface` (OfferSurfaceIntroStep where the flow decides, or
// OfferSurfaceFinalScreen), in any arm. experiment and variant are the plan
// response's assignment on ExperimentSurfaceOfferInApp ("" when none) and
// available as WelcomeOfferShows takes it; the event's shows prop is
// WelcomeOfferShows. Nil when not available: a network that could not be
// shown the offer in any arm is not exposed to it.
func NewOfferScreenEligibleEvent(surface string, experiment string, variant string, available bool) *ClientEvent {
	if !available {
		return nil
	}
	return newClientEvent(EventOfferScreenEligible).
		setString("surface", surface).
		setBool("shows", WelcomeOfferShows(variant, available)).
		setString("experiment", experiment).
		setString("variant", variant)
}

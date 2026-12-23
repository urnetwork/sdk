//go:build !sidecar_page

package sdk

import (
	"slices"
	"strings"
)

// The paywall impression (paywall.shown): one event each time a surface that
// sells Pro is presented, on every platform, carrying where it was opened
// from. offer.screen.shown fires only while a welcome offer is on the
// surface, so without this event the Get Pro and upgrade sheets, the
// out-of-data notices that open plans, and the Pro feature gates were
// invisible, as was every paywall after the offer expired and in the offer
// test's holdout.
//
// The entry points and features are closed sets, the same on every platform
// and in the server schema (server model/onboarding_event_schema.go). The
// web's twin is js/src/utils/paywall_events.ts, and both replay
// js/test/paywall_purchase_vectors.json. A platform sends one event per
// presentation, not per redraw: the guard is the platform's, since only it
// knows when a sheet is presented again.

const EventPaywallShown = "paywall.shown"

// Where a paywall was opened from (paywall.shown entry_point).
const (
	// the onboarding's plan picker, its first step
	PaywallEntryPointOnboardingPlan = "onboarding_plan"
	// the onboarding's welcome-offer page, its last step
	PaywallEntryPointOnboardingOffer = "onboarding_offer"
	// a plan button the user chose with no other reason in view: Get Pro,
	// Upgrade, Change or Renew on an account, plan, settings or connect surface
	PaywallEntryPointGetPro = "get_pro"
	// the balance ran out or is running out: an out-of-data or insufficient
	// balance notice, a connect the balance refused, the low data warning
	PaywallEntryPointOutOfData = "out_of_data"
	// a Pro feature the network does not have; the event's feature names it
	PaywallEntryPointFeatureGate = "feature_gate"
	// a payment that did not go through: the past due notice, or a purchase
	// the server refused, tried again
	PaywallEntryPointPaymentFailed = "payment_failed"
	// a campaign email's offer link
	PaywallEntryPointEmailLink = "email_link"
	// anything else, and any value outside this set
	PaywallEntryPointOther = "other"
)

// The Pro feature a feature gate is about (paywall.shown feature).
const (
	// the network's client limit: a device held at the limit, or a proxy
	// over it
	PaywallFeatureClientLimit = "client_limit"
	// a SOCKS, WireGuard or OpenVPN proxy (pro.yml socks_proxy,
	// wireguard_proxy and openvpn_proxy)
	PaywallFeatureProxyProtocol = "proxy_protocol"
	// a proxy whose exit no other proxy of the network uses
	PaywallFeatureUniqueExit = "unique_exit"
)

var paywallEntryPoints = []string{
	PaywallEntryPointOnboardingPlan,
	PaywallEntryPointOnboardingOffer,
	PaywallEntryPointGetPro,
	PaywallEntryPointOutOfData,
	PaywallEntryPointFeatureGate,
	PaywallEntryPointPaymentFailed,
	PaywallEntryPointEmailLink,
	PaywallEntryPointOther,
}

var paywallFeatures = []string{
	PaywallFeatureClientLimit,
	PaywallFeatureProxyProtocol,
	PaywallFeatureUniqueExit,
}

// A surface that sells Pro was presented. entryPoint is one of the
// PaywallEntryPoint* values; a value outside the set is sent as
// PaywallEntryPointOther, so the impression still counts. feature is one of
// the PaywallFeature* values, sent only with PaywallEntryPointFeatureGate and
// left out otherwise. offer is whether the welcome offer is on the surface.
func NewPaywallShownEvent(entryPoint string, feature string, offer bool) *ClientEvent {
	entryPoint = strings.TrimSpace(entryPoint)
	if !slices.Contains(paywallEntryPoints, entryPoint) {
		entryPoint = PaywallEntryPointOther
	}
	event := newClientEvent(EventPaywallShown).setString("entry_point", entryPoint)
	feature = strings.TrimSpace(feature)
	if entryPoint == PaywallEntryPointFeatureGate && slices.Contains(paywallFeatures, feature) {
		event.setString("feature", feature)
	}
	return event.setBool("offer", offer)
}

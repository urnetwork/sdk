//go:build !sidecar_page

package sdk

import (
	"slices"
	"strings"
)

// The beta's four closed-schema events (mmm/SIDECAR-BETA.md §10, G11): the
// request card shown, a request, a leave, and a member's beta link tapped.
// Each carries the program and one closed value, never an identifier or free
// text. The server's schema (server model/onboarding_event_schema.go) takes
// the same names, props and values. A constructor returns nil for a program
// or value outside its set, and the queue drops nil, so nothing the server
// would refuse is sent.
//
// The apps send `surface` EarlyAccessSurfaceBuild; ur.io sends install,
// products or app through ParseClientEventsJson.

// Event names.
const (
	EventEarlyAccessCardShown  = "early_access.card_shown"
	EventEarlyAccessRequested  = "early_access.requested"
	EventEarlyAccessLeft       = "early_access.left"
	EventEarlyAccessLinkTapped = "early_access.link_tapped"
)

// Where the card or the request was (card_shown and requested `surface`).
const (
	EarlyAccessSurfaceInstall  = "install"
	EarlyAccessSurfaceProducts = "products"
	EarlyAccessSurfaceApp      = "app"
	EarlyAccessSurfaceBuild    = "build"
)

// What was left (left `from`); EarlyAccessSnapshot.LeftFrom gives it.
const (
	EarlyAccessLeftFromWaitlist = "waitlist"
	EarlyAccessLeftFromBeta     = "beta"
)

// Which beta link was tapped (link_tapped `platform`): TestFlight's for
// iPhone, iPad and Mac is ios.
const (
	EarlyAccessLinkPlatformIos     = "ios"
	EarlyAccessLinkPlatformAndroid = "android"
	EarlyAccessLinkPlatformDesktop = "desktop"
)

var earlyAccessEventPrograms = []string{
	EarlyAccessProgramSidecar,
}

var earlyAccessSurfaces = []string{
	EarlyAccessSurfaceInstall,
	EarlyAccessSurfaceProducts,
	EarlyAccessSurfaceApp,
	EarlyAccessSurfaceBuild,
}

var earlyAccessLeftFroms = []string{
	EarlyAccessLeftFromWaitlist,
	EarlyAccessLeftFromBeta,
}

var earlyAccessLinkPlatforms = []string{
	EarlyAccessLinkPlatformIos,
	EarlyAccessLinkPlatformAndroid,
	EarlyAccessLinkPlatformDesktop,
}

// The two client paths share a closed set of names, keys and values. In
// particular a web page cannot put arbitrary text in an allowed prop.
func earlyAccessEventProp(name string) (string, []string) {
	switch name {
	case EventEarlyAccessCardShown, EventEarlyAccessRequested:
		return "surface", earlyAccessSurfaces
	case EventEarlyAccessLeft:
		return "from", earlyAccessLeftFroms
	case EventEarlyAccessLinkTapped:
		return "platform", earlyAccessLinkPlatforms
	default:
		return "", nil
	}
}

// An event with the program and one closed prop, or nil when either is
// outside its set.
func newEarlyAccessEvent(name string, program string, value string) *ClientEvent {
	key, values := earlyAccessEventProp(name)
	program = strings.TrimSpace(program)
	value = strings.TrimSpace(value)
	if !slices.Contains(earlyAccessEventPrograms, program) || !slices.Contains(values, value) {
		return nil
	}
	return newClientEvent(name).setString("program", program).setString(key, value)
}

// The request card was presented on surface (an EarlyAccessSurface* value):
// once per presentation, not per redraw.
func NewEarlyAccessCardShownEvent(program string, surface string) *ClientEvent {
	return newEarlyAccessEvent(EventEarlyAccessCardShown, program, surface)
}

// The person tapped Request beta on surface (an EarlyAccessSurface* value).
func NewEarlyAccessRequestedEvent(program string, surface string) *ClientEvent {
	return newEarlyAccessEvent(EventEarlyAccessRequested, program, surface)
}

// The person left the waitlist or the beta (EarlyAccessLeftFrom*, from the
// snapshot before leaving).
func NewEarlyAccessLeftEvent(program string, from string) *ClientEvent {
	return newEarlyAccessEvent(EventEarlyAccessLeft, program, from)
}

// A member tapped a beta link (EarlyAccessLinkPlatform*).
func NewEarlyAccessLinkTappedEvent(program string, platform string) *ClientEvent {
	return newEarlyAccessEvent(EventEarlyAccessLinkTapped, program, platform)
}

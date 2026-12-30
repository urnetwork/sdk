//go:build !sidecar_page

package sdk

// hosted_proxies_status.go -- what an app or the web says about hosted proxies
// once they are part of Pro: nothing, "yours works until {date}", or "part of
// Pro".
//
// The server decides, and reports it beside the network's proxies
// (GET /network/proxies `plan`):
//   - no hosted_proxies: the rule is not in force, or the server is from before
//     it. Every surface reads and behaves as it did before the rule, so a
//     client may ship first;
//   - "included": the network has hosted proxies, by Pro or another allowance;
//   - "grace": the network has no Pro and keeps its hosted proxy until
//     hosted_proxies_end_time;
//   - "pro_required": the network needs Pro for a hosted proxy.
//
// A create the rule refuses says the same: auth-client's error with the reason
// proxy_pro_required (HostedProxiesStatusForRefusal). The reason decides, never
// a flag beside it.
//
// No clock is read here: a client whose clock is wrong would contradict the
// server, and an app reads the plan again every hour while it is open
// (ProFeaturesViewController). A date is said only when the server sent one.
//
// The notice on an app's main screen and above its device list is the Pro
// features notice (pro_features_status.go), which carries this status and words
// it for a network that holds a proxy.
//
// js/src/utils/hosted_proxies.ts is the TypeScript twin, for ur.io and the
// extension, and js/test/hosted_proxies_vectors.json holds the vectors both
// replay.

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// the server's words for what the network has (plan hosted_proxies)
	HostedProxiesIncluded    = "included"
	HostedProxiesGrace       = "grace"
	HostedProxiesProRequired = "pro_required"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// nothing to say
	HostedProxiesPromptNone = ""
	// hosted proxies are moving to Pro, and the network's works until EndTime
	HostedProxiesPromptGrace = "grace"
	// hosted proxies are part of Pro, and the network has no Pro
	HostedProxiesPromptProRequired = "pro_required"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// the settings entry to the proxies page on ur.io, as before the rule: its
	// note says which proxy types need Pro
	HostedProxiesEntryUnchanged = ""
	// the entry opens the page, and its note says only that. It names no plan:
	// it is a link out of the app, and the page sells Pro
	HostedProxiesEntrySite = "site"
	// the entry says hosted proxies are part of Pro and opens the app's own
	// upgrade flow, never the page
	HostedProxiesEntryUpgrade = "upgrade"
)

// AuthNetworkClientReasonProxyProRequired is the reason of an auth-client
// refused because hosted proxies are part of Pro (AuthNetworkClientError.Reason).
// Untyped so gomobile exports it on every app platform.
const AuthNetworkClientReasonProxyProRequired = "proxy_pro_required"

// HostedProxiesEmbedAddress is where someone whose proxy needs go beyond the
// plans writes to us, as a text shows it: an email address, so a link to it is a
// mailto. The name is from when the line pointed at the Embed plan; it stays
// because released sdks export it. Untyped so gomobile exports it on every app
// platform.
const HostedProxiesEmbedAddress = "support@ur.io"

// HostedProxiesStatus is one readout of what to say about hosted proxies. Plain
// fields so gomobile and the cgo/js bindings carry it as is.
type HostedProxiesStatus struct {
	// what a surface that offers hosted proxies says: HostedProxiesPromptNone,
	// HostedProxiesPromptGrace or HostedProxiesPromptProRequired
	Prompt string
	// when the network's hosted proxy stops working without Pro, in unix epoch
	// milliseconds, as the server sent it; 0 for any other prompt
	EndTime int64
	// the rule is in force, so no text may say that the free plan has a hosted
	// proxy: the benefits line names hosted proxies among what Pro adds
	PartOfPro bool
	// what the settings entry to the proxies page says and opens:
	// HostedProxiesEntryUnchanged, HostedProxiesEntrySite or
	// HostedProxiesEntryUpgrade
	Entry string
	// HostedProxiesEmbedAddress with a prompt, for the line that asks someone
	// with special proxy needs to tell us about their use case; else empty. An
	// app shows the line only in a build whose store allows a way to pay outside
	// it
	EmbedAddress string
}

// HostedProxiesStatusFor reads the network's proxies list (GET /network/proxies)
// into what to say. A nil list, or one whose plan does not report hosted
// proxies, says nothing. Never nil.
func HostedProxiesStatusFor(result *NetworkClientsResult) *HostedProxiesStatus {
	if result == nil || result.Plan == nil || result.Plan.HostedProxies == "" {
		return &HostedProxiesStatus{}
	}
	plan := result.Plan
	status := &HostedProxiesStatus{
		PartOfPro: true,
		Entry:     HostedProxiesEntrySite,
	}
	switch {
	case plan.Pro:
		// a network that holds Pro is never told to upgrade
	case plan.HostedProxies == HostedProxiesGrace && plan.HostedProxiesEndTime != nil:
		status.Prompt = HostedProxiesPromptGrace
		status.EndTime = plan.HostedProxiesEndTime.UnixMilli()
		status.EmbedAddress = HostedProxiesEmbedAddress
	case plan.HostedProxies == HostedProxiesProRequired:
		status.Prompt = HostedProxiesPromptProRequired
		status.Entry = HostedProxiesEntryUpgrade
		status.EmbedAddress = HostedProxiesEmbedAddress
	}
	return status
}

// HostedProxiesStatusForRefusal is what to say for a refused auth-client: that
// hosted proxies are part of Pro when that is the reason, and nothing for any
// other refusal. Never nil.
func HostedProxiesStatusForRefusal(refusal *AuthNetworkClientError) *HostedProxiesStatus {
	if refusal == nil || refusal.Reason != AuthNetworkClientReasonProxyProRequired {
		return &HostedProxiesStatus{}
	}
	return &HostedProxiesStatus{
		Prompt:       HostedProxiesPromptProRequired,
		PartOfPro:    true,
		Entry:        HostedProxiesEntryUpgrade,
		EmbedAddress: HostedProxiesEmbedAddress,
	}
}

func cloneHostedProxiesStatus(status *HostedProxiesStatus) *HostedProxiesStatus {
	if status == nil {
		return &HostedProxiesStatus{}
	}
	copied := *status
	return &copied
}

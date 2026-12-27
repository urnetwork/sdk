//go:build !sidecar_page

package sdk

// pro_features_status.go -- the "Pro features in use" notice: a network
// without Pro whose hosted proxies hold SOCKS or WireGuard credentials, or
// connected over OpenVPN, the three proxy features pro.yml puts in Pro (server
// model/pro.go).
//
// While the server's enforce_features switch is off, every plan uses SOCKS,
// WireGuard and OpenVPN. Once it is on, the proxy refuses them to a network
// without Pro: a SOCKS sign-in fails, a WireGuard peer is dropped, an OpenVPN
// connection is refused at its next handshake, and a new proxy is issued none
// of them. HTTP and HTTPS keep working while the network has hosted proxies at
// all. Every proxy issued while the switch was off holds a SOCKS url, so a
// network without Pro that holds any proxy from then has the notice.
//
// Once hosted proxies as a whole are part of Pro (hosted_proxies_status.go),
// the notice says that instead, to a network without Pro that holds a proxy of
// any kind: one notice, about the widest thing that changes for it.
//
// The server decides everything the notice says (GET /network/proxies):
//   - the list's plan: whether the network holds Pro now, read live and not
//     from the jwt's pro claim, which is stale after an upgrade or a lapse,
//     whether enforce_features is on, and whether the network has hosted
//     proxies (hosted_proxies);
//   - each proxy's pro_features: the Pro-only features it holds credentials
//     for, and openvpn_proxy when it connected over OpenVPN in the last 14
//     days.
//
// A server before the plan reports none, and the notice stays off: without a
// live Pro the client could tell a Pro network to upgrade.
//
// The prompt is the decision an app shows, the same on every platform
// (ProFeaturesStatus.Prompt):
//   - ProFeaturesPromptUpgrade, before enforcement: SOCKS, WireGuard and
//     OpenVPN proxies are part of Pro, and an upgrade keeps them working;
//   - ProFeaturesPromptStopped, after enforcement: they stopped working on the
//     network's proxies, and an upgrade turns them back on;
//   - ProFeaturesPromptStoppedGrace: they stopped, and HTTP and HTTPS work until
//     HostedProxies.EndTime;
//   - ProFeaturesPromptHostedProxiesGrace: hosted proxies are moving to Pro, and
//     the network's work until HostedProxies.EndTime;
//   - ProFeaturesPromptHostedProxiesProRequired: hosted proxies are part of Pro,
//     and the network's no longer work without it.
//
// Each offers the app's upgrade flow, the one the client limit prompt opens.
// The app shows the prompt where it lists the network's proxies, and as a
// notice on its main screen, which ProFeaturesNoticeTracker shows and
// withdraws as ClientLimitNoticeTracker does the client limit's notice.
//
// js/src/utils/pro_features.ts is the TypeScript twin, for ur.io, and
// js/test/pro_features_vectors.json holds the vectors both replay.

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// the pro.yml feature names the server lists in a proxy's pro_features
	ProFeatureSocksProxy     = "socks_proxy"
	ProFeatureWireguardProxy = "wireguard_proxy"
	ProFeatureOpenVpnProxy   = "openvpn_proxy"
)

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// nothing to say: the network holds Pro, holds no proxy its plan leaves
	// out, or the server did not report its plan
	ProFeaturesPromptNone = ""
	// enforcement is off: SOCKS, WireGuard and OpenVPN proxies are part of Pro,
	// and an upgrade keeps them working
	ProFeaturesPromptUpgrade = "upgrade"
	// enforcement is on: SOCKS, WireGuard and OpenVPN stopped working on the
	// network's proxies, and an upgrade turns them back on
	ProFeaturesPromptStopped = "stopped"
	// as ProFeaturesPromptStopped, and hosted proxies are moving to Pro: HTTP and
	// HTTPS work on the network's proxies until HostedProxies.EndTime
	ProFeaturesPromptStoppedGrace = "stopped_grace"
	// hosted proxies are moving to Pro: the network's work until
	// HostedProxies.EndTime
	ProFeaturesPromptHostedProxiesGrace = "hosted_proxies_grace"
	// hosted proxies are part of Pro: the network's no longer work without it,
	// and an upgrade turns them back on
	ProFeaturesPromptHostedProxiesProRequired = "hosted_proxies_pro_required"
)

// NetworkProxiesPlan is the plan the server reports beside the network's
// proxies (GET /network/proxies `plan`).
type NetworkProxiesPlan struct {
	// the network holds Pro now, read live by the server
	Pro bool `json:"pro"`
	// the server refuses SOCKS, WireGuard and OpenVPN to a network without Pro
	// (pro.yml enforce_features)
	ProFeaturesEnforced bool `json:"pro_features_enforced"`
	// whether the network has hosted proxies: HostedProxiesIncluded,
	// HostedProxiesGrace or HostedProxiesProRequired; empty while hosted proxies
	// are on every plan, and from a server before this
	// (hosted_proxies_status.go)
	HostedProxies string `json:"hosted_proxies,omitempty"`
	// when the network's hosted proxy stops working without Pro
	// (HostedProxiesGrace only)
	HostedProxiesEndTime *Time `json:"hosted_proxies_end_time,omitempty"`
}

// ProFeaturesStatus is one readout of the network's Pro features in use.
// Plain fields so gomobile and the cgo/js bindings carry it as is.
type ProFeaturesStatus struct {
	// what the app shows, a ProFeaturesPrompt constant
	Prompt string
	// the network's hosted proxies, of any kind
	ProxyCount int
	// the network's proxies that hold a SOCKS url, those that hold a
	// WireGuard config, and those that connected over OpenVPN in the last 14
	// days, of the features the free plan does not include. A proxy with more
	// than one counts in each.
	SocksProxyCount     int
	WireguardProxyCount int
	OpenVpnProxyCount   int
	// the server reported the network's plan with its proxies; false for a
	// server before it, or before the list loaded
	PlanKnown bool
	// the network holds Pro now (PlanKnown only)
	Pro bool
	// the server refuses SOCKS, WireGuard and OpenVPN to a network without Pro
	// (PlanKnown only)
	ProFeaturesEnforced bool
	// what to say about hosted proxies as a whole: the date of a grace prompt,
	// the settings entry to the proxies page, and whether the benefits line
	// names them (hosted_proxies_status.go). Never nil.
	HostedProxies *HostedProxiesStatus
}

// ProFeaturesStatusFor reads the network's proxies list (GET /network/proxies)
// into the notice's status. A nil list, or one without the plan, has no
// prompt.
func ProFeaturesStatusFor(result *NetworkClientsResult) *ProFeaturesStatus {
	status := &ProFeaturesStatus{HostedProxies: HostedProxiesStatusFor(result)}
	if result == nil {
		return status
	}
	if result.Clients != nil {
		for i := 0; i < result.Clients.Len(); i += 1 {
			client := result.Clients.Get(i)
			if client == nil {
				continue
			}
			status.ProxyCount += 1
			if client.ProFeatures == nil {
				continue
			}
			if client.ProFeatures.Contains(ProFeatureSocksProxy) {
				status.SocksProxyCount += 1
			}
			if client.ProFeatures.Contains(ProFeatureWireguardProxy) {
				status.WireguardProxyCount += 1
			}
			if client.ProFeatures.Contains(ProFeatureOpenVpnProxy) {
				status.OpenVpnProxyCount += 1
			}
		}
	}
	if result.Plan == nil {
		return status
	}
	status.PlanKnown = true
	status.Pro = result.Plan.Pro
	status.ProFeaturesEnforced = result.Plan.ProFeaturesEnforced
	status.Prompt = proFeaturesPromptFor(status)
	return status
}

// proFeaturesPromptFor decides the prompt: none for a Pro network, or with no
// plan from the server. Hosted proxies as a whole come first, for a network that
// holds one; then SOCKS, WireGuard and OpenVPN: what stopped once enforcement is
// on, and the upgrade before.
func proFeaturesPromptFor(status *ProFeaturesStatus) string {
	inUse := 0 < status.SocksProxyCount || 0 < status.WireguardProxyCount || 0 < status.OpenVpnProxyCount
	stopped := inUse && status.ProFeaturesEnforced
	hostedPrompt := HostedProxiesPromptNone
	if 0 < status.ProxyCount {
		hostedPrompt = status.HostedProxies.Prompt
	}
	switch {
	case !status.PlanKnown || status.Pro:
		return ProFeaturesPromptNone
	case hostedPrompt == HostedProxiesPromptProRequired:
		return ProFeaturesPromptHostedProxiesProRequired
	case hostedPrompt == HostedProxiesPromptGrace && stopped:
		return ProFeaturesPromptStoppedGrace
	case hostedPrompt == HostedProxiesPromptGrace:
		return ProFeaturesPromptHostedProxiesGrace
	case stopped:
		return ProFeaturesPromptStopped
	case inUse:
		return ProFeaturesPromptUpgrade
	default:
		return ProFeaturesPromptNone
	}
}

func cloneProFeaturesStatus(status *ProFeaturesStatus) *ProFeaturesStatus {
	if status == nil {
		return nil
	}
	copied := *status
	copied.HostedProxies = cloneHostedProxiesStatus(status.HostedProxies)
	return &copied
}

const (
	// Keep these untyped so gomobile exports them on every app platform.

	// leave the notice as it is
	ProFeaturesNoticeNone = ""
	// show the notice and alert the user
	ProFeaturesNoticePost = "post"
	// show the notice, or replace the one showing, without alerting
	ProFeaturesNoticeUpdate = "update"
	// withdraw the notice
	ProFeaturesNoticeRemove = "remove"
)

// ProFeaturesNoticeTracker decides the notice an app shows on its main screen
// for the network's Pro features in use, the same on every platform; the app
// supplies only the words and the notice itself. Its rules are the client
// limit notice's (ClientLimitNoticeTracker), with a sign-in in place of a
// connection request:
//   - the notice shows while the status has a prompt;
//   - it alerts once per sign-in: a notice that returns after it went shows
//     again without alerting, and a prompt change (enforcement turning on, or
//     hosted proxies moving to Pro) replaces it in place;
//   - it goes when the prompt ends (an upgrade, or no proxy it is about left)
//     and at Reset (sign out);
//   - Dismiss, the user closing it, withdraws it until its prompt changes or
//     it ends and returns, and Reset clears that.
//
// The list of proxies shows the status's prompt whatever the tracker says.
//
// Not safe for concurrent use: an app calls it from one thread, its main thread.
type ProFeaturesNoticeTracker struct {
	// a notice shows, saying shownPrompt
	shown       bool
	shownPrompt string
	// a notice alerted during this sign-in
	alerted bool
	// the prompt the user dismissed; ProFeaturesPromptNone when none is
	dismissedPrompt string
}

func NewProFeaturesNoticeTracker() *ProFeaturesNoticeTracker {
	return &ProFeaturesNoticeTracker{}
}

// Update takes the network's current status and returns what to do with the
// notice: one of the ProFeaturesNotice actions.
func (self *ProFeaturesNoticeTracker) Update(status *ProFeaturesStatus) string {
	prompt := ProFeaturesPromptNone
	if status != nil {
		prompt = status.Prompt
	}
	if prompt == ProFeaturesPromptNone {
		// a prompt that returns later shows again, quietly
		self.dismissedPrompt = ProFeaturesPromptNone
		return self.withdraw()
	}
	if prompt == self.dismissedPrompt {
		return self.withdraw()
	}
	// a new prompt ends the dismissal of the old one
	self.dismissedPrompt = ProFeaturesPromptNone
	if self.shown && self.shownPrompt == prompt {
		return ProFeaturesNoticeNone
	}
	self.shown = true
	self.shownPrompt = prompt
	if self.alerted {
		return ProFeaturesNoticeUpdate
	}
	self.alerted = true
	return ProFeaturesNoticePost
}

// Dismiss is the user closing the notice. It returns ProFeaturesNoticeRemove
// when one shows, and keeps it withdrawn while its prompt stays the same.
func (self *ProFeaturesNoticeTracker) Dismiss() string {
	if !self.shown {
		return ProFeaturesNoticeNone
	}
	self.dismissedPrompt = self.shownPrompt
	return self.withdraw()
}

// Reset ends the sign-in, for a sign out or an account switch, and returns
// what to do with the notice: ProFeaturesNoticeRemove when one shows.
func (self *ProFeaturesNoticeTracker) Reset() string {
	self.alerted = false
	self.dismissedPrompt = ProFeaturesPromptNone
	return self.withdraw()
}

// GetShownPrompt is the prompt of the notice showing, ProFeaturesPromptNone
// when none does.
func (self *ProFeaturesNoticeTracker) GetShownPrompt() string {
	if !self.shown {
		return ProFeaturesPromptNone
	}
	return self.shownPrompt
}

func (self *ProFeaturesNoticeTracker) withdraw() string {
	if !self.shown {
		return ProFeaturesNoticeNone
	}
	self.shown = false
	self.shownPrompt = ProFeaturesPromptNone
	return ProFeaturesNoticeRemove
}

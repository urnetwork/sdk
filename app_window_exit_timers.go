//go:build !sidecar_page

package sdk

// The exit timers of an app's windows (owner, 2026-11-14: "go ahead and fix
// all 5"; connect ip_remote_multi_client_exit_stall.go and
// transfer_link_evidence.go).
//
// An exit that takes packets and acknowledges none of them holds every flow
// on it until its window client's send-ack lifetime closes the sequence, and
// a hole in an exit's return stream freezes every flow on it until the
// receive sequence's GapTimeout. Connect's window defaults, 30 s and 60 s,
// are what the owner's iOS logs of 2026-11-13 measured: 15 exits held their
// flows for the whole 30 s (70% of the flows reset), and four exits held a
// hole for the whole 60 s, one of them carrying 65 flows.
//
// The apps shortened both to 12 s and 15 s on wall time, calibrated on Wi-Fi
// logs (64 of 65 transport losses under 5 s). On a phone with a slow, lossy
// or interrupted link that ended healthy exits (cellular-1210 §2.3): at a
// 1.5 s round trip a handover's re-dial takes 6-9 s, and a 9 s fade that
// starts 2.9 s after an exit's last acknowledgement is answered only about
// 20 s after it, once the segment's resends, backed off to 3 s and 6 s inside
// the fade and capped at 8 s, get through; the lifetime ended the channel
// 12-22 s in and reset every tcp flow on it.
//
// So the apps now keep the short bounds only where they are calibrated: while
// the device's link delivers. Every window client's timers leave out the time
// the device's own link is silent: its carrier down, a network change, a
// resume (connect transfer_link_evidence.go). On top of that the apps set:
//   - WarmAckTimeout 12 s and WarmGapTimeout 15 s: the short bounds, which
//     end an exit only while the tunnel receives from other exits, counted
//     from the start of that run of traffic. Then the exit's silence is its
//     own: a provider that is gone still leaves in 12 s;
//   - connect's AckTimeout 30 s and GapTimeout 60 s as the full bounds, for a
//     silence nothing explains. 30 s outlasts that 9 s fade at a 1.5 s round
//     trip (about 20 s, with room for one more lost resend) and equals the
//     platform transport's read deadline and the no-send-ack verdict
//     (connect BlackholeTimeout), which end a dead carrier at the same time.
//
// A gone provider's idle exit is convicted by its idle ping's send-ack
// lifetime, so connect's ping wait (CPingTimeout, 40 s) outlasts the full
// lifetime; while the apps ran 12 s that held by itself.
//
// Every app platform runs these: iOS, Android, and the macOS, Windows and
// Linux desktops build their DeviceLocal windows here, and the apps read none
// of these timers themselves. A hosted device (DeviceLocalSettings
// .HostedIncompatible, the proxy service) keeps connect's values, and so does
// the device's own provider client, whose settings these never touch.
//
// Neither timer cuts an exit that is merely slow. The send-ack lifetime
// renews on every advance of the cumulative head (connect
// SendSequence.ackLifetimeDeadline), so it ends only an exit whose head has
// stopped; and a hole in a working, lossy stream fills within a few resend
// rounds, far inside the gap timeout. A gap timeout evicts its exit only
// while the tunnel receives return traffic (connect receiveGapTimedOut), so a
// phone between networks keeps its exits.

import (
	"time"

	"github.com/urnetwork/connect"
)

const (
	// The short send-ack lifetime of an app window client, while the device's
	// link delivers: about four send-stall bars (3 s), and outside every
	// transport loss in the owner's Wi-Fi logs of 2026-11-13 (64 of 65 were
	// under 5 s, the other under 10 s). The full bound stays connect's.
	appWindowWarmAckTimeout = 12 * time.Second
	// The short receive gap timeout of an app window client, while the
	// device's link delivers: a hole in a working, lossy stream fills within a
	// few resend rounds, so one still open at 15 s is an exit that has stopped
	// resending it. Above the short send-ack lifetime, so an exit whose acks
	// stopped too leaves by the lifetime. The full bound stays connect's.
	appWindowWarmGapTimeout = 15 * time.Second
)

// Gives the windows of an app device the app's short send-ack lifetime. A
// hosted device keeps connect's.
func applyAppWindowAckTimeout(settings *connect.MultiClientSettings, deviceLocalSettings *DeviceLocalSettings) {
	if settings == nil || deviceLocalSettings == nil || deviceLocalSettings.HostedIncompatible {
		return
	}
	settings.WarmAckTimeout = appWindowWarmAckTimeout
}

// Gives one window client of an app device the app's short receive gap
// timeout. The settings are the window client's own, built fresh for it; a
// hosted device keeps connect's.
func applyAppWindowGapTimeout(clientSettings *connect.ClientSettings, deviceLocalSettings *DeviceLocalSettings) {
	if clientSettings == nil || clientSettings.ReceiveBufferSettings == nil ||
		deviceLocalSettings == nil || deviceLocalSettings.HostedIncompatible {
		return
	}
	clientSettings.ReceiveBufferSettings.WarmGapTimeout = appWindowWarmGapTimeout
}

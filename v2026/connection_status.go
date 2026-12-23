package sdk

// The connection status the connect screen shows (connect_view_controller.go)
// and the rule that gives it for a grid's window. Neither needs anything the
// iOS network extension's binding (ios_extension) leaves out, so both build in
// every binding, and the extension's tests read the status of their windows
// as the screen would show it (fixed_ip_backup_window_test.go).

type ConnectionStatus = string

const (
	Disconnected   string = "DISCONNECTED"
	Connecting     string = "CONNECTING"
	DestinationSet string = "DESTINATION_SET"
	Connected      string = "CONNECTED"
	// ConnectFailed is the window honesty layer's terminal outcome: the
	// connect window hit its outcome deadline twice with zero providers Added
	// (WindowExpandEvent.Failed / WindowStatus.Failed). The app renders a
	// failure state with a Retry; the session itself is still standing, so a
	// provider that lands later flips this back to Connecting/Connected.
	ConnectFailed string = "CONNECT_FAILED"
)

// gridConnectionStatus is the status shown for a connected grid.
//
// A window is Connected when it reaches its minimum size. The minimum (4 for
// the mobile quality window, 2 for a quality or speed profile) is not capped by
// the number of providers the selected location has, so in a location with
// fewer providers than the minimum the window can never be satisfied, and the
// status stayed Connecting with every provider of the location already active.
// When the active providers cover the location's provider count, there is no
// provider left to connect to, and the status is Connected.
// A location without a provider count (best available, a group, a client id)
// relies on the window minimum alone.
func gridConnectionStatus(
	minSatisfied bool,
	failed bool,
	activeProviderCount int,
	locationProviderCount int32,
) ConnectionStatus {
	// the satisfied cases, the rule the device's post-quantum notice also
	// reads (connectionSatisfied)
	if connectionSatisfied(minSatisfied, activeProviderCount, locationProviderCount) {
		return Connected
	}
	if failed {
		// the window honesty layer's terminal outcome: zero Added past
		// both deadlines. Checked after the satisfied cases so a recovered
		// window's satisfied state always wins.
		return ConnectFailed
	}
	return Connecting
}

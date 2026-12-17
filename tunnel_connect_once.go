//go:build !js && !ios_extension

// The once per tunnel connect decision of the apple apps.
//
// An apple app asks the running tunnel for some things once per connect: the
// macOS app asks for the identity the tunnel presents (AppProvider), and the
// iOS and macOS apps hand the tunnel the provide power mode. The app learns
// the tunnel's status from the system's status notifications, and those
// repeat: each connection object the app makes for a profile reports the
// status again once it has read it, and a reasserting tunnel reports connected
// again. An app that acted on every connected report sent the tunnel a message
// per report; with an observer that also loaded the profiles per report, each
// load made the next report and the macOS app ran out of mach ports (the
// 2026.12.3 crash reports).
//
// A connect is identified by its connect time, the time the system gives the
// session when it connected (NEVPNConnection.connectedDate), which every
// connection object of that session reports alike.
package sdk

import (
	"sync"
)

// Acts once per tunnel connect. The app reports every status it observes for
// its own tunnel, with the connect time of a connected session, and runs its
// action when the report answers true:
//   - a connected report acts once per connect time, and never again for that
//     connect time, whatever is reported between: a report of a session that
//     already acted, after a disconnected one from a new connection object
//     that had not read the status yet, is the same connect;
//   - a connected report without a connect time (0) acts once, and again only
//     after a disconnected or invalid report. A connect time reported later in
//     the same connect is adopted without acting;
//   - every other status (connecting, reasserting, disconnecting, unknown)
//     changes nothing.
//
// Safe for concurrent use.
type TunnelConnectOnce struct {
	stateLock sync.Mutex
	// whether a connected report acted since the last disconnected or invalid
	// report
	acted bool
	// the connect time of the last connect acted on, or 0 when it acted
	// without one
	actedConnectTimeUnixMilli int64
}

// Nothing reported yet: the first connected report acts.
func NewTunnelConnectOnce() *TunnelConnectOnce {
	return &TunnelConnectOnce{}
}

// Reports a status the app observes for its tunnel, one of the
// AppProviderTunnelStatus values, with the connected session's connect time
// in unix milliseconds (0 when there is none). True when the app acts now.
func (self *TunnelConnectOnce) Report(tunnelStatus string, connectTimeUnixMilli int64) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	switch tunnelStatus {
	case AppProviderTunnelStatusConnected:
	case AppProviderTunnelStatusDisconnected, AppProviderTunnelStatusInvalid:
		self.acted = false
		return false
	default:
		return false
	}

	if connectTimeUnixMilli != 0 && connectTimeUnixMilli == self.actedConnectTimeUnixMilli {
		// the connect already acted on
		self.acted = true
		return false
	}
	if self.acted {
		if connectTimeUnixMilli == 0 {
			return false
		}
		if self.actedConnectTimeUnixMilli == 0 {
			// the connect acted without a time: this is its time
			self.actedConnectTimeUnixMilli = connectTimeUnixMilli
			return false
		}
		// a new connect time without a disconnect report between: a connect
		// whose disconnect was not observed
	}
	self.acted = true
	self.actedConnectTimeUnixMilli = connectTimeUnixMilli
	return true
}

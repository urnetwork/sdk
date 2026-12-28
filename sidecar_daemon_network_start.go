//go:build !ios_extension && !js && !sidecar_http

// Whether anybody has started the person's network, and the hold's part in a start (§7.5; owner decision 1148). A paired
// daemon that starts the network runs as a top-level client meanwhile, and is given back to this app's client by one
// more pairing (§5.8), which needs no press: the person pressed to start.

package sdk

import "time"

// SidecarDaemonSnapshot.NetworkStart.
const (
	// Nobody has started the network, as its server says.
	SidecarDaemonNetworkStartAbsent = "absent"
	// This computer is starting it.
	SidecarDaemonNetworkStartAsked = "asked"
	// The start has ended, and this computer is being paired again. The person has nothing to do. Then started, or absent
	// where the server refused the start.
	SidecarDaemonNetworkStartReturn  = "return"
	SidecarDaemonNetworkStartStarted = "started"
)

// What the daemon says of networkId's start, "" where it has not read it.
func sidecarDaemonNetworkStartOf(status *sidecarControlStatus, networkId *Id) string {
	for i := range status.Networks {
		if row := &status.Networks[i]; sidecarControlSameId(row.NetworkId, networkId) {
			return row.NetworkStart
		}
	}
	return ""
}

// Whether a start in this state still replaces the daemon's client.
func sidecarDaemonStartsNetwork(networkStart string) bool {
	return networkStart == SidecarDaemonNetworkStartAsked || networkStart == SidecarDaemonNetworkStartReturn
}

// Pairs again where look found a start that waits for it, and answers how long until the next look, 0 for none by time.
// Each try mints a client, so they are bounded: a daemon that never takes one would use up the person's devices.
func (self *SidecarDaemon) followNetworkStart(look *sidecarDaemonLook) time.Duration {
	if person := look.attached.identity.sidecarPerson; person != self.returnPerson {
		self.returnPerson, self.returnCount = person, 0
	}
	switch look.networkStart {
	case SidecarDaemonNetworkStartAsked:
		// the daemon tells each step, and one that was missed is seen here
		self.returnCount = 0
		return self.tuning.LookMaxInterval
	case SidecarDaemonNetworkStartAbsent, SidecarDaemonNetworkStartStarted:
		// the pairing was taken: absent after a start that the server refused, which the person may ask for again
		self.returnCount = 0
	case SidecarDaemonNetworkStartReturn:
		if self.tuning.ReturnMaxCount <= self.returnCount {
			return 0
		}
		if rest := self.tuning.ReturnInterval - self.now().Sub(self.returnTime); 0 < self.returnCount && 0 < rest {
			return rest
		}
		ready := func(snapshot *SidecarDaemonSnapshot) bool {
			return snapshot.State == SidecarDaemonStateReady && snapshot.NetworkStart == SidecarDaemonNetworkStartReturn
		}
		if self.actWhere(ready, SidecarDaemonActionPair, self.tuning.PairTimeout, self.pair) {
			self.returnCount += 1
			self.returnTime = self.now()
		}
		// the action that runs looks again as it ends
	}
	return 0
}

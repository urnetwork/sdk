//go:build !sidecar_page

package sdk

import (
	"github.com/urnetwork/connect"
)

// The local route's nat of a connected device: the multi client's local nat
// (deviceMultiClientLocalUserNatSettings), read for a debug app's samples.
// The counts are connect's (RemoteUserNatMultiClient.LocalNatStats): the
// flows the nat holds now and the most it has held at once, the new flows and
// the packets its ledger refused, by protocol, those a parent ledger (the
// transfer root) refused while the nat ledger had room, the flows a flow cap
// evicted, and the packets the local route dropped while the ledger had not
// admitted the nat. All of them start over with each multi client, that is at
// each connect. The ledger's use and limit are the device's nat ledger, which
// the fallback, exit and local nats share.

// The stats of the connected device's multi client's local nat, and true; or
// zero stats and false while the device has no multi client (disconnected, or
// a fixed destination). Takes stateLock briefly; the read is connect's
// atomics, outside it.
func (self *DeviceLocal) localRouteNatStats() (connect.MultiClientLocalNatStats, bool) {
	multiClient := func() *connect.RemoteUserNatMultiClient {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		multiClient, _ := self.remoteUserNatClient.(*connect.RemoteUserNatMultiClient)
		return multiClient
	}()
	if multiClient == nil {
		return connect.MultiClientLocalNatStats{}, false
	}
	return multiClient.LocalNatStats(), true
}

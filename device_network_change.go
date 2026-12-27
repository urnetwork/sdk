//go:build !sidecar_page

package sdk

// device_network_change.go -- the network changes the host reports, as events
// for the device's own components.
//
// The host watches the OS network in the process that runs the device:
// ConnectivityManager on android, NWPathMonitor in the apple tunnel, the egress
// monitor of the windows service, the route watch of the linux daemon. It
// reports three things:
//   - SetOffline: whether the OS has a network for the device at all;
//   - NetworkChanged: the path moved to another network, type or interface;
//   - NetworkQualityChanged: the quality of the same path moved, for example
//     validated, constrained, metered or expensive flipped, or a signal level
//     crossed a bar.
//
// Each report becomes one networkChange for the listeners here, and for the
// device's retry of a failed connect (device_local_network_retry.go), which runs
// in the process that runs the tunnel, so it also runs with the app closed.
//
// The offline report also sets the transport delay's NoNetwork, which hides the
// slow internet notice (transport_delay.go). Before the host's first report the
// device's offline state is only DefaultOffline, so NoNetwork stays false: a
// host that does not report the network keeps the notice as it was.

import (
	"time"

	"github.com/urnetwork/connect"
)

// One network change the host reported.
type networkChange string

const (
	// the OS has a network for the device again (SetOffline false)
	networkChangeBack networkChange = "back"
	// the OS has no network for the device (SetOffline true)
	networkChangeLost networkChange = "lost"
	// another network, type or interface (NetworkChanged)
	networkChangePath networkChange = "path"
	// the quality of the same path moved (NetworkQualityChanged)
	networkChangeQuality networkChange = "quality"
)

// Hears the network changes of a device. Must not block: the host reports
// changes from its own threads.
type networkChangeListener interface {
	networkChanged(change networkChange)
}

// Whether the host said that the OS has no network for the device. False until
// the host reports it.
func (self *DeviceLocal) noNetwork() bool {
	return self.offlineReported.Load() && self.offline.Load()
}

func (self *DeviceLocal) addNetworkChangeListener(listener networkChangeListener) Sub {
	if self.networkChangeListeners == nil {
		return newSub(func() {})
	}
	callbackId := self.networkChangeListeners.Add(listener)
	return newSub(func() {
		self.networkChangeListeners.Remove(callbackId)
	})
}

// Tells the device's retry of a failed connect and the listeners, on the
// caller's goroutine.
func (self *DeviceLocal) networkChangeReported(change networkChange) {
	if self.networkRetry != nil {
		self.networkRetry.changed(change)
	}
	if self.networkChangeListeners == nil {
		return
	}
	for _, listener := range self.networkChangeListeners.Get() {
		connect.HandleError(func() {
			listener.networkChanged(change)
		})
	}
}

// The OS network went away (offline) or came back. A network that comes back
// starts the transport quality over: the samples and stalls from before, and
// the time the transports tried without a network, say nothing about it.
// Otherwise the time without a network would read as slow as soon as the
// network is back. Then the listeners hear the change.
func (self *DeviceLocal) networkAvailabilityChanged(offline bool) {
	if !offline {
		if self.transportDelay != nil {
			self.transportDelay.restart()
		}
		if self.transportConnect != nil {
			self.transportConnect.restartStalls(time.Now())
		}
	}
	self.notifyTransportDelay()
	if offline {
		self.networkChangeReported(networkChangeLost)
	} else {
		self.networkChangeReported(networkChangeBack)
	}
}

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
// Each report becomes one networkChange for the listeners here. The connect
// screen listens to retry a failed connect when the network changes
// (connect_view_controller_network_retry.go). A DeviceRemote hears the changes
// of its device process through the device rpc, so the app's connect screen
// follows the network that the tunnel sees.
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

// Tells the listeners, on the caller's goroutine.
func (self *DeviceLocal) networkChangeReported(change networkChange) {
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

// The device process's network changes, which the remote hears through the
// device rpc. A device process that predates them answers no listener, and the
// remote hears no change.
func (self *DeviceRemote) addNetworkChangeListener(listener networkChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.networkChangeListeners,
		"DeviceLocalRpc.AddNetworkChangeListener",
		"DeviceLocalRpc.RemoveNetworkChangeListener",
	)
}

// A network change the device process pushed.
func (self *DeviceRemote) networkChangeReported(change networkChange) {
	listeners := func() []networkChangeListener {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return listenerList(self.networkChangeListeners)
	}()
	for _, listener := range listeners {
		connect.HandleError(func() {
			listener.networkChanged(change)
		})
	}
}

// AddNetworkChangeListener forwards the device's network changes to the remote
// listener listenerId.
func (self *DeviceLocalRpc) AddNetworkChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addNetworkChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addNetworkChangeListenerWithLock(listenerId connect.Id) {
	self.networkChangeListenerIds[listenerId] = true
	if self.networkChangeListenerSub == nil {
		self.networkChangeListenerSub = self.deviceLocal.addNetworkChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeNetworkChangeListenerWithLock(listenerId connect.Id) {
	delete(self.networkChangeListenerIds, listenerId)
	if len(self.networkChangeListenerIds) == 0 && self.networkChangeListenerSub != nil {
		self.networkChangeListenerSub.Close()
		self.networkChangeListenerSub = nil
	}
}

// RemoveNetworkChangeListener stops forwarding to the remote listener
// listenerId.
func (self *DeviceLocalRpc) RemoveNetworkChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeNetworkChangeListenerWithLock(listenerId)
	return nil
}

// The device's networkChangeListener. The reverse notification coalesces with
// one still queued, so a burst of changes reaches the remote as its last one.
// That is enough: each change only says the network moved.
func (self *DeviceLocalRpc) networkChanged(change networkChange) {
	self.reverseNotify("DeviceRemoteRpc.NetworkChanged", string(change))
}

// NetworkChanged re-emits a network change the device process pushed.
func (self *DeviceRemoteRpc) NetworkChanged(change string, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]NetworkChanged %s", change)
	self.dispatch(func() {
		self.deviceRemote.networkChangeReported(networkChange(change))
	})
	return nil
}

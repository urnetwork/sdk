package sdk

import (
	"errors"
)

// A DeviceRemote reaches its device process over rpc, and no call holds
// stateLock across that i/o. The apps call the remote's getters on their main
// thread; a getter that waited for stateLock while another call's rpc held it
// (a write, another read, an api request) waited as long as the device process
// took to answer, up to the call timeout. The apple app's launch hang was ~50
// main thread calls waiting behind one another this way while the tunnel
// extension started.
//
// A call takes stateLock to read the current service and its state, releases
// it for the rpc (deviceRemoteRpc), and takes it again to record the answer.
// The writes (setters and other commands) also hold commandLock across their
// rpc, which keeps them in order with one another, with the run loop's sync
// request (takeSyncRequest) and with the device's change reports (the
// DeviceRemoteRpc handlers' state updates), as stateLock did: a write reaches
// the device before or after a sync takes the pending state, never between its
// rpc and its pending state, and a report the device makes during a write's
// rpc lands after the write's own state. Reads, listener changes and api
// requests never take commandLock, so none of them waits for a write's rpc. A
// read's answer can land after a newer report; it only feeds the last known
// state a read answers with no connection, which the next sync replaces.
//
// Lock order: commandLock, then stateLock.

var errDeviceRemoteNoService = errors.New("rpc service is down")

// deviceRemoteRpc runs call on the current service without stateLock. It is
// called with stateLock held and holds it again when it returns. A call that
// fails closes the service it used, when that is still the current one.
func deviceRemoteRpc[T any](
	self *DeviceRemote,
	call func(rpcService *rpcClient, rpcCleanup func()) (T, error),
) (T, error) {
	service := self.service
	if service == nil {
		var zero T
		return zero, errDeviceRemoteNoService
	}
	self.stateLock.Unlock()
	failed := false
	result, err := call(service, func() {
		failed = true
	})
	if failed {
		self.closeServiceInstance(service)
	}
	self.stateLock.Lock()
	return result, err
}

// deviceRemoteRpcVoid is deviceRemoteRpc for a call with no answer.
func deviceRemoteRpcVoid(
	self *DeviceRemote,
	call func(rpcService *rpcClient, rpcCleanup func()) error,
) error {
	_, err := deviceRemoteRpc(self, func(rpcService *rpcClient, rpcCleanup func()) (struct{}, error) {
		return struct{}{}, call(rpcService, rpcCleanup)
	})
	return err
}

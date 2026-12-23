//go:build !sidecar_page

package sdk

import (
	"errors"
	"time"
)

// A DeviceRemote reaches its device process over rpc, and no call holds
// stateLock across that i/o. The apps call the remote's getters on their main
// thread; a getter that waited for stateLock while another call's rpc held it
// (a write, another read, an api request) waited as long as the device process
// took to answer, up to the call timeout. The getters' own reads run in the
// background (device_remote_getter_read.go).
//
// A call takes stateLock to read the current service and its state, releases
// it for the rpc (deviceRemoteRpc), and takes it again to record the answer.
// Two orders keep what that released lock kept:
//
//   - The writes (setters and other commands) hold commandLock across their
//     rpc (lockCommand), which keeps them in order with one another, with the
//     run loop's sync request (takeSyncRequest) and with the device's change
//     reports: a write reaches the device before or after a sync takes the
//     pending state, never between its rpc and its pending state, and a report
//     the device makes during a write's rpc lands after the write's own state.
//     A setter, and any write that answers nothing, makes its rpc on the
//     remote's writer and returns at once (device_remote_write_queue.go); a
//     command with an answer makes it on its caller. Reads, most listener
//     changes and api requests never take commandLock, so none of them waits
//     for a write's rpc.
//   - A read records its answer only when nothing it could contradict landed
//     during its rpc (deviceRemoteReadRpc): a write, a report and a sync each
//     bump stateRevision as they end. An answer they overtook may predate them,
//     and recording it would put the older value back: in the state a getter
//     answers with no connection, in the lists an edit starts from, and, for
//     the split rules, the dns settings and the blocker, in what is saved for
//     the next device (device_remote_saved_settings.go). A read that records
//     nothing needs none of this, and asks once.
//
// Lock order: commandLock, then stateLock.

var errDeviceRemoteNoService = errors.New("rpc service is down")

// How often an overtaken read asks, and how long it may have taken to ask again
// (deviceRemoteReadRpc): a slow device process is asked once.
const deviceRemoteReadAttemptCount = 3
const deviceRemoteReadRetryTimeout = 250 * time.Millisecond

// lockCommand takes commandLock and stateLock for a write, a report or a sync
// request, and returns their release, which ends the change as reads see it.
// The release is deferred: `defer self.lockCommand()()`.
func (self *DeviceRemote) lockCommand() func() {
	self.commandLock.Lock()
	self.stateLock.Lock()
	return func() {
		self.stateRevision += 1
		self.stateLock.Unlock()
		self.commandLock.Unlock()
	}
}

// deviceRemoteRpc runs call on the current service without stateLock. It is
// called with stateLock held and holds it again when it returns, also by a
// panic in call, so the caller's own release stands. A call that fails closes
// the service it used, when that is still the current one.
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
	defer self.stateLock.Lock()
	failed := false
	result, err := call(service, func() {
		failed = true
	})
	if failed {
		self.closeServiceInstance(service)
	}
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

// deviceRemoteReadRpc is deviceRemoteRpc for a read whose caller records the
// answer before it releases stateLock, and reports whether it may: current is
// false for an answer that a write, a report or a sync overtook during the rpc,
// or one from a service that has since been replaced. The read asks again, a
// few times and only while the device process answers quickly, so that what it
// answers follows the change; then it answers what it has, unrecorded.
func deviceRemoteReadRpc[T any](
	self *DeviceRemote,
	call func(rpcService *rpcClient, rpcCleanup func()) (T, error),
) (result T, current bool, err error) {
	startTime := time.Now()
	for attempt := 1; ; attempt += 1 {
		service := self.service
		revision := self.stateRevision
		result, err = deviceRemoteRpc(self, call)
		if err != nil {
			return result, false, err
		}
		if self.service == service && self.stateRevision == revision {
			return result, true, nil
		}
		if deviceRemoteReadAttemptCount <= attempt || deviceRemoteReadRetryTimeout <= time.Since(startTime) {
			return result, false, nil
		}
	}
}

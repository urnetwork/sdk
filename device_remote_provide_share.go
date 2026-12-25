//go:build !sidecar_page

package sdk

// device_remote_provide_share.go -- the share limits through the device rpc
// (provide_share.go). The app sets them on its remote; the device process,
// which runs the provider, applies and keeps them, and pushes its status.
//
// The limits follow the provider extender setting's pattern: a write while
// the device process cannot be reached is queued and replayed at the next
// sync, and a device process too old to have the setter drops the write
// rather than replaying it on every reconnect. The status follows the client
// limit status: the getter answers the last value, which the reads in the
// background (device_remote_getter_read.go) keep, and the listener is
// compatible, so an app attached to an older device process keeps its session
// and reads the getter.

import (
	"reflect"
	"time"

	"github.com/urnetwork/connect"
)

func cloneProvideShareLimits(limits *ProvideShareLimits) *ProvideShareLimits {
	if limits == nil {
		return nil
	}
	clone := *limits
	return &clone
}

func cloneProvideShareStatus(status *ProvideShareStatus) *ProvideShareStatus {
	if status == nil {
		return nil
	}
	clone := *status
	return &clone
}

// The status of a device that shares nothing: no limits and no data this
// month.
func noneProvideShareStatus(now time.Time) *ProvideShareStatus {
	start, end := provideSharePeriod(now, time.UTC)
	return &ProvideShareStatus{
		PeriodStartMillis: start.UnixMilli(),
		PeriodEndMillis:   end.UnixMilli(),
	}
}

// GetProvideShareLimits answers the limits of the local device: the value
// queued for it, else the last value read or reported, else none. The device
// reports its limits in its status alone, so limits that are not what the
// status listeners were told are told to them (device_remote_unreported.go).
func (self *DeviceRemote) GetProvideShareLimits() *ProvideShareLimits {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	// a pending write is the device's state once delivered
	if self.state.ProvideShareLimits.IsSet {
		return self.provideShareLimitsWithLock()
	}
	deviceRemoteUnreportedReadWithLock(
		self,
		"DeviceLocalRpc.GetProvideShareLimits",
		func() any {
			return *self.provideShareLimitsWithLock()
		},
		func(limits *ProvideShareLimits) func() {
			if limits != nil {
				self.lastKnownState.ProvideShareLimits.Set(cloneProvideShareLimits(limits))
			}
			return nil
		},
		nil,
		self.tellProvideShareLimits,
	)
	return self.provideShareLimitsWithLock()
}

// What GetProvideShareLimits answers, a copy, with the change that waits for
// the next sync made. Must be called with stateLock.
func (self *DeviceRemote) provideShareLimitsWithLock() *ProvideShareLimits {
	limits := ProvideShareLimits{}
	if known := self.state.ProvideShareLimits.Get(self.lastKnownState.ProvideShareLimits.Get(nil)); known != nil {
		limits = *known
	}
	limits = self.waitingProvideShareLimitsChange.apply(limits)
	return &limits
}

// Tells the status listeners the last status with the limits the getter
// answers: a screen reads the limits again when those of the status are not
// the ones it shows. Called without stateLock.
func (self *DeviceRemote) tellProvideShareLimits() {
	deviceRemoteTellListeners(
		self,
		self.provideShareStatusChangeListeners,
		func() *ProvideShareStatus {
			status := self.provideShareStatusWithLock()
			limits := self.provideShareLimitsWithLock()
			status.MaxBytesPerSecond = limits.MaxBytesPerSecond
			status.MonthlyByteCount = limits.MonthlyByteCount
			return status
		},
		ProvideShareStatusChangeListener.ProvideShareStatusChanged,
	)
}

// Keeps a status the device answered or reported, with the limits it has them
// in force, unless a write of them is pending: limits changed elsewhere (a
// command line, another app) are the ones a change here starts from. Must be
// called with stateLock.
func (self *DeviceRemote) learnProvideShareStatusWithLock(status *ProvideShareStatus) {
	self.lastProvideShareStatus = cloneProvideShareStatus(status)
	if !self.state.ProvideShareLimits.IsSet {
		self.lastKnownState.ProvideShareLimits.Set(&ProvideShareLimits{
			MaxBytesPerSecond: status.MaxBytesPerSecond,
			MonthlyByteCount:  status.MonthlyByteCount,
		})
	}
}

// SetProvideShareLimits writes both limits through to the local device, which
// keeps them and applies them at once. While the device process cannot be
// reached the value is queued and replayed at the next sync; a device process
// too old to have the setter drops the write. A hosted device has no provider,
// so the setter is guarded there as SetProvideMode is.
func (self *DeviceRemote) SetProvideShareLimits(limits *ProvideShareLimits) {
	self.changeProvideShareLimits("SetProvideShareLimits", newProvideShareLimitsChange(limits))
}

// SetProvideShareLimits of the sharing speed alone: the budget stays as the
// device has it.
func (self *DeviceRemote) SetProvideShareMaxBytesPerSecond(maxBytesPerSecond int64) {
	self.changeProvideShareLimits("SetProvideShareMaxBytesPerSecond", provideShareLimitsChange{
		maxBytesPerSecond: &maxBytesPerSecond,
	})
}

// SetProvideShareLimits of the monthly budget alone: the speed stays as the
// device has it.
func (self *DeviceRemote) SetProvideShareMonthlyByteCount(monthlyByteCount int64) {
	self.changeProvideShareLimits("SetProvideShareMonthlyByteCount", provideShareLimitsChange{
		monthlyByteCount: &monthlyByteCount,
	})
}

func (self *DeviceRemote) changeProvideShareLimits(name string, change provideShareLimitsChange) {
	if self.hostedIncompatibleGuarded(name) {
		return
	}
	self.writeProvideShareLimitsChange(change)
}

// Writes the limits with the change made. The rpc carries both, and the remote
// may know the other limit not at all, before its first sync, or not as it is
// now, after a change made elsewhere. So a change of one waits for a
// connection, and is made over the limits the device then answers; a change
// made elsewhere between that answer and the write, which follows it at once,
// is the one thing it can undo. A change of both is queued as any write is. The
// run loop calls it after each sync with no change, for the one that waits.
func (self *DeviceRemote) writeProvideShareLimitsChange(change provideShareLimitsChange) {
	// what the write sets, once it is made
	var limits ProvideShareLimits
	// delivered in the background (device_remote_write_queue.go)
	deviceRemoteWrite(
		self,
		"ProvideShareLimits",
		func() bool {
			change = self.waitingProvideShareLimitsChange.then(change)
			if change == (provideShareLimitsChange{}) {
				return false
			}
			if self.service == nil && !change.both() {
				self.waitingProvideShareLimitsChange = change
				return false
			}
			limits = change.apply(*self.provideShareLimitsWithLock())
			self.waitingProvideShareLimitsChange = provideShareLimitsChange{}
			self.state.ProvideShareLimits.Set(cloneProvideShareLimits(&limits))
			return true
		},
		func(rpcService *rpcClient, rpcCleanup func()) error {
			if !change.both() {
				current, err := rpcCallNoArgAllowMissingMethod[*ProvideShareLimits](rpcService, "DeviceLocalRpc.GetProvideShareLimits", rpcCleanup)
				if err != nil {
					return err
				}
				limits = change.apply(*current)
			}
			return rpcCallVoidAllowMissingMethod(rpcService, "DeviceLocalRpc.SetProvideShareLimits", &limits, rpcCleanup)
		},
		func(err error) func() {
			switch {
			case err == nil:
				self.state.ProvideShareLimits.Unset()
				self.lastKnownState.ProvideShareLimits.Set(cloneProvideShareLimits(&limits))
			case rpcMissingMethodError(err):
				self.state.ProvideShareLimits.Unset()
				self.log.Infof("[dr]provide share limits dropped: the device process has no setter")
			case !change.both():
				// not delivered: it waits again, and the other limit stays the
				// device's
				self.state.ProvideShareLimits.Unset()
				self.waitingProvideShareLimitsChange = change.then(self.waitingProvideShareLimitsChange)
			default:
				// a queued value is kept as last known too, as SetProvideExtender keeps it
				self.lastKnownState.ProvideShareLimits.Set(cloneProvideShareLimits(&limits))
			}
			return nil
		},
	)
}

// GetProvideShareStatus answers the last status the local device answered or
// pushed, else none.
func (self *DeviceRemote) GetProvideShareStatus() *ProvideShareStatus {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()

	deviceRemoteNewerNoArgGetterReadWithLock(
		self,
		"DeviceLocalRpc.GetProvideShareStatus",
		func(status *ProvideShareStatus) func() {
			if status == nil {
				return nil
			}
			changed := !reflect.DeepEqual(self.lastProvideShareStatus, status)
			self.learnProvideShareStatusWithLock(status)
			if !changed {
				return nil
			}
			return deviceRemoteTellWithLock(
				self,
				self.provideShareStatusChangeListeners,
				self.provideShareStatusWithLock,
				ProvideShareStatusChangeListener.ProvideShareStatusChanged,
			)
		},
		nil,
	)
	return self.provideShareStatusWithLock()
}

// What GetProvideShareStatus answers. Must be called with stateLock.
func (self *DeviceRemote) provideShareStatusWithLock() *ProvideShareStatus {
	if self.lastProvideShareStatus != nil {
		return cloneProvideShareStatus(self.lastProvideShareStatus)
	}
	return noneProvideShareStatus(time.Now())
}

// The status mirrors as the client limit status does: the local device's
// callback is forwarded over the reverse rpc and re-emitted here. Compatible,
// so an app attached to a device process that does not have the listener yet
// keeps its session and degrades to the getter.
func (self *DeviceRemote) AddProvideShareStatusChangeListener(listener ProvideShareStatusChangeListener) Sub {
	return addCompatibleListener(
		self,
		listener,
		self.provideShareStatusChangeListeners,
		"DeviceLocalRpc.AddProvideShareStatusChangeListener",
		"DeviceLocalRpc.RemoveProvideShareStatusChangeListener",
	)
}

// The pushed status refreshes the cached last value, so a getter called right
// after a disconnect answers what the device last published.
func (self *DeviceRemote) provideShareStatusChanged(status *ProvideShareStatus) {
	listenerList := func() []ProvideShareStatusChangeListener {
		defer self.lockCommand()()
		if status != nil {
			self.learnProvideShareStatusWithLock(status)
		}
		return listenerList(self.provideShareStatusChangeListeners)
	}()
	// a listener is handed the published value, never nil
	published := cloneProvideShareStatus(status)
	if published == nil {
		published = noneProvideShareStatus(time.Now())
	}
	for _, provideShareStatusChangeListener := range listenerList {
		connect.HandleError(func() {
			provideShareStatusChangeListener.ProvideShareStatusChanged(cloneProvideShareStatus(published))
		})
	}
}

func (self *DeviceLocalRpc) GetProvideShareLimits(_ RpcNoArg, limits **ProvideShareLimits) error {
	*limits = self.deviceLocal.GetProvideShareLimits()
	return nil
}

func (self *DeviceLocalRpc) SetProvideShareLimits(limits *ProvideShareLimits, _ RpcVoid) error {
	if self.hostedIncompatibleRpcGuarded("SetProvideShareLimits") {
		return nil
	}
	self.deviceLocal.SetProvideShareLimits(limits)
	return nil
}

func (self *DeviceLocalRpc) GetProvideShareStatus(_ RpcNoArg, status **ProvideShareStatus) error {
	*status = self.deviceLocal.GetProvideShareStatus()
	return nil
}

// AddProvideShareStatusChangeListener forwards the device's provide share
// status to the remote listener listenerId.
func (self *DeviceLocalRpc) AddProvideShareStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.addProvideShareStatusChangeListenerWithLock(listenerId)
	return nil
}

// Subscribes to the device once, for the first remote listener.
func (self *DeviceLocalRpc) addProvideShareStatusChangeListenerWithLock(listenerId connect.Id) {
	self.provideShareStatusChangeListenerIds[listenerId] = true
	if self.provideShareStatusChangeListenerSub == nil {
		self.provideShareStatusChangeListenerSub = self.deviceLocal.AddProvideShareStatusChangeListener(self)
	}
}

// Unsubscribes from the device with the last remote listener.
func (self *DeviceLocalRpc) removeProvideShareStatusChangeListenerWithLock(listenerId connect.Id) {
	delete(self.provideShareStatusChangeListenerIds, listenerId)
	if len(self.provideShareStatusChangeListenerIds) == 0 && self.provideShareStatusChangeListenerSub != nil {
		self.provideShareStatusChangeListenerSub.Close()
		self.provideShareStatusChangeListenerSub = nil
	}
}

// RemoveProvideShareStatusChangeListener stops forwarding to the remote
// listener listenerId.
func (self *DeviceLocalRpc) RemoveProvideShareStatusChangeListener(listenerId connect.Id, _ RpcVoid) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.removeProvideShareStatusChangeListenerWithLock(listenerId)
	return nil
}

// ProvideShareStatusChanged is the device's ProvideShareStatusChangeListener.
func (self *DeviceLocalRpc) ProvideShareStatusChanged(status *ProvideShareStatus) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.provideShareStatusChangedWithLock(status)
}

// Enqueues an async, coalescing reverse notification (see sendLoop). Every
// field is a plain value, so the status crosses as it stands; gob cannot
// carry nil, so none is sent as a status of no sharing.
func (self *DeviceLocalRpc) provideShareStatusChangedWithLock(status *ProvideShareStatus) {
	if status == nil {
		status = noneProvideShareStatus(time.Now())
	}
	self.reverseNotify("DeviceRemoteRpc.ProvideShareStatusChanged", status)
}

// ProvideShareStatusChanged re-emits a status the device process pushed.
func (self *DeviceRemoteRpc) ProvideShareStatusChanged(status *ProvideShareStatus, _ RpcVoid) error {
	self.deviceRemote.log.Infof("[drrpc]ProvideShareStatusChanged")
	self.dispatch(func() {
		self.deviceRemote.provideShareStatusChanged(status)
	})
	return nil
}

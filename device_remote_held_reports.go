//go:build !sidecar_page

package sdk

// The device's reports that land while a write they follow is pending.
//
// A write is pending from its call until the device has it
// (device_remote_write_queue.go). A report that lands meanwhile was made
// before the device had the write: the writer holds commandLock across a
// write's rpc, and a report takes it. So the report is not told as it lands,
// which would flip a view back from the write the getters already answer.
//
// The next sync replays every value to its listeners, so a report dropped
// ahead of one is never missed. A write made while the rpc is live is delivered
// by the writer with no sync after it, and the device reports only what the
// write changed. A write that leaves the reported value as it was is then
// followed by nothing: a connect after the write that turned providing on, the
// second of two equal writes. Dropping the report lost the change, and the
// listeners and the getters kept the value from before it. So a report that
// lands while its write is pending is settled as the write is delivered:
//
//   - The provide mode and provide enabled follow the connect and control mode
//     writes as well as their own, and the written value does not say what they
//     become. The report is held, the latest of each, and is kept and told once
//     no write they follow is pending. When the last write did change them, the
//     device's report of that lands after it, so the listeners hear the changes
//     in order and the latest last. A provide mode write replaces a held mode
//     that differs from it: the device then reports the mode again.
//   - The offline listeners hear two values with a write each. A report's value
//     with no write pending is kept as it lands, and the pending write tells
//     both as it ends (DeviceRemote.offlineReported).
//   - A value setting, whose delivered write leaves its listeners to the
//     device's report, remembers that it dropped one, and the write tells its
//     value as it ends.
//
// The connect state and the other told settings (device_remote_connect_state.go,
// device_remote_setting_state.go) need neither: their values are the written
// ones, and the write tells them as it ends.
//
// A report can also arrive before a write is sent and be handled after the
// write ended: the reports of a connection are handled one at a time, and each
// waits for commandLock, which the writer takes again for every queued write.
// No write is pending by then, so the report was kept and told, and the app
// showed the value from before its own write until the device's report of the
// write was handled: a switch that flipped back for a moment, a connect
// location that read as none. So a report carries how many write rpcs were
// sent as it arrived (deviceRemoteReportArrival), and the connect state and
// the told settings with a write of their own drop one that arrived before
// their latest write was sent: the device made it before it had the write,
// which told its own value as it ended.
//
// A report that arrives after the write was sent is kept as before. It may
// still be one from before the write, on its way as the write was, and nothing
// in it says so. The device's report of the write, or its next change, follows
// it. The provide mode and provide enabled keep every report, whenever it
// arrived: they follow other writes too, and a write that leaves them as they
// were is followed by no report to replace a dropped one. So do the value
// settings, whose listeners hear a delivered write from the device's report.

// How many write rpcs the remote had sent as a report arrived.
type deviceRemoteReportArrival uint64

// The arrival of a report that arrives now. Called without stateLock, on the
// goroutine that reads the reports of a connection.
func (self *DeviceRemote) reportArrival() deviceRemoteReportArrival {
	return deviceRemoteReportArrival(self.writes.sent.Load())
}

// Whether a report arrived before the latest write of `key` was sent, so the
// device made it before it had that write. Must be called with stateLock.
func (self *DeviceRemote) reportPredatesWriteWithLock(arrival deviceRemoteReportArrival, key string) bool {
	return uint64(arrival) < self.writes.keySents[key]
}

// Guarded by `DeviceRemote.stateLock`.
type deviceRemoteHeldReports struct {
	provideMode    deviceRemoteValue[ProvideMode]
	provideEnabled deviceRemoteValue[bool]
	// the write keys of the value settings whose report was dropped
	droppedKeys map[string]bool
}

// Remembers that a report of the value setting written as `key` was dropped for
// its pending write. Must be called with stateLock.
func (self *DeviceRemote) dropReportWithLock(key string) {
	if self.heldReports.droppedKeys == nil {
		self.heldReports.droppedKeys = map[string]bool{}
	}
	self.heldReports.droppedKeys[key] = true
}

// Whether a report of the value setting written as `key` was dropped since its
// last write was delivered. The caller ends a delivered write, and tells the
// written value when one was, since the device may report nothing more. Must be
// called with stateLock.
func (self *DeviceRemote) takeDroppedReportWithLock(key string) bool {
	dropped := self.heldReports.droppedKeys[key]
	delete(self.heldReports.droppedKeys, key)
	return dropped
}

// Keeps the held provide reports as last known once no write they follow is
// pending, and returns their tells, to run once stateLock is released, or nil:
// the mode and then provide enabled, as the device reports them. Must be called
// with stateLock.
func (self *DeviceRemote) settleHeldReportsWithLock() func() {
	if self.provideQueuedWithLock() {
		return nil
	}
	provideMode := self.heldReports.provideMode
	self.heldReports.provideMode.Unset()
	provideEnabled := self.heldReports.provideEnabled
	self.heldReports.provideEnabled.Unset()

	var provideModeDeliver func()
	if provideMode.IsSet && self.settingsTold.provideMode.reportWithLock(provideMode.Value, false, &self.lastKnownState.ProvideMode) {
		provideModeDeliver = self.deliverProvideMode
	}
	var provideEnabledDeliver func()
	if provideEnabled.IsSet {
		self.lastKnownState.ProvideEnabled.Set(provideEnabled.Value)
		if self.settingsTold.provideEnabled.tellAgainWithLock(provideEnabled.Value) {
			provideEnabledDeliver = self.deliverProvideEnabled
		}
	}
	if provideModeDeliver == nil && provideEnabledDeliver == nil {
		return nil
	}
	return deviceRemoteAfter(provideModeDeliver, provideEnabledDeliver)
}

// Forgets the reports a sync replays. Must be called with stateLock, as the sync
// takes the pending state.
func (self *DeviceRemote) forgetHeldReportsWithLock() {
	self.heldReports = deviceRemoteHeldReports{}
}

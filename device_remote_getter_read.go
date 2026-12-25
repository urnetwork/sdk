//go:build !sidecar_page

package sdk

import (
	"reflect"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// A DeviceRemote getter answers without waiting on the device process. The
// apps call the getters on their main thread, and a getter that made its rpc
// there waited as long as the device process took to answer, up to the call
// timeout: the residual of the apple launch hang, whose main thread waited in
// the Go runtime under a getter after the remote's state lock no longer spanned
// any rpc (device_remote_rpc_unlocked.go).
//
// A getter answers from the remote's own state: a pending write first, then
// what the remote last learned of the device, else its default. The remote
// learns from the sync reply, from the device's reports, from its own writes,
// and from the getters' reads, which run in the background:
//
//   - A getter called while the rpc is live starts one read of its value on a
//     goroutine of the remote, unless a read of the same value is in flight,
//     and answers at once. A later call answers what the read learned.
//   - The read records its answer as the getter recorded it before: with
//     stateLock, and only when no write, report or sync overtook it
//     (deviceRemoteReadRpc), so an older answer never replaces a newer value.
//   - When the answer changes what the remote knew, the value's listeners are
//     told, as a report of the device tells them: through the told values for
//     the connect state and the settings (device_remote_connect_state.go,
//     device_remote_setting_state.go), and for the other values on the
//     connection's report dispatcher, after the reports the device made
//     before, with what the getter answers then. A listener that registers
//     seeds itself from the getters, which may answer a value the device
//     changed while nothing followed it; the read that seed starts tells the
//     listener the device's value.
//   - A change is one of the value, not of how the device wrote it down this
//     time (device_remote_value_changed.go): the same set in another order
//     tells nobody.
//   - A listener that is told reads the value again, so a read that told a
//     change starts another read, and a value that differs at every read (a
//     count that grows with traffic) would be read and told without end. So
//     after a read that changed what the remote knew, the next read of that
//     value starts GetterReadChangedInterval after that one started, once for
//     every call made meanwhile. The last read still starts after the last
//     call, so a change the device does not report is learned at most that
//     much later; one it reports is told at once, and the getter answers it.
//
// A value the device reports no change of is told to the listeners of the
// screen that shows it (device_remote_unreported.go).
//
// So a getter can answer a value the device has since changed, until the read
// it started lands. The values an app follows with listeners stay current,
// since the device reports their changes.
//
// The reads with no value of the remote's own (the stats, the exits, the probe
// results) keep their last answer, which a getter answers while the rpc is
// live, and nothing without it, as it answered nothing without a service
// before (deviceRemoteGetterAnswerWithLock). An answer outlives a reconnect,
// so a getter answers the last one until the read on the new connection lands.
//
// The apps decide on the connection state: whether connect is enabled, the
// connect location, the tunnel, the contract and window status, the client
// limit hold and the provide state. A native remote follows them itself
// (followConnectionState): the device reports each change of them whether or
// not an app listens, so their getters answer the device's last report, not
// a value from before a change nothing reported.
//
// A write returns at once too: its rpc is made on the remote's writer
// (device_remote_write_queue.go). A listener add still waits for its rpc.

// The answer a read with no value of the remote's own last got, and the
// connection it came from.
type deviceRemoteGetterAnswer struct {
	service *rpcClient
	answer  any
}

// Starts the background read of a getter's value (see the file comment) and
// returns at once. `record` is called with stateLock when the read's answer is
// current, and `recordMissing`, if not nil, when the device process has no
// such method (it predates it); each returns what to run once stateLock is
// released (the tell of a changed value, a save), or nil. Nothing starts
// without a service, while a read of the same method is in flight, or once
// the remote is closed. Must be called with stateLock.
func deviceRemoteGetterReadWithLock[T any](
	self *DeviceRemote,
	method string,
	call func(rpcService *rpcClient, rpcCleanup func()) (T, error),
	record func(answer T) func(),
	recordMissing func() func(),
) {
	deviceRemoteStartGetterReadWithLock(self, method, call, false, record, recordMissing)
}

// deviceRemoteGetterReadWithLock, where `keepOvertaken` also records an
// answer that a write, a report or a sync overtook. Must be called with
// stateLock.
func deviceRemoteStartGetterReadWithLock[T any](
	self *DeviceRemote,
	method string,
	call func(rpcService *rpcClient, rpcCleanup func()) (T, error),
	keepOvertaken bool,
	record func(answer T) func(),
	recordMissing func() func(),
) {
	if self.service == nil {
		return
	}
	overtakenRetryCount := 0
	if self.settings != nil {
		overtakenRetryCount = self.settings.GetterReadOvertakenRetryCount
	}
	deviceRemoteBackgroundWithLock(self, method, func() bool {
		for retry := 0; ; retry += 1 {
			var after func()
			// the reports of the connection whose reports overtook the read
			var overtakingReports *DeviceRemoteRpc
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()

				answer, current, err := deviceRemoteReadRpc(self, call)
				switch {
				case err == nil && (current || keepOvertaken):
					after = record(answer)
				case err == nil:
					overtakingReports = self.reports
				case recordMissing != nil && rpcMissingMethodError(err):
					after = recordMissing()
				}
			}()
			if after != nil {
				after()
			}
			// a burst of reports overtakes every quick attempt of a read: the
			// device replays each value the remote follows after a sync, which
			// is when the apps read. Asked again once the reports that arrived
			// are applied, the answer is no older than them
			if overtakingReports == nil || overtakenRetryCount <= retry || !overtakingReports.drain() {
				return after != nil
			}
		}
	})
}

// Runs `work` on a goroutine of the remote, one at a time per `key`, and
// returns at once. A start while the work of the key runs runs it once more
// after, so the last run starts after the last start: a getter called after a
// change the read in flight may predate gets a read after it. `work` returns
// whether it told a change (or saved a setting, as a read of one does each
// time); its next run then starts no sooner than GetterReadChangedInterval
// after it started, and a start meanwhile is run at that time (see the file
// comment). Nothing starts once the remote is
// closed. `work` is called without stateLock. Must be called with stateLock.
func deviceRemoteBackgroundWithLock(self *DeviceRemote, key string, work func() (changed bool)) {
	if self.closed {
		return
	}
	if self.backgroundKeyAgains == nil {
		self.backgroundKeyAgains = map[string]bool{}
	}
	if _, running := self.backgroundKeyAgains[key]; running {
		self.backgroundKeyAgains[key] = true
		return
	}
	self.backgroundKeyAgains[key] = false
	// added with stateLock while the remote is open, so before Close and the
	// join that waits for the workers
	self.backgroundWorkers.Add(1)
	go connect.HandleError(func() {
		defer self.backgroundWorkers.Done()
		for self.runBackgroundRead(key, work) {
			// A caller asked again while the preceding read ran.
		}
	})
}

// A caller taking stateLock after the last run must be able to start a new
// read. Decide to repeat or remove the key in the same critical section, so
// no caller can request another run from a worker that has decided to exit.
// After a run that told a change, the decision waits until
// GetterReadChangedInterval after the run's start.
func (self *DeviceRemote) runBackgroundRead(key string, work func() (changed bool)) (again bool) {
	changedInterval := time.Duration(0)
	if self.settings != nil {
		changedInterval = self.settings.GetterReadChangedInterval
	}
	completed := false
	defer func() {
		afterBackground := func() func(string) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if completed && self.backgroundKeyAgains[key] && !self.closed {
				self.backgroundKeyAgains[key] = false
				again = true
				return nil
			}
			// A panic also leaves the key available to a later caller.
			delete(self.backgroundKeyAgains, key)
			return self.testingAfterBackground
		}()
		if again {
			return
		}
		if completed && self.testingBackgroundChecked != nil {
			self.testingBackgroundChecked(key)
		}
		if afterBackground != nil {
			afterBackground(key)
		}
	}()

	startTime := time.Now()
	if work() && 0 < changedInterval {
		// from the start, so a caller that reads at this pace gets its read on
		// time, however long each takes
		select {
		case <-self.ctx.Done():
		case <-time.After(changedInterval - time.Since(startTime)):
		}
	}
	completed = true
	return
}

// Answers the last answer of a read with no value of the remote's own while
// the rpc is live, and starts the next read (see deviceRemoteGetterReadWithLock).
// The read keeps its answer even when a write, a report or a sync overtook it,
// since nothing else keeps such a value, but not one from a connection that
// has since been replaced. When `tell` is not nil and what the getter answers
// (`answer`, read with stateLock) changed with the answer kept, `tell` is
// called with stateLock and returns what to run once stateLock is released
// (the tell of the listeners), or nil. Must be called with stateLock.
func deviceRemoteGetterAnswerWithLock[T any](
	self *DeviceRemote,
	method string,
	call func(rpcService *rpcClient, rpcCleanup func()) (T, error),
	answer func() any,
	tell func() func(),
) (T, bool) {
	deviceRemoteStartGetterReadWithLock(
		self,
		method,
		func(rpcService *rpcClient, rpcCleanup func()) (deviceRemoteGetterAnswer, error) {
			answer, err := call(rpcService, rpcCleanup)
			if err != nil {
				return deviceRemoteGetterAnswer{}, err
			}
			return deviceRemoteGetterAnswer{
				service: rpcService,
				answer:  answer,
			}, nil
		},
		true,
		func(kept deviceRemoteGetterAnswer) func() {
			if kept.service != self.service {
				return nil
			}
			var answered any
			if tell != nil && answer != nil {
				answered = answer()
			}
			if self.getterAnswers == nil {
				self.getterAnswers = map[string]deviceRemoteGetterAnswer{}
			}
			known := self.getterAnswers[method]
			self.getterAnswers[method] = kept
			if tell == nil || answer == nil {
				return nil
			}
			if !deviceRemoteAnswersEqual(answered, answer()) {
				return tell()
			}
			if known.answer != nil {
				// the same answer, perhaps in another order: the one the app
				// has stays
				self.getterAnswers[method] = deviceRemoteGetterAnswer{
					service: kept.service,
					answer:  known.answer,
				}
			}
			return nil
		},
		nil,
	)
	return deviceRemoteGetterAnswerOfWithLock[T](self, method)
}

// The answer kept for `method`, while the rpc is live. Must be called with
// stateLock.
func deviceRemoteGetterAnswerOfWithLock[T any](self *DeviceRemote, method string) (answer T, ok bool) {
	if self.service == nil {
		return answer, false
	}
	kept, ok := self.getterAnswers[method]
	if !ok {
		return answer, false
	}
	answer, ok = kept.answer.(T)
	return answer, ok
}

// Keeps `answer` for `method` as a read on the live connection would, for a
// command whose success says what the device would answer now (a probe suite
// started or stopped), so the getter does not answer the value from before it.
// Must be called with stateLock.
func deviceRemoteKeepGetterAnswerWithLock(self *DeviceRemote, method string, answer any) {
	if self.service == nil {
		return
	}
	if self.getterAnswers == nil {
		self.getterAnswers = map[string]deviceRemoteGetterAnswer{}
	}
	self.getterAnswers[method] = deviceRemoteGetterAnswer{
		service: self.service,
		answer:  answer,
	}
}

// Returns the telling of a value's listeners, to run once stateLock is
// released, or nil when nothing listens or there is no connection: on the
// connection's report dispatcher, after the reports the device made before,
// each listener is told `answer()`, the value the getter answers then, read
// with stateLock. A report that lands after it tells its own value after it.
// Must be called with stateLock.
func deviceRemoteTellWithLock[L any, V any](
	self *DeviceRemote,
	listeners map[connect.Id]L,
	answer func() V,
	tell func(listener L, value V),
) func() {
	reports := self.reports
	if reports == nil || len(listeners) == 0 {
		return nil
	}
	return func() {
		reports.dispatch(func() {
			deviceRemoteTellListeners(self, listeners, answer, tell)
		})
	}
}

// Tells each of `listeners` `answer()`, read with stateLock. Called without
// stateLock, on the connection's report dispatcher.
func deviceRemoteTellListeners[L any, V any](
	self *DeviceRemote,
	listeners map[connect.Id]L,
	answer func() V,
	tell func(listener L, value V),
) {
	value, currentListeners := func() (V, []L) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return answer(), listenerList(listeners)
	}()
	for _, listener := range currentListeners {
		connect.HandleError(func() {
			tell(listener, value)
		})
	}
}

// Records a value the device answered as last known, and returns whether it
// changed what the remote knew. Must be called with stateLock.
func deviceRemoteLearnWithLock[T comparable](lastKnown *deviceRemoteValue[T], value T) bool {
	changed := !lastKnown.IsSet || lastKnown.Value != value
	lastKnown.Set(value)
	return changed
}

// deviceRemoteLearnWithLock for a value compared by its contents.
func deviceRemoteLearnDeepWithLock[T any](lastKnown *deviceRemoteValue[T], value T) bool {
	changed := !lastKnown.IsSet || !reflect.DeepEqual(lastKnown.Value, value)
	lastKnown.Set(value)
	return changed
}

// Returns the run of each of `afters` that is not nil, in order, or nil when
// all are.
func deviceRemoteAfter(afters ...func()) func() {
	afters = slices.DeleteFunc(afters, func(after func()) bool {
		return after == nil
	})
	if len(afters) == 0 {
		return nil
	}
	return func() {
		for _, after := range afters {
			after()
		}
	}
}

// deviceRemoteGetterReadWithLock for a read that calls `method` with no
// argument. Must be called with stateLock.
func deviceRemoteNoArgGetterReadWithLock[T any](
	self *DeviceRemote,
	method string,
	record func(answer T) func(),
) {
	deviceRemoteGetterReadWithLock(
		self,
		method,
		func(rpcService *rpcClient, rpcCleanup func()) (T, error) {
			return rpcCallNoArg[T](rpcService, method, rpcCleanup)
		},
		record,
		nil,
	)
}

// deviceRemoteGetterReadWithLock for a read that calls `method` with no
// argument, which a device process from before the method does not have: that
// process keeps its rpc session, and `recordMissing`, if not nil, takes its
// answer. Must be called with stateLock.
func deviceRemoteNewerNoArgGetterReadWithLock[T any](
	self *DeviceRemote,
	method string,
	record func(answer T) func(),
	recordMissing func() func(),
) {
	deviceRemoteGetterReadWithLock(
		self,
		method,
		func(rpcService *rpcClient, rpcCleanup func()) (T, error) {
			return rpcCallNoArgAllowMissingMethod[T](rpcService, method, rpcCleanup)
		},
		record,
		recordMissing,
	)
}

// deviceRemoteGetterAnswerWithLock for a read that calls `method` with no
// argument. Must be called with stateLock.
func deviceRemoteNoArgGetterAnswerWithLock[T any](
	self *DeviceRemote,
	method string,
	answer func() any,
	tell func() func(),
) (T, bool) {
	return deviceRemoteGetterAnswerWithLock(
		self,
		method,
		func(rpcService *rpcClient, rpcCleanup func()) (T, error) {
			return rpcCallNoArg[T](rpcService, method, rpcCleanup)
		},
		answer,
		tell,
	)
}

// deviceRemoteGetterAnswerWithLock for a read that calls `method` with no
// argument, which a device process from before the method does not have: that
// process keeps its rpc session and answers nothing. Must be called with
// stateLock.
func deviceRemoteNewerNoArgGetterAnswerWithLock[T any](
	self *DeviceRemote,
	method string,
	answer func() any,
	tell func() func(),
) (T, bool) {
	return deviceRemoteGetterAnswerWithLock(
		self,
		method,
		func(rpcService *rpcClient, rpcCleanup func()) (T, error) {
			return rpcCallNoArgAllowMissingMethod[T](rpcService, method, rpcCleanup)
		},
		answer,
		tell,
	)
}

// The remote's own listener of the connection state (followConnectionState).
// It does nothing: its registration makes the device report each change, which
// the remote keeps as it does for any listener.
type deviceRemoteConnectionStateFollower struct{}

func (self deviceRemoteConnectionStateFollower) ConnectChanged(connectEnabled bool) {}

func (self deviceRemoteConnectionStateFollower) ConnectLocationChanged(location *ConnectLocation) {}

func (self deviceRemoteConnectionStateFollower) TunnelChanged(tunnelStarted bool) {}

func (self deviceRemoteConnectionStateFollower) ContractStatusChanged(contractStatus *ContractStatus) {
}

func (self deviceRemoteConnectionStateFollower) WindowStatusChanged(windowStatus *WindowStatus) {}

func (self deviceRemoteConnectionStateFollower) ClientLimitStatusChanged(status *ClientLimitStatus) {}

func (self deviceRemoteConnectionStateFollower) ProvideChanged(provideEnabled bool) {}

func (self deviceRemoteConnectionStateFollower) ProvideModeChanged(provideMode ProvideMode) {}

func (self deviceRemoteConnectionStateFollower) ProvidePausedChanged(providePaused bool) {}

// Follows the connection state for the life of a native remote (see the file
// comment): the follower is in the listener ids of every sync request, so
// every device the remote syncs with reports the state's changes. A browser
// remote reads only what its device synchronized and pushed to it, and is
// left as it is. The constructor calls this before the run loop starts, so it
// sets the listeners without stateLock, as queueSavedSettings sets the state.
func (self *DeviceRemote) followConnectionState() {
	if self.settings == nil || self.settings.BrowserStateOnly {
		return
	}
	follower := deviceRemoteConnectionStateFollower{}
	self.connectChangeListeners[connect.NewId()] = follower
	self.connectLocationChangeListeners[connect.NewId()] = follower
	self.tunnelChangeListeners[connect.NewId()] = follower
	self.contractStatusChangeListeners[connect.NewId()] = follower
	self.windowStatusChangeListeners[connect.NewId()] = follower
	self.clientLimitStatusChangeListeners[connect.NewId()] = follower
	self.provideChangeListeners[connect.NewId()] = follower
	self.provideModeChangeListeners[connect.NewId()] = follower
	self.providePausedChangeListeners[connect.NewId()] = follower
}

//go:build !sidecar_page

package sdk

import (
	"sync/atomic"

	"github.com/urnetwork/connect"
)

// A DeviceRemote's writes, its setters and the commands that answer nothing,
// return without waiting on the device process. The apps call the setters on
// their main thread. A setter made its rpc there and held commandLock across
// it, as every other write and the window monitor's add do across their own
// (device_remote_rpc_unlocked.go), so a toggle froze the screen for as long as
// the device process took to answer whatever held the lock, up to the call
// timeout: a connect view opening its grid was enough. The getters answer the
// same way (device_remote_getter_read.go).
//
// A write is made in two parts:
//
//   - At the call, with stateLock only: the setter's own checks, and the write
//     recorded as pending (`DeviceRemote.state`), so the getters answer it at
//     once, and a report or a read the device made before it is dropped, as
//     for a write made while the rpc is down. Without a live rpc the write
//     ends there as it did: pending for the next sync, and told to its
//     listeners at once, on the caller.
//   - With a live rpc, its delivery is queued, and the remote's writer
//     delivers the queued writes one at a time in the order they were made,
//     each with commandLock held across its rpc as the setter held it, so a
//     write still reaches the device before or after a sync takes the pending
//     state and a report the device makes during its rpc lands after it. The
//     writer then records the result as the setter did: delivered, the write
//     is no longer pending and its listeners are told; not delivered (the rpc
//     went down, or failed, which closes the connection as it did), the write
//     stays pending for the next sync and is told as pending.
//
// So the device process gets the writes in the order the app made them,
// across settings too, and never one after a later one. A write that a later
// write of the same value (its key) replaced while it was queued is still
// sent in its turn; only the latest of a key records its result and tells its
// listeners. A sync takes the pending state, the writes still queued included
// (takeSyncRequest), and a write it took is not sent again: it is told as a
// pending write. A command that is not kept for the next sync (an advanced
// mode action, a removal of a connected provider) and that a sync overtook is
// dropped, as it is when made while the rpc is down: the connection it was
// made for has ended.
//
// A command with an answer (RetryClientLimit, MigrateExit, StartProbeSuite,
// FlushGlog, ...) waits for its rpc as it did, and delivers the writes queued
// before it first, so the device has them in call order
// (lockCommandAfterWrites).
//
// Lock order: commandLock, then stateLock. The queue is guarded by stateLock.

// One queued write.
type deviceRemoteQueuedWrite struct {
	key      string
	sequence uint64
	call     func(rpcService *rpcClient, rpcCleanup func()) error
	settle   func(err error) func()
}

// The writes of a remote. Guarded by `DeviceRemote.stateLock`.
type deviceRemoteWrites struct {
	queue []*deviceRemoteQueuedWrite
	// the write taken from the queue whose rpc runs, nil between writes
	delivering *deviceRemoteQueuedWrite
	// a writer delivers the queue. It ends, and this is false, only once the
	// queue is empty
	writing bool
	// advanced by each write as it is made
	sequence uint64
	// the sequence of the latest write of each key
	keySequences map[string]uint64
	// the last write the last sync took
	syncedSequence uint64
	// counts the write rpcs as each is about to be sent. A report reads it as
	// it arrives, without stateLock (device_remote_held_reports.go)
	sent atomic.Uint64
	// `sent` as the latest rpc of each key was about to be sent
	keySents map[string]uint64
	// notified as the writer ends
	idleMonitor *connect.Monitor
}

// Makes a write of the remote (see the file comment). `pend` is called with
// stateLock at the call: it makes the setter's checks, returning false to drop
// the write, and records the write as pending. `call` makes the rpc, without
// stateLock. `settle` is called with stateLock, for the latest write of `key`
// only (every write when `key` is empty), once the write ends: with nil when
// the device has it, with errDeviceRemoteNoService when it was not sent (no
// live rpc, or a sync took it) and it stays pending, and with the rpc's error
// otherwise; it returns what to run once stateLock is released (the tells, a
// save), or nil. `pend` and `settle` may be nil. Never called with stateLock.
func deviceRemoteWrite(
	self *DeviceRemote,
	key string,
	pend func() bool,
	call func(rpcService *rpcClient, rpcCleanup func()) error,
	settle func(err error) func(),
) {
	var after func()
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()

		if pend != nil && !pend() {
			return
		}
		self.writes.sequence += 1
		write := &deviceRemoteQueuedWrite{
			key:      key,
			sequence: self.writes.sequence,
			call:     call,
			settle:   settle,
		}
		if key != "" {
			if self.writes.keySequences == nil {
				self.writes.keySequences = map[string]uint64{}
			}
			self.writes.keySequences[key] = write.sequence
		}
		// a read in flight predates the write (deviceRemoteReadRpc)
		self.stateRevision += 1
		if self.service == nil || self.closed {
			// as a write made while the rpc is down: pending for the next
			// sync, and told at once
			if settle != nil {
				after = settle(errDeviceRemoteNoService)
			}
			return
		}
		self.writes.queue = append(self.writes.queue, write)
		self.startWriterWithLock()
	}()
	if after != nil {
		after()
	}
}

// Starts the writer, unless one runs. Nothing starts once the remote is
// closed; the writes it would deliver end with the next sync's, which there is
// none of. Must be called with stateLock.
func (self *DeviceRemote) startWriterWithLock() {
	if self.writes.writing || self.closed {
		return
	}
	self.writes.writing = true
	// added with stateLock while the remote is open, so before Close and the
	// join that waits for the workers
	self.backgroundWorkers.Add(1)
	go connect.HandleError(func() {
		defer self.backgroundWorkers.Done()
		ended := false
		defer func() {
			if ended {
				return
			}
			// a write panicked: it is out of the queue, and the writer starts
			// again for the rest
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.endWriterWithLock()
			if 0 < len(self.writes.queue) {
				self.startWriterWithLock()
			}
		}()
		self.deliverWrites()
		ended = true
	})
}

// Ends the writer. Must be called with stateLock.
func (self *DeviceRemote) endWriterWithLock() {
	self.writes.writing = false
	if self.writes.idleMonitor != nil {
		self.writes.idleMonitor.NotifyAll()
	}
}

// The writer: delivers the queued writes in order, one at a time, until the
// queue is empty.
func (self *DeviceRemote) deliverWrites() {
	for {
		var after func()
		more := func() bool {
			defer self.lockCommand()()

			write := self.takeWriteWithLock()
			if write == nil {
				self.endWriterWithLock()
				return false
			}
			after = self.deliverWriteWithLock(write)
			return true
		}()
		if after != nil {
			after()
		}
		if !more {
			return
		}
	}
}

// Takes the next queued write, or nil. Must be called with stateLock.
func (self *DeviceRemote) takeWriteWithLock() *deviceRemoteQueuedWrite {
	if len(self.writes.queue) == 0 {
		return nil
	}
	write := self.writes.queue[0]
	self.writes.queue[0] = nil
	self.writes.queue = self.writes.queue[1:]
	return write
}

// Counts a write of `key` as its rpc is about to be sent. Must be called with
// stateLock.
func (self *DeviceRemote) sendingWriteWithLock(key string) {
	sent := self.writes.sent.Add(1)
	if key == "" {
		return
	}
	if self.writes.keySents == nil {
		self.writes.keySents = map[string]uint64{}
	}
	self.writes.keySents[key] = sent
}

// Delivers a queued write and settles it, and returns what to run once the
// locks are released. Must be called with commandLock and stateLock.
func (self *DeviceRemote) deliverWriteWithLock(write *deviceRemoteQueuedWrite) func() {
	latest := func() bool {
		return write.key == "" || self.writes.keySequences[write.key] == write.sequence
	}
	var err error
	if write.sequence <= self.writes.syncedSequence || self.service == nil {
		// a sync took the write, or the rpc went down since: the sync, or the
		// next, carries it
		err = errDeviceRemoteNoService
	} else {
		self.sendingWriteWithLock(write.key)
		err = func() error {
			self.writes.delivering = write
			// also by a panic in the call, which holds stateLock again
			defer func() {
				self.writes.delivering = nil
			}()
			return deviceRemoteRpcVoid(self, write.call)
		}()
	}
	var after func()
	// a later write of the key settles its own
	if write.settle != nil && latest() {
		after = write.settle(err)
	}
	// no sync follows a delivered write, so a report that landed while it was
	// pending is told now (device_remote_held_reports.go)
	held := self.settleHeldReportsWithLock()
	if after == nil && held == nil {
		return nil
	}
	return deviceRemoteAfter(after, held)
}

// lockCommand for a command with an answer, which waits for its rpc: it first
// delivers the writes queued before it, so the device has them in the order
// they were made. The release also runs what their results call for, once the
// locks are released. The release is deferred: `defer
// self.lockCommandAfterWrites()()`.
func (self *DeviceRemote) lockCommandAfterWrites() func() {
	release := self.lockCommand()
	var afters []func()
	func() {
		defer func() {
			// a write that panics ends here, as the writer's would: the
			// caller never gets the release to defer
			if r := recover(); r != nil {
				release()
				panic(r)
			}
		}()
		for {
			write := self.takeWriteWithLock()
			if write == nil {
				return
			}
			if after := self.deliverWriteWithLock(write); after != nil {
				afters = append(afters, after)
			}
		}
	}()
	return func() {
		release()
		for _, after := range afters {
			after()
		}
	}
}

// Keeps the writes a sync takes as last known while it is in flight, as the
// writes pending while the rpc is down are kept, so the getters answer them
// until the sync's reply; and records that the sync took every write made so
// far, which the writer then does not send. Must be called with commandLock
// and stateLock, as the sync takes the pending state.
func (self *DeviceRemote) syncTakesWritesWithLock() {
	self.writes.syncedSequence = self.writes.sequence
	self.forgetHeldReportsWithLock()
	self.recordPendingSettingWritesWithLock()
	if self.hasPendingConnectStateWithLock() {
		self.recordPendingConnectWriteWithLock(&self.state)
	}
}

// Whether a write of `key` has not ended: it is queued, or its rpc runs, during
// which the device may still answer the value from before it. Must be called
// with stateLock.
func (self *DeviceRemote) writeUnsettledWithLock(key string) bool {
	if self.writes.delivering != nil && self.writes.delivering.key == key {
		return true
	}
	for _, write := range self.writes.queue {
		if write.key == key {
			return true
		}
	}
	return false
}

// Runs `change` as a command: with commandLock and stateLock, as the device's
// report of a change is taken (lockCommand), then what it returns once the
// locks are released.
func (self *DeviceRemote) commandChange(change func() func()) {
	var after func()
	func() {
		defer self.lockCommand()()
		after = change()
	}()
	if after != nil {
		after()
	}
}

// Returns the tell of each of `listeners` with `value`, to run once stateLock
// is released, or nil when nothing listens. Must be called with stateLock.
func deviceRemoteTellEachWithLock[L any, V any](listeners map[connect.Id]L, value V, tell func(listener L, value V)) func() {
	orderedListeners := listenerList(listeners)
	if len(orderedListeners) == 0 {
		return nil
	}
	return func() {
		for _, listener := range orderedListeners {
			connect.HandleError(func() {
				tell(listener, value)
			})
		}
	}
}

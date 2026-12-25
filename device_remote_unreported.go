//go:build !sidecar_page

package sdk

import (
	"reflect"
)

// The values a device reports no change of, which an app shows beside ones it
// does report: the device's own identity key, for one. A getter answers what
// the remote knows (device_remote_getter_read.go). For a screen that opens
// before the connection is up, or before the value's first read lands, that is
// nothing or a default, and no event brought the screen the device's value.
//
// So the listeners of the screen that shows such a value are told once it is
// not what they were last told, or, before any tell, what its getter first
// answered. It is compared as a read lands and after each sync. The sync also
// reads again each value a getter was called for, since a getter called with
// no connection starts no read. A tell that its connection drops tells
// nothing, so the next sync makes up for it.
//
// A told listener reads the value again and is answered what it was told, so
// the reads end there, and a value that differs at every read keeps the reads'
// pace (GetterReadChangedInterval).
//
// Guarded by `DeviceRemote.stateLock`.
type deviceRemoteUnreportedValue struct {
	// what the listeners were last told, or the getter first answered
	told any
	// what the getter answers. Called with stateLock
	answer func() any
	// starts the read of the value. Called with stateLock
	read func()
	// tells the listeners of the screen that shows it. Called without stateLock
	tell func()
}

// Starts the read of the value `method` answers, which the device reports no
// change of. `answer` is what the getter answers, `record` keeps an answer of
// the device and returns what to run once stateLock is released, or nil, and
// `recordMissing`, if not nil, is called when the device process has no such
// method: it keeps its rpc session. `tell` tells the listeners of the screen
// that shows the value. Must be called with stateLock.
func deviceRemoteUnreportedReadWithLock[T any](
	self *DeviceRemote,
	method string,
	answer func() any,
	record func(answer T) func(),
	recordMissing func(),
	tell func(),
) {
	value, ok := self.unreportedValues[method]
	if !ok {
		value = &deviceRemoteUnreportedValue{
			told:   answer(),
			answer: answer,
			tell:   tell,
		}
		var missing func() func()
		if recordMissing != nil {
			missing = func() func() {
				recordMissing()
				return self.tellUnreportedWithLock(value)
			}
		}
		value.read = func() {
			deviceRemoteNewerNoArgGetterReadWithLock(
				self,
				method,
				func(answer T) func() {
					after := record(answer)
					return deviceRemoteAfter(after, self.tellUnreportedWithLock(value))
				},
				missing,
			)
		}
		if self.unreportedValues == nil {
			self.unreportedValues = map[string]*deviceRemoteUnreportedValue{}
		}
		self.unreportedValues[method] = value
	}
	value.read()
}

// Returns the tell of the value's listeners, to run once stateLock is
// released, or nil when it is what they were told or there is no connection.
// It runs on the connection's report dispatcher, after the reports the device
// made before. Must be called with stateLock.
func (self *DeviceRemote) tellUnreportedWithLock(value *deviceRemoteUnreportedValue) func() {
	reports := self.reports
	if reports == nil || reflect.DeepEqual(value.told, value.answer()) {
		return nil
	}
	return func() {
		reports.dispatch(func() {
			func() {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				value.told = value.answer()
			}()
			value.tell()
		})
	}
}

// After a sync: tells the values it brought that the listeners were not told,
// and reads each value again that a getter was called for.
func (self *DeviceRemote) syncUnreportedValues() {
	after := func() func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		afters := []func(){}
		for _, value := range self.unreportedValues {
			afters = append(afters, self.tellUnreportedWithLock(value))
			value.read()
		}
		return deviceRemoteAfter(afters...)
	}()
	if after != nil {
		after()
	}
}

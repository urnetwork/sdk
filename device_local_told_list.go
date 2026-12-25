//go:build !sidecar_page

package sdk

// device_local_told_list.go -- whether a change event of DeviceLocal has a
// change to announce.
//
// Connect reports the provider identities, the connected provider locations and
// the network peers by "may have changed": every candidate a window tries and
// drops ends its sessions and moves its provider event, whether or not it ever
// was in a list, and the platform announces every peer again after each
// reconnect. A listener reads the list again at each event, and to an app in
// another process each event is an rpc and each read another, so an event is
// told only when the list reads otherwise than the listeners know it.

import (
	"reflect"
	"slices"
	"sync"
)

// What the listeners of a list know of it: the list at the last event told,
// unless a getter has answered another one since. Then some reader holds a list
// the last event does not announce, and the next event is told whatever the
// list is, so a list that moves and moves back never leaves that reader behind.
// The lists are compared in order, so a set is given in an order of its own.
// The zero value knows nothing: the first event is told. Safe for concurrent
// use.
type toldList[T any] struct {
	stateLock sync.Mutex
	known     bool
	values    []T
}

// Takes the list at an event and returns whether to tell the listeners.
func (self *toldList[T]) tell(values []T) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.known && toldListsEqual(self.values, values) {
		return false
	}
	self.known = true
	self.values = values
	return true
}

// Takes the list a getter answered.
func (self *toldList[T]) answered(values []T) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.known && !toldListsEqual(self.values, values) {
		self.known = false
		self.values = nil
	}
}

// No listener is left to know the list: the next event is told.
func (self *toldList[T]) forget() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.known = false
	self.values = nil
}

func toldListsEqual[T any](a []T, b []T) bool {
	return slices.EqualFunc(a, b, func(a T, b T) bool {
		return reflect.DeepEqual(a, b)
	})
}

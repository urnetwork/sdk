//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_record_news.go -- when the record is worth another read. An act of the person over one Sidecar that erases texts
// of the record, or shows some again, tells the other open controllers of that Sidecar: a shown thread, list of sessions
// or list of hidden texts reads itself again, and no app does it for them. One that isn't shown reads as it starts.
//
// Safe for concurrent use. What is told only queues, on the goroutine that tells.

import (
	"maps"
	"slices"
	"sync"
)

// Zero is ready. nil, in a controller that no Sidecar opened, tells nobody.
type sidecarRecordNews struct {
	stateLock sync.Mutex
	// by the controller that hears it
	heard map[any]func()
}

// Calls changed after each act of another controller than view, until the answer closes.
func (self *sidecarRecordNews) listen(view any, changed func()) Sub {
	if self == nil {
		return newSub(func() {})
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.heard == nil {
		self.heard = map[any]func(){}
	}
	self.heard[view] = changed
	return newSub(func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		delete(self.heard, view)
	})
}

// view changed what the record shows.
func (self *sidecarRecordNews) tell(view any) {
	if self == nil {
		return
	}
	heard := func() []func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		others := maps.Clone(self.heard)
		delete(others, view)
		return slices.Collect(maps.Values(others))
	}()
	for _, changed := range heard {
		changed()
	}
}

//go:build !ios_extension && !sidecar_http

package sdk

import "sync"

// The set-ups that pages of one Sidecar began. One counts until its work is over and its page has closed: a page that
// opened anew meanwhile would show other words than those that the person has just written down. Safe for concurrent use.
type sidecarSetUpsAtWork struct {
	stateLock sync.Mutex
	count     int
	// hears that the last one ended, nil for nobody
	ended func()
}

// Counts one more until end, which may be called more than once.
func (self *sidecarSetUpsAtWork) begin() (end func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.count += 1
	return sync.OnceFunc(func() {
		ended := func() func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.count -= 1
			if 0 < self.count {
				return nil
			}
			return self.ended
		}()
		if ended != nil {
			ended()
		}
	})
}

func (self *sidecarSetUpsAtWork) some() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return 0 < self.count
}

// Calls ended, the only one that hears, as the last one ends.
func (self *sidecarSetUpsAtWork) listen(ended func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.ended = ended
}

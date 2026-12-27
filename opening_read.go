//go:build !sidecar_page

package sdk

// A view controller follows a value of the device: it listens for the changes,
// then reads the value once. A change that lands during that read reaches the
// listener with a newer value than the read answers, so the read's answer must
// not replace it.
//
// The zero value is ready to use. The lock that guards the value guards this.
type openingRead struct {
	heard bool
}

// Whether to apply a value: always one the listener heard, and the opening
// read's answer only while the listener has heard nothing.
func (self *openingRead) applies(heard bool) bool {
	if heard {
		self.heard = true
		return true
	}
	return !self.heard
}

// Orders the reads of a value that is read again at each change, by the
// listeners and by the opening read: two reads can overlap, and the answer of
// the one that began first must not replace the other's.
//
// Begin a read before asking the device and store its answer only if `stores`
// allows it. Both are called with the lock that guards the value, which is
// never held while asking: a device may call a listener from inside the
// question. The zero value is ready to use.
type numberedReads struct {
	begun  uint64
	stored uint64
}

// The number of a read that begins now.
func (self *numberedReads) begin() uint64 {
	self.begun += 1
	return self.begun
}

// Whether to store the answer of the read: not once the answer of a later one
// is stored.
func (self *numberedReads) stores(number uint64) bool {
	if number < self.stored {
		return false
	}
	self.stored = number
	return true
}

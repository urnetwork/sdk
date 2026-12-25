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

//go:build !ios_extension && !sidecar_page

// The legacy private extender (EXTENDER.md F1, K6: it stays as an advanced
// field with its exclusive override) as the account screen's Extenders section
// edits it, one rule for every app: what a blank address means, and that a save
// which changes nothing writes nothing. It is a value of the network space, so
// a screen with no device (a desktop app signed in while disconnected, an
// android app before its device) saves it on the space, and a screen with a
// device saves it through ExtenderViewController on the device's space, the
// same way. Excluded from the ios packet tunnel extension, which only reads the
// stored values.
package sdk

import (
	"strings"
)

// The private extender in force: its address and secret, both empty for none.
// Never nil.
func (self *NetworkSpace) GetPrivateExtender() *NetExtender {
	values := self.valuesCopy()
	if values.NetExtender == nil {
		return &NetExtender{}
	}
	netExtender := *values.NetExtender
	return &netExtender
}

// Saves the private extender, which replaces every discovered extender while
// it is set. Both fields are trimmed. A blank address clears it, the whole
// value with its secret, which is what "Reset extenders" leaves and how the
// client strategy reads an address that does not parse: no private extender,
// and discovery resumes.
//
// The save goes through the space's manager in place (updateInPlaceValues), so
// the space, a device bound to it and the screen that saved stay valid, and a
// save that changes nothing writes nothing: the manager makes a new space
// generation for any value it is handed, and a screen saving an unchanged form
// must not tear the space down. Returns whether the value changed.
//
// The space a cloud host shares among its hosted devices
// (NewPlatformNetworkSpace) refuses it, since its host would dial it: nothing
// is saved and the answer is false, the hosted-incompatible no-op.
func (self *NetworkSpace) SetPrivateExtender(ip string, secret string) bool {
	if self.hostedIncompatibleGuarded("SetPrivateExtender") {
		return false
	}
	ip = strings.TrimSpace(ip)
	secret = strings.TrimSpace(secret)
	return self.updateInPlaceValues(func(values *NetworkSpaceValues) {
		if ip == "" {
			values.NetExtender = nil
		} else {
			values.NetExtender = &NetExtender{
				Ip:     ip,
				Secret: secret,
			}
		}
	})
}

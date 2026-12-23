//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_disclosure_text.go -- one disclosure as a screen shows it whole: a
// support message's, a connected service's, a plan's, the network's. Its words
// are the policy's, in the person's language, and never shortened. An
// acknowledgment names the version, revision and locale of the text that was
// shown, and is refused once that is no longer the current one.

import (
	"reflect"
)

// A disclosure's text and where its acknowledgment stands. Immutable.
type SidecarDisclosureText struct {
	// rises at each change of what is below
	Version int64  `json:"version"`
	Id      string `json:"id"`
	// what an acknowledgment names: the text's version and revision, and the
	// language it is in
	TextVersion  int64  `json:"text_version"`
	TextRevision int64  `json:"text_revision"`
	Locale       string `json:"locale"`
	// the provider's label in words, "" where it has none
	LabelText string `json:"label_text"`
	// the one line every card of the service shows
	Summary string `json:"summary"`
	// "Could be exposed" and "Private", in order
	Exposed *StringList `json:"exposed"`
	Private *StringList `json:"private"`
	// it waits for an acknowledgment before use, and what it asks before
	Asks     bool   `json:"asks"`
	AsksText string `json:"asks_text"`
	// this version is acknowledged
	Acknowledged bool `json:"acknowledged"`
	// a use may go ahead now, through an earlier version's grace included
	Covered bool `json:"covered"`
	// it changed since the person last opened it whole
	Changed bool `json:"changed"`
}

// text with the version it takes after held, nil for none, or held when they
// say the same.
func (self *SidecarDisclosureText) following(held *SidecarDisclosureText) *SidecarDisclosureText {
	if held == nil {
		self.Version = 1
		return self
	}
	self.Version = held.Version
	if reflect.DeepEqual(self, held) {
		return held
	}
	self.Version += 1
	return self
}

// Whether other is the same words: the one an acknowledgment of self names.
func (self *SidecarDisclosureText) sameText(other *SidecarDisclosureText) bool {
	return other != nil && self.Id == other.Id && self.TextVersion == other.TextVersion &&
		self.TextRevision == other.TextRevision && self.Locale == other.Locale
}

// The core's refusal of an act on a text that is no longer the current one.
const sidecarDisclosureChangedId = "disclosure_changed"

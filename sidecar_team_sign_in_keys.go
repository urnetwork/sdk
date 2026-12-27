//go:build !ios_extension

package sdk

// sidecar_team_sign_in_keys.go -- the key a Team signs in to its own provider
// with (TM8; the method SidecarTeamAuthPrivateKeyJwt). It is the Team's, not one
// provider's, as a provider asks for the key before it gives a client id. The
// server keeps the private half and publishes the public one at an address the
// provider reads. A provider that takes the key itself gets it as text.
//
//   - The first key is in use at once, since nothing signs in with another.
//   - A later one is replaced in two steps, so that no sign-in fails between
//     them: a new key is published beside the one in use, and the Team switches
//     once its provider has it. The old key stays readable for a day.
//   - A switch before the provider has the new key fails every sign-in through
//     it, so the question says so, and says more for a key that is new.

import (
	"context"
	"time"
)

// What is done to the keys (SidecarTeamSignInChange.ActId).
const (
	SidecarTeamSignInMakeKey = "make_key"
	SidecarTeamSignInNewKey  = "new_key"
	SidecarTeamSignInUseKey  = "use_key"
)

// How a key stands (SidecarTeamSignInKey.StateId).
const (
	SidecarTeamKeyUsed = "used"
	// published, and not signed with
	SidecarTeamKeyNext = "next"
	// replaced, and readable to its EndMillis
	SidecarTeamKeyPast = "past"
)

// Why the server refused a change of the keys (SidecarTeamSignInChange.ErrorId).
const (
	SidecarTeamErrorKeyGone  = "key_gone"
	SidecarTeamErrorKeyWaits = "key_waits"
)

// One published key. It has no private half.
type SidecarTeamSignInKey struct {
	Id string `json:"id"`
	// a SidecarTeamKey* value
	StateId    string `json:"state_id"`
	MadeMillis int64  `json:"made_millis"`
	// when a past key is no longer readable, 0 for the others
	EndMillis int64 `json:"end_millis"`
	// the public key as text, for a provider that takes the key itself
	Pem string `json:"pem"`
	// the person can switch to it
	CanUse bool `json:"can_use"`
}

type SidecarTeamSignInKeyList struct {
	exportedList[*SidecarTeamSignInKey]
}

// The Team's keys on the page, and in the form where its method needs one.
type SidecarTeamSignInKeys struct {
	// the page shows them: there is one, or a provider needs one
	Shown bool `json:"shown"`
	// where a provider reads them, "" while there is none
	Url string `json:"url"`
	// the one in use first, then the next, then the past ones, newest first
	Keys *SidecarTeamSignInKeyList `json:"keys"`
	// there is none and the person can make it; one is being made
	CanMake bool `json:"can_make"`
	Making  bool `json:"making"`
	// the person can publish a new one beside the one in use
	CanNew bool `json:"can_new"`
	// why the person can change nothing here, "" where they can
	ReasonId string `json:"reason_id"`
}

// Changes the keys with the source.
type sidecarTeamKeyChanger interface {
	// next: beside the one in use, else the Team's first
	makeKey(ctx context.Context, next bool) error
	useKey(ctx context.Context, keyId string) error
}

// The key that is in the state, nil for none.
func (self *sidecarTeamSignInFacts) keyIn(stateId string) *SidecarTeamSignInKey {
	for i := range self.keys {
		if self.keys[i].StateId == stateId {
			return &self.keys[i]
		}
	}
	return nil
}

// Whether the Team can sign in to a provider with the method.
func (self *sidecarTeamSignInState) signsBy(auth string) bool {
	return auth != SidecarTeamAuthPrivateKeyJwt || self.facts != nil && self.facts.signInFacts.keyIn(SidecarTeamKeyUsed) != nil
}

// The keys as the page has them, never nil.
func (self *sidecarTeamSignInState) keysSnapshot() *SidecarTeamSignInKeys {
	keys := &SidecarTeamSignInKeys{Keys: &SidecarTeamSignInKeyList{}, ReasonId: self.notChangeable()}
	if self.facts == nil || self.facts.refused != nil || !self.facts.standing.sees(sidecarTeamActReadSettings) || !self.facts.signInFacts.known {
		return keys
	}
	facts := &self.facts.signInFacts
	changeable := keys.ReasonId == ""
	used, next := facts.keyIn(SidecarTeamKeyUsed), facts.keyIn(SidecarTeamKeyNext)
	for i := range facts.keys {
		row := facts.keys[i]
		row.CanUse = changeable && row.StateId == SidecarTeamKeyNext
		keys.Keys.Add(&row)
	}
	if used != nil {
		keys.Url = facts.keyUrl
	}
	keys.Making = self.change != nil && self.change.act == SidecarTeamSignInMakeKey && self.change.step == SidecarTeamStepSending
	keys.CanMake = changeable && used == nil && !keys.Making
	keys.CanNew = changeable && used != nil && next == nil
	keys.Shown = 0 < len(facts.keys)
	for i := range facts.providers {
		keys.Shown = keys.Shown || facts.providers[i].AuthId == SidecarTeamAuthPrivateKeyJwt
	}
	return keys
}

// Makes the Team's first key at once: nothing is replaced, so nothing is asked.
// Once it is made there is no change to close; a refusal stays as the change.
func (self *SidecarTeamSignInViewController) MakeKey() {
	self.openChange(SidecarTeamSignInMakeKey, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		return state.notChangeable() == "" && state.facts.signInFacts.known && state.facts.signInFacts.keyIn(SidecarTeamKeyUsed) == nil
	})
	self.do(func() {
		if change := self.current().change; change != nil && change.act == SidecarTeamSignInMakeKey && change.step == SidecarTeamStepConfirm {
			self.confirmChange(change.id)
		}
	})
}

// Asks whether to publish a new key beside the one in use.
func (self *SidecarTeamSignInViewController) OpenNewKey() {
	self.openChange(SidecarTeamSignInNewKey, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		facts := &state.facts.signInFacts
		return facts.keyIn(SidecarTeamKeyUsed) != nil && facts.keyIn(SidecarTeamKeyNext) == nil
	})
}

// Asks whether to sign in with the next key from now on.
func (self *SidecarTeamSignInViewController) OpenUseKey(keyId string) {
	self.openChange(SidecarTeamSignInUseKey, func(state *sidecarTeamSignInState, change *sidecarTeamSignInChange) bool {
		next := state.facts.signInFacts.keyIn(SidecarTeamKeyNext)
		if next == nil || next.Id != keyId {
			return false
		}
		change.keyId = keyId
		change.keyFresh = time.Now().Before(time.UnixMilli(next.MadeMillis).Add(self.settings.KeyFreshDuration))
		return true
	})
}

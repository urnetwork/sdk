//go:build !ios_extension && !js

package sdk

// sidecar_person_unlock.go -- the computer's own unlock, asked by a Mac app itself
// (owner decision 1269): the app has the system ask, with LocalAuthentication, and the
// core decides when, with which words and how often. On Windows and Linux ur's daemon
// asks, inside the app or beside it, and no app sets this.

import (
	"context"
	"errors"
	"sync"
)

// What has the system ask the person for the computer's unlock: SidecarAppHost.
// SetPersonUnlock.
type SidecarPersonUnlock interface {
	// Asks once, on a Go thread, and returns at once. words are the core's: show them as
	// they are. answer takes one answer, also after Cancel of the prompt that this
	// returns. Nothing of an earlier answer may be used again: on a Mac each call makes
	// an LAContext of its own.
	Ask(words string, answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt
}

// The prompt that stands.
type SidecarPersonUnlockPrompt interface {
	// Takes it off the screen, on a Go thread. Its answer still comes.
	Cancel()
}

// How a prompt ended. Safe for concurrent use; the first answer counts.
type SidecarPersonUnlockAnswer struct {
	once   sync.Once
	result chan error
}

func newSidecarPersonUnlockAnswer() *SidecarPersonUnlockAnswer {
	return &SidecarPersonUnlockAnswer{result: make(chan error, 1)}
}

// The person unlocked.
func (self *SidecarPersonUnlockAnswer) Unlocked() {
	self.once.Do(func() { self.result <- nil })
}

// They did not: code is the LAError's.
func (self *SidecarPersonUnlockAnswer) NotUnlocked(code int64) {
	self.once.Do(func() { self.result <- &sidecarPersonUnlockCode{code: code} })
}

type sidecarPersonUnlockCode struct {
	code int64
}

func (self *sidecarPersonUnlockCode) Error() string {
	return "the system did not unlock the computer for the person"
}

var errSidecarPersonUnlockNone = errors.New("the app has no unlock to ask the person for")

// Asks through host until the prompt closed, which an end of ctx has it do: nil only for
// an unlock that came before that.
func sidecarAskPersonUnlock(ctx context.Context, host SidecarPersonUnlock, words string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	answer := newSidecarPersonUnlockAnswer()
	prompt := host.Ask(words, answer)
	if prompt == nil {
		return errSidecarPersonUnlockNone
	}
	select {
	case err := <-answer.result:
		return err
	case <-ctx.Done():
		prompt.Cancel()
		<-answer.result
		return ctx.Err()
	}
}

//go:build !ios_extension && !js

package sdk

// sidecar_person_unlock.go -- the computer's own unlock, and its approval key, asked
// by a Mac app itself (owner decisions 1269 and 1272): the app has the system ask, with
// LocalAuthentication, and the core decides when, with which words and how often. On
// Windows and Linux ur's daemon asks, inside the app or beside it, and no app sets this.

import (
	"context"
	"errors"
	"sync"
)

// What has the system ask the person at this computer: SidecarAppHost.SetPersonUnlock.
// Each call asks once, on a Go thread, and returns at once. words are the core's: they
// are shown as they are. answer takes one answer, also after Cancel of the prompt that the
// call returns, which is nil where there is none. Nothing of an earlier answer may be used
// again: on a Mac each call makes an LAContext of its own.
type SidecarPersonUnlock interface {
	// Asks for the computer's unlock, and answers Unlocked or NotUnlocked.
	Ask(words string, answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt
	// Asks for the approval key name of the app's SidecarPresenceKeyHost, signs the
	// SHA-256 of message with it, and answers Signed or NotSigned.
	AskKey(name string, message []byte, words string, answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt
}

// The prompt that stands.
type SidecarPersonUnlockPrompt interface {
	// Takes it off the screen, on a Go thread. Its answer still comes.
	Cancel()
}

// How a prompt ended. Safe for concurrent use; the first answer counts.
type SidecarPersonUnlockAnswer struct {
	once   sync.Once
	result chan sidecarPersonUnlockResult
}

type sidecarPersonUnlockResult struct {
	unlocked  bool
	signature []byte
	err       error
}

func newSidecarPersonUnlockAnswer() *SidecarPersonUnlockAnswer {
	return &SidecarPersonUnlockAnswer{result: make(chan sidecarPersonUnlockResult, 1)}
}

// One that nobody waits for, as an app's tests make it, takes no answer.
func (self *SidecarPersonUnlockAnswer) set(result sidecarPersonUnlockResult) {
	self.once.Do(func() {
		if self.result != nil {
			self.result <- result
		}
	})
}

// The person unlocked.
func (self *SidecarPersonUnlockAnswer) Unlocked() {
	self.set(sidecarPersonUnlockResult{unlocked: true})
}

// They did not: code is the LAError's, 0 for none.
func (self *SidecarPersonUnlockAnswer) NotUnlocked(code int64) {
	self.set(sidecarPersonUnlockResult{err: &sidecarPersonUnlockCode{code: code}})
}

// The person confirmed, and the key signed: the DER signature.
func (self *SidecarPersonUnlockAnswer) Signed(signature []byte) {
	self.set(sidecarPersonUnlockResult{signature: append([]byte{}, signature...)})
}

// It did not: why, a SidecarPresenceKey* value.
func (self *SidecarPersonUnlockAnswer) NotSigned(statusId string) {
	self.set(sidecarPersonUnlockResult{err: &sidecarPersonKeyStatus{statusId: statusId}})
}

type sidecarPersonUnlockCode struct {
	code int64
}

func (self *sidecarPersonUnlockCode) Error() string {
	return "the system did not unlock the computer for the person"
}

type sidecarPersonKeyStatus struct {
	statusId string
}

func (self *sidecarPersonKeyStatus) Error() string {
	return "the computer's approval key signed nothing: " + self.statusId
}

var errSidecarPersonUnlockNone = errors.New("the app has no prompt to ask the person with")

// Has the system ask until the prompt closed, which an end of ctx has it do. What came once
// ctx had ended is no answer.
func sidecarAwaitPersonUnlock(ctx context.Context, ask func(answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt) (sidecarPersonUnlockResult, error) {
	if err := ctx.Err(); err != nil {
		return sidecarPersonUnlockResult{}, err
	}
	answer := newSidecarPersonUnlockAnswer()
	prompt := ask(answer)
	if prompt == nil {
		return sidecarPersonUnlockResult{}, errSidecarPersonUnlockNone
	}
	select {
	case result := <-answer.result:
		if err := ctx.Err(); err != nil {
			return sidecarPersonUnlockResult{}, err
		}
		return result, result.err
	case <-ctx.Done():
		prompt.Cancel()
		<-answer.result
		return sidecarPersonUnlockResult{}, ctx.Err()
	}
}

// Nil only where the person unlocked.
func sidecarAskPersonUnlock(ctx context.Context, host SidecarPersonUnlock, words string) error {
	result, err := sidecarAwaitPersonUnlock(ctx, func(answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt {
		return host.Ask(words, answer)
	})
	if err == nil && !result.unlocked {
		return errSidecarPersonUnlockNone
	}
	return err
}

// The signature of the key name over message, which the person confirmed.
func sidecarAskPersonKey(ctx context.Context, host SidecarPersonUnlock, name string, message []byte, words string) ([]byte, error) {
	result, err := sidecarAwaitPersonUnlock(ctx, func(answer *SidecarPersonUnlockAnswer) SidecarPersonUnlockPrompt {
		return host.AskKey(name, message, words, answer)
	})
	if err != nil {
		return nil, err
	}
	if len(result.signature) == 0 {
		return nil, &sidecarPersonKeyStatus{statusId: SidecarPresenceKeyFailed}
	}
	return result.signature, nil
}

//go:build darwin && (!ios || macos) && !ios_extension && !js

package sdk

// sidecar_approvals_unlock_mac.go -- approving what this Mac's own agent asks, in the
// app's own process, with the computer's unlock, or with its approval key what lasts and
// can be taken back (sidecar_person_unlock.go). The key's prompt says what is approved, as
// the unlock's does, so the person is asked once.

import (
	"bytes"
	"context"
	"errors"
	"sync"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"
)

// The app's one asker. The core's desk holds one prompt at a time, how many there were
// lately and how often the person turned one down, over every Sidecar that the app
// opens after another.
var sidecarMacUnlock = &sidecarMacPersonUnlock{}

var sidecarMacUnlockDesk = sync.OnceValue(func() *sidecar.PersonUnlockDesk {
	return sidecar.NewPersonUnlockDesk(sidecarMacUnlock, nil, nil)
})

type sidecarMacPersonUnlock struct {
	stateLock sync.Mutex
	host      SidecarPersonUnlock
}

func (self *sidecarMacPersonUnlock) set(host SidecarPersonUnlock) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.host = host
}

func (self *sidecarMacPersonUnlock) current() SidecarPersonUnlock {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.host
}

// See sidecar.PersonUnlock.
func (self *sidecarMacPersonUnlock) Unlock(ctx context.Context, prompt *sidecar.PersonUnlockPrompt) error {
	host := self.current()
	if host == nil {
		return &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockUnsupported}
	}
	return sidecarMacUnlockErrOf(sidecarAskPersonUnlock(ctx, host, prompt.Words()))
}

// What the system said, as the core names it.
func sidecarMacUnlockErrOf(err error) error {
	var unlock *sidecarPersonUnlockCode
	var key *sidecarPersonKeyStatus
	switch {
	case errors.As(err, &unlock):
		return sidecar.PersonUnlockLaError(unlock.code)
	case errors.As(err, &key):
		switch key.statusId {
		case SidecarPresenceKeyRefused:
			return &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockDeclined}
		case SidecarPresenceKeyNoPasscode:
			return &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockNotSetUp}
		}
		return &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockFailed, Err: err}
	}
	return err
}

func setSidecarPersonUnlock(host SidecarPersonUnlock) {
	sidecarMacUnlock.set(host)
}

// This Mac's approval key, whose prompt shows the core's words. See
// sidecar.PresenceWordsProvider.
type sidecarMacKey struct {
	*sidecarPresenceKeyProvider
}

func (self *sidecarMacKey) AssertWords(ctx context.Context, keyId []byte, message []byte, words string) (*bridge.WebAuthnEvidence, error) {
	host := sidecarMacUnlock.current()
	if host == nil {
		return nil, &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockUnsupported}
	}
	evidence, err := self.assertBy(ctx, keyId, message, func() ([]byte, error) {
		return sidecarAskPersonKey(ctx, host, self.keys.name(keyId), bytes.Clone(message), words)
	})
	return evidence, sidecarMacUnlockErrOf(err)
}

type sidecarMacUnlocker struct {
	owner *Sidecar
}

// This Mac's key, nil for a Mac that can hold none.
func (self *sidecarMacUnlocker) key() sidecar.PresenceProvider {
	signer, ok := self.owner.presenceSigner.(*sidecarPresenceKeySigner)
	if !ok {
		return nil
	}
	return &sidecarMacKey{sidecarPresenceKeyProvider: signer.provider(sidecarPresenceAct{id: SidecarPresenceActApprove})}
}

// See sidecarApprovalUnlocker.
func (self *sidecarMacUnlocker) host(approver *sidecar.ApprovalApprover) *sidecar.ApprovalApprover {
	return approver.ForHost(sidecar.ApprovalHostAppRemote).WithPresence(self.key())
}

// See sidecarApprovalUnlocker.
func (self *sidecarMacUnlocker) approve(ctx context.Context, approvalId sidecar.Id, review string, selected []uint32) error {
	local, _ := self.owner.backends()
	if local == nil {
		return errSidecarApprovalsUnavailable
	}
	params := &sidecar.DaemonApprovalsUnlockParams{ApprovalId: approvalId, Review: review}
	if selected != nil {
		params.Selected = &selected
	}
	reply, err := local.ApproveWithUnlockAndKey(ctx, sidecarMacUnlockDesk(), self.key(), params)
	if err != nil {
		return err
	}
	return sidecarApprovalUnlockErrOf(reply.Approved, string(reply.Refused), true)
}

// How a Mac app approves what its own agent asks; nil for a phone's class, which a test on
// a Mac opens too.
func (self *Sidecar) approvalUnlocker() sidecarApprovalUnlocker {
	if self.hostClass == nil || self.hostClass.foregroundOnly {
		return nil
	}
	return &sidecarMacUnlocker{owner: self}
}

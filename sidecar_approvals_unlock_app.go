//go:build !js && !android && !sidecar_http && !ios_extension && (!ios || macos) && (!sdk_mobile_bind || macos || (darwin && !ios))

package sdk

// sidecar_approvals_unlock_app.go -- approving what this computer's own agent asks, in
// the app's own process, with the computer's unlock, or with its approval key what lasts
// and can be taken back (sidecar_person_unlock.go). The key's prompt says what is
// approved, as the unlock's does, so the person is asked once. The Mac's apps alone use
// it (sidecar_approvals_unlock_mac.go); it is built wherever the core has the unlock, so
// that its tests run on every computer.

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
var sidecarAppUnlockAsker = &sidecarAppPersonUnlock{}

var sidecarAppUnlockDesk = sync.OnceValue(func() *sidecar.PersonUnlockDesk {
	return sidecar.NewPersonUnlockDesk(sidecarAppUnlockAsker, nil, nil)
})

type sidecarAppPersonUnlock struct {
	stateLock sync.Mutex
	host      SidecarPersonUnlock
}

func (self *sidecarAppPersonUnlock) set(host SidecarPersonUnlock) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.host = host
}

func (self *sidecarAppPersonUnlock) current() SidecarPersonUnlock {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.host
}

// See sidecar.PersonUnlock.
func (self *sidecarAppPersonUnlock) Unlock(ctx context.Context, prompt *sidecar.PersonUnlockPrompt) error {
	host := self.current()
	if host == nil {
		return &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockUnsupported}
	}
	return sidecarAppUnlockErrOf(sidecarAskPersonUnlock(ctx, host, prompt.Words()))
}

// What the system said, as the core names it.
func sidecarAppUnlockErrOf(err error) error {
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

// This computer's approval key, whose prompt shows the core's words. See
// sidecar.PresenceWordsProvider.
type sidecarAppKey struct {
	*sidecarPresenceKeyProvider
}

func (self *sidecarAppKey) AssertWords(ctx context.Context, keyId []byte, message []byte, words string) (*bridge.WebAuthnEvidence, error) {
	host := sidecarAppUnlockAsker.current()
	if host == nil {
		return nil, &sidecar.PersonUnlockRefusal{Reason: sidecar.PersonUnlockUnsupported}
	}
	evidence, err := self.assertBy(ctx, keyId, message, func() ([]byte, error) {
		return sidecarAskPersonKey(ctx, host, self.keys.name(keyId), bytes.Clone(message), words)
	})
	return evidence, sidecarAppUnlockErrOf(err)
}

type sidecarAppUnlocker struct {
	owner *Sidecar
}

// This computer's key, nil for one that can hold none.
func (self *sidecarAppUnlocker) key() sidecar.PresenceProvider {
	signer, ok := self.owner.presenceSigner.(*sidecarPresenceKeySigner)
	if !ok {
		return nil
	}
	return &sidecarAppKey{sidecarPresenceKeyProvider: signer.provider(sidecarPresenceAct{id: SidecarPresenceActApprove})}
}

// See sidecarApprovalUnlocker.
func (self *sidecarAppUnlocker) host(approver *sidecar.ApprovalApprover) *sidecar.ApprovalApprover {
	return approver.ForHost(sidecar.ApprovalHostAppRemote).WithPresence(self.key())
}

// See sidecarApprovalUnlocker.
func (self *sidecarAppUnlocker) lettingIn(ctx context.Context) context.Context {
	return sidecarAppUnlockDesk().WithDeviceUnlock(ctx)
}

// See sidecarApprovalUnlocker.
func (self *sidecarAppUnlocker) approve(ctx context.Context, approvalId sidecar.Id, review string, selected []uint32, filesShown []string) error {
	local, _ := self.owner.backends()
	if local == nil {
		return errSidecarApprovalsUnavailable
	}
	params := &sidecar.DaemonApprovalsUnlockParams{ApprovalId: approvalId, Review: review, FilesShown: filesShown}
	if selected != nil {
		params.Selected = &selected
	}
	reply, err := local.ApproveWithUnlockAndKey(ctx, sidecarAppUnlockDesk(), self.key(), params)
	if err != nil {
		return err
	}
	return sidecarApprovalUnlockErrOf(reply.Approved, string(reply.Refused), true)
}

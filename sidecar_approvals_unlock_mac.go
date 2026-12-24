//go:build darwin && (!ios || macos) && !ios_extension && !js

package sdk

// sidecar_approvals_unlock_mac.go -- approving what this Mac's own agent asks with the
// computer's unlock, in the app's own process (sidecar_person_unlock.go).

import (
	"context"
	"errors"
	"sync"

	"github.com/urnetwork/sidecar"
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
		return errSidecarPersonUnlockNone
	}
	err := sidecarAskPersonUnlock(ctx, host, prompt.Words())
	var refused *sidecarPersonUnlockCode
	if errors.As(err, &refused) {
		return sidecar.PersonUnlockLaError(refused.code)
	}
	return err
}

func setSidecarPersonUnlock(host SidecarPersonUnlock) {
	sidecarMacUnlock.set(host)
}

type sidecarMacUnlocker struct {
	owner *Sidecar
}

// See sidecarApprovalUnlocker.
func (self *sidecarMacUnlocker) approve(ctx context.Context, params *sidecar.DaemonApprovalsUnlockParams) (*sidecar.DaemonApprovalsUnlockReply, error) {
	local, _ := self.owner.backends()
	if local == nil {
		return nil, errSidecarApprovalsUnavailable
	}
	return local.ApproveWithUnlock(ctx, sidecarMacUnlockDesk(), params)
}

// How this Mac approves what its own agent asks: with its approval key where the app
// holds one, nil for that, and else with the computer's unlock.
func (self *Sidecar) approvalUnlocker() sidecarApprovalUnlocker {
	if sidecarMacUnlock.current() == nil {
		return nil
	}
	switch self.ownPresenceId() {
	case SidecarPresenceKeyNone, SidecarPresenceKeyLost, SidecarPresenceKeyUnsupported:
		return &sidecarMacUnlocker{owner: self}
	}
	return nil
}

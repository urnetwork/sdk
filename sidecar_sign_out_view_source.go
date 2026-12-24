//go:build !ios_extension && !js

package sdk

// sidecar_sign_out_view_source.go -- the sign-out of a phone, whose app hosts its own Sidecar (SidecarAppHost).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

var errSidecarSignOutUnread = errors.New("the storage here couldn't be read")

// Sign out, for an app that hosts its Sidecar. It ends with the host, not with the
// Sidecar, which a sign-out closes.
func (self *SidecarAppHost) OpenSignOutViewController() *SidecarSignOutViewController {
	return newSidecarSignOutViewController(self.ctx, &sidecarAppSignOutSource{host: self})
}

type sidecarAppSignOutSource struct {
	host *SidecarAppHost
}

// See sidecarSignOutSource. The person who is signed in now has a Sidecar in this app.
func (self *sidecarAppSignOutSource) enrolled() bool {
	self.host.stateLock.Lock()
	defer self.host.stateLock.Unlock()
	return self.host.account != nil && self.host.enrolledHereWithLock()
}

// The Sidecar as it is open now, nil while it isn't: one that waits for the person's unlock says nothing of what it holds.
func (self *sidecarAppSignOutSource) owner() *Sidecar {
	self.host.stateLock.Lock()
	defer self.host.stateLock.Unlock()
	if session := self.host.session; session != nil && session.shown {
		return session.role.sidecar()
	}
	return nil
}

func (self *sidecarAppSignOutSource) read(ctx context.Context) (*sidecarSignOutRead, error) {
	owner := self.owner()
	if owner == nil {
		return nil, sidecar.ErrSidecarStoreLocked
	}
	core, done, err := owner.signOutCore()
	if err != nil {
		return nil, err
	}
	defer done()
	read, err := readSidecarSignOut(ctx, func(ctx context.Context) (*sidecarUnsavedSessions, error) {
		return readSidecarUnsavedSessions(ctx, core, nil, "")
	}, func(ctx context.Context) (*SidecarSignOutStorage, error) {
		held, err := core.LogoutStorage(ctx)
		if err != nil {
			return nil, err
		}
		return newSidecarSignOutStorage(held), nil
	})
	if err != nil {
		return nil, err
	}
	read.where = sidecarStorageWhereOf(sidecarStorageStatusOf(core.StorageStatus()))
	read.lastDevice = core.OnlyDevice() == sidecar.SidecarOnlyDeviceAccess
	return read, nil
}

func (self *sidecarAppSignOutSource) signOut(ctx context.Context, deleteStorage bool, keepUnreadableStorage bool) (*SidecarResult, error) {
	return awaitSidecarSignOutResult(ctx, func(callback SidecarResultCallback) {
		self.host.SignOut(deleteStorage, keepUnreadableStorage, callback)
	})
}

type sidecarSignOutAnswer func(result *SidecarResult, err error)

func (self sidecarSignOutAnswer) Result(result *SidecarResult, err error) { self(result, err) }

// Waits for the answer of one call, which goes on by itself after ctx.
func awaitSidecarSignOutResult(ctx context.Context, call func(callback SidecarResultCallback)) (*SidecarResult, error) {
	answered := make(chan func() (*SidecarResult, error), 1)
	call(sidecarSignOutAnswer(func(result *SidecarResult, err error) {
		answered <- func() (*SidecarResult, error) { return result, err }
	}))
	select {
	case answer := <-answered:
		return answer()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

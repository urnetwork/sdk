//go:build !ios_extension && !js

package sdk

// sidecar_sign_out_view_source.go -- the sign-out of a phone, whose app hosts its own Sidecar (SidecarAppHost).

import (
	"context"
	"errors"

	"github.com/urnetwork/sidecar"
)

var (
	errSidecarSignOutUnread = errors.New("the storage here couldn't be read")
	// SidecarSignOutNotOpen, of the look before it
	errSidecarSignOutNotOpen = errors.New("the sidecar on this phone can't be opened now")
)

// Sign out, for an app that hosts its Sidecar. It ends with the host, not with the
// Sidecar, which a sign-out closes.
func (self *SidecarAppHost) OpenSignOutViewController() *SidecarSignOutViewController {
	return newSidecarSignOutViewController(self.ctx, &sidecarAppSignOutSource{host: self})
}

type sidecarAppSignOutSource struct {
	host *SidecarAppHost
}

// See sidecarSignOutSource. The person who is signed in now has a Sidecar in this app, or has the state of one here: after
// a new sign-in their storage is here before the phone is enrolled again. SidecarAppHost.MaySignOut goes by the same.
func (self *sidecarAppSignOutSource) enrolled() bool {
	instance, signedIn, enrolled := func() (string, bool, bool) {
		self.host.stateLock.Lock()
		defer self.host.stateLock.Unlock()
		signedIn := self.host.account != nil && !self.host.account.namesNobody()
		return self.host.place.instance, signedIn, signedIn && self.host.enrolledHereWithLock()
	}()
	return enrolled || signedIn && self.host.platform.keepsState(instance)
}

// See sidecarSignOutSource.
func (self *sidecarAppSignOutSource) answered() { self.host.leave(nil) }

// The app's Sidecar once it has said whose it is, by the same rules as SidecarAppHost.SignOut: while it opens this waits.
func (self *sidecarAppSignOutSource) owner(ctx context.Context) (*Sidecar, error) {
	changed := make(chan struct{}, 1)
	sub := self.host.AddListener(sidecarSignOutHostListener(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	}))
	defer sub.Close()
	for {
		if owner, err := self.opened(); owner != nil || err != nil {
			return owner, err
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// The Sidecar, or why there is none now. Neither while it opens.
func (self *sidecarAppSignOutSource) opened() (*Sidecar, error) {
	self.host.stateLock.Lock()
	defer self.host.stateLock.Unlock()
	session := self.host.session
	switch {
	case session == nil || session.openRefusal != nil || session.isCutOff():
		return nil, errSidecarSignOutNotOpen
	case !session.shown && (session.unlock == sidecarAppUnlockFailed || session.unlock == sidecarAppUnlockLate):
		return nil, sidecar.ErrSidecarStoreLocked
	case session.kindId == sidecarAppSessionApp && session.shown:
		return session.role.sidecar(), nil
	}
	return nil, nil
}

type sidecarSignOutHostListener func()

func (self sidecarSignOutHostListener) HostChanged() { self() }

func (self *sidecarAppSignOutSource) read(ctx context.Context) (*sidecarSignOutRead, error) {
	owner, err := self.owner(ctx)
	if err != nil {
		return nil, err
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
	}, func(ctx context.Context) (*sidecarSignOutLosses, error) { return readSidecarSignOutLosses(core) })
	if err != nil {
		return nil, err
	}
	read.where = sidecarStorageWhereOf(sidecarStorageStatusOf(core.StorageStatus()))
	read.lastDevice = core.OnlyDevice() == sidecar.SidecarOnlyDeviceAccess
	return read, nil
}

func (self *sidecarAppSignOutSource) signOut(ctx context.Context, shown *sidecarSignOutLosses, deleteStorage bool, keepUnreadableStorage bool) (*SidecarResult, error) {
	return sidecarSignOutAsShown(ctx, shown, self.losses, func(ctx context.Context, review string) (*SidecarResult, error) {
		return awaitSidecarSignOutResult(ctx, func(callback SidecarResultCallback) {
			self.host.SignOut(review, deleteStorage, keepUnreadableStorage, callback)
		})
	})
}

func (self *sidecarAppSignOutSource) losses(ctx context.Context) (*sidecarSignOutLosses, error) {
	owner, err := self.owner(ctx)
	if err != nil {
		return nil, err
	}
	core, done, err := owner.signOutCore()
	if err != nil {
		return nil, err
	}
	defer done()
	return readSidecarSignOutLosses(core)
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

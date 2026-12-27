//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_harness_held_link.go -- the link that manages the person's harness on
// another device of theirs (sidecar_harness_views.go), held while a page shows
// that device: opening one can ask the person for that computer's unlock, so it
// is opened once for all that the page asks. It carries one call at a time.

import (
	"context"
	"errors"
	"sync"

	"github.com/urnetwork/sidecar"
)

// See the file header. Safe for concurrent use.
type sidecarHarnessHeldLink struct {
	// the harness's key, "device:" and the device's sidecar id
	device   string
	callerOf func() (*sidecarHarnessCaller, error)
	// nil, or whether this device may ask for a link at all: before each is opened
	admits func(ctx context.Context, caller *sidecarHarnessCaller) error
	// taken by whoever opens the link
	turn chan struct{}

	stateLock sync.Mutex
	// nil while no link is open
	view   *sidecarManagedHarness
	caller *sidecarHarnessCaller
	// why the person's computer refused a link, as where they declined its unlock:
	// nothing asks them a second time by itself
	declined error
	// the pages that follow the device: the link ends with the last
	followCount int
}

func newSidecarHarnessHeldLink(device string, callerOf func() (*sidecarHarnessCaller, error)) *sidecarHarnessHeldLink {
	return &sidecarHarnessHeldLink{device: device, callerOf: callerOf, turn: make(chan struct{}, 1)}
}

// The person asks once more, so they may be asked too.
func (self *sidecarHarnessHeldLink) askAgain() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.declined = nil
}

// The link, opened where none is. Opening one can ask the person for their
// computer's unlock.
func (self *sidecarHarnessHeldLink) link(ctx context.Context) (*sidecarHarnessCaller, *sidecarManagedHarness, error) {
	select {
	case self.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-self.turn }()
	caller, view, declined := func() (*sidecarHarnessCaller, *sidecarManagedHarness, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.caller, self.view, self.declined
	}()
	if view != nil && view.life.Err() == nil {
		return caller, view, nil
	}
	if declined != nil {
		return caller, nil, declined
	}
	caller, err := self.callerOf()
	if err != nil {
		return nil, nil, err
	}
	if self.admits != nil {
		if err := self.admits(ctx, caller); err != nil {
			return caller, nil, err
		}
	}
	life, stop := context.WithCancel(caller.ctx)
	view = &sidecarManagedHarness{name: self.device, life: life, stop: stop, member: caller.member}
	reply, err := caller.open(ctx, view, "manage", nil)
	if err != nil {
		stop()
		var refused *sidecarReadError
		if errors.As(err, &refused) && refused.id != "" {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.declined = err
		}
		return caller, nil, err
	}
	view.handle = reply.View
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.caller, self.view = caller, view
	return caller, view, nil
}

// Lets go of view, unless another took its place. The next call opens one.
func (self *sidecarHarnessHeldLink) drop(view *sidecarManagedHarness) {
	caller := func() *sidecarHarnessCaller {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if view == nil || self.view != view {
			return nil
		}
		self.view = nil
		return self.caller
	}()
	if caller != nil {
		view.stop()
		caller.call(caller.ctx, view, "unmanage", nil)
	}
}

func (self *sidecarHarnessHeldLink) follow(count int) {
	last := func() *sidecarManagedHarness {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.followCount += count
		if self.followCount != 0 {
			return nil
		}
		return self.view
	}()
	self.drop(last)
}

// Asks the device once: a call whose answer is lost is never sent again. caller,
// nil where this device can reach none, tells why it failed (reachErrorId).
func (self *sidecarHarnessHeldLink) call(ctx context.Context, operation string, body any) (*sidecar.HarnessRemoteReply, *sidecarHarnessCaller, error) {
	// a page that is hidden or closed follows no more, and its last act still goes
	self.follow(1)
	defer self.follow(-1)
	caller, view, err := self.link(ctx)
	if err != nil {
		return nil, caller, err
	}
	reply, err := caller.call(ctx, view, operation, body)
	if err != nil {
		self.drop(view)
		return nil, caller, err
	}
	return reply, caller, nil
}

// Why the device wasn't reached: SidecarThreadLinkDenied, SidecarThreadLinkStopped
// or SidecarThreadLinkNotAnswering.
func (self *sidecarHarnessHeldLink) reachErrorId(ctx context.Context, caller *sidecarHarnessCaller, err error) string {
	if caller != nil {
		if id := caller.threadLinkErrorId(ctx, self.device, "", "", err); id == SidecarThreadLinkDenied || id == SidecarThreadLinkStopped {
			return id
		}
	}
	return SidecarThreadLinkNotAnswering
}

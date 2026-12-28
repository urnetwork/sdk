//go:build !ios_extension && !js && !sidecar_http

package sdk

// The signed head a Team settings view was read at, over ur daemon. State answers from memory and never waits, so it
// cannot ask the daemon: the daemon says instead, on a session of the view's own, when its head leaves the view's
// (team.read.wait). The view stands only while that call is open and every answer so far named the same head, so a role
// change alone retires it, and so does a daemon that goes away or cannot say.

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/urnetwork/sidecar"
)

type teamDaemonHeadWatch struct {
	*teamDaemonReadScope
	standing atomic.Bool
}

type teamDaemonReadWaitParams struct {
	sidecar.MemberReviewScope
	Chain  string `json:"chain"`
	WaitMs int64  `json:"wait_ms"`
}

// A watch of the head scope was read at, which stands until follow ends.
func newTeamDaemonHeadWatch(scope *teamDaemonReadScope) *teamDaemonHeadWatch {
	self := &teamDaemonHeadWatch{teamDaemonReadScope: scope}
	self.standing.Store(true)
	return self
}

// Whether the view still stands, without waiting on the daemon or any SDK lock.
func (self *teamDaemonHeadWatch) Current() bool {
	return self.standing.Load() && self.teamDaemonReadScope.Current()
}

// Follows the head until it moves, the daemon cannot say, or ctx ends. The first two call moved, once the view no
// longer stands.
func (self *teamDaemonHeadWatch) follow(ctx context.Context, moved func()) {
	defer self.standing.Store(false)
	session := newSidecarRemoteSession(self.backend)
	defer session.close()
	settings := self.backend.settings
	params := self.waitParams(settings.EventWaitTimeout)
	for {
		reply := teamDaemonReadPin{}
		err := func() error {
			callCtx, cancel := context.WithTimeout(ctx, settings.EventWaitTimeout+settings.CallTimeout)
			defer cancel()
			return session.call(callCtx, sidecarControlMethodTeamReadWait, params, false, &reply)
		}()
		if ctx.Err() != nil {
			return
		}
		// a call the daemon refuses is one whose enrollment ended
		if err != nil || reply != self.pin {
			self.standing.Store(false)
			moved()
			return
		}
	}
}

// The wait's params at the scope's own head.
func (self *teamDaemonReadScope) waitParams(wait time.Duration) *teamDaemonReadWaitParams {
	return &teamDaemonReadWaitParams{MemberReviewScope: self.scope(), Chain: self.pin.Chain, WaitMs: wait.Milliseconds()}
}

// Whether the daemon can say when the head moves, and it has not moved yet.
func (self *teamDaemonReadScope) watchable(ctx context.Context) *sidecarTeamRefusal {
	reply := teamDaemonReadPin{}
	if self.call(ctx, sidecarControlMethodTeamReadWait, self.waitParams(0), &reply) != nil {
		return teamReadUnavailable()
	}
	if reply != self.pin {
		return teamMemberReadChanged()
	}
	return nil
}

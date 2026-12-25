//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_waiting_view_source_daemon.go -- the page of a computer that waits to be let in, whose sidecar ur daemon runs
// (sidecar's daemon_network_waiting_wire.go). The page draws the daemon's last answer, which is asked for again with each
// event that moves it and each turn of the page. The recovery code crosses once per try, after the daemon has named the
// signed-in person (sidecar_recovery_daemon.go).

import (
	"context"
	"errors"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

var errSidecarWaitingUnasked = errors.New("the ur services haven't said yet where this computer stands")

// See sidecarWaitingSource. Safe for concurrent use.
type sidecarWaitingDaemonSource struct {
	owner  *Sidecar
	remote sidecarBackend

	stateLock sync.Mutex
	// while the page is shown
	ctx     context.Context
	changed func()
	// nil before the first answer
	answer *sidecarWaitingRead
	// one ask at a time, with one more after it where something asked meanwhile, and whether that one has the log asked too
	asking   bool
	again    bool
	againLog bool
}

func (self *sidecarWaitingDaemonSource) read() (*sidecarWaitingRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.answer == nil {
		return nil, errSidecarWaitingUnasked
	}
	return self.answer, nil
}

func (self *sidecarWaitingDaemonSource) follow(ctx context.Context, changed func()) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.ctx, self.changed = ctx, changed
	}()
	sub := self.owner.AddEventListener(sidecarWaitingEvents(func() { self.ask(false) }))
	context.AfterFunc(ctx, sub.Close)
}

type sidecarWaitingEvents func()

func (self sidecarWaitingEvents) SidecarEventReceived(event *SidecarEvent) {
	switch event.Kind {
	case string(sidecar.SidecarEventWaiting), string(sidecar.SidecarEventState), string(sidecar.SidecarEventNetworkStart):
		self()
	}
}

func (self *sidecarWaitingDaemonSource) askLog() { self.ask(true) }

// Asks the daemon where this computer stands, and tells the page of each answer. Nothing while the page isn't shown.
func (self *sidecarWaitingDaemonSource) ask(log bool) {
	begin := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.ctx == nil || self.ctx.Err() != nil {
			return false
		}
		self.again, self.againLog = true, self.againLog || log
		if self.asking {
			return false
		}
		self.asking = true
		return true
	}()
	if begin {
		go connect.HandleError(self.askWhileAsked)
	}
}

func (self *sidecarWaitingDaemonSource) askWhileAsked() {
	next := func() (ctx context.Context, changed func(), log bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if !self.again || self.ctx.Err() != nil {
			self.asking, self.again, self.againLog = false, false, false
			return nil, nil, false
		}
		log = self.againLog
		self.again, self.againLog = false, false
		return self.ctx, self.changed, log
	}
	for {
		ctx, changed, log := next()
		if ctx == nil {
			return
		}
		// a failed one leaves what the page knew, and its next turn asks again
		if err := self.call(ctx, &sidecar.DaemonNetworkWaitingParams{Ask: log}); err == nil {
			changed()
		}
	}
}

// One call on a session of its own, since a read of the log can take long. What it answers is kept for the page.
func (self *sidecarWaitingDaemonSource) call(ctx context.Context, params *sidecar.DaemonNetworkWaitingParams) error {
	// the page asks by itself, which is no use of the keychain
	ctx, cancel := context.WithTimeout(sidecarQuiet(ctx), sidecarWaitingTryTimeout)
	defer cancel()
	scope, err := sidecarRecoveryScopeOf(self.remote, self.owner.signedInMember)
	if err != nil {
		return err
	}
	params.DaemonRecoveryScope = *scope
	session := newSidecarRemoteSession(self.remote)
	defer session.close()
	reply := &sidecar.DaemonNetworkWaitingReply{}
	if err := session.call(ctx, sidecar.DaemonMethodNetworkWaiting, params, false, reply); err != nil {
		return sidecarRecoveryDaemonErr(err)
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answer = &sidecarWaitingRead{
		waiting: reply.Waiting(), safetyNumber: reply.SafetyNumber, sidecarId: reply.SidecarId, hasOldDevice: reply.KeepsOldDevice,
	}
	return nil
}

func (self *sidecarWaitingDaemonSource) readLog(ctx context.Context) error {
	return self.call(ctx, &sidecar.DaemonNetworkWaitingParams{Read: true})
}

func (self *sidecarWaitingDaemonSource) postAgain(ctx context.Context) {
	// the page reads what came of it, and its next ask tries again
	_ = self.call(ctx, &sidecar.DaemonNetworkWaitingParams{Post: true})
}

func (self *sidecarWaitingDaemonSource) enterCode(ctx context.Context, words *sidecarTeamSecret) (*sidecar.SidecarRecovery, error) {
	var code *sidecar.RecoveryCode
	err := error(sidecar.ErrRecoveryCodeWords)
	words.use(func(value []byte) { code, err = sidecar.ParseRecoveryCodeBytes(value) })
	if err != nil {
		return nil, err
	}
	defer code.Erase()
	ctx, cancel := context.WithTimeout(ctx, sidecarWaitingTryTimeout)
	defer cancel()
	recovery, err := sidecarRecoverOverDaemon(ctx, self.remote, self.owner.signedInMember, code)
	// what the page reads next is where the code stands now
	_ = self.call(ctx, &sidecar.DaemonNetworkWaitingParams{})
	return recovery, err
}

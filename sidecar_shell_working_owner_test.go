//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

// Every answer told, in order, and none taken twice.
type testShellTold struct {
	stateLock sync.Mutex
	answers   []bool
}

func (self *testShellTold) tell(working bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers = append(self.answers, working)
}

func (self *testShellTold) require(t *testing.T, when string, want ...bool) {
	t.Helper()
	synctest.Wait()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if !slices.Equal(self.answers, want) {
		t.Fatalf("%s: told %v for %v", when, self.answers, want)
	}
	self.answers = nil
}

// A mail component whose counts a test sets.
type testShellMail struct {
	hints         *sidecar.MonitorValue[uint64]
	unsubscribing *sidecar.MonitorValue[sidecar.MailUnsubscribing]
}

func newTestShellMail(revision uint64, startedCount uint64) *testShellMail {
	return &testShellMail{hints: sidecar.NewMonitorValue(revision),
		unsubscribing: sidecar.NewMonitorValue(sidecar.MailUnsubscribing{Started: startedCount})}
}

func (self *testShellMail) ImapHints() (uint64, chan struct{}) { return self.hints.Get() }

func (self *testShellMail) Unsubscribing() (sidecar.MailUnsubscribing, chan struct{}) {
	return self.unsubscribing.Get()
}

func TestSidecarShellMovesBurnerWhileMailMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer func() {
			cancel()
			synctest.Wait()
		}()
		var stateLock sync.Mutex
		var mail sidecarShellMail
		sending := false
		set := func(change func()) {
			stateLock.Lock()
			defer stateLock.Unlock()
			change()
		}
		moves := &sidecarShellMailMoves{wake: newSidecarAreasWake(),
			mail: func() sidecarShellMail {
				stateLock.Lock()
				defer stateLock.Unlock()
				return mail
			},
			sending: func() bool {
				stateLock.Lock()
				defer stateLock.Unlock()
				return sending
			}}
		told := &testShellTold{}
		go moves.follow(ctx, told.tell)
		told.require(t, "no mail")

		first := newTestShellMail(7, 3)
		set(func() { mail = first })
		moves.wake.offer()
		told.require(t, "attached with what it took in before")
		first.hints.Set(8)
		told.require(t, "a message arrived", true, false)

		set(func() { sending = true })
		moves.wake.offer()
		told.require(t, "a message is sent", true)
		first.hints.Set(9)
		told.require(t, "one arrives meanwhile", true)
		set(func() { sending = false })
		moves.wake.offer()
		told.require(t, "it left", false)

		first.unsubscribing.Set(sidecar.MailUnsubscribing{Running: 1, Started: 4})
		told.require(t, "a list is asked", true)
		first.unsubscribing.Set(sidecar.MailUnsubscribing{Started: 4})
		told.require(t, "it answered", false)
		// one that ended before it was looked at
		first.unsubscribing.Set(sidecar.MailUnsubscribing{Started: 5})
		told.require(t, "a short one", true, false)

		// another client counts anew
		set(func() { mail = newTestShellMail(100, 100) })
		moves.wake.offer()
		told.require(t, "another client")
		time.Sleep(time.Hour)
		told.require(t, "an hour without mail")
	})
}

// A daemon that answers agents.working.
type testShellDaemon struct {
	testSidecarRemote
	stateLock sync.Mutex
	working   bool
	needsYou  bool
	err       error
	calls     []string
}

func (self *testShellDaemon) network() string { return "n" }

func (self *testShellDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	encoded, err := json.Marshal(params)
	if err != nil || confirmed {
		return errSidecarRemoteOffline
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, method+string(encoded))
	if self.err != nil {
		return self.err
	}
	reply := map[string]bool{"working": self.working}
	if self.needsYou {
		reply["needs_you"] = true
	}
	answer, err := json.Marshal(reply)
	if err != nil {
		return err
	}
	return json.Unmarshal(answer, result)
}

func (self *testShellDaemon) set(working bool, err error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.working, self.err = working, err
}

func (self *testShellDaemon) setNeedsYou(needsYou bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.needsYou = needsYou
}

func (self *testShellDaemon) takeCalls() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := self.calls
	self.calls = nil
	return calls
}

// Over a daemon Bot's icon follows one small question a second, and Burner's is still.
func TestSidecarShellAsksADaemonForBotsIcon(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		remote := &testShellDaemon{}
		owner := &sidecarShellCoreOwner{owner: &Sidecar{ctx: ctx, remote: remote}}
		bot := &testShellTold{}
		sub := owner.listenWorking(sidecarShellWorkingChanged{bot: bot.tell, burner: func(bool) { t.Error("Burner's icon moved over a daemon") }})
		bot.require(t, "idle")
		remote.set(true, nil)
		time.Sleep(time.Second)
		bot.require(t, "at work", true)
		time.Sleep(10 * time.Second)
		bot.require(t, "still at work")
		if calls := remote.takeCalls(); len(calls) != 12 || calls[0] != `agents.working{"network":"n"}` {
			t.Fatalf("asked %d times in 11 s: %v", len(calls), calls[:1])
		}
		remote.set(true, errSidecarRemoteOffline)
		time.Sleep(time.Second)
		bot.require(t, "out of reach", false)
		remote.set(true, nil)
		time.Sleep(time.Second)
		bot.require(t, "back", true)

		// closed, it asks no more
		sub.Close()
		synctest.Wait()
		remote.takeCalls()
		time.Sleep(time.Minute)
		if calls := remote.takeCalls(); len(calls) != 0 {
			t.Fatalf("asked %d times once closed", len(calls))
		}
		bot.require(t, "closed")
	})
}

// Bot's dot comes with the same answer, moves nothing, and goes while the daemon can't be reached.
func TestSidecarShellAsksADaemonForBotsDot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer func() {
			cancel()
			synctest.Wait()
		}()
		remote := &testShellDaemon{}
		owner := &sidecarShellCoreOwner{owner: &Sidecar{ctx: ctx, remote: remote}}
		bot, dot := &testShellTold{}, &testShellTold{}
		defer owner.listenWorking(sidecarShellWorkingChanged{bot: bot.tell, burner: bot.tell, botNeedsYou: dot.tell}).Close()
		dot.require(t, "nobody waits")
		remote.setNeedsYou(true)
		time.Sleep(10 * time.Second)
		dot.require(t, "one waits", true)
		remote.set(false, errSidecarRemoteOffline)
		time.Sleep(time.Second)
		dot.require(t, "out of reach", false)
		remote.set(false, nil)
		time.Sleep(time.Second)
		dot.require(t, "back", true)
		remote.setNeedsYou(false)
		time.Sleep(time.Second)
		dot.require(t, "answered", false)
		bot.require(t, "nothing worked")
	})
}

// An ur without the method is asked once, and again only once its daemon says that something changed.
func TestSidecarShellAsksAnOlderDaemonOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer func() {
			cancel()
			synctest.Wait()
		}()
		events := newSidecarEventDispatch(ctx, defaultSidecarEventSettings())
		remote := &testShellDaemon{err: &sidecarControlError{Code: sidecarControlCodeMethodNotFound, Message: "no method"}}
		owner := &sidecarShellCoreOwner{owner: &Sidecar{ctx: ctx, remote: remote, events: events}}
		bot := &testShellTold{}
		defer owner.listenWorking(sidecarShellWorkingChanged{bot: bot.tell, burner: bot.tell}).Close()
		time.Sleep(time.Hour)
		if calls := remote.takeCalls(); len(calls) != 1 {
			t.Fatalf("an older daemon was asked %d times in an hour", len(calls))
		}
		remote.set(true, nil)
		for _, listener := range events.listeners.Get() {
			listener.SidecarEventReceived(&SidecarEvent{Kind: string(sidecar.SidecarEventState)})
		}
		bot.require(t, "the daemon was replaced", true)
	})
}

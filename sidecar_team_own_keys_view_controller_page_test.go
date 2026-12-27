//go:build !ios_extension && !sidecar_http && js && sidecar_page

package sdk

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"
)

// The switch as the core has it, which asks the person before it saves. Safe for concurrent use.
type testTeamOwnKeysPage struct {
	lock    sync.Mutex
	now     sidecarTeamOwnKeysNow
	err     error
	offline bool
	// what a save comes to, once the person answered
	saveErr   error
	changed   func()
	readCount int
	sent      []bool
}

func (self *testTeamOwnKeysPage) set(change func(source *testTeamOwnKeysPage)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *testTeamOwnKeysPage) listen(changed func()) Sub {
	self.set(func(source *testTeamOwnKeysPage) { source.changed = changed })
	return newSub(func() {})
}

func (self *testTeamOwnKeysPage) ownKeys(ctx context.Context) (*sidecarTeamOwnKeysNow, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	self.readCount += 1
	now := self.now
	return &now, self.err
}

func (self *testTeamOwnKeysPage) setOwnKeys(ctx context.Context, allowed bool) error {
	self.set(func(source *testTeamOwnKeysPage) { source.sent = append(source.sent, allowed) })
	// the person reads the sheet
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(10 * time.Second):
	}
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.saveErr
}

func (self *testTeamOwnKeysPage) coreOffline() bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.offline
}

func (self *testTeamOwnKeysPage) sentSoFar() []bool {
	self.lock.Lock()
	defer self.lock.Unlock()
	return slices.Clone(self.sent)
}

func openTestTeamOwnKeysPage(t *testing.T, ownerCtx context.Context, source *testTeamOwnKeysPage) *SidecarTeamOwnKeysViewController {
	t.Helper()
	view := newSidecarTeamOwnKeysViewController(ownerCtx, source, nil)
	view.Start()
	sidecarViewSettle()
	return view
}

// Either way is asked for once, in the key origin's sheet that the core opens, and no question of the page's own comes first.
func TestSidecarTeamOwnKeysOfAPageAreAskedForOnce(t *testing.T) {
	for _, allowed := range []bool{true, false} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testTeamOwnKeysPage{now: sidecarTeamOwnKeysNow{allowed: !allowed, some: !allowed}}
			view := openTestTeamOwnKeysPage(t, ownerCtx, source)
			defer view.Close()
			if keys := view.GetSnapshot().OwnKeys; keys == nil || keys.Allowed == allowed || keys.ReasonId != "" {
				t.Fatalf("before: %+v", keys)
			}
			view.OpenOwnKeys(!allowed)
			view.OpenOwnKeys(allowed)
			view.OpenOwnKeys(allowed)
			time.Sleep(time.Second)
			keys := view.GetSnapshot().OwnKeys
			if keys.Change == nil || keys.Change.StateId != SidecarTeamStepSending || keys.Change.Allowed != allowed || keys.Allowed == allowed || keys.ReasonId != SidecarTeamNotBusy {
				t.Errorf("while the sheet is open: %+v, %+v", keys, keys.Change)
			}
			sidecarViewSettle()
			if keys := view.GetSnapshot().OwnKeys; keys.Allowed != allowed || keys.Some || keys.Change != nil || keys.ReasonId != "" {
				t.Errorf("after the yes: %+v", keys)
			}
			if sent := source.sentSoFar(); !slices.Equal(sent, []bool{allowed}) {
				t.Errorf("sent %v", sent)
			}
		})
	}
}

// Whoever may not change the switch sees it and why, and a press asks for nothing. A Team without such rules has no switch.
func TestSidecarTeamOwnKeysOfAPageThatCannotBeChanged(t *testing.T) {
	for reason, source := range map[string]*testTeamOwnKeysPage{
		SidecarTeamNotRole:    {now: sidecarTeamOwnKeysNow{allowed: true, reason: SidecarTeamNotRole}},
		SidecarTeamNotHere:    {now: sidecarTeamOwnKeysNow{allowed: true, reason: SidecarTeamNotHere}},
		SidecarTeamNotUnread:  {err: &sidecarTeamError{code: SidecarTeamErrorFailed}},
		SidecarTeamNotOffline: {now: sidecarTeamOwnKeysNow{allowed: true}, offline: true},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view := openTestTeamOwnKeysPage(t, ownerCtx, source)
			defer view.Close()
			if keys := view.GetSnapshot().OwnKeys; keys == nil || keys.ReasonId != reason {
				t.Errorf("%s: %+v", reason, keys)
			}
			view.OpenOwnKeys(false)
			view.OpenOwnKeys(true)
			sidecarViewSettle()
			if sent := source.sentSoFar(); len(sent) != 0 || view.GetSnapshot().OwnKeys.Change != nil {
				t.Errorf("%s: sent %v", reason, sent)
			}
		})
	}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTeamOwnKeysPage{now: sidecarTeamOwnKeysNow{absent: true}}
		view := openTestTeamOwnKeysPage(t, ownerCtx, source)
		defer view.Close()
		view.OpenOwnKeys(true)
		sidecarViewSettle()
		if keys := view.GetSnapshot().OwnKeys; keys != nil || len(source.sentSoFar()) != 0 {
			t.Errorf("a switch without rules: %+v", keys)
		}
	})
}

// A no, a passkey that doesn't work and a refusal leave the switch as it is, and say so until the person closes it.
func TestSidecarTeamOwnKeysOfAPageThatWereNotSaved(t *testing.T) {
	for _, refusal := range []*sidecarTeamError{
		{code: SidecarTeamErrorRole}, {code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyNone}, {code: SidecarTeamErrorPresence, presenceId: SidecarPresenceKeyRefused},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			source := &testTeamOwnKeysPage{now: sidecarTeamOwnKeysNow{allowed: true}, saveErr: refusal}
			view := openTestTeamOwnKeysPage(t, ownerCtx, source)
			defer view.Close()
			view.OpenOwnKeys(false)
			sidecarViewSettle()
			snapshot := view.GetSnapshot()
			keys := snapshot.OwnKeys
			if !keys.Allowed || keys.Change == nil || keys.Change.StateId != SidecarTeamStepFailed || keys.Change.ErrorId != refusal.code || snapshot.PresenceId != refusal.presenceId {
				t.Fatalf("%s: %+v, %+v, presence %q", refusal.code, keys, keys.Change, snapshot.PresenceId)
			}
			view.CloseOwnKeys(keys.Change.Id + 1)
			sidecarViewSettle()
			if view.GetSnapshot().OwnKeys.Change == nil {
				t.Errorf("%s: closed by another change's id", refusal.code)
			}
			view.CloseOwnKeys(keys.Change.Id)
			sidecarViewSettle()
			if snapshot := view.GetSnapshot(); snapshot.OwnKeys.Change != nil || snapshot.PresenceId != "" || !snapshot.OwnKeys.Allowed {
				t.Errorf("%s: closed: %+v", refusal.code, snapshot.OwnKeys)
			}
		})
	}
}

// The rules that this browser follows move by an entry of anybody's, and the switch with them.
func TestSidecarTeamOwnKeysOfAPageFollowTheRules(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTeamOwnKeysPage{now: sidecarTeamOwnKeysNow{allowed: true}}
		view := openTestTeamOwnKeysPage(t, ownerCtx, source)
		defer view.Close()
		source.set(func(source *testTeamOwnKeysPage) { source.now = sidecarTeamOwnKeysNow{reason: SidecarTeamNotRole} })
		source.changed()
		sidecarViewSettle()
		if keys := view.GetSnapshot().OwnKeys; keys.Allowed || keys.ReasonId != SidecarTeamNotRole {
			t.Errorf("after the entry: %+v", keys)
		}
	})
}

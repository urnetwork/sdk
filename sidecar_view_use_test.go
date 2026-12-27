//go:build !ios_extension

package sdk

// sidecar_view_use_test.go -- what of a view uses the keychain: what the person asked for, and nothing the view reads
// by itself.

import (
	"context"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

// A keychain that the idle time can close, and what used it.
type testViewUser struct {
	stateLock sync.Mutex
	open      chan struct{}
	used      []string
}

func newTestViewUser() *testViewUser {
	self := &testViewUser{open: make(chan struct{})}
	close(self.open)
	return self
}

func (self *testViewUser) rest() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.open = make(chan struct{})
}

func (self *testViewUser) use(ctx context.Context, sends bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.used = append(self.used, map[bool]string{false: "read", true: "send"}[sends])
	select {
	case <-self.open:
	default:
		close(self.open)
	}
}

func (self *testViewUser) awaitUse(ctx context.Context) {
	open := func() chan struct{} {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.open
	}()
	select {
	case <-open:
	case <-ctx.Done():
	}
}

func (self *testViewUser) take() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	used := self.used
	self.used = nil
	return used
}

func TestSidecarViewUsesTheKeychainForThePersonAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		user := newTestViewUser()
		ownerCtx = context.WithValue(ownerCtx, sidecarViewUserKey{}, sidecarViewUser(user))
		var view *sidecarView[sidecarTestState]
		var reader *sidecarReader[sidecarTestState, int]
		var news func()
		var pace sidecarViewPace
		reads := 0
		view = newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
			start: func() {
				sidecarViewFollow(view, &pace, func(changed func()) Sub {
					news = changed
					return newSub(func() {})
				}, func() { reader.ask(false) })
				reader.ask(false)
			},
		})
		reader = &sidecarReader[sidecarTestState, int]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read: func(ctx context.Context) (int, error) {
				reads += 1
				return reads, ctx.Err()
			},
			set: func(state *sidecarTestState, answer int) bool {
				state.count = answer
				return false
			},
		}
		require := func(step string, wantReads int, wantUsed ...string) {
			t.Helper()
			sidecarViewSettle()
			if used := user.take(); reads != wantReads || view.current().count != wantReads || !slices.Equal(used, wantUsed) {
				t.Fatalf("%s: %d reads, %d shown, used for %v", step, reads, view.current().count, used)
			}
		}

		// the person opened the page, whatever the keychain's state
		user.rest()
		view.Start()
		require("the page opened", 1, "read")
		// what the source tells of is read, and is no use
		news()
		require("news", 2)

		user.rest()
		news()
		require("news while the keychain rests", 2)
		// a person who refreshes gets the answer, and what waited is read no more than once
		view.do(func() { reader.ask(true) })
		require("a refresh", 3, "read")

		user.rest()
		news()
		var sends sidecarViewSends
		wrote := 0
		view.do(func() {
			sidecarViewSend(view, &sends, func(ctx context.Context) (bool, error) {
				wrote += 1
				return true, nil
			}, func(bool, error) {})
		})
		// the send opens it, and what waited is read with it
		require("a send", 4, "send")
		if wrote != 1 {
			t.Fatalf("written %d times", wrote)
		}

		// a page that closes while it waits leaves nothing behind
		user.rest()
		news()
		synctest.Wait()
		view.Close()
		sidecarViewSettle()
		if reads != 4 {
			t.Fatalf("%d reads after the close", reads)
		}
	})
}

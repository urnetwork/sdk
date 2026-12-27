//go:build !ios_extension

package sdk

// sidecar_view_failure_test.go -- what the owner's ctx tells of a failed read or
// write (sidecarViewFailureKey), in the one place that all of them run through.

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestSidecarViewTellsWhatAFailureComesOf(t *testing.T) {
	failure := errors.New("no store")
	reason := errors.New("the storage is moving")
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		toldCount := 0
		tellingCtx := context.WithValue(ownerCtx, sidecarViewFailureKey{}, func(err error) error {
			toldCount += 1
			return fmt.Errorf("%w: %w", reason, err)
		})
		for _, check := range []struct {
			ctx  context.Context
			call func(ctx context.Context) (int, error)
			told bool
		}{
			{ctx: tellingCtx, call: func(ctx context.Context) (int, error) { return 0, failure }, told: true},
			{ctx: ownerCtx, call: func(ctx context.Context) (int, error) { return 0, failure }},
			// one that did not fail asks for nothing
			{ctx: tellingCtx, call: func(ctx context.Context) (int, error) { return 1, nil }},
		} {
			for _, isSend := range []bool{false, true} {
				toldCount = 0
				view := newSidecarTestView(check.ctx, sidecarViewHooks[sidecarTestState]{})
				answers := 0
				var err error
				done := func(answer int, callErr error) {
					answers += 1
					err = callErr
				}
				view.Start()
				var asks sidecarViewAsks
				var sends sidecarViewSends
				view.do(func() {
					if isSend {
						sidecarViewSend(view, &sends, check.call, done)
					} else {
						sidecarViewAsk(view, &asks, check.call, done)
					}
				})
				sidecarViewSettle()
				_, callErr := check.call(ownerCtx)
				if answers != 1 || !errors.Is(err, callErr) || errors.Is(err, reason) != check.told || (0 < toldCount) != check.told {
					t.Errorf("send %t: %d answers, %v, told %d times", isSend, answers, err, toldCount)
				}
				view.Close()
			}
		}
	})
}

// A panic in what tells is its own: the failure stands as it was.
func TestSidecarViewKeepsAFailureThatNothingCouldTell(t *testing.T) {
	failure := errors.New("no store")
	ctx := context.WithValue(t.Context(), sidecarViewFailureKey{}, func(err error) error {
		panic("the owner's")
	})
	if _, err := sidecarViewCall(ctx, func(ctx context.Context) (int, error) { return 0, failure }); err != failure {
		t.Fatal(err)
	}
}

// What a person may not see, and what is locked, hides and clears what is held whatever
// its cause says, in one change. What only waits for the vault or the storage keeps it,
// though the source said that there is none.
func TestSidecarReadHidesWhateverTheCauseSays(t *testing.T) {
	for _, check := range []struct {
		state  string
		hidden bool
	}{
		{state: SidecarReadNotAllowed, hidden: true},
		{state: SidecarReadLocked, hidden: true},
		{state: SidecarReadUnavailable},
		{state: ""},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			var readErr error
			view := newSidecarTestView(ownerCtx, sidecarViewHooks[sidecarTestState]{
				forget: func(state *sidecarTestState) { state.names = nil },
			})
			defer view.Close()
			reader := &sidecarReader[sidecarTestState, []string]{
				view:   view,
				readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
				read:   func(ctx context.Context) ([]string, error) { return []string{"held"}, readErr },
				set: func(state *sidecarTestState, names []string) bool {
					state.names = names
					return false
				},
			}
			view.Start()
			view.do(func() { reader.ask(true) })
			sidecarViewSettle()
			_, before, _ := view.since(0)
			readErr = &sidecarReadError{state: check.state, id: "its own", cause: &sidecarControlError{Reason: SidecarStorageSwitching}}
			view.do(func() { reader.ask(false) })
			sidecarViewSettle()
			state, after, _ := view.since(0)
			read := state.read.snapshot()
			if check.hidden {
				if read.State != check.state || read.ErrorId != "its own" || state.names != nil {
					t.Errorf("%q: %+v, held %v", check.state, read, state.names)
				}
			} else if read.State != SidecarReadContent || read.ErrorId != SidecarStorageSwitching || read.Stale != SidecarStaleRefreshFailed || len(state.names) != 1 {
				t.Errorf("%q: %+v, held %v", check.state, read, state.names)
			}
			if after != before+1 {
				t.Errorf("%q: %d changes", check.state, after-before)
			}
		})
	}
}

// A source that told a refusal apart is not offline for what its cause says.
func TestSidecarOfflineIsTheSourcesWord(t *testing.T) {
	for _, check := range []struct {
		err     error
		offline bool
	}{
		{err: &sidecarReadError{id: "refused", cause: errSidecarRemoteOffline}},
		{err: &sidecarReadError{offline: true}, offline: true},
		{err: fmt.Errorf("list: %w", errSidecarRemoteOffline), offline: true},
	} {
		read := sidecarRead{}
		read.fail(check.err, time.Time{})
		if sidecarIsOffline(check.err) != check.offline || read.offline != check.offline {
			t.Errorf("%v: offline %t", check.err, read.offline)
		}
	}
}

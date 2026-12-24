//go:build !ios_extension && !sidecar_http && !js

package sdk

// The way back from a start over, over a source a test answers for: the page says what is lost before anything can be
// pressed, one press is one try, and no secret stays in it.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// Safe for concurrent use.
type testTakeBackSource struct {
	stateLock sync.Mutex
	read      *sidecarTakeBackRead
	result    *SidecarResult
	tried     []string
	changed   func()
}

func (self *testTakeBackSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testTakeBackSource) kept(ctx context.Context) (*sidecarTakeBackRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.read, nil
}

func (self *testTakeBackSource) takeBack(ctx context.Context, secret *sidecarTeamSecret, isPass bool) *SidecarResult {
	kind := "code "
	if isPass {
		kind = "pass "
	}
	self.set(func() { self.tried = append(self.tried, kind+secret.text()) })
	_ = sidecarViewWait(ctx, time.Second)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.result
}

func (self *testTakeBackSource) watch(changed func()) Sub {
	self.set(func() { self.changed = changed })
	return newSub(func() { self.set(func() { self.changed = nil }) })
}

func openTestTakeBackView(ownerCtx context.Context, source *testTakeBackSource) *SidecarTakeBackViewController {
	view := newSidecarTakeBackViewController(ownerCtx, source, &testTeamMember{})
	view.Start()
	sidecarViewSettle()
	return view
}

func TestSidecarTakeBackSaysWhatIsLostFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		words := testRecoveryWords(t, 7)
		source := &testTakeBackSource{
			read:   &sidecarTakeBackRead{startedAtMillis: 1000, losesSince: true, hasCodeField: true},
			result: &SidecarResult{Ok: true, Value: "the old device"},
		}
		view := openTestTakeBackView(ownerCtx, source)
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.StartedAtMillis, int64(1000))
		connect.AssertEqual(t, []bool{snapshot.LosesSince, snapshot.Stored, snapshot.Unread}, []bool{true, false, false})
		connect.AssertEqual(t, []bool{snapshot.HasPassField, snapshot.HasCodeField, snapshot.CanTakeBack}, []bool{false, true, true})

		// no field for a pass, so none is tried
		view.TakeBackWithPass([]byte("a pass"))
		typed := []byte(words)
		view.TakeBackWithCode(typed)
		clear(typed)
		view.TakeBackWithCode([]byte(words))
		time.Sleep(500 * time.Millisecond)
		connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarTakeBackReturning)
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.StateId, SidecarTakeBackReturned)
		connect.AssertEqual(t, source.tried, []string{"code " + words})
		shown := sidecarTestJson(t, snapshot)
		connect.AssertEqual(t, slices.ContainsFunc(strings.Fields(words), func(word string) bool { return strings.Contains(shown, `"`+word) }), false)
		view.Close()
	})
}

// Nothing is deleted to go back: what this device stored since stands in the way, and so does what can't be read.
func TestSidecarTakeBackLeavesWhatWasStoredSince(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		words := []byte(testRecoveryWords(t, 7))
		source := &testTakeBackSource{result: &SidecarResult{Code: SidecarCodeTakeBackStored}}
		read := func(change func(read *sidecarTakeBackRead)) {
			now := &sidecarTakeBackRead{startedAtMillis: 1000, hasCodeField: true}
			change(now)
			source.set(func() { source.read = now })
		}
		read(func(read *sidecarTakeBackRead) { read.stored = true })
		view := openTestTakeBackView(ownerCtx, source)
		for _, unread := range []bool{false, true} {
			snapshot := view.GetSnapshot()
			connect.AssertEqual(t, []bool{snapshot.Stored, snapshot.Unread, snapshot.CanTakeBack}, []bool{!unread, unread, false})
			connect.AssertEqual(t, snapshot.StartedAtMillis, int64(1000))
			view.TakeBackWithCode(words)
			sidecarViewSettle()
			connect.AssertEqual(t, len(source.tried), 0)
			read(func(read *sidecarTakeBackRead) { read.unread = true })
			view.Refresh()
			sidecarViewSettle()
		}

		// it was empty as the page looked, and mail came in before the act: the page says so, and asks no more
		read(func(read *sidecarTakeBackRead) {})
		view.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().CanTakeBack, true)
		view.TakeBackWithCode(words)
		read(func(read *sidecarTakeBackRead) { read.stored = true })
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, len(source.tried), 1)
		connect.AssertEqual(t, snapshot.StateId, SidecarTakeBackChoose)
		connect.AssertEqual(t, []bool{snapshot.Stored, snapshot.CanTakeBack}, []bool{true, false})
		connect.AssertEqual(t, snapshot.ErrorId, "")
		view.Close()
	})
}

func TestSidecarTakeBackThatIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTakeBackSource{
			read:   &sidecarTakeBackRead{hasPassField: true, hasCodeField: true},
			result: &SidecarResult{Code: SidecarCodeTakeBackWrongPass},
		}
		view := openTestTakeBackView(ownerCtx, source)
		// a word that isn't on the list is said by its place, and is no try
		mistyped := strings.Fields(testRecoveryWords(t, 7))
		mistyped[3] = "zzzz"
		view.TakeBackWithCode([]byte(strings.Join(mistyped, " ")))
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarCodeRecoveryWords)
		connect.AssertEqual(t, snapshot.CodeWordPosition, int64(4))
		connect.AssertEqual(t, len(source.tried), 0)
		connect.AssertEqual(t, snapshot.TryCount, 0)

		// the last try for now
		source.set(func() { source.read = &sidecarTakeBackRead{hasPassField: true, nextTryIn: 10 * time.Minute} })
		view.TakeBackWithPass([]byte("a pass"))
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarCodeTakeBackWrongPass)
		connect.AssertEqual(t, snapshot.CodeWordPosition, int64(0))
		connect.AssertEqual(t, snapshot.RetryAfterSeconds, int64(600))
		connect.AssertEqual(t, snapshot.TryCount, 1)
		view.TakeBackWithPass([]byte("a pass"))
		sidecarViewSettle()
		connect.AssertEqual(t, source.tried, []string{"pass a pass"})
		source.set(func() {
			source.read = &sidecarTakeBackRead{hasPassField: true}
			source.result = &SidecarResult{Code: SidecarCodeTakeBackAdmitted}
		})
		time.Sleep(10 * time.Minute)
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().CanTakeBack, true)

		// the network let the new device in meanwhile: the way is gone, and the page still says why
		view.TakeBackWithPass([]byte("a pass"))
		source.set(func() { source.read = nil })
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, snapshot.CanTakeBack, false)
		connect.AssertEqual(t, snapshot.ErrorId, SidecarCodeTakeBackAdmitted)
		view.Close()
	})
}

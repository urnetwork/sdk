//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The threads with their weekly notice. Safe for concurrent use.
type testLeftOpenNoticeThreads struct {
	sidecarLeftOpenThreads

	stateLock sync.Mutex
	left      bool
	digest    *sidecar.ThreadDigest
	err       error
	heard     func(review *sidecar.ThreadReview)
	settled   []string
}

func (self *testLeftOpenNoticeThreads) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

func (self *testLeftOpenNoticeThreads) watch(changed func(review *sidecar.ThreadReview)) Sub {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.heard = changed
	}()
	changed(nil)
	return newSub(func() {})
}

func (self *testLeftOpenNoticeThreads) review(ctx context.Context) (*sidecar.ThreadReview, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return nil, self.err
	}
	return &sidecar.ThreadReview{Digest: self.digest}, nil
}

func (self *testLeftOpenNoticeThreads) acknowledge(ctx context.Context, notice string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.err != nil {
		return self.err
	}
	if self.digest == nil || self.digest.Id != notice {
		return sidecar.ErrThreadReviewChanged
	}
	self.digest = nil
	self.settled = append(self.settled, notice)
	return nil
}

func (self *testLeftOpenNoticeThreads) change(set func(threads *testLeftOpenNoticeThreads)) {
	heard := func() func(review *sidecar.ThreadReview) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		set(self)
		return self.heard
	}()
	heard(nil)
}

type testLeftOpenNoticeApp struct {
	*sidecarTestApp[SidecarLeftOpenNoticeSnapshot]
	vc *SidecarLeftOpenNoticeViewController
}

func newTestLeftOpenNoticeApp(t *testing.T, ownerCtx context.Context, threads *testLeftOpenNoticeThreads) *testLeftOpenNoticeApp {
	t.Helper()
	vc := newSidecarLeftOpenNoticeViewController(ownerCtx, &sidecarLeftOpenThreadsSource{threads: threads}, threads, defaultSidecarViewSettings())
	self := &testLeftOpenNoticeApp{vc: vc}
	self.sidecarTestApp = &sidecarTestApp[SidecarLeftOpenNoticeSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarLeftOpenNoticeSnapshot { return vc.GetSnapshot() },
		versionOf: func(snapshot *SidecarLeftOpenNoticeSnapshot) int64 { return snapshot.Version },
	}
	vc.AddListener(self)
	return self
}

func (self *testLeftOpenNoticeApp) LeftOpenNoticeChanged() {
	self.changed()
}

func (self *testLeftOpenNoticeApp) settle() *SidecarLeftOpenNotice {
	self.t.Helper()
	testReviewSettle()
	self.checkGiven()
	return self.vc.GetSnapshot().Notice
}

// The week's notice has its two counts and no title, and is told once, by a key that stays until then.
func TestLeftOpenNoticeIsToldOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		threads := &testLeftOpenNoticeThreads{}
		app := newTestLeftOpenNoticeApp(t, ownerCtx, threads)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, (*SidecarLeftOpenNotice)(nil), app.settle())

		threads.change(func(threads *testLeftOpenNoticeThreads) {
			threads.digest = &sidecar.ThreadDigest{Id: "week-1", New: []string{"a", "b"}, Amber: []string{"c"}}
		})
		connect.AssertEqual(t, SidecarLeftOpenNotice{Key: "week-1", NewCount: 2, WaitingCount: 1}, *app.settle())
		// one of them is done meanwhile
		threads.change(func(threads *testLeftOpenNoticeThreads) {
			threads.digest = &sidecar.ThreadDigest{Id: "week-1", New: []string{"a"}, Amber: []string{"c"}}
		})
		connect.AssertEqual(t, SidecarLeftOpenNotice{Key: "week-1", NewCount: 1, WaitingCount: 1}, *app.settle())

		app.vc.Told("another")
		connect.AssertEqual(t, "week-1", app.settle().Key)
		app.vc.Told("week-1")
		app.vc.Told("week-1")
		connect.AssertEqual(t, (*SidecarLeftOpenNotice)(nil), app.settle())
		connect.AssertEqual(t, []string{"week-1"}, threads.settled)

		// the settling is lost: it is not told again, and is settled with the next read
		threads.change(func(threads *testLeftOpenNoticeThreads) {
			threads.digest = &sidecar.ThreadDigest{Id: "week-2", New: []string{"d"}}
		})
		connect.AssertEqual(t, "week-2", app.settle().Key)
		threads.change(func(threads *testLeftOpenNoticeThreads) { threads.err = errors.New("no answer") })
		app.vc.Told("week-2")
		connect.AssertEqual(t, (*SidecarLeftOpenNotice)(nil), app.settle())
		connect.AssertEqual(t, 1, len(threads.settled))
		threads.change(func(threads *testLeftOpenNoticeThreads) { threads.err = nil })
		connect.AssertEqual(t, (*SidecarLeftOpenNotice)(nil), app.settle())
		connect.AssertEqual(t, []string{"week-1", "week-2"}, threads.settled)
	})
}

// Another person's sign-in is told nothing.
func TestLeftOpenNoticeIsTheMembers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		threads := &testLeftOpenNoticeThreads{digest: &sidecar.ThreadDigest{Id: "week-1", New: []string{"a"}}}
		app := newTestLeftOpenNoticeApp(t, ownerCtx, threads)
		defer app.vc.Close()
		app.vc.Start()
		connect.AssertEqual(t, "week-1", app.settle().Key)
		threads.change(func(threads *testLeftOpenNoticeThreads) { threads.left = true })
		connect.AssertEqual(t, (*SidecarLeftOpenNotice)(nil), app.settle())
		connect.AssertEqual(t, 0, len(threads.settled))
	})
}

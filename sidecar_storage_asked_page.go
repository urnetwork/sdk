//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_storage_asked_page.go -- what the pages of bringing files into a storage share (sidecar_storage_join_,
// sidecar_storage_bring_back_ and sidecar_storage_copies_view_controller.go): one answer of the core that says all there
// is, asked for as the page opens, at each change of the storage, and again and again while something runs. An act is
// followed by a new answer. One whose own answer was lost isn't made again.

import (
	"context"
	"time"
)

const (
	// how often what runs is asked for
	sidecarStorageAskedRunningInterval = time.Second
	// how often what waits for another device or for days is asked for
	sidecarStorageAskedWaitingInterval = 15 * time.Second
)

// Where such a page reads. Safe for concurrent use.
type sidecarStorageAskedSource[R any] interface {
	// calls changed when the answer may have changed, until ctx ends
	follow(ctx context.Context, changed func())
	reading(ctx context.Context) (*R, error)
}

type sidecarStorageAskedState[R any] struct {
	read       sidecarRead
	reading    *R
	actId      string
	actKey     string
	noticeId   string
	noticeText string
	// the row whose question is open, "" for none
	asked string
	// what else the reading asks and the person said no to, "" for nothing
	kept string
	// what the person was shown last to answer, and which it was
	shown        string
	shownVersion int64
}

type sidecarStorageAskedPage[R any] struct {
	*sidecarView[sidecarStorageAskedState[R]]
	source sidecarStorageAskedSource[R]
	// how long until the next look at reading, 0 where nothing changes by itself
	looksAfter func(reading *R) time.Duration
	// what reading has the person answer, of the row asked where a question is of one, "" for nothing
	shownOf func(reading *R, asked string) string
	// the page is hidden or closed, on its goroutine, nil for nothing to do
	forgot func()
	told   sidecarViewFold

	// the goroutine's own
	asks       sidecarViewAsks
	looks      sidecarViewAsks
	acts       sidecarViewSends
	asking     bool
	askNext    bool
	answeredAt time.Time
}

func newSidecarStorageAskedPage[R any](
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarStorageAskedSource[R],
	settings *sidecarViewSettings,
	looksAfter func(reading *R) time.Duration,
	shownOf func(reading *R, asked string) string,
) *sidecarStorageAskedPage[R] {
	self := &sidecarStorageAskedPage[R]{source: source, looksAfter: looksAfter, shownOf: shownOf}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarStorageAskedState[R]{}, sidecarViewHooks[sidecarStorageAskedState[R]]{
		member: member,
		left: func(state *sidecarStorageAskedState[R]) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
		stop:  func() { self.asking, self.askNext = false, false },
		// a question doesn't outlive the page
		forget: func(state *sidecarStorageAskedState[R]) {
			state.asked, state.shown, state.kept = "", "", ""
			if self.forgot != nil {
				self.forgot()
			}
			if state.read.hidden != "" {
				state.reading = nil
			}
		},
	})
	return self
}

func (self *sidecarStorageAskedPage[R]) start() {
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go self.source.follow(ctx, func() {
		self.told.do(self.do, func() { self.ask(false) })
	})
	self.ask(false)
}

// Asks for the answer now. asked is the person's Retry or pull. What changed while an answer was out is asked for after it.
func (self *sidecarStorageAskedPage[R]) ask(asked bool) {
	if self.asking && !asked {
		self.askNext = true
		return
	}
	self.asking, self.askNext = true, false
	self.change(func(state *sidecarStorageAskedState[R]) { state.read.begin(asked) })
	sidecarViewAsk(self.sidecarView, &self.asks, self.source.reading, func(reading *R, err error) {
		self.asking = false
		self.take(reading, err)
		if self.askNext {
			self.ask(false)
		}
	})
}

func (self *sidecarStorageAskedPage[R]) take(reading *R, err error) {
	if err == nil && reading == nil {
		err = errSidecarViewUnavailable
	}
	if err == nil {
		self.answeredAt = time.Now()
	}
	hidden := false
	self.change(func(state *sidecarStorageAskedState[R]) {
		hidden = sidecarReadHeld(state, func(state *sidecarStorageAskedState[R]) *sidecarRead { return &state.read }, reading != nil, err, self.answeredAt, func() bool {
			state.reading = reading
			self.show(state)
			return false
		})
	})
	if hidden {
		self.forgetState()
		return
	}
	self.look()
}

// The question that state's reading has now: another one than was shown has another version, and one that is over closes.
func (self *sidecarStorageAskedPage[R]) show(state *sidecarStorageAskedState[R]) {
	shown := ""
	if self.shownOf != nil && state.reading != nil {
		shown = self.shownOf(state.reading, state.asked)
	}
	if shown == "" {
		state.asked = ""
	}
	if shown != state.shown {
		state.shown = shown
		state.shownVersion += 1
	}
}

// Opens the question of the row key, or closes the one that is open with "".
func (self *sidecarStorageAskedPage[R]) askAbout(key string) {
	self.change(func(state *sidecarStorageAskedState[R]) {
		state.asked = key
		self.show(state)
	})
}

// Has the answer asked for again after a while, where it changes without a word from the core.
func (self *sidecarStorageAskedPage[R]) look() {
	wait := sidecarStorageAskedWaitingInterval
	if state := self.current(); state.reading != nil && !state.read.failed {
		if wait = self.looksAfter(state.reading); wait <= 0 {
			return
		}
	}
	sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, wait)
	}, func(ended bool, err error) {
		if err == nil {
			self.ask(false)
		}
	})
}

// Makes one act, where the page's answer is a current one and may allows it, with nothing else going on.
func (self *sidecarStorageAskedPage[R]) act(
	actId string,
	actKey string,
	may func(reading *R) bool,
	act func(ctx context.Context) (*SidecarResult, error),
) bool {
	state := self.current()
	if state.actId != "" || state.read.failed || state.reading == nil || !may(state.reading) {
		return false
	}
	self.change(func(state *sidecarStorageAskedState[R]) {
		state.actId, state.actKey = actId, actKey
		state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
	})
	sidecarViewSend(self.sidecarView, &self.acts, act, func(result *SidecarResult, err error) {
		self.change(func(state *sidecarStorageAskedState[R]) {
			state.actId, state.actKey = "", ""
			state.noticeId, state.noticeText = sidecarStorageNoticeOf(result, err)
		})
		if !self.stopped {
			self.ask(false)
		}
	})
	return true
}

func (self *sidecarStorageAskedPage[R]) dismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarStorageAskedState[R]) {
			state.noticeId, state.noticeText = SidecarStorageNoticeNone, ""
		})
	})
}

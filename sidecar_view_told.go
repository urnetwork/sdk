//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_view_told.go -- a source that holds what a screen shows, read already,
// and only tells that it changed.

import (
	"sync/atomic"
	"time"
)

// One action of a view that waits to run at most once. The zero value is ready.
// Safe for concurrent use.
type sidecarViewFold struct {
	waiting atomic.Bool
}

// Queues action with do, a view's, unless one of this fold is queued already: that
// one runs after this call too, and finds what this one is about.
func (self *sidecarViewFold) do(do func(action func()), action func()) {
	if self.waiting.CompareAndSwap(false, true) {
		do(func() {
			self.waiting.Store(false)
			action()
		})
	}
}

// Sets in state what the source holds, with set, and its read's state with it.
// An error says that the source's last read failed, and held that it still has
// what one before it answered. Whether what is shown is hidden now.
func sidecarReadHeld[S any](
	state *S,
	readOf func(state *S) *sidecarRead,
	held bool,
	err error,
	answeredAt time.Time,
	set func() (empty bool),
) bool {
	if err == nil {
		sidecarReadAnswered(state, readOf, answeredAt, set)
		return false
	}
	if held {
		readOf(state).answer(set())
	}
	return readOf(state).fail(err, answeredAt)
}

// The state of a page's read whose rows are windowed by a list of its own: it is
// loading until the first of them are in.
func sidecarReadWithRows(read *sidecarRead, rows *sidecarRead) *sidecarRead {
	if read.answered && !read.empty && !rows.answered && !rows.failed {
		return &sidecarRead{offline: read.offline}
	}
	return read
}

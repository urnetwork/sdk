//go:build !ios_extension

package sdk

import (
	"time"
)

// The least time between two reads that the news of a source starts, so that a burst of news is a few reads. Under what
// a person takes for a delay.
const sidecarViewNewsInterval = 250 * time.Millisecond

// How often the news of one kind is acted on. The zero value is ready. For the view's goroutine alone.
type sidecarViewPace struct {
	actedAt time.Time
	waiting bool
	// what the wait ends with: the last one's
	action func()
}

// Runs action, which acts on all the news so far, at once or as soon as the interval since the last time is over. News
// that comes while it waits is in it. The action checks for itself whether it is still wanted. What a person asks for
// does not go through here.
func sidecarViewPaced[S any](view *sidecarSharedView[S], pace *sidecarViewPace, action func()) {
	pace.action = action
	if pace.waiting {
		return
	}
	wait := sidecarViewNewsInterval - time.Since(pace.actedAt)
	if wait <= 0 {
		pace.actedAt = time.Now()
		action()
		return
	}
	pace.waiting = true
	go func() {
		if sidecarViewWait(view.ctx, wait) != nil {
			return
		}
		view.do(func() {
			pace.waiting = false
			pace.actedAt = time.Now()
			pace.action()
		})
	}()
}

// Follows a source while the view is started: read is run for its news, at the pace of sidecarViewPaced. For a view's
// start.
func sidecarViewFollow[S any](view *sidecarSharedView[S], pace *sidecarViewPace, watch func(changed func()) Sub, read func()) {
	following := true
	sub := watch(func() {
		view.do(func() {
			sidecarViewPaced(view, pace, func() {
				if following {
					view.asking(true, read)
				}
			})
		})
	})
	view.keep(newSub(func() {
		following = false
		sub.Close()
	}))
}

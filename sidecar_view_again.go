//go:build !ios_extension

package sdk

// sidecar_view_again.go -- a part of a screen that could not be read while the rest of it
// was: a run's texts, the card of a message that a run read, a message as it was sent. The
// screen shows what it has, and the part is asked for again by itself, more and more
// rarely, for as long as the screen is shown and until there is an answer. Without this one
// failure, as on a phone that has only just started, stands until the person pulls. Where
// the screen says itself that a read failed, with Retry, nothing of this is needed.

import (
	"context"
	"time"
)

const (
	// The pause after the first failure, doubled after each one more. A person who waits hardly sees it.
	sidecarViewAgainInterval = 250 * time.Millisecond
	// The most that it grows to.
	sidecarViewAgainIntervalMax = 10 * time.Second
)

// The asks for one part of a screen. Its zero value is ready. The view's goroutine's own.
type sidecarViewAgain struct {
	pause sidecarViewAsks
	// how many asks failed in a row
	failures int
}

// The part was answered, or is no longer shown.
func (self *sidecarViewAgain) end() {
	self.pause.drop()
	self.failures = 0
}

// The part's ask failed: runs ask after the pause, unless the view stopped meanwhile. Called on the view's goroutine, as
// ask is.
func sidecarViewAskAfterFailure[S any](view *sidecarSharedView[S], again *sidecarViewAgain, ask func()) {
	again.failures += 1
	wait := sidecarViewAgainInterval
	for i := 1; i < again.failures && wait < sidecarViewAgainIntervalMax; i += 1 {
		wait *= 2
	}
	wait = min(wait, sidecarViewAgainIntervalMax)
	sidecarViewAsk(view, &again.pause, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, sidecarViewWait(ctx, wait)
	}, func(_ struct{}, err error) {
		if err == nil {
			ask()
		}
	})
}

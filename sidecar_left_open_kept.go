//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_left_open_kept.go -- whether this device keeps folders of sessions whose work isn't saved, for Bot's
// indicator. The person may wipe the device on "Nothing left behind", so NothingLeft alone is the leave to say it, and
// what couldn't be read is told as that (owner decision 1273). The folders are SidecarKeptViewController's.

import (
	"context"
	"errors"
	"time"
)

// Whether something is kept (SidecarLeftOpenSnapshot.KeptId). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// not known yet, or there is no Bot here: say nothing of it
	SidecarLeftOpenKeptUnknown = ""
	SidecarLeftOpenKeptNone    = "none"
	// there is unsaved work here, in KeptCount folders
	SidecarLeftOpenKeptWork = "kept"
	// it can't be read, so say that and never that nothing is there
	SidecarLeftOpenKeptUnread = "unread"
)

// What is known of the kept folders. A value.
type sidecarLeftOpenKept struct {
	id    string
	count int
	// the last read failed
	failed bool
}

// What is known after a read. Work that was there is there until a read says otherwise. The first failure is not told
// yet: at a start the device may not have looked into its folders.
func (self sidecarLeftOpenKept) after(count int, err error) sidecarLeftOpenKept {
	var refused *sidecarReadError
	switch {
	case errors.As(err, &refused) && refused.state == SidecarReadUnavailable:
		return sidecarLeftOpenKept{}
	case err != nil && self.id == SidecarLeftOpenKeptWork:
		return sidecarLeftOpenKept{id: self.id, count: self.count, failed: true}
	case err != nil && self.failed:
		return sidecarLeftOpenKept{id: SidecarLeftOpenKeptUnread, failed: true}
	case err != nil:
		return sidecarLeftOpenKept{failed: true}
	case 0 < count:
		return sidecarLeftOpenKept{id: SidecarLeftOpenKeptWork, count: count}
	}
	return sidecarLeftOpenKept{id: SidecarLeftOpenKeptNone}
}

// Whether nothing is left behind: all of it was read, and none of it is there.
func (self *sidecarLeftOpenState) nothingLeft() bool {
	answer := self.answer
	return answer != nil && self.read.hidden == "" && self.read.answered && !self.read.failed && !self.read.offline &&
		answer.questionCount+answer.workCount+answer.problemCount == 0 && self.kept.id == SidecarLeftOpenKeptNone
}

// Reads them anew for a page that starts. That nothing was there when it was left isn't said again before.
func (self *SidecarLeftOpenViewController) startKept() {
	self.keptReading = false
	self.change(func(state *sidecarLeftOpenState) {
		if state.kept.id == SidecarLeftOpenKeptNone {
			state.kept = sidecarLeftOpenKept{}
		}
	})
	self.readKept()
}

// Reads whether something is kept, and again in a while as long as the page is there: nothing tells of a folder that
// came or went. News while a read is out is read after it, so that much news can't put it off.
func (self *SidecarLeftOpenViewController) readKept() {
	if self.keptReading {
		self.keptAgain = true
		return
	}
	self.keptReading, self.keptAgain = true, false
	sidecarViewAsk(self.sidecarView, &self.keptReads, self.source.keptCount, func(count int, err error) {
		self.keptReading = false
		self.change(func(state *sidecarLeftOpenState) { state.kept = state.kept.after(count, err) })
		wait := self.settings.KeptPollInterval
		switch {
		case self.keptAgain:
			wait = sidecarViewNewsInterval
		case self.current().kept.failed:
			wait = self.settings.KeptRetryInterval
		}
		if wait <= 0 {
			return
		}
		// quietly, so a page that is left open doesn't keep the keychain open
		self.sidecarView.asking(true, func() {
			sidecarViewAsk(self.sidecarView, &self.keptReads, func(ctx context.Context) (bool, error) {
				return true, sidecarViewWait(ctx, wait)
			}, func(waited bool, err error) {
				if err == nil {
					self.sidecarView.asking(true, self.readKept)
				}
			})
		})
	})
}

// The time between two reads of a page that is shown.
const (
	sidecarLeftOpenKeptPollInterval  = 15 * time.Second
	sidecarLeftOpenKeptRetryInterval = 3 * time.Second
)

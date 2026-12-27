//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_takeout_begin.go -- a readable copy that begins with the folder the person picked. The page may still be counting
// what there is, and the folder's room is read first: the copy begins once both are known and it can, and not at all where
// something stands in the way, which the page then shows. It is one press for the person, and one call for the app.

type sidecarTakeoutIntent struct {
	place  string
	logins bool
	word   string
	// what there is was counted again for it once
	counted bool
}

// Takes the folder as ChoosePlace does and begins the copy there by itself (WillBegin until then). logins is whether the
// person asked for the saved logins, and word what they typed for AsksWord. Where AsksDeviceUnlock, the app calls it right
// after the unlock, and not without. Without the logins that were asked for it doesn't begin. Without the word neither: the
// folder stays chosen, and Begin takes the word.
func (self *SidecarTakeoutViewController) ChoosePlaceAndBegin(dir string, name string, logins bool, word string) {
	self.do(func() {
		state := self.current()
		if dir == "" || state.actId != SidecarTakeoutActNone {
			return
		}
		switch state.stateId() {
		case SidecarTakeoutStateRunning, SidecarTakeoutStateWaiting, SidecarTakeoutStateStopped, SidecarTakeoutStateDone:
			// the page shows another copy
			return
		}
		if name == "" && state.host.partByteCount == 0 {
			name = dir
		}
		self.change(func(state *sidecarTakeoutState) {
			state.place, state.placeName, state.logins = dir, name, logins && state.canLogins()
			state.intent = &sidecarTakeoutIntent{place: dir, logins: logins, word: word}
		})
		self.readRoom()
	})
}

func (self *SidecarTakeoutViewController) dropIntent() {
	if self.current().intent != nil {
		self.change(func(state *sidecarTakeoutState) { state.intent = nil })
	}
}

// Begins what the person asked for with their folder, once that is known to be possible.
func (self *SidecarTakeoutViewController) goOnWithIntent() {
	state := self.current()
	intent := state.intent
	switch {
	case intent == nil || self.stopped:
		return
	case state.actId != SidecarTakeoutActNone, state.place != intent.place, state.errorId != SidecarTakeoutErrorNone:
		self.dropIntent()
		return
	case state.readingPlace || state.standing == nil || self.counting.asking():
		return
	}
	switch state.stateId() {
	case SidecarTakeoutStateCounting:
		return
	case SidecarTakeoutStateIdle:
		if intent.counted {
			self.dropIntent()
			return
		}
		counted := *intent
		counted.counted = true
		self.change(func(state *sidecarTakeoutState) { state.intent = &counted })
		self.count()
		return
	case SidecarTakeoutStateReady:
	default:
		self.dropIntent()
		return
	}
	if intent.logins && !state.logins && state.canLogins() {
		// the copy is larger with them
		self.change(func(state *sidecarTakeoutState) { state.logins = true })
		self.readRoom()
		return
	}
	self.dropIntent()
	asksWord := state.standing.AsksWord != "" || state.cannotUnlock
	if intent.logins != state.logins || asksWord && intent.word == "" {
		return
	}
	self.Begin(intent.word)
}

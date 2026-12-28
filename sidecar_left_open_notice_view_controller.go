//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_left_open_notice_view_controller.go -- the weekly digest of what is left open (DESIGN-UI T72, DESIGN-COMPUTE
// §36.15), where the person turned it on: one notice a week, at the time they chose on this device.
//
//   - It is told once. The app calls Told after the system took the notification, or after the person opened the list or
//     pressed Got it where the app shows a row of its own; until then the same notice, with the same key, is given again.
//   - A device that was off for weeks gives one notice for all of them, soon after its storage is open.
//   - It holds two counts and no title: what a notification says can be read on a locked screen.
//   - Open leads to the list (T35), which settles the notice by itself once it is looked at.

import (
	"context"

	"github.com/urnetwork/sidecar"
)

// The week's notice. Immutable.
type SidecarLeftOpenNotice struct {
	// names the notification, and Told
	Key string `json:"key"`
	// what is new since the last one, and what began to wait on the person for more than a week. One of them is above 0
	NewCount     int `json:"new_count"`
	WaitingCount int `json:"waiting_count"`
}

// What the app's notifier shows. Immutable.
type SidecarLeftOpenNoticeSnapshot struct {
	Version int64 `json:"version"`
	// nil for none
	Notice *SidecarLeftOpenNotice `json:"notice"`
}

type SidecarLeftOpenNoticeListener interface {
	LeftOpenNoticeChanged()
}

// Where the notice comes from. Each method but watch runs off the view's goroutine.
type sidecarLeftOpenNoticeSource interface {
	watch(changed func()) Sub
	// nil for none
	reminder(ctx context.Context) (*SidecarLeftOpenNotice, error)
	acknowledge(ctx context.Context, notice string) error
}

// The snapshot's state. Immutable.
type sidecarLeftOpenNoticeState struct {
	read   sidecarRead
	notice *SidecarLeftOpenNotice
}

type SidecarLeftOpenNoticeViewController struct {
	*sidecarView[sidecarLeftOpenNoticeState]
	source sidecarLeftOpenNoticeSource
	reader *sidecarReader[sidecarLeftOpenNoticeState, *SidecarLeftOpenNotice]
	// the notice that the app told, "" for none, and whether the core has that, or is being told
	told      string
	isSettled bool
	settles   sidecarViewSends
}

// Opens the weekly notice of the member signed in to api. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenLeftOpenNoticeViewController(api *Api) *SidecarLeftOpenNoticeViewController {
	return newSidecarLeftOpenNoticeViewController(self.ctx, &sidecarLeftOpenThreadsSource{threads: newSidecarLeftOpenThreads(self)},
		newSidecarViewMember(self, api), defaultSidecarViewSettings())
}

func newSidecarLeftOpenNoticeViewController(
	ownerCtx context.Context,
	source sidecarLeftOpenNoticeSource,
	member sidecarViewMember,
	viewSettings *sidecarViewSettings,
) *SidecarLeftOpenNoticeViewController {
	self := &SidecarLeftOpenNoticeViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarLeftOpenNoticeState{}, sidecarViewHooks[sidecarLeftOpenNoticeState]{
		member: member,
		left: func(state *sidecarLeftOpenNoticeState) {
			*state = sidecarLeftOpenNoticeState{read: sidecarRead{hidden: SidecarReadNotAllowed}}
		},
		start: func() {
			if self.checkMember() {
				self.keep(source.watch(func() {
					self.do(func() { self.reader.ask(false) })
				}))
			}
		},
	})
	self.reader = &sidecarReader[sidecarLeftOpenNoticeState, *SidecarLeftOpenNotice]{
		view:   self.sidecarView,
		readOf: func(state *sidecarLeftOpenNoticeState) *sidecarRead { return &state.read },
		read:   source.reminder,
		set:    self.set,
	}
	return self
}

func (self *SidecarLeftOpenNoticeViewController) AddListener(listener SidecarLeftOpenNoticeListener) Sub {
	return self.listen(listener.LeftOpenNoticeChanged)
}

func (self *SidecarLeftOpenNoticeViewController) GetSnapshot() *SidecarLeftOpenNoticeSnapshot {
	state, version, _ := self.since(0)
	return &SidecarLeftOpenNoticeSnapshot{Version: version, Notice: state.notice}
}

// Sets the notice that was read, unless the app told it.
func (self *SidecarLeftOpenNoticeViewController) set(state *sidecarLeftOpenNoticeState, notice *SidecarLeftOpenNotice) bool {
	if notice != nil && notice.Key == self.told {
		if !self.isSettled {
			// it could not be settled before
			key := notice.Key
			self.do(func() { self.settle(key) })
		}
		notice = nil
	}
	state.notice = notice
	return notice == nil
}

// The system has the notification of key, or the person opened what it is about or put it away: it is not given again.
func (self *SidecarLeftOpenNoticeViewController) Told(key string) {
	self.do(func() {
		if notice := self.current().notice; notice == nil || notice.Key != key {
			return
		}
		self.told = key
		self.change(func(state *sidecarLeftOpenNoticeState) {
			state.notice = nil
			state.read.empty = true
		})
		self.settle(key)
	})
}

func (self *SidecarLeftOpenNoticeViewController) settle(key string) {
	self.isSettled = true
	sidecarViewSend(self.sidecarView, &self.settles, func(ctx context.Context) (bool, error) {
		return true, self.source.acknowledge(ctx, key)
	}, func(_ bool, err error) {
		if err != nil && self.told == key {
			// told all the same. The next read says whether the core has it
			self.isSettled = false
		}
	})
}

// See sidecarLeftOpenNoticeSource.
func (self *sidecarLeftOpenThreadsSource) reminder(ctx context.Context) (*SidecarLeftOpenNotice, error) {
	review := self.takeTold()
	if review == nil {
		var err error
		if review, err = self.threads.review(ctx); err != nil {
			return nil, sidecarLeftOpenReadError(err)
		}
	}
	return sidecarLeftOpenNoticeOf(review), nil
}

func sidecarLeftOpenNoticeOf(review *sidecar.ThreadReview) *SidecarLeftOpenNotice {
	digest := review.Digest
	if digest == nil || digest.Id == "" || len(digest.New)+len(digest.Amber) == 0 {
		return nil
	}
	return &SidecarLeftOpenNotice{Key: digest.Id, NewCount: len(digest.New), WaitingCount: len(digest.Amber)}
}

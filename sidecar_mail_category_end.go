//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_category_end.go -- "Done with this login" on a category's screen
// (DESIGN-UI.md UI-157): unsubscribe from the site's own lists, burn the address
// and put the login in Trash for 30 days, on one sheet and after one unlock.
//
//   - The sheet says before the tap which of the three it will do. EndLogin names
//     the version of it that the person read, and does nothing for another.
//   - A step that failed says so. A failed unsubscribe doesn't stop the burn; a
//     burn that fails keeps the login, and the same button goes on from there.
//   - An act that runs goes on when the sheet closes or the screen hides.
//   - Trash shows a login's name and address alone. Put back asks for no unlock.
//   - ur.io shows no secret and has no device's lock to ask for, so there the
//     sheet's own button is the whole confirmation.

import (
	"context"
	"time"

	"github.com/urnetwork/sidecar"
)

// The unlock for the end of a login (SidecarMailUnlock.Secret), beside the ones
// that show a secret. Keep it untyped so gomobile exports it on every app
// platform.
const SidecarMailSecretEnd = "end"

// Where a step of SidecarMailLoginEnd stands. Keep these untyped so gomobile
// exports them on every app platform.
const (
	SidecarMailEndWaiting = "waiting"
	SidecarMailEndWorking = "working"
	SidecarMailEndDone    = "done"
	SidecarMailEndFailed  = "failed"
	// there is nothing to do for it, and no line of it is drawn
	SidecarMailEndSkipped = "skipped"
)

// Why the site's list wasn't left (SidecarMailLoginEnd.UnsubscribeReasonId).
// Keep these untyped so gomobile exports them on every app platform.
const (
	// the site said no
	SidecarMailEndReasonRefused = "refused"
	// it was asked and gave no answer: it may have happened
	SidecarMailEndReasonNoAnswer = "no_answer"
	// nothing left this device
	SidecarMailEndReasonOffline = "offline"
)

// The sheet that ends one login: before the tap what it will do, and from then on
// what each step came to.
type SidecarMailLoginEnd struct {
	EntryId string `json:"entry_id"`
	// rises where what the person reads here changed, for EndLogin
	Version int64 `json:"version"`
	// of what it will do
	Read *SidecarReadState `json:"read"`
	// what the login is called, "" for one with no name
	Site string `json:"site"`
	// its page, for Open; "" where it has none
	SiteUrl string `json:"site_url"`
	Address string `json:"address"`
	// the other logins that use the address, which then stays; empty for none
	KeptFor *StringList `json:"kept_for"`
	// the lists of the site's own that it leaves
	ListCount int `json:"list_count"`
	// EndLogin works: before the tap, and again after a step that failed
	CanEnd bool `json:"can_end"`
	// each a SidecarMailEnd* value, in this order
	Unsubscribe string `json:"unsubscribe"`
	Burn        string `json:"burn"`
	Delete      string `json:"delete"`
	// a SidecarMailEndReason* value, "" where the unsubscribe didn't fail
	UnsubscribeReasonId string `json:"unsubscribe_reason_id"`
	// of the whole act, none before the tap
	Task *SidecarMailTask `json:"task"`
}

// A login in Trash.
type SidecarMailTrashedLogin struct {
	// the vault entry's id
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// "" for one with none
	Name    string `json:"name"`
	Address string `json:"address"`
	// when it is deleted for good
	EndsMillis int64 `json:"ends_millis"`
	// PutBack works, while no TrashTask runs
	CanPutBack bool `json:"can_put_back"`
}

func (self *SidecarMailTrashedLogin) rowKey() string {
	return self.Key
}

func (self *SidecarMailTrashedLogin) rowVersion() *int64 {
	return &self.Version
}

type SidecarMailTrashedLoginList struct {
	exportedList[*SidecarMailTrashedLogin]
}

func NewSidecarMailTrashedLoginList() *SidecarMailTrashedLoginList {
	return &SidecarMailTrashedLoginList{
		exportedList: *newExportedList[*SidecarMailTrashedLogin](),
	}
}

// The end of a login, from the sheet's opening.
type sidecarMailLoginEndState struct {
	entryId string
	version int64
	read    sidecarRead
	// what the person is shown, nil until it is read
	review *sidecar.MailLoginEndReview
	steps  sidecar.MailLoginEndState
	task   sidecarMailTask
	// the sheet was closed while the act runs
	closed bool
}

// Opens the sheet for a login and reads what ending it will do; again to read it
// again. Only for one whose CanEnd is true.
func (self *SidecarMailCategoryViewController) ReviewEnd(entryId string) {
	entryId = idTextOf(entryId)
	self.do(func() {
		state := self.current()
		if !self.showing {
			return
		}
		if end := state.end; end != nil && end.task.running() {
			if end.entryId == entryId {
				self.changeEnd(func(end *sidecarMailLoginEndState) { end.closed = false })
			}
			return
		}
		site := state.login(entryId)
		if site == nil || !state.current() || state.busy() || state.book.categoryOf(site.address) == nil {
			return
		}
		self.closeReveal()
		if end := state.end; end == nil || end.entryId != entryId {
			self.endVersion += 1
			version := self.endVersion
			self.change(func(state *sidecarMailCategoryState) {
				state.end = &sidecarMailLoginEndState{entryId: entryId, version: version}
			})
		}
		self.readEnd()
	})
}

// Ends the login, as the person confirmed it on the sheet with this version. For
// another version it only reads the sheet again. After a failure it goes on with
// what is left.
func (self *SidecarMailCategoryViewController) EndLogin(entryId string, version int64) {
	entryId = idTextOf(entryId)
	self.do(func() {
		state := self.current()
		end := state.end
		switch {
		case end == nil || end.entryId != entryId || !self.showing || !end.canEnd(state):
		case end.version != version:
			self.readEnd()
		case state.book.secretsBlocked != "":
			// it takes an unlock, which is asked for where the login's secrets are
		case self.takeUnlock(entryId, SidecarMailSecretEnd, false):
			self.endLogin()
		default:
			unlock := *self.current().unlock
			unlock.endVersion = version
			self.setUnlock(&unlock)
		}
	})
}

// Closes the sheet. An act that runs goes on.
func (self *SidecarMailCategoryViewController) CloseEnd() {
	self.do(self.closeEnd)
}

func (self *SidecarMailCategoryViewController) closeEnd() {
	self.dropEndUnlock()
	if self.ending {
		self.changeEnd(func(end *sidecarMailLoginEndState) { end.closed = true })
		return
	}
	self.endAsks.drop()
	self.change(func(state *sidecarMailCategoryState) {
		state.end = nil
	})
}

// Takes a login out of Trash. Its address stays burned.
func (self *SidecarMailCategoryViewController) PutBack(entryId string) {
	entryId = idTextOf(entryId)
	self.do(func() {
		state := self.current()
		found := false
		for _, login := range state.trash.rows {
			found = found || login.Key == entryId
		}
		if !found || !state.current() || state.busy() {
			return
		}
		self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
			state.trashTask = task
		}, func(ctx context.Context) error {
			return self.source.putBackLogin(ctx, entryId)
		}, nil)
	})
}

// Changes the end there is, on a copy.
func (self *SidecarMailCategoryViewController) changeEnd(change func(end *sidecarMailLoginEndState)) {
	self.change(func(state *sidecarMailCategoryState) {
		if state.end != nil {
			next := *state.end
			change(&next)
			state.end = &next
		}
	})
}

// Whether the act can begin, or go on with what a failure left.
func (self *sidecarMailLoginEndState) canEnd(state *sidecarMailCategoryState) bool {
	return self.review != nil && !self.read.failed && self.task.state != SidecarMailTaskDone && self.task.state != SidecarMailTaskUnknown &&
		state.current() && !state.busy() && state.login(self.entryId) != nil
}

// Goes on with the act that the person unlocked the device for, unless the sheet
// says something else by now.
func (self *SidecarMailCategoryViewController) endUnlocked(unlock *sidecarMailUnlockState) {
	state := self.current()
	switch end := state.end; {
	case end == nil || end.entryId != unlock.entryId || end.version != unlock.endVersion:
		self.setUnlock(nil)
	case end.canEnd(state) && self.takeUnlock(unlock.entryId, SidecarMailSecretEnd, false):
		self.endLogin()
	}
}

func (self *SidecarMailCategoryViewController) dropEndUnlock() {
	if unlock := self.current().unlock; unlock != nil && unlock.secret == SidecarMailSecretEnd {
		self.setUnlock(nil)
	}
}

func (self *SidecarMailCategoryViewController) endLogin() {
	entryId := self.current().end.entryId
	review := self.current().end.review.Review
	self.endAsks.drop()
	self.ending = true
	var ended *sidecar.MailLoginEndState
	self.ask(func(state *sidecarMailCategoryState, task sidecarMailTask) {
		if state.end == nil || state.end.entryId != entryId {
			return
		}
		next := *state.end
		next.task = task
		if ended != nil {
			next.steps = *ended
		}
		if SidecarUnlockKindOf(task.errorId) == SidecarUnlockKindQuiet {
			// the person said no, and knows
			next.task = sidecarMailTask{}
		}
		state.end = &next
	}, func(ctx context.Context) error {
		var err error
		ended, err = self.source.endLogin(ctx, entryId, review)
		return err
	}, func(err error) {
		self.ending = false
		self.endAsks.drop()
		end := self.current().end
		switch {
		case end == nil:
		case err != nil:
			// what is left is the person's to see, also where the sheet was closed
			self.changeEnd(func(end *sidecarMailLoginEndState) { end.closed = false })
			self.followEnd()
		case end.closed:
			self.closeEnd()
		}
	})
	self.followEnd()
}

// Asks for what the sheet of an act doesn't say yet: how far it is, whether one
// whose answer was lost ended, or what is left after one that failed.
func (self *SidecarMailCategoryViewController) followEnd() {
	end := self.current().end
	switch {
	case end == nil || !self.showing || end.task.state == SidecarMailTaskDone:
		return
	case !end.task.running() && end.task.state != SidecarMailTaskUnknown:
		self.readEnd()
		return
	}
	entryId := end.entryId
	sidecarViewAsk(self.sidecarView, &self.endAsks, func(ctx context.Context) (*sidecar.MailLoginEndState, error) {
		if err := sidecarViewWait(ctx, self.settings.EndPollInterval); err != nil {
			return nil, err
		}
		return self.source.loginEndState(ctx, entryId)
	}, func(steps *sidecar.MailLoginEndState, err error) {
		end := self.current().end
		switch {
		case end == nil || end.entryId != entryId:
		case self.ending && (err != nil || !steps.Running):
			// not begun yet, or its answer is on the way
			self.followEnd()
		case err != nil:
			self.readEnd()
		case steps.Running:
			self.changeEnd(func(end *sidecarMailLoginEndState) {
				end.steps = *steps
				end.task = sidecarMailTask{state: SidecarMailTaskRunning}
			})
			self.followEnd()
		case steps.Delete == sidecar.MailLoginEndDone:
			self.changeEnd(func(end *sidecarMailLoginEndState) {
				end.steps = *steps
				end.task = sidecarMailTask{state: SidecarMailTaskDone}
			})
			self.desk.readBook()
		default:
			self.desk.readBook()
			self.readEnd()
		}
	})
}

// Reads what the act will do, or what is left of it.
func (self *SidecarMailCategoryViewController) readEnd() {
	end := self.current().end
	if end == nil {
		return
	}
	entryId := end.entryId
	sidecarViewAsk(self.sidecarView, &self.endAsks, func(ctx context.Context) (*sidecar.MailLoginEndReview, error) {
		return self.source.reviewLoginEnd(ctx, entryId)
	}, func(review *sidecar.MailLoginEndReview, err error) {
		end := self.current().end
		if end == nil || end.entryId != entryId {
			return
		}
		if err != nil {
			self.changeEnd(func(end *sidecarMailLoginEndState) {
				end.read.fail(err, time.Time{})
				if end.task.running() {
					// another app's act, of which nothing is known now
					end.task = sidecarMailTask{state: SidecarMailTaskUnknown, errorId: sidecarMailErrorIdOf(err)}
				}
			})
			return
		}
		version := end.version
		if end.review == nil || end.review.Review != review.Review || end.steps != review.State {
			self.endVersion += 1
			version = self.endVersion
		}
		self.changeEnd(func(end *sidecarMailLoginEndState) {
			end.read.answer(false)
			end.version = version
			end.review = review
			end.steps = review.State
			switch {
			case review.State.Running:
				end.task = sidecarMailTask{state: SidecarMailTaskRunning}
			case end.task.running(), end.task.state == SidecarMailTaskUnknown:
				// it ended before its last step, or never began
				end.task = sidecarMailTask{state: SidecarMailTaskRefused, errorId: sidecarMailCodeUnavailable}
			}
		})
		if unlock := self.current().unlock; unlock != nil && unlock.endVersion != version {
			self.dropEndUnlock()
		}
		if review.State.Running {
			self.followEnd()
		}
	})
}

// Holds the sheet against a new book: the login may be another by now, or gone.
func (self *SidecarMailCategoryViewController) checkEnd() {
	end := self.current().end
	switch {
	case end == nil || end.task.running() || end.task.state == SidecarMailTaskDone || end.task.state == SidecarMailTaskUnknown:
	case self.login(end.entryId) == nil:
		self.closeEnd()
	default:
		self.readEnd()
	}
}

func (self *sidecarMailCategoryState) endOf() *SidecarMailLoginEnd {
	end := self.end
	if end == nil || end.closed {
		return nil
	}
	snapshot := &SidecarMailLoginEnd{
		EntryId: end.entryId, Version: end.version, Read: end.read.snapshot(), KeptFor: NewStringList(), CanEnd: end.canEnd(self),
		Unsubscribe: end.steps.Unsubscribe, Burn: end.steps.Burn, Delete: end.steps.Delete, UnsubscribeReasonId: end.steps.UnsubscribeReason,
		Task: end.task.snapshot(),
	}
	if review := end.review; review != nil {
		snapshot.Site = sidecarMailLine(review.Site)
		snapshot.SiteUrl = sidecarMailLine(review.SiteUrl)
		snapshot.Address = review.Address
		snapshot.ListCount = review.ListCount
		for _, name := range review.KeptFor {
			snapshot.KeptFor.Add(sidecarMailLine(name))
		}
	}
	return snapshot
}

// The logins in Trash that belong on this page.
func (self *sidecarMailCategoryState) trashRows() []*SidecarMailTrashedLogin {
	rows := []*SidecarMailTrashedLogin{}
	if self.book == nil || self.label == "" || !self.vaultOpen() {
		return rows
	}
	category := self.book.category(self.label)
	for _, login := range self.book.trash {
		if sidecarMailLoginsKeyed(self.label) {
			if self.label != sidecarMailLoginsKey && self.label != sidecarMailLoginKey+login.entryId {
				continue
			}
		} else if category == nil || self.book.categoryOf(login.address) != category {
			continue
		}
		rows = append(rows, &SidecarMailTrashedLogin{
			Key: login.entryId, Name: sidecarMailLine(login.name), Address: login.address, EndsMillis: login.endsMillis, CanPutBack: true,
		})
	}
	return rows
}

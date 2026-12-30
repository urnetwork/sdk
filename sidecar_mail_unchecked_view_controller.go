//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mail_unchecked_view_controller.go -- what removed devices had deleted of the
// person's logins and mail, where no device can tell whether the person meant it
// (DESIGN-UI.md D-UI-102, D-UI-73). Nothing of it is gone: the person is asked once, on
// one row for each removed device, with two answers and none chosen ahead.
//
//   - Delete deletes all of the row for good. The app has the person confirm it, and
//     where the app holds the vault also unlock the device: UnlockNumber asks for that,
//     and Unlocked goes on. On a desktop ur asks for the computer's unlock itself.
//   - Keep deletes nothing, and the row isn't asked about on this device again.
//
// Both name what the person was shown. A row that came to more or less since does
// nothing, and is shown again. Only the person's own press calls either.
//
// It is opened from Other devices, from Logins and from Mail. ur.io's page shows the
// rows and keeps them, and the key origin's own sheet deletes
// (sidecar_removed_deletions_sheet_js.go).

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarRemovedDeletionsViewListener interface {
	RemovedDeletionsViewChanged()
}

// What is being answered (SidecarRemovedDeletionsSnapshot.ActId).
const (
	SidecarRemovedDeletionsActNone   = ""
	SidecarRemovedDeletionsActDelete = "delete"
	SidecarRemovedDeletionsActKeep   = "keep"
)

// How the last answer went (SidecarRemovedDeletionsSnapshot.NoticeId).
const (
	SidecarRemovedDeletionsNoticeNone = ""
	// all of it is gone: LoginCount and MessageCount
	SidecarRemovedDeletionsNoticeDeleted = "deleted"
	// a part of it is gone. LoginLeftCount and MessageLeftCount are still there, and
	// asked about again
	SidecarRemovedDeletionsNoticeDeletedPart = "deleted_part"
	SidecarRemovedDeletionsNoticeKept        = "kept"
	// it is not what the person was shown any more, and nothing was done: review it
	// again
	SidecarRemovedDeletionsNoticeChanged = "changed"
	// nothing was done, and NoticeErrorId says why. SidecarUnlockKindOf says whether
	// that is worth a word
	SidecarRemovedDeletionsNoticeRefused = "refused"
	// it may have been done: what is shown once read again says
	SidecarRemovedDeletionsNoticeCheck = "check"
)

// What one removed device had deleted, all of it still there. Immutable.
type SidecarRemovedDeletion struct {
	// the device's id
	Key string `json:"key"`
	// "" where it had none. ShortId is what ur's own prompt says then
	DeviceName string `json:"device_name"`
	ShortId    string `json:"short_id"`

	LoginCount   int64 `json:"login_count"`
	MessageCount int64 `json:"message_count"`
	// what the first of the logins are called, and how many more there are: those
	// past the first 20, and those without a name
	LoginNames     *StringList `json:"login_names"`
	LoginMoreCount int64       `json:"login_more_count"`

	// Delete and Keep name it
	Review string `json:"review"`
}

type SidecarRemovedDeletionList struct {
	exportedList[*SidecarRemovedDeletion]
}

func NewSidecarRemovedDeletionList() *SidecarRemovedDeletionList {
	return &SidecarRemovedDeletionList{
		exportedList: *newExportedList[*SidecarRemovedDeletion](),
	}
}

// The screen as it is now.
type SidecarRemovedDeletionsSnapshot struct {
	Version int64 `json:"version"`
	// unavailable where this device has no mail. Without an answer it is not known,
	// and not empty
	Read *SidecarReadState           `json:"read"`
	Rows *SidecarRemovedDeletionList `json:"rows"`

	// a SidecarRemovedDeletionsAct* value, and of which row
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`
	// the app has the person unlock the device now, and tells Unlocked with this
	// number; 0 for none
	UnlockNumber int64 `json:"unlock_number"`

	// a SidecarRemovedDeletionsNotice* value, with the device it is of
	NoticeId         string `json:"notice_id"`
	NoticeName       string `json:"notice_name"`
	NoticeErrorId    string `json:"notice_error_id"`
	LoginCount       int64  `json:"login_count"`
	MessageCount     int64  `json:"message_count"`
	LoginLeftCount   int64  `json:"login_left_count"`
	MessageLeftCount int64  `json:"message_left_count"`
}

// Where the controller reads and answers. Safe for concurrent use.
type sidecarRemovedDeletionsSource interface {
	// Tells book of each change of the logins, inbox of each of the mail.
	listen(book func(), inbox func()) Sub
	// Whether what holds the vault asks the person to unlock it. Else the app does.
	unlocksItself() bool
	readUnchecked(ctx context.Context) ([]*sidecar.MailUncheckedReview, error)
	// A delete may take as long as the person does to unlock it.
	answerUnchecked(ctx context.Context, sidecarId string, answer sidecar.MailUncheckedAnswer, review string) (*sidecar.MailUncheckedAnswered, error)
}

// A delete that waits for the device's unlock.
type sidecarRemovedDeletionsUnlock struct {
	number int64
	key    string
	review string
}

type sidecarRemovedDeletionsNotice struct {
	id       string
	name     string
	errorId  string
	answered sidecar.MailUncheckedAnswered
}

type sidecarRemovedDeletionsState struct {
	read   sidecarRead
	rows   []*SidecarRemovedDeletion
	actId  string
	actKey string
	unlock *sidecarRemovedDeletionsUnlock
	notice sidecarRemovedDeletionsNotice
}

type SidecarRemovedDeletionsViewController struct {
	*sidecarView[sidecarRemovedDeletionsState]
	source sidecarRemovedDeletionsSource

	// the goroutine's own
	rows         *sidecarReader[sidecarRemovedDeletionsState, []*sidecar.MailUncheckedReview]
	acts         sidecarViewSends
	unlockNumber int64
}

func newSidecarRemovedDeletionsViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarRemovedDeletionsSource,
	settings *sidecarViewSettings,
) *SidecarRemovedDeletionsViewController {
	self := &SidecarRemovedDeletionsViewController{source: source}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarRemovedDeletionsState{}, sidecarViewHooks[sidecarRemovedDeletionsState]{
		member: member,
		left: func(state *sidecarRemovedDeletionsState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			again := func() { self.do(func() { self.rows.ask(false) }) }
			self.keep(self.source.listen(again, again))
			self.rows.ask(false)
		},
		// a delete that waits for the device's unlock stays: the unlock's own screen can
		// stop this one
		forget: func(state *sidecarRemovedDeletionsState) {
			if state.read.hidden != "" {
				state.rows = nil
			}
		},
	})
	self.rows = &sidecarReader[sidecarRemovedDeletionsState, []*sidecar.MailUncheckedReview]{
		view:   self.sidecarView,
		readOf: func(state *sidecarRemovedDeletionsState) *sidecarRead { return &state.read },
		read:   source.readUnchecked,
		set: func(state *sidecarRemovedDeletionsState, reviews []*sidecar.MailUncheckedReview) bool {
			rows := sidecarRemovedDeletionsOf(reviews)
			if !slices.EqualFunc(rows, state.rows, func(a *SidecarRemovedDeletion, b *SidecarRemovedDeletion) bool {
				return a.Key == b.Key && a.Review == b.Review && a.DeviceName == b.DeviceName && slices.Equal(a.LoginNames.getAll(), b.LoginNames.getAll())
			}) {
				state.rows = rows
			}
			return len(rows) == 0
		},
	}
	return self
}

// The core's reviews as rows, in its order. One that names nothing to answer, or no
// device, is left out.
func sidecarRemovedDeletionsOf(reviews []*sidecar.MailUncheckedReview) []*SidecarRemovedDeletion {
	rows := []*SidecarRemovedDeletion{}
	for _, review := range reviews {
		if review == nil || review.SidecarId == (sidecar.Id{}) || review.Review == "" || review.LoginCount <= 0 && review.MessageCount <= 0 {
			continue
		}
		key := review.SidecarId.String()
		row := &SidecarRemovedDeletion{
			Key: key, DeviceName: sidecarShownName(review.Device), ShortId: key[:8],
			LoginCount: int64(review.LoginCount), MessageCount: int64(review.MessageCount), LoginNames: NewStringList(), Review: review.Review,
		}
		for _, name := range review.LoginNames {
			if name := sidecarShownName(name); name != "" {
				row.LoginNames.Add(name)
			}
		}
		// as the core counts them, and each name that shows as nothing
		row.LoginMoreCount = max(0, row.LoginCount-int64(row.LoginNames.Len()))
		rows = append(rows, row)
	}
	return rows
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarRemovedDeletionsViewController) AddListener(listener SidecarRemovedDeletionsViewListener) Sub {
	return self.listen(listener.RemovedDeletionsViewChanged)
}

// Reads the rows again: the person's Retry or pull.
func (self *SidecarRemovedDeletionsViewController) Refresh() {
	self.do(func() { self.rows.ask(true) })
}

// The row of key as the person was shown it, nil where it isn't that any more or
// something is being answered.
func (self *SidecarRemovedDeletionsViewController) rowOf(key string, review string) *SidecarRemovedDeletion {
	state := self.current()
	i := slices.IndexFunc(state.rows, func(row *SidecarRemovedDeletion) bool { return row.Key == key })
	switch {
	case state.read.hidden != "" || state.actId != "" || i < 0 || review == "":
		return nil
	case state.rows[i].Review != review:
		self.change(func(state *sidecarRemovedDeletionsState) {
			state.unlock = nil
			state.notice = sidecarRemovedDeletionsNotice{id: SidecarRemovedDeletionsNoticeChanged, name: state.rows[i].DeviceName}
		})
		return nil
	}
	return state.rows[i]
}

// Deletes for good all that the row of key names, as review showed it. The app confirms
// it first.
func (self *SidecarRemovedDeletionsViewController) Delete(key string, review string) {
	self.do(func() {
		row := self.rowOf(key, review)
		if row == nil {
			return
		}
		if self.source.unlocksItself() {
			self.answer(row, SidecarRemovedDeletionsActDelete)
			return
		}
		self.unlockNumber += 1
		number := self.unlockNumber
		self.change(func(state *sidecarRemovedDeletionsState) {
			state.notice = sidecarRemovedDeletionsNotice{}
			state.unlock = &sidecarRemovedDeletionsUnlock{number: number, key: key, review: review}
		})
	})
}

// The person unlocked the device for UnlockNumber, or did not: then nothing is done.
func (self *SidecarRemovedDeletionsViewController) Unlocked(number int64, ok bool) {
	self.do(func() {
		unlock := self.current().unlock
		if unlock == nil || unlock.number != number {
			return
		}
		self.change(func(state *sidecarRemovedDeletionsState) { state.unlock = nil })
		if !ok {
			return
		}
		if row := self.rowOf(unlock.key, unlock.review); row != nil {
			self.answer(row, SidecarRemovedDeletionsActDelete)
		}
	})
}

// Keeps all that the row of key names, as review showed it, and doesn't ask about it on
// this device again.
func (self *SidecarRemovedDeletionsViewController) Keep(key string, review string) {
	self.do(func() {
		if row := self.rowOf(key, review); row != nil {
			self.answer(row, SidecarRemovedDeletionsActKeep)
		}
	})
}

func (self *SidecarRemovedDeletionsViewController) answer(row *SidecarRemovedDeletion, actId string) {
	self.change(func(state *sidecarRemovedDeletionsState) {
		state.unlock = nil
		state.notice = sidecarRemovedDeletionsNotice{}
		state.actId, state.actKey = actId, row.Key
	})
	answer := sidecar.MailUncheckedKeep
	if actId == SidecarRemovedDeletionsActDelete {
		answer = sidecar.MailUncheckedDelete
	}
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecar.MailUncheckedAnswered, error) {
		return self.source.answerUnchecked(ctx, row.Key, answer, row.Review)
	}, func(answered *sidecar.MailUncheckedAnswered, err error) {
		notice := sidecarRemovedDeletionsNotice{name: row.DeviceName}
		var refusal *sidecarMailRefusal
		switch {
		case errors.As(err, &refusal) && !refusal.unknown:
			notice.id, notice.errorId = SidecarRemovedDeletionsNoticeRefused, sidecarMailErrorIdOf(err)
			if notice.errorId == SidecarUnlockChanged {
				notice.id, notice.errorId = SidecarRemovedDeletionsNoticeChanged, ""
			}
		case err != nil:
			notice.id = SidecarRemovedDeletionsNoticeCheck
		case actId == SidecarRemovedDeletionsActKeep:
			notice.id = SidecarRemovedDeletionsNoticeKept
		default:
			notice.id, notice.answered = SidecarRemovedDeletionsNoticeDeleted, *answered
			if 0 < answered.LoginLeftCount || 0 < answered.MessageLeftCount {
				notice.id = SidecarRemovedDeletionsNoticeDeletedPart
			}
		}
		self.change(func(state *sidecarRemovedDeletionsState) {
			state.actId, state.actKey = "", ""
			state.notice = notice
			if err == nil && notice.id != SidecarRemovedDeletionsNoticeDeletedPart {
				state.rows = slices.DeleteFunc(slices.Clone(state.rows), func(other *SidecarRemovedDeletion) bool {
					return other.Key == row.Key && other.Review == row.Review
				})
			}
		})
		self.rows.ask(false)
	})
}

// The notice was seen.
func (self *SidecarRemovedDeletionsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarRemovedDeletionsState) { state.notice = sidecarRemovedDeletionsNotice{} })
	})
}

// The screen now.
func (self *SidecarRemovedDeletionsViewController) GetSnapshot() *SidecarRemovedDeletionsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarRemovedDeletionsSnapshot{
		Version: version, Read: state.read.snapshot(), Rows: NewSidecarRemovedDeletionList(), ActId: state.actId, ActKey: state.actKey,
		NoticeId: state.notice.id, NoticeName: state.notice.name, NoticeErrorId: state.notice.errorId,
		LoginCount: int64(state.notice.answered.LoginCount), MessageCount: int64(state.notice.answered.MessageCount),
		LoginLeftCount: int64(state.notice.answered.LoginLeftCount), MessageLeftCount: int64(state.notice.answered.MessageLeftCount),
	}
	snapshot.Rows.addAll(state.rows...)
	if state.unlock != nil {
		snapshot.UnlockNumber = state.unlock.number
	}
	return snapshot
}

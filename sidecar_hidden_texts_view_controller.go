//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_hidden_texts_view_controller.go -- the texts of the person's conversations that a removed device erased, where
// no device can tell whether the person meant it (DESIGN-UI.md D-UI-102). They are hidden and not deleted: the person
// is asked on one row for each removed device, with two answers and none chosen ahead.
//
//   - KeepErased deletes them for good, as any erasing of the record does. The app has the person confirm it.
//   - ShowAgain brings them back, on every device of the person.
//
// Both name what the person was shown. A row that came to more or less since does nothing, and is shown again. Only the
// person's own press calls either. ShowAgain takes a device that may approve for the person (CanShow): ur.io's page is
// none, so it shows the rows and says where to go.
//
// It is opened from Other devices with every hidden text, and from a message of a conversation (a row of the thread
// whose gone is hidden) with the EntryIds of that message alone.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarHiddenTextsViewListener interface {
	HiddenTextsViewChanged()
}

// What is being done (SidecarHiddenTextsSnapshot.ActId).
const (
	SidecarHiddenTextsActNone  = ""
	SidecarHiddenTextsActErase = "erase"
	SidecarHiddenTextsActShow  = "show"
)

// How the last answer went (SidecarHiddenTextsSnapshot.NoticeId).
const (
	SidecarHiddenTextsNoticeNone = ""
	// they are gone for good
	SidecarHiddenTextsNoticeErased = "erased"
	// they are back
	SidecarHiddenTextsNoticeShown = "shown"
	// the answer is kept and not sent yet: they come back once it is
	SidecarHiddenTextsNoticeShownLater = "shown_later"
	// it is not what the person was shown any more, and nothing was done: review it again
	SidecarHiddenTextsNoticeChanged = "changed"
	// nothing was done, and NoticeErrorId says why
	SidecarHiddenTextsNoticeRefused = "refused"
	// it may have been done, or a part of it: what is shown once read again says
	SidecarHiddenTextsNoticeCheck = "check"
)

// Why an answer was refused (SidecarHiddenTextsSnapshot.NoticeErrorId), or the id of a vault or a storage that can't be
// used now.
const (
	// this device may not erase in the record
	SidecarHiddenTextsErrorNotAdmin = SidecarRecordEraseErrorNotAdmin
	// the daemon took no yes from this app
	SidecarHiddenTextsErrorNotConfirmed = SidecarRecordEraseErrorNotConfirmed
	// this device can't show them again: it doesn't approve for the person
	SidecarHiddenTextsErrorDevice = "device"
	SidecarHiddenTextsErrorFailed = SidecarRecordEraseErrorFailed
)

// What one removed device's erasing hides. Immutable.
type SidecarHiddenTextsRow struct {
	// the device's id
	Key string `json:"key"`
	// "" where it had none, or none can be read. ShortId is the start of its id
	DeviceName string `json:"device_name"`
	ShortId    string `json:"short_id"`
	// how many conversations its texts are of, 0 where it is none's, and of how many entries of the record: a message
	// can be more than one
	ConversationCount int `json:"conversation_count"`
	EntryCount        int `json:"entry_count"`
	// KeepErased and ShowAgain name it
	Review string `json:"review"`
}

type SidecarHiddenTextsRowList struct {
	exportedList[*SidecarHiddenTextsRow]
}

func NewSidecarHiddenTextsRowList() *SidecarHiddenTextsRowList {
	return &SidecarHiddenTextsRowList{
		exportedList: *newExportedList[*SidecarHiddenTextsRow](),
	}
}

// The screen as it is now.
type SidecarHiddenTextsSnapshot struct {
	Version int64 `json:"version"`
	// without an answer it is not known, and not empty
	Read *SidecarReadState          `json:"read"`
	Rows *SidecarHiddenTextsRowList `json:"rows"`
	// this device may bring them back. Else "Show them again" is not offered, and the page says that another device can
	CanShow bool `json:"can_show"`
	// it was opened for one message's EntryIds
	OneMessage bool `json:"one_message"`

	// a SidecarHiddenTextsAct* value, and of which row
	ActId  string `json:"act_id"`
	ActKey string `json:"act_key"`

	// a SidecarHiddenTextsNotice* value, with the device it is of
	NoticeId         string `json:"notice_id"`
	NoticeName       string `json:"notice_name"`
	NoticeErrorId    string `json:"notice_error_id"`
	NoticeEntryCount int    `json:"notice_entry_count"`
}

// Where the controller reads and answers. Safe for concurrent use.
type sidecarHiddenTextsSource interface {
	sidecarViewMember
	// What is hidden in the member's record, of entryIds alone unless empty, with the devices' names by id.
	hidden(ctx context.Context, entryIds []sidecar.Id) (*sidecarHiddenTexts, error)
	// The person's own answer, for the entries of logId that review is of.
	showAgain(ctx context.Context, logId sidecar.Id, device *sidecar.RecordHiddenDevice) (*sidecar.RecordShownAgain, error)
	// The person's own answer: exactly the entries that spec names, for good.
	erase(ctx context.Context, spec *sidecar.SessionPruneSpec) (*sidecar.SessionPruned, error)
}

type sidecarHiddenTexts struct {
	list        *sidecar.RecordHiddenList
	deviceNames map[string]string
}

type sidecarHiddenTextsNotice struct {
	id         string
	name       string
	errorId    string
	entryCount int
}

type sidecarHiddenTextsState struct {
	read    sidecarRead
	logId   sidecar.Id
	devices []*sidecar.RecordHiddenDevice
	rows    []*SidecarHiddenTextsRow
	canShow bool
	actId   string
	actKey  string
	notice  sidecarHiddenTextsNotice
}

type SidecarHiddenTextsViewController struct {
	*sidecarView[sidecarHiddenTextsState]
	source   sidecarHiddenTextsSource
	entryIds []sidecar.Id
	// the other controllers of its Sidecar, nil for none
	recordNews *sidecarRecordNews

	// the goroutine's own
	rows *sidecarReader[sidecarHiddenTextsState, *sidecarHiddenTexts]
	acts sidecarViewSends
}

// Opens what removed devices erased of the conversations of the member signed in to api: of one hidden message, by its
// SidecarThreadRow's EntryIds, or all of it for "". Close it with the screen.
func (self *Sidecar) OpenHiddenTextsViewController(api *Api, entryIds string) *SidecarHiddenTextsViewController {
	view := newSidecarHiddenTextsViewController(self.ctx, newSidecarHiddenTextsSource(self, api), entryIds, defaultSidecarViewSettings())
	view.recordNews = &self.recordNews
	return view
}

func newSidecarHiddenTextsViewController(
	ownerCtx context.Context,
	source sidecarHiddenTextsSource,
	entryIds string,
	settings *sidecarViewSettings,
) *SidecarHiddenTextsViewController {
	self := &SidecarHiddenTextsViewController{source: source}
	if entryIds != "" {
		for _, text := range strings.Split(entryIds, ",") {
			entryId, err := sidecar.ParseId(text)
			if err != nil {
				// no entry has the zero id, so nothing of it is hidden, and never everything is asked about in its place
				entryId = sidecar.Id{}
			}
			self.entryIds = append(self.entryIds, entryId)
		}
	}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarHiddenTextsState{}, sidecarViewHooks[sidecarHiddenTextsState]{
		member: source,
		left: func(state *sidecarHiddenTextsState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			self.keep(self.recordNews.listen(self, func() { self.do(func() { self.rows.ask(false) }) }))
			self.rows.ask(false)
		},
		forget: func(state *sidecarHiddenTextsState) {
			if state.read.hidden != "" {
				state.devices, state.rows, state.canShow = nil, nil, false
			}
		},
	})
	self.rows = &sidecarReader[sidecarHiddenTextsState, *sidecarHiddenTexts]{
		view:   self.sidecarView,
		readOf: func(state *sidecarHiddenTextsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarHiddenTexts, error) {
			return self.source.hidden(ctx, self.entryIds)
		},
		set: func(state *sidecarHiddenTextsState, texts *sidecarHiddenTexts) bool {
			state.logId, state.devices, state.canShow = texts.list.LogId, texts.list.Devices, texts.list.CanShow
			state.rows = sidecarHiddenTextsRowsOf(texts)
			return len(state.rows) == 0
		},
	}
	return self
}

func sidecarHiddenTextsRowsOf(texts *sidecarHiddenTexts) []*SidecarHiddenTextsRow {
	rows := []*SidecarHiddenTextsRow{}
	for _, device := range texts.list.Devices {
		key := device.EraserSidecarId.String()
		rows = append(rows, &SidecarHiddenTextsRow{
			Key: key, DeviceName: sidecarShownName(texts.deviceNames[key]), ShortId: key[:8],
			ConversationCount: device.RunCount, EntryCount: len(device.EntryIds), Review: device.Review,
		})
	}
	return rows
}

// Calls listener once for the changes of the snapshot that come together, until the answer closes.
func (self *SidecarHiddenTextsViewController) AddListener(listener SidecarHiddenTextsViewListener) Sub {
	return self.listen(listener.HiddenTextsViewChanged)
}

// Reads the rows again: the person's Retry or pull.
func (self *SidecarHiddenTextsViewController) Refresh() {
	self.do(func() { self.rows.ask(true) })
}

// The row of key and the entries behind it as the person was shown them, nil where it isn't that any more or something
// is being answered.
func (self *SidecarHiddenTextsViewController) rowOf(key string, review string) (*SidecarHiddenTextsRow, *sidecar.RecordHiddenDevice) {
	state := self.current()
	i := slices.IndexFunc(state.rows, func(row *SidecarHiddenTextsRow) bool { return row.Key == key })
	switch {
	case state.read.hidden != "" || state.actId != "" || i < 0 || review == "":
		return nil, nil
	case state.rows[i].Review != review:
		self.change(func(state *sidecarHiddenTextsState) {
			state.notice = sidecarHiddenTextsNotice{id: SidecarHiddenTextsNoticeChanged, name: state.rows[i].DeviceName}
		})
		return nil, nil
	}
	return state.rows[i], state.devices[i]
}

// Deletes for good the texts that the row of key counts, as review showed it: "Keep them erased". The app confirms it
// first.
func (self *SidecarHiddenTextsViewController) KeepErased(key string, review string) {
	self.do(func() {
		row, device := self.rowOf(key, review)
		if row == nil {
			return
		}
		logId := self.current().logId
		self.answer(row, SidecarHiddenTextsActErase, func(ctx context.Context) (string, error) {
			_, err := self.source.erase(ctx, &sidecar.SessionPruneSpec{LogId: &logId, EntryIds: device.EntryIds})
			return SidecarHiddenTextsNoticeErased, err
		})
	})
}

// Brings the texts back that the row of key counts, as review showed it: "Show them again".
func (self *SidecarHiddenTextsViewController) ShowAgain(key string, review string) {
	self.do(func() {
		row, device := self.rowOf(key, review)
		if row == nil || !self.current().canShow {
			return
		}
		logId := self.current().logId
		self.answer(row, SidecarHiddenTextsActShow, func(ctx context.Context) (string, error) {
			shown, err := self.source.showAgain(ctx, logId, device)
			if err == nil && shown.Waiting {
				return SidecarHiddenTextsNoticeShownLater, nil
			}
			return SidecarHiddenTextsNoticeShown, err
		})
	})
}

// Runs act for row and says how it went; act answers the notice of a success.
func (self *SidecarHiddenTextsViewController) answer(row *SidecarHiddenTextsRow, actId string, act func(ctx context.Context) (string, error)) {
	self.change(func(state *sidecarHiddenTextsState) {
		state.notice = sidecarHiddenTextsNotice{}
		state.actId, state.actKey = actId, row.Key
	})
	sidecarViewSend(self.sidecarView, &self.acts, act, func(noticeId string, err error) {
		notice := sidecarHiddenTextsNotice{id: noticeId, name: row.DeviceName, entryCount: row.EntryCount}
		if err != nil {
			notice.id, notice.errorId = sidecarHiddenTextsNoticeOf(err)
		}
		self.change(func(state *sidecarHiddenTextsState) {
			state.actId, state.actKey, state.notice = "", "", notice
			if err == nil && notice.id != SidecarHiddenTextsNoticeShownLater {
				i := slices.IndexFunc(state.rows, func(other *SidecarHiddenTextsRow) bool { return other.Key == row.Key && other.Review == row.Review })
				if 0 <= i {
					state.rows, state.devices = slices.Delete(slices.Clone(state.rows), i, i+1), slices.Delete(slices.Clone(state.devices), i, i+1)
				}
			}
		})
		self.rows.ask(false)
		if err == nil || notice.id == SidecarHiddenTextsNoticeCheck {
			// an open thread and the lists read themselves again
			self.recordNews.tell(self)
		}
	})
}

// The notice of a failed act and its error's id. What isn't known as a refusal may have been done.
func sidecarHiddenTextsNoticeOf(err error) (string, string) {
	if waiting := sidecarVaultWaiting(err); waiting != "" {
		return SidecarHiddenTextsNoticeRefused, waiting
	}
	switch {
	case errors.Is(err, sidecar.ErrRecordShowAgainChanged), errors.Is(err, sidecar.ErrRecordShowAgainNothing):
		return SidecarHiddenTextsNoticeChanged, ""
	case errors.Is(err, sidecar.ErrRecordShowAgainDevice):
		return SidecarHiddenTextsNoticeRefused, SidecarHiddenTextsErrorDevice
	case errors.Is(err, sidecar.ErrRecordShowAgainUnconfirmed), errors.Is(err, sidecar.ErrRecordEraseUnconfirmed):
		return SidecarHiddenTextsNoticeRefused, SidecarHiddenTextsErrorNotConfirmed
	case errors.Is(err, sidecar.ErrRecordEraseNotAdmin):
		return SidecarHiddenTextsNoticeRefused, SidecarHiddenTextsErrorNotAdmin
	}
	return SidecarHiddenTextsNoticeCheck, ""
}

// The notice was seen.
func (self *SidecarHiddenTextsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarHiddenTextsState) { state.notice = sidecarHiddenTextsNotice{} })
	})
}

// The screen now.
func (self *SidecarHiddenTextsViewController) GetSnapshot() *SidecarHiddenTextsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarHiddenTextsSnapshot{
		Version: version, Read: state.read.snapshot(), Rows: NewSidecarHiddenTextsRowList(), CanShow: state.canShow, OneMessage: 0 < len(self.entryIds),
		ActId: state.actId, ActKey: state.actKey,
		NoticeId: state.notice.id, NoticeName: state.notice.name, NoticeErrorId: state.notice.errorId, NoticeEntryCount: state.notice.entryCount,
	}
	snapshot.Rows.addAll(state.rows...)
	return snapshot
}

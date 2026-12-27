//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_auto_approvals_view_controller.go -- Settings > Automatic approvals:
// whether this device's check may approve for the person, and what it approved.
//
// The mode changes only over the exact proposal the core prepared, which holds
// what it changes from. Asking every time narrows what the check may do, so
// SetMode saves it at once, also where it is what is shown while Automatic is
// kept and only its disclosure is missing: the person's word holds from then on,
// whatever is acknowledged later. Automatic waits for the person: its disclosure is
// shown whole, and Save names the version that was shown. A save whose answer
// was lost is not made again: the mode is read again, and until it answers
// nothing is said of it.

import (
	"cmp"
	"context"
	"errors"
	"time"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarAutoApprovalsViewListener interface {
	AutoApprovalsViewChanged()
}

// The modes (SidecarAutoApprovalsSnapshot.ModeId).
const (
	SidecarAutoApprovalAsk  = "ask"
	SidecarAutoApprovalAuto = "auto"
)

// Why the last change did not go as asked (SidecarAutoApprovalsSnapshot.NoticeId).
const (
	SidecarAutoApprovalsNoticeNone = ""
	// the mode or its disclosure changed since: review it again
	SidecarAutoApprovalsNoticeChanged = "changed"
	// it may have been saved: what is shown once read again says
	SidecarAutoApprovalsNoticeCheck = "check"
)

// The mode as it acts: automatic only with its disclosure acknowledged.
func sidecarAutoApprovalModeOf(preference string, acknowledged bool) string {
	if !acknowledged {
		return SidecarAutoApprovalAsk
	}
	return preference
}

// The change to Automatic that waits for the person.
type SidecarAutoApprovalReview struct {
	// Save names it
	Version    int64                  `json:"version"`
	Disclosure *SidecarDisclosureText `json:"disclosure"`
	// the disclosure is acknowledged at the version shown; without it the change
	// waits for the person to acknowledge it in Disclosures
	CanSave bool `json:"can_save"`
}

// One request the check decided: what it approved, or left to the person. Immutable.
type SidecarAutoApprovalRow struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarAutoApprovalApproved or Asked value
	OutcomeId string `json:"outcome_id"`
	// a SidecarAutoApprovalKind* value, and where the request went, "" where the record doesn't say
	KindId    string `json:"kind_id"`
	PlaceText string `json:"place_text"`
	// why it asked: SidecarApprovalNoteCheck* values, as the request's own card says them
	Reasons *SidecarApprovalNoteList `json:"reasons"`
	// the person can say that this one should have been asked
	CanMark bool `json:"can_mark"`
	// when they did, 0 for not
	MarkedAtMillis int64 `json:"marked_at_millis"`
	// the act, as record.proto names it, "" where the record holds no request
	ActionId string `json:"action_id"`
	AtMillis int64  `json:"at_millis"`
	// the device whose check decided
	DeviceId   string `json:"device_id"`
	DeviceName string `json:"device_name"`
	// "" for none
	RunId     string `json:"run_id"`
	ModelText string `json:"model_text"`
	// the check's score, and the score it asks at, in hundredths of a percent
	ScoreBasisPoints     int64 `json:"score_basis_points"`
	ThresholdBasisPoints int64 `json:"threshold_basis_points"`
	// what a review of it can open, of what the check read
	InputCount int64  `json:"input_count"`
	OpensCount int64  `json:"opens_count"`
	ReviewText string `json:"review_text"`
	// the record holds the verdict the decision names
	VerdictHeld bool `json:"verdict_held"`
}

type SidecarAutoApprovalRowList struct {
	exportedList[*SidecarAutoApprovalRow]
}

func NewSidecarAutoApprovalRowList() *SidecarAutoApprovalRowList {
	return &SidecarAutoApprovalRowList{
		exportedList: *newExportedList[*SidecarAutoApprovalRow](),
	}
}

// See sidecarListRow.
func (self *SidecarAutoApprovalRow) rowKey() string {
	return self.Key
}

// See sidecarListRow.
func (self *SidecarAutoApprovalRow) rowVersion() *int64 {
	return &self.Version
}

func compareSidecarAutoApprovalRows(a *SidecarAutoApprovalRow, b *SidecarAutoApprovalRow) int {
	return cmp.Compare(a.AtMillis, b.AtMillis)
}

// The page as it is now.
type SidecarAutoApprovalsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// a SidecarAutoApproval* value, "" until it is known
	ModeId string `json:"mode_id"`
	// the network's policy has the disclosure Automatic needs
	AutoOffered bool `json:"auto_offered"`
	// SetMode doesn't turn Automatic on here: ur.io's key origin does, in a sheet of its own, where AutoOffered says that it
	// can. This page shows the setting, and can set it to ask
	AutoElsewhere bool `json:"auto_elsewhere"`
	// the person acknowledged that disclosure at its version now
	Acknowledged bool `json:"acknowledged"`
	// the network lets the check decide nothing, whatever the mode is
	NetworkRefuses bool `json:"network_refuses"`
	// how many this device's check approved today, and how many it left to the person, -1 when not known
	TodayCount      int64 `json:"today_count"`
	TodayAskedCount int64 `json:"today_asked_count"`
	// the check on this device: said above the modes, before one is chosen
	Check *SidecarSafetyCheckState `json:"check"`
	// the mode can be changed now
	CanChange bool `json:"can_change"`
	// nil for none
	Review *SidecarAutoApprovalReview `json:"review"`
	// a change is being prepared or saved: the mode it is to
	ChangingToId string `json:"changing_to_id"`
	Saving       bool   `json:"saving"`
	// a SidecarAutoApprovalsNotice* value; in ur.io's own sheet also SidecarSaveNoKey, and SidecarSaveNotConfirmed, after
	// which nothing was saved
	NoticeId string `json:"notice_id"`

	// what the check approved, and what it left to the person
	HistoryRead *SidecarReadState           `json:"history_read"`
	History     *SidecarListWindow          `json:"history"`
	Rows        *SidecarAutoApprovalRowList `json:"rows"`
	// this device read all of the record: without it there may be more
	HistoryComplete bool `json:"history_complete"`
}

// The person's setting as the source gives it.
type sidecarAutoApprovalSettings struct {
	// the mode as it acts
	modeId string
	// the mode that is kept, which is Automatic for a person who chose nothing yet
	keptId          string
	autoOffered     bool
	autoElsewhere   bool
	acknowledged    bool
	networkRefuses  bool
	todayCount      int64
	todayAskedCount int64
}

// A change of the mode as the core prepared it.
type sidecarAutoApprovalProposal struct {
	// the mode it changes, as it acts and as it is kept. A change to ask, which has
	// no disclosure to tell them apart by, has the kept one twice
	priorId    string
	keptId     string
	targetId   string
	disclosure *SidecarDisclosureText
	// what the source saves it by
	proof any
}

// Whether the person may save it: Automatic only with the disclosure that is
// shown acknowledged.
func (self *sidecarAutoApprovalProposal) canSave() bool {
	return self.targetId == SidecarAutoApprovalAsk || self.disclosure != nil && self.disclosure.Acknowledged && self.disclosure.Covered
}

// Where the controller reads and saves. Safe for concurrent use.
type sidecarAutoApprovalsViewSource interface {
	settings(ctx context.Context) (sidecarAutoApprovalSettings, error)
	// the change to modeId, for this member's setting as it is now
	prepare(ctx context.Context, modeId string) (*sidecarAutoApprovalProposal, error)
	// saves the change that was prepared, unless anything it was prepared from
	// changed. An error can follow a save that was made
	save(ctx context.Context, proposal *sidecarAutoApprovalProposal) error
	// every request the check decided; complete is whether the record was read whole
	history(ctx context.Context) (rows []*SidecarAutoApprovalRow, complete bool, err error)
	// where the check stands on the device that decides here
	check(ctx context.Context) (sidecarSafetyCheck, error)
	// brings the check's files, or stops that where get is false, and says where it stands then
	changeCheck(ctx context.Context, get bool) (sidecarSafetyCheck, error)
	// saves the person's word that this approval should have been asked. An error can follow a mark that was saved
	mark(ctx context.Context, approvalId string) error
}

type sidecarAutoApprovalsViewState struct {
	read     sidecarRead
	settings sidecarAutoApprovalSettings
	check    sidecarSafetyCheck

	changingToId  string
	saving        bool
	review        *sidecarAutoApprovalProposal
	reviewVersion int64
	noticeId      string

	historyRead     sidecarRead
	history         sidecarWindow[SidecarAutoApprovalRow]
	historyComplete bool
}

// Whether the mode shown is known and nothing changes it.
func (self *sidecarAutoApprovalsViewState) canChange() bool {
	return self.settings.modeId != "" && self.changingToId == "" && !self.saving
}

type SidecarAutoApprovalsViewController struct {
	*sidecarView[sidecarAutoApprovalsViewState]
	source sidecarAutoApprovalsViewSource

	// the goroutine's own
	mode     *sidecarReader[sidecarAutoApprovalsViewState, sidecarAutoApprovalSettings]
	history  *sidecarList[sidecarAutoApprovalsViewState, SidecarAutoApprovalRow]
	prepares sidecarViewAsks
	saves    sidecarViewSends
	// the check's reads and changes, and the marks with the rows they are out for
	checkReads sidecarViewAsks
	checkSends sidecarViewSends
	marks      sidecarViewSends
	marking    map[string]bool
}

func newSidecarAutoApprovalsViewController(
	ownerCtx context.Context,
	member sidecarViewMember,
	source sidecarAutoApprovalsViewSource,
	settings *sidecarViewSettings,
	listSettings *sidecarListSettings,
) *SidecarAutoApprovalsViewController {
	self := &SidecarAutoApprovalsViewController{source: source, marking: map[string]bool{}}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarAutoApprovalsViewState{}, sidecarViewHooks[sidecarAutoApprovalsViewState]{
		member: member,
		left: func(state *sidecarAutoApprovalsViewState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.historyRead.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: func() {
			self.mode.ask(false)
			self.readCheck()
			self.history.open()
		},
		// a change that was not saved does not outlive the page
		forget: func(state *sidecarAutoApprovalsViewState) {
			state.review = nil
			if !state.saving {
				state.changingToId = ""
			}
			if state.read.hidden != "" {
				state.settings = sidecarAutoApprovalSettings{}
				state.check = sidecarSafetyCheck{}
			}
		},
	})
	self.mode = &sidecarReader[sidecarAutoApprovalsViewState, sidecarAutoApprovalSettings]{
		view:   self.sidecarView,
		readOf: func(state *sidecarAutoApprovalsViewState) *sidecarRead { return &state.read },
		read:   source.settings,
		set: func(state *sidecarAutoApprovalsViewState, answer sidecarAutoApprovalSettings) bool {
			state.settings = answer
			return false
		},
	}
	self.history = newSidecarList(self.sidecarView, sidecarListConfig[sidecarAutoApprovalsViewState, SidecarAutoApprovalRow]{
		source:   &sidecarAutoApprovalHistory{source: source},
		settings: listSettings,
		windowOf: func(state *sidecarAutoApprovalsViewState) *sidecarWindow[SidecarAutoApprovalRow] {
			return &state.history
		},
		readOf:      func(state *sidecarAutoApprovalsViewState) *sidecarRead { return &state.historyRead },
		compare:     compareSidecarAutoApprovalRows,
		newestFirst: true,
		setFacts:    func(state *sidecarAutoApprovalsViewState, facts any) { state.historyComplete = facts.(bool) },
	})
	return self
}

// The history as the list's source, each page a read of it: nobody follows it
// as it is read, and it is not held.
type sidecarAutoApprovalHistory struct {
	source sidecarAutoApprovalsViewSource
}

// See sidecarListSource. The page's facts are whether the record was read whole.
func (self *sidecarAutoApprovalHistory) readPage(ctx context.Context, request *sidecarPageRequest[SidecarAutoApprovalRow]) (*sidecarPage[SidecarAutoApprovalRow], error) {
	rows, complete, err := self.source.history(ctx)
	if err != nil {
		return nil, err
	}
	page := sidecarPageOf(rows, request, compareSidecarAutoApprovalRows)
	page.facts = complete
	return page, nil
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarAutoApprovalsViewController) AddListener(listener SidecarAutoApprovalsViewListener) Sub {
	return self.listen(listener.AutoApprovalsViewChanged)
}

// Reads the page again: the person's Retry or pull, and a return from
// Disclosures.
func (self *SidecarAutoApprovalsViewController) Refresh() {
	self.do(func() {
		if self.current().saving {
			// its own read follows
			return
		}
		self.mode.ask(true)
		self.readCheck()
		self.history.refresh(true)
	})
}

func (self *SidecarAutoApprovalsViewController) LoadOlder() {
	self.do(self.history.loadOlder)
}

func (self *SidecarAutoApprovalsViewController) LoadNewer() {
	self.do(self.history.loadNewer)
}

// The person's choice of a SidecarAutoApproval* mode. Asking every time is
// saved; Automatic is prepared, and Review shows it. The mode that is shown
// changes nothing, but for ask while Automatic is kept.
func (self *SidecarAutoApprovalsViewController) SetMode(modeId string) {
	self.do(func() {
		state := self.current()
		priorId, keptId := state.settings.modeId, state.settings.keptId
		if !state.canChange() || modeId == priorId && modeId == keptId || modeId != SidecarAutoApprovalAsk &&
			(modeId != SidecarAutoApprovalAuto || !state.settings.autoOffered) {
			return
		}
		self.change(func(state *sidecarAutoApprovalsViewState) {
			state.changingToId = modeId
			state.noticeId = SidecarAutoApprovalsNoticeNone
			state.review = nil
		})
		sidecarViewAsk(self.sidecarView, &self.prepares, func(ctx context.Context) (*sidecarAutoApprovalProposal, error) {
			return self.source.prepare(ctx, modeId)
		}, func(proposal *sidecarAutoApprovalProposal, err error) {
			switch {
			case err != nil:
				self.readAfter(sidecarAutoApprovalsNoticeOf(err, SidecarAutoApprovalsNoticeChanged))
			case proposal.keptId != keptId || proposal.targetId != modeId || modeId == SidecarAutoApprovalAuto && proposal.priorId != priorId:
				self.readAfter(SidecarAutoApprovalsNoticeChanged)
			case modeId == SidecarAutoApprovalAsk:
				self.save(proposal, nil)
			default:
				self.change(func(state *sidecarAutoApprovalsViewState) {
					state.changingToId = ""
					state.review = proposal
					state.reviewVersion += 1
				})
			}
		})
	})
}

// Leaves the change that Review shows.
func (self *SidecarAutoApprovalsViewController) CancelReview() {
	self.do(func() {
		self.prepares.drop()
		self.change(func(state *sidecarAutoApprovalsViewState) {
			state.review = nil
			if !state.saving {
				state.changingToId = ""
			}
		})
	})
}

// The person's Save under the disclosure that Review of that version shows.
func (self *SidecarAutoApprovalsViewController) Save(reviewVersion int64) {
	self.do(func() {
		state := self.current()
		if state.review == nil || state.reviewVersion != reviewVersion || state.saving || !state.review.canSave() {
			return
		}
		self.save(state.review, nil)
	})
}

// Saves proposal, and tells told, nil for nobody, how it went.
func (self *SidecarAutoApprovalsViewController) save(proposal *sidecarAutoApprovalProposal, told func(err error)) {
	self.change(func(state *sidecarAutoApprovalsViewState) {
		state.review = nil
		state.changingToId = proposal.targetId
		state.saving = true
	})
	sidecarViewSend(self.sidecarView, &self.saves, func(ctx context.Context) (bool, error) {
		return true, self.source.save(ctx, proposal)
	}, func(saved bool, err error) {
		if told != nil {
			told(err)
		}
		if err != nil {
			self.readAfter(sidecarAutoApprovalsNoticeOf(err, SidecarAutoApprovalsNoticeCheck))
			return
		}
		self.change(func(state *sidecarAutoApprovalsViewState) {
			state.saving = false
			state.changingToId = ""
			state.settings.modeId, state.settings.keptId = proposal.targetId, proposal.targetId
		})
		self.mode.ask(false)
	})
}

// A NoticeId that a source gives as the error of a change that failed.
type sidecarAutoApprovalsNotice string

func (self sidecarAutoApprovalsNotice) Error() string {
	return "the change to automatic approvals ended with " + string(self)
}

// The source's own notice for err, or else noticeId.
func sidecarAutoApprovalsNoticeOf(err error, noticeId string) string {
	var own sidecarAutoApprovalsNotice
	if errors.As(err, &own) {
		return string(own)
	}
	return noticeId
}

// Reads the mode again after a change that did not go as asked. What was shown
// may be wrong now, so it goes until the read answers.
func (self *SidecarAutoApprovalsViewController) readAfter(noticeId string) {
	self.change(func(state *sidecarAutoApprovalsViewState) {
		state.read = sidecarRead{}
		state.settings = sidecarAutoApprovalSettings{}
		state.review = nil
		state.changingToId = ""
		state.saving = false
		state.noticeId = noticeId
	})
	self.mode.ask(false)
}

// The notice was seen.
func (self *SidecarAutoApprovalsViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarAutoApprovalsViewState) {
			state.noticeId = SidecarAutoApprovalsNoticeNone
		})
	})
}

// The page now, whole.
func (self *SidecarAutoApprovalsViewController) GetSnapshot() *SidecarAutoApprovalsSnapshot {
	return self.GetSnapshotSince(0)
}

// The page now, its rows as what changed since the version the app holds.
func (self *SidecarAutoApprovalsViewController) GetSnapshotSince(version int64) *SidecarAutoApprovalsSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarAutoApprovalRow]
	if held != nil {
		heldWindow = &held.history
	}
	settings := &state.settings
	snapshot := &SidecarAutoApprovalsSnapshot{
		Version:         nowVersion,
		Read:            state.read.snapshot(),
		ModeId:          settings.modeId,
		AutoOffered:     settings.autoOffered,
		AutoElsewhere:   settings.autoElsewhere,
		Acknowledged:    settings.acknowledged,
		NetworkRefuses:  settings.networkRefuses,
		TodayCount:      settings.todayCount,
		TodayAskedCount: settings.todayAskedCount,
		Check:           state.check.snapshot(),
		CanChange:       state.canChange(),
		ChangingToId:    state.changingToId,
		Saving:          state.saving,
		NoticeId:        state.noticeId,
		HistoryRead:     state.historyRead.snapshot(),
		Rows:            NewSidecarAutoApprovalRowList(),
		HistoryComplete: state.historyComplete,
	}
	if settings.modeId == "" {
		snapshot.TodayCount, snapshot.TodayAskedCount = -1, -1
	}
	if state.review != nil {
		snapshot.Review = &SidecarAutoApprovalReview{
			Version:    state.reviewVersion,
			Disclosure: state.review.disclosure,
			CanSave:    state.review.canSave(),
		}
	}
	snapshot.History = sidecarListWindowOf(&state.history, heldWindow, snapshot.Rows.Add)
	return snapshot
}

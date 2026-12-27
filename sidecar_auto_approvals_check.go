//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_auto_approvals_check.go -- the check behind Automatic approvals, as the page shows it: whether this device can
// run it, how far its download is, what it left to the person beside what it approved, and the person's "This should have
// been asked".
//
// The check's place is said before the choice: a device that can't run it says so above the two modes, and the person may
// still turn Automatic on, for their other devices. What this device's agents ask then comes to the person every time.
//
// "This should have been asked" only ever narrows. From then on the check approves nothing more in that run, and nothing
// that goes to the same place, until the person has approved such a request themselves. There is no undo beside that
// approval: a tap that takes a mark back would let a mistake widen what goes on without the person.

import (
	"context"
	"slices"
	"time"
)

// Where the check stands on this device (SidecarSafetyCheckState.StateId).
const (
	// not known: the page is loading
	SidecarSafetyCheckUnknown = ""
	// it is here and decides
	SidecarSafetyCheckReady = "ready"
	// its files aren't here. They come by themselves with the first request that needs them, or with GetCheck
	SidecarSafetyCheckNeeded = "needed"
	// they are coming: DoneByteCount of ByteCount
	SidecarSafetyCheckGetting = "getting"
	// the last download ended without them: ReasonId says why, GetCheck tries again
	SidecarSafetyCheckFailed = "failed"
	// this device can't run it: ReasonId says why. What its agents ask comes to the person
	SidecarSafetyCheckNone = "none"
)

// Why the check isn't here (SidecarSafetyCheckState.ReasonId).
const (
	SidecarSafetyCheckReasonNone = ""
	// none: too little memory
	SidecarSafetyCheckReasonMemory = "memory"
	// none: no check is made for this kind of device or its system's version
	SidecarSafetyCheckReasonDevice = "device"
	// none: a browser. The person's phones and computers check for themselves
	SidecarSafetyCheckReasonBrowser = "browser"
	// none: this device may not approve for the person
	SidecarSafetyCheckReasonNoApprovals = "no_approvals"
	// none: this version of the app was released with the check off
	SidecarSafetyCheckReasonOff = "off"
	// failed: no connection to our servers
	SidecarSafetyCheckReasonOffline = "offline"
	// failed: not enough free space
	SidecarSafetyCheckReasonSpace = "space"
	// failed: what came was not the file this version names, so it was deleted
	SidecarSafetyCheckReasonChanged = "changed"
	// failed: our servers don't have the file now
	SidecarSafetyCheckReasonAbsent = "absent"
	// failed: the check doesn't start on this device
	SidecarSafetyCheckReasonEngine = "engine"
)

// The check on this device. Immutable.
type SidecarSafetyCheckState struct {
	// a SidecarSafetyCheck* value
	StateId string `json:"state_id"`
	// a SidecarSafetyCheckReason* value
	ReasonId string `json:"reason_id"`
	// the whole download, and how much of it is here
	ByteCount     int64 `json:"byte_count"`
	DoneByteCount int64 `json:"done_byte_count"`
	// the model that checks, its publisher and its license, "" where none is
	ModelName     string `json:"model_name"`
	PublisherName string `json:"publisher_name"`
	LicenseName   string `json:"license_name"`
	// GetCheck and CancelGetCheck do something now
	CanGet    bool `json:"can_get"`
	CanCancel bool `json:"can_cancel"`
	// said above the two modes, before anything is turned on: the person's agents on this device always ask
	AsksHere bool `json:"asks_here"`
}

// What the check did with a request (SidecarAutoApprovalRow.OutcomeId).
const (
	SidecarAutoApprovalApproved = "approved"
	// it left the request to the person: ReasonIds say why
	SidecarAutoApprovalAsked = "asked"
)

// What the request was (SidecarAutoApprovalRow.KindId). PlaceText names where it went.
const (
	// the record holds no request
	SidecarAutoApprovalKindUnknown = ""
	// opens a web address an agent put together: PlaceText is the site
	SidecarAutoApprovalKindAddress = "address"
	// sends an agent's text or command to the person's own cloud computer: PlaceText is its name
	SidecarAutoApprovalKindEnclave = "enclave"
	// adds, changes or removes events without guests: PlaceText is the calendar
	SidecarAutoApprovalKindCalendar = "calendar"
	// changes the person's own data at a connected service: PlaceText is the service
	SidecarAutoApprovalKindService = "service"
	// a message to URnetwork's support
	SidecarAutoApprovalKindSupport = "support"
)

// What came of a tap beside the mode (SidecarAutoApprovalsSnapshot.NoticeId).
const (
	// the mark is saved
	SidecarAutoApprovalsNoticeMarked = "marked"
	// it isn't: nothing changed
	SidecarAutoApprovalsNoticeMarkFailed = "mark_failed"
)

// Downloads the check's files now, over the connection there is. Nothing where they are here, are coming or can't run here.
func (self *SidecarAutoApprovalsViewController) GetCheck() {
	self.do(self.getCheck)
}

// Stops the download. What came is kept for the next one.
func (self *SidecarAutoApprovalsViewController) CancelGetCheck() {
	self.do(self.cancelGetCheck)
}

// The person's "This should have been asked" on an approved row, by its Key.
func (self *SidecarAutoApprovalsViewController) MarkShouldHaveAsked(rowKey string) {
	self.do(func() { self.markShouldHaveAsked(rowKey) })
}

// How often a download that runs is looked at.
const sidecarSafetyCheckPollInterval = time.Second

func (self *SidecarAutoApprovalsViewController) getCheck() {
	if self.current().check.snapshot().CanGet {
		self.sendCheck(true)
	}
}

func (self *SidecarAutoApprovalsViewController) cancelGetCheck() {
	if self.current().check.snapshot().CanCancel {
		self.sendCheck(false)
	}
}

// Brings the check's files or stops that, and shows where it stands then.
func (self *SidecarAutoApprovalsViewController) sendCheck(get bool) {
	// what a read that is out answers is older than this
	self.checkReads.drop()
	sidecarViewSend(self.sidecarView, &self.checkSends, func(ctx context.Context) (sidecarSafetyCheck, error) {
		return self.source.changeCheck(ctx, get)
	}, func(check sidecarSafetyCheck, err error) {
		self.setCheck(check, err)
	})
}

// Reads where the check stands. A read that fails leaves what was shown: it says nothing of the check.
func (self *SidecarAutoApprovalsViewController) readCheck() {
	sidecarViewAsk(self.sidecarView, &self.checkReads, self.source.check, self.setCheck)
}

// Shows check, and looks again while its files come.
func (self *SidecarAutoApprovalsViewController) setCheck(check sidecarSafetyCheck, err error) {
	if err == nil {
		self.change(func(state *sidecarAutoApprovalsViewState) {
			state.check = check
		})
	}
	if self.current().check.state.StateId != SidecarSafetyCheckGetting {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.checkReads, func(ctx context.Context) (sidecarSafetyCheck, error) {
		if err := sidecarViewWait(ctx, sidecarSafetyCheckPollInterval); err != nil {
			return sidecarSafetyCheck{}, err
		}
		return self.source.check(ctx)
	}, self.setCheck)
}

func (self *SidecarAutoApprovalsViewController) markShouldHaveAsked(rowKey string) {
	markable := slices.ContainsFunc(self.current().history.rows, func(row *SidecarAutoApprovalRow) bool {
		return row.Key == rowKey && row.CanMark
	})
	if !markable || self.marking[rowKey] {
		return
	}
	self.marking[rowKey] = true
	sidecarViewSend(self.sidecarView, &self.marks, func(ctx context.Context) (bool, error) {
		return true, self.source.mark(ctx, rowKey)
	}, func(marked bool, err error) {
		delete(self.marking, rowKey)
		self.change(func(state *sidecarAutoApprovalsViewState) {
			state.noticeId = SidecarAutoApprovalsNoticeMarked
			if err != nil {
				state.noticeId = SidecarAutoApprovalsNoticeMarkFailed
			}
		})
		// also after an error, which can follow a mark that was saved
		self.history.refresh(false)
	})
}

// The check as the source gives it. The zero value is not known.
type sidecarSafetyCheck struct {
	state SidecarSafetyCheckState
}

// A copy for the page, with what can be done now.
func (self sidecarSafetyCheck) snapshot() *SidecarSafetyCheckState {
	state := self.state
	state.CanGet = state.StateId == SidecarSafetyCheckNeeded || state.StateId == SidecarSafetyCheckFailed
	state.CanCancel = state.StateId == SidecarSafetyCheckGetting
	state.AsksHere = state.StateId == SidecarSafetyCheckNone
	return &state
}

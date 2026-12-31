//go:build !ios_extension

package sdk

// sidecar_team_waiting_view_controller.go -- the devices that wait to be let in
// (DESIGN-UI.md's TM3): every admission this device knows of, and the request of
// the one the person opened, with its safety number and its approval.
//
//   - A device is let in by a person who compared its number with the one it
//     shows, and says so with the approval: Approve is "It matches. Approve".
//     api's word for whose device it is proves nothing. A request whose device
//     changed has another id, so a tap on what was there before approves
//     nothing. One at a time: nothing here approves several (Q-UI-114).
//   - The person's own new device is let in here too, in a Team and in a network
//     of their own (OpenDevice).
//   - An approval reads what waits again and signs only the very device that was
//     shown.
//   - A browser is let in only once the page showed what the code served to it can
//     do: until SayBrowserNoteShown, CanApprove is false and Approve does nothing.
//   - An admission this person may not approve is shown with why. Who may is the
//     core's to say, and every verifier's.
//   - The first device of a person who was invited is let in only by the device
//     that made the invite, whose own check proves the request, and approving it
//     lets the person into the Team too (D-UI-83). Whom, and as what, is as this
//     device kept the invite. A device the server alone names has no approval.

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"
)

// Why a waiting device is not this person's to approve
// (SidecarTeamWaitingRow.ReasonId).
const (
	// an Owner, Admin or IT admin approves it, or its own member where the
	// network lets members add their own devices
	SidecarTeamWaitingOther = "other_approver"
	// signed here, and it takes another admin's signature too
	SidecarTeamWaitingSigned = "signed"
	// no safety number is known, so there is nothing to compare
	SidecarTeamWaitingNoNumber = "no_number"
	// the open request is no longer there: answered elsewhere, or withdrawn
	SidecarTeamWaitingGone = "gone"
	// the open request is no longer there, and this device's verified log has the
	// person's device as let in
	SidecarTeamWaitingAdmitted = "admitted"
)

// Why a waiting device was not refused (SidecarTeamWaitingRequest.ErrorId), beside
// the refusals every Team call has.
const (
	// it was let in, or taken out, already
	SidecarTeamErrorWaitingSettled = "settled"
	// it waits no longer
	SidecarTeamErrorWaitingGone = "gone"
	// an Owner, Admin or IT admin refuses it
	SidecarTeamErrorWaitingForbidden = "forbidden"
)

// What the person's own device can read once it is approved
// (SidecarTeamWaitingRequest.ReadsId).
const (
	// mail, passwords and bot sessions
	SidecarTeamDeviceReadsAll = "all"
	// in a team, whose devices do not open each other's bot sessions
	SidecarTeamDeviceReadsMailAndPasswords = "mail_passwords"
)

// What the last approval did (SidecarTeamWaitingSnapshot.ApprovedId).
const (
	SidecarTeamApprovedOwn = "own"
	// a colleague's device, which reads their personal projects once they confirm it
	// on one of their own
	SidecarTeamApprovedColleague = "colleague"
	// signed here, and it waits for another admin
	SidecarTeamApprovedSigned = "signed"
	// an invited person, in the Team now, and their first device
	SidecarTeamApprovedInvited = "invited"
)

// The digits of a safety number, and of each group of it as it is shown.
const (
	sidecarSafetyNumberDigitCount = 60
	sidecarSafetyNumberGroupCount = 5
)

// Whether a safety number can be compared: 60 ASCII digits, and nothing else.
func sidecarSafetyNumberValid(safetyNumber string) bool {
	if len(safetyNumber) != sidecarSafetyNumberDigitCount {
		return false
	}
	for i := range len(safetyNumber) {
		if safetyNumber[i] < '0' || '9' < safetyNumber[i] {
			return false
		}
	}
	return true
}

// A safety number as it is read out and compared: 12 groups of 5 digits. None
// for one that cannot be compared, so it is never shown as one that can.
func sidecarSafetyNumberGroups(safetyNumber string) []string {
	if !sidecarSafetyNumberValid(safetyNumber) {
		return nil
	}
	groups := []string{}
	for start := 0; start < len(safetyNumber); start += sidecarSafetyNumberGroupCount {
		groups = append(groups, safetyNumber[start:start+sidecarSafetyNumberGroupCount])
	}
	return groups
}

// A device that waits. Comparable: an approval signs one that is still the same
// in every field.
type sidecarTeamAdmission struct {
	// the item's id
	id        string
	sidecarId string
	memberId  string
	// as the Team lists its member, "" for not known
	memberEmail string
	// it would be this person's own device, and in a network of their own
	mine         bool
	personal     bool
	raisedMillis int64
	safetyNumber string
	// how many admins signed, and how many it takes; 0 for one signature
	signatureCount   int64
	signaturesNeeded int64
	// this device's signature counts, and has not been given
	approvable bool
	signed     bool
	// what is said before a browser is let in: the note's id and its English, "" for a device that is none
	browserNoteId   string
	browserNoteText string
	// which browsers letting this one in signs out (sidecarTeamSignsOutText), "" for none
	signsOut string
	// the invite of this device that let the person ask, "" for none: the address
	// as it was typed, its end, the role it names, the role approving gives, and
	// whether the person is in the Team already
	inviteId           string
	inviteEmail        string
	inviteExpireMillis int64
	inviteRole         string
	inviteGives        string
	inviteStands       bool
	// a SidecarAdmission* value, "" for none
	refusal string
}

// An admission is paged as a list's row is, and shown as another
// (SidecarTeamWaitingRow), which has the version.
func (self *sidecarTeamAdmission) rowKey() string {
	return self.id
}

func (self *sidecarTeamAdmission) rowVersion() *int64 {
	return nil
}

// The one raised last first: it is the device the person has in hand.
func sidecarTeamAdmissionCompare(a *sidecarTeamAdmission, b *sidecarTeamAdmission) int {
	return cmp.Compare(a.raisedMillis, b.raisedMillis)
}

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarTeamWaitingViewListener interface {
	TeamWaitingChanged()
}

// One waiting device.
type SidecarTeamWaitingRow struct {
	// its request's id
	Key     string `json:"key"`
	Version int64  `json:"version"`

	SidecarId string `json:"sidecar_id"`
	MemberId  string `json:"member_id"`
	// the member's address, "" for not known; shown as it is
	MemberEmail string `json:"member_email"`
	// it would be the person's own device, and not a colleague's
	Mine bool `json:"mine"`
	// it is a browser
	Browser      bool  `json:"browser"`
	RaisedMillis int64 `json:"raised_millis"`
	// how many admins signed, and how many it takes; 0 where one is enough
	SignatureCount   int64 `json:"signature_count"`
	SignaturesNeeded int64 `json:"signatures_needed"`

	// the first device of a person this device invited, which proved it. The
	// request says: "This also lets <InvitedEmail> into the Team as <GivesRoleId>",
	// unless they are in it
	Invited bool `json:"invited"`
	// the address as the inviting person typed it; shown as it is
	InvitedEmail string `json:"invited_email"`
	// SidecarTeamRole* values: the role of the invite, and the one that approving
	// gives, member for an admin role, which is given afterwards
	InvitedRoleId string `json:"invited_role_id"`
	GivesRoleId   string `json:"gives_role_id"`
	InTeam        bool   `json:"in_team"`
	// when the invite ends
	InviteExpireMillis int64 `json:"invite_expire_millis"`

	// "" where the person may approve it, else a SidecarTeamWaiting* value, a
	// SidecarAdmission* one or SidecarTeamNotOffline
	ReasonId string `json:"reason_id"`
}

func (self *SidecarTeamWaitingRow) rowKey() string {
	return self.Key
}

func (self *SidecarTeamWaitingRow) rowVersion() *int64 {
	return &self.Version
}

// The rows of a snapshot.
type SidecarTeamWaitingRowList struct {
	exportedList[*SidecarTeamWaitingRow]
}

// The request the person opened.
type SidecarTeamWaitingRequest struct {
	// what an action names
	Id  int64                  `json:"id"`
	Row *SidecarTeamWaitingRow `json:"row"`
	// 12 groups of 5 digits, for three lines of four; none where no number is
	// known
	SafetyNumber *StringList `json:"safety_number"`
	CanApprove   bool        `json:"can_approve"`
	// what the device can read then, a SidecarTeamDeviceReads* value, "" for a
	// colleague's, which reads what is theirs
	ReadsId string `json:"reads_id"`
	// for a browser, the sentence to show before the yes, on what the code served to it can do: its id, whose words are
	// approval_note_<id>, and its English. The page says that it shows it (SayBrowserNoteShown), and CanApprove is false
	// until then. "" for any other device
	BrowserNoteId   string `json:"browser_note_id"`
	BrowserNoteText string `json:"browser_note_text"`
	// the browsers that approving also signs out, said before the yes beside the sentence above, which CanApprove waits
	// for in the same way: a SidecarApprovalNoteSignsOut* id, "" for none, whose words are approval_note_<id>, and its
	// English. The words take the name and last use of the only one of SignsOutBrowsers, or how many there are and
	// SignsOutDays, with a line for each below
	SignsOutNoteId   string                           `json:"signs_out_note_id"`
	SignsOutNoteText string                           `json:"signs_out_note_text"`
	SignsOutDays     int64                            `json:"signs_out_days"`
	SignsOutBrowsers *SidecarTeamSignedOutBrowserList `json:"signs_out_browsers"`
	// SidecarTeamStepConfirm, SidecarTeamStepSending, SidecarTeamStepFailed, or
	// SidecarTeamStepMismatch: the device shows another number, and the page only
	// warns. Nothing was refused, and it still waits. SidecarTeamStepRefuse asks
	// whether to refuse it: it leaves the list and gets no access, and the same
	// person can ask again
	StateId string `json:"state_id"`
	// the person may refuse it: their own device, one of somebody they invited, or
	// any for an Owner, Admin or IT admin
	CanRefuse bool `json:"can_refuse"`
	// what is being sent, or failed, is the refusal and not the approval
	Refusing bool `json:"refusing"`
	// a SidecarTeamError* value, or a SidecarUnlock* one: this computer was not unlocked for it, and nothing was signed.
	// A prompt that the person closed is no error, and the request stands as before
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

// The waiting list as it is now.
type SidecarTeamWaitingSnapshot struct {
	Version int64                      `json:"version"`
	Read    *SidecarReadState          `json:"read"`
	List    *SidecarListWindow         `json:"list"`
	Rows    *SidecarTeamWaitingRowList `json:"rows"`
	Request *SidecarTeamWaitingRequest `json:"request"`
	// the read that OpenDevice waits for, nil once Request is there
	Opening *SidecarReadState `json:"opening"`
	// what the last approval did, a SidecarTeamApproved* value, until the next
	// request opens or the screen goes; "" for none
	ApprovedId string `json:"approved_id"`
	// the last request was refused, until the next one opens or the screen goes. The
	// same person can ask again
	Refused bool `json:"refused"`
	// why the open request's device cannot be refused here, "" where it can:
	// SidecarTeamWaitingOther, who says that an Owner, Admin or IT admin does, or a
	// SidecarTeamNot* value
	RefuseReasonId string `json:"refuse_reason_id"`
	// why the requests of invited people could not be read, "" where they were, or
	// where this person invites nobody: what waits may be missing some
	InvitedErrorId      string `json:"invited_error_id"`
	InvitedErrorMessage string `json:"invited_error_message"`
}

// The waiting list's source.
type sidecarTeamWaitingSource interface {
	sidecarTeamSource
	// Tells what waits when it may have changed, until the answer closes. Nothing
	// is told while it cannot be read.
	listenAdmissions(changed func(admissions []sidecarTeamAdmission)) Sub
	// What waits now.
	admissions(ctx context.Context) ([]sidecarTeamAdmission, error)
	// Signs the admission as the person was shown it, once.
	approve(ctx context.Context, admission *sidecarTeamAdmission) error
	// Takes the waiting device off the Team's list, once. It signs nothing.
	refuse(ctx context.Context, sidecarId string) error
	// Whether the verified log has sidecarId as a live device of the person's;
	// false too where that could not be read.
	admitted(ctx context.Context, sidecarId string) bool
}

// What waits, whole: where the list's window is read from. Safe for concurrent
// use.
type sidecarTeamWaitingQueue struct {
	source sidecarTeamWaitingSource

	stateLock sync.Mutex
	known     bool
	// the oldest first, as a page is read; the list shows them the other way
	admissions []*sidecarTeamAdmission
	byId       map[string]*sidecarTeamAdmission
	offline    bool
}

func (self *sidecarTeamWaitingQueue) set(admissions []sidecarTeamAdmission) error {
	byId := map[string]*sidecarTeamAdmission{}
	ordered := make([]*sidecarTeamAdmission, 0, len(admissions))
	for i := range admissions {
		admission := &admissions[i]
		if admission.id == "" || byId[admission.id] != nil {
			return &sidecarTeamError{code: SidecarTeamErrorFailed}
		}
		byId[admission.id] = admission
		ordered = append(ordered, admission)
	}
	slices.SortFunc(ordered, func(a *sidecarTeamAdmission, b *sidecarTeamAdmission) int {
		return sidecarCompareRows(sidecarTeamAdmissionCompare, a, b)
	})
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.known = true
	self.admissions, self.byId = ordered, byId
	return nil
}

// Forgets what waits, so the next read asks for it.
func (self *sidecarTeamWaitingQueue) drop() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.known = false
}

// The admission of id as it waits now, nil for none, and whether that is known.
func (self *sidecarTeamWaitingQueue) now(id string) (*sidecarTeamAdmission, bool) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.byId[id], self.known
}

// Tells whether offline is new.
func (self *sidecarTeamWaitingQueue) setOffline(offline bool) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	moved := self.offline != offline
	self.offline = offline
	return moved
}

func (self *sidecarTeamWaitingQueue) isOffline() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.offline
}

// Why the admission is not the person's to approve now, "" where it is.
func (self *sidecarTeamAdmission) reason(offline bool) string {
	switch {
	case self.signed:
		return SidecarTeamWaitingSigned
	case self.refusal != "":
		return self.refusal
	case !self.approvable:
		return SidecarTeamWaitingOther
	case !sidecarSafetyNumberValid(self.safetyNumber):
		return SidecarTeamWaitingNoNumber
	case offline:
		return SidecarTeamNotOffline
	}
	return ""
}

func (self *sidecarTeamAdmission) row(offline bool) *SidecarTeamWaitingRow {
	return &SidecarTeamWaitingRow{
		Key:              self.id,
		SidecarId:        self.sidecarId,
		MemberId:         self.memberId,
		MemberEmail:      self.memberEmail,
		Mine:             self.mine,
		Browser:          self.browserNoteId != "",
		RaisedMillis:     self.raisedMillis,
		SignatureCount:   self.signatureCount,
		SignaturesNeeded: self.signaturesNeeded,

		Invited:            self.inviteId != "",
		InvitedEmail:       self.inviteEmail,
		InvitedRoleId:      self.inviteRole,
		GivesRoleId:        self.inviteGives,
		InTeam:             self.inviteStands,
		InviteExpireMillis: self.inviteExpireMillis,

		ReasonId: self.reason(offline),
	}
}

// What the person's own device can read once it is let in.
func (self *sidecarTeamAdmission) reads() string {
	switch {
	case !self.mine:
		return ""
	case self.personal:
		return SidecarTeamDeviceReadsAll
	}
	return SidecarTeamDeviceReadsMailAndPasswords
}

// Whether what the person compared is the same in later: the number, the device,
// whose it is said to be, and whom approving it lets in, as what.
func (self *sidecarTeamAdmission) comparesAs(later *sidecarTeamAdmission) bool {
	return self.safetyNumber == later.safetyNumber && self.sidecarId == later.sidecarId &&
		self.memberId == later.memberId && self.memberEmail == later.memberEmail && self.mine == later.mine &&
		self.browserNoteId == later.browserNoteId && self.signsOut == later.signsOut &&
		self.inviteId == later.inviteId && self.inviteEmail == later.inviteEmail &&
		self.inviteRole == later.inviteRole && self.inviteGives == later.inviteGives && self.inviteStands == later.inviteStands
}

// See sidecarListSource.
func (self *sidecarTeamWaitingQueue) readPage(ctx context.Context, request *sidecarPageRequest[SidecarTeamWaitingRow]) (*sidecarPage[SidecarTeamWaitingRow], error) {
	known, offline := func() (bool, bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.known, self.offline
	}()
	if !known {
		admissions, err := self.source.admissions(ctx)
		if err == nil {
			err = self.set(admissions)
		}
		if err != nil {
			return nil, sidecarTeamReadError(err, offline)
		}
	}
	asked := &sidecarPageRequest[sidecarTeamAdmission]{inclusive: request.inclusive, older: request.older, rowCount: request.rowCount}
	if request.from != nil {
		asked.from = &sidecarTeamAdmission{id: request.from.Key, raisedMillis: request.from.RaisedMillis}
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	found := sidecarPageOf(self.admissions, asked, sidecarTeamAdmissionCompare)
	page := &sidecarPage[SidecarTeamWaitingRow]{more: found.more, totalCount: found.totalCount}
	for _, admission := range found.rows {
		page.rows = append(page.rows, admission.row(self.offline))
	}
	return page, nil
}

// The request the person opened, as they last saw its device.
type sidecarTeamWaitingRequest struct {
	id        int64
	admission sidecarTeamAdmission
	// the device waits no longer, and whether it is known to be let in
	gone     bool
	admitted bool
	// the step is the refusal's
	refusing bool
	// the person said that the device shows another number. Only a request that is
	// compared anew takes it back: leaving the refusal, or one that failed, does not
	mismatched bool
	// the page shows this request's sentence on browsers
	browserNoteShown bool
	step             string
	err              *sidecarTeamError
}

type sidecarTeamWaitingState struct {
	read       sidecarRead
	window     sidecarWindow[SidecarTeamWaitingRow]
	teamRead   sidecarRead
	facts      *sidecarTeamFacts
	request    *sidecarTeamWaitingRequest
	approvedId string
	refused    bool
	// the device to open, and the read that finds it
	opening  *sidecarTeamAdmission
	openRead sidecarRead
}

// The controller. Safe for concurrent use.
type SidecarTeamWaitingViewController struct {
	*sidecarView[sidecarTeamWaitingState]
	source sidecarTeamWaitingSource

	// the goroutine's own
	reading *sidecarTeamReading[sidecarTeamWaitingState]
	queue   *sidecarTeamWaitingQueue
	list    *sidecarList[sidecarTeamWaitingState, SidecarTeamWaitingRow]
	opener  *sidecarReader[sidecarTeamWaitingState, []sidecarTeamAdmission]
	sends   sidecarViewSends
	// whether a device that is gone was let in
	admittedAsks sidecarViewAsks
	nextId       int64
}

// The devices waiting for the person signed in to api. Close it with the screen.
func (self *Sidecar) OpenTeamWaitingViewController(api *Api) *SidecarTeamWaitingViewController {
	return newSidecarTeamWaitingViewController(self.ctx, newSidecarTeamViewSource(self, api), newSidecarViewPersonMember(self, api))
}

func newSidecarTeamWaitingViewController(ctx context.Context, source sidecarTeamWaitingSource, member sidecarViewMember) *SidecarTeamWaitingViewController {
	self := &SidecarTeamWaitingViewController{
		source: source,
		queue:  &sidecarTeamWaitingQueue{source: source},
	}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarTeamWaitingState{}, sidecarViewHooks[sidecarTeamWaitingState]{
		member: member,
		left: func(state *sidecarTeamWaitingState) {
			state.read.fail(sidecarTeamReadError(errSidecarViewLeft, false), time.Time{})
		},
		start: self.start,
		stop:  self.stop,
	})
	self.list = newSidecarList(self.sidecarView, sidecarListConfig[sidecarTeamWaitingState, SidecarTeamWaitingRow]{
		source:   self.queue,
		settings: defaultSidecarListSettings(),
		windowOf: func(state *sidecarTeamWaitingState) *sidecarWindow[SidecarTeamWaitingRow] { return &state.window },
		readOf:   func(state *sidecarTeamWaitingState) *sidecarRead { return &state.read },
		compare: func(a *SidecarTeamWaitingRow, b *SidecarTeamWaitingRow) int {
			return cmp.Compare(a.RaisedMillis, b.RaisedMillis)
		},
		newestFirst: true,
	})
	self.reading = &sidecarTeamReading[sidecarTeamWaitingState]{
		view:    self.sidecarView,
		source:  source,
		readOf:  func(state *sidecarTeamWaitingState) *sidecarRead { return &state.teamRead },
		factsOf: func(state *sidecarTeamWaitingState) **sidecarTeamFacts { return &state.facts },
		moved:   self.factsMoved,
	}
	opened := []sidecarTeamAdmission{}
	self.opener = &sidecarReader[sidecarTeamWaitingState, []sidecarTeamAdmission]{
		view:   self.sidecarView,
		readOf: func(state *sidecarTeamWaitingState) *sidecarRead { return &state.openRead },
		read: func(ctx context.Context) ([]sidecarTeamAdmission, error) {
			admissions, err := self.source.admissions(ctx)
			if err == nil {
				err = self.queue.set(admissions)
			}
			if err != nil {
				return nil, sidecarTeamReadError(err, self.queue.isOffline())
			}
			return admissions, nil
		},
		set: func(state *sidecarTeamWaitingState, admissions []sidecarTeamAdmission) bool {
			opened = admissions
			return false
		},
		done: func(err error) {
			if err == nil {
				self.heard(opened)
				self.openFound()
			}
		},
	}
	return self
}

// Listens for changes of the snapshot, until the answer closes.
func (self *SidecarTeamWaitingViewController) AddListener(listener SidecarTeamWaitingViewListener) Sub {
	return self.listen(listener.TeamWaitingChanged)
}

func (self *SidecarTeamWaitingViewController) start() {
	self.reading.start()
	self.list.open()
	self.keep(self.source.listenAdmissions(func(admissions []sidecarTeamAdmission) {
		self.do(func() {
			self.heard(admissions)
		})
	}))
}

// A comparison is of the number on the screen now, so its request ends with it,
// and so does what was approved. One being sent answers for itself.
func (self *SidecarTeamWaitingViewController) stop() {
	self.closeRequest()
	self.change(func(state *sidecarTeamWaitingState) {
		state.approvedId = ""
	})
	self.stopOpening()
}

func (self *SidecarTeamWaitingViewController) stopOpening() {
	self.opener.drop()
	self.change(func(state *sidecarTeamWaitingState) {
		state.opening, state.openRead = nil, sidecarRead{}
	})
}

func (self *SidecarTeamWaitingViewController) closeRequest() {
	if request := self.current().request; request != nil && request.step != SidecarTeamStepSending {
		self.setRequest(nil)
	}
}

func (self *SidecarTeamWaitingViewController) setRequest(request *sidecarTeamWaitingRequest) {
	self.change(func(state *sidecarTeamWaitingState) {
		state.request = request
	})
}

func (self *SidecarTeamWaitingViewController) heard(admissions []sidecarTeamAdmission) {
	self.take(admissions)
	self.list.refresh(false)
}

// Holds what waits as it was just read, and shows the open request's device as it
// is in it.
func (self *SidecarTeamWaitingViewController) take(admissions []sidecarTeamAdmission) {
	if self.queue.set(admissions) != nil {
		self.queue.drop()
	}
	request := self.current().request
	if request == nil || request.step == SidecarTeamStepSending {
		return
	}
	admission, known := self.queue.now(request.admission.id)
	if !known {
		return
	}
	next := *request
	next.gone = admission == nil
	next.admitted = request.admitted && next.gone
	if admission != nil {
		if !request.admission.comparesAs(admission) {
			// another number to compare: what is tapped of the one before is nothing
			self.nextId += 1
			next.id, next.browserNoteShown = self.nextId, false
			if next.mismatched || next.step == SidecarTeamStepRefuse {
				next.step, next.mismatched, next.refusing, next.err = SidecarTeamStepConfirm, false, false, nil
			}
		}
		next.admission = *admission
	}
	if next != *request {
		self.setRequest(&next)
		if next.gone && !request.gone {
			self.askAdmitted(&next)
		}
	}
}

// Finds out whether the device of a request that is gone was let in.
func (self *SidecarTeamWaitingViewController) askAdmitted(gone *sidecarTeamWaitingRequest) {
	id, sidecarId := gone.id, gone.admission.sidecarId
	if !gone.admission.mine || sidecarId == "" {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.admittedAsks, func(ctx context.Context) (bool, error) {
		return self.source.admitted(ctx, sidecarId), nil
	}, func(admitted bool, err error) {
		if request := self.current().request; err == nil && admitted && request != nil && request.id == id && request.gone {
			next := *request
			next.admitted = true
			self.setRequest(&next)
		}
	})
}

func (self *SidecarTeamWaitingViewController) factsMoved(facts *sidecarTeamFacts) {
	if self.queue.setOffline(facts.standing.offline) && self.list.opened {
		self.list.refresh(false)
	}
}

// Reads what waits again, as the person asked.
func (self *SidecarTeamWaitingViewController) Refresh() {
	self.do(func() {
		self.queue.drop()
		if self.current().opening != nil {
			self.opener.ask(true)
		}
		self.list.refresh(true)
		self.source.refresh()
	})
}

// Reads the rows after and before the ones held.
func (self *SidecarTeamWaitingViewController) LoadOlder() {
	self.do(self.list.loadOlder)
}

func (self *SidecarTeamWaitingViewController) LoadNewer() {
	self.do(self.list.loadNewer)
}

// Whether the list is scrolled to its top.
func (self *SidecarTeamWaitingViewController) SetAtNewest(atNewest bool) {
	self.do(func() {
		self.list.setAtNewest(atNewest)
	})
}

// Opens the request of the row key. One whose approval is being sent stays.
func (self *SidecarTeamWaitingViewController) OpenRequest(key string) {
	self.do(func() {
		admission, _ := self.queue.now(key)
		if request := self.current().request; admission == nil || request != nil && request.step == SidecarTeamStepSending {
			return
		}
		self.stopOpening()
		self.open(&sidecarTeamWaitingRequest{admission: *admission})
	})
}

func (self *SidecarTeamWaitingViewController) open(request *sidecarTeamWaitingRequest) {
	self.nextId += 1
	request.id, request.step = self.nextId, SidecarTeamStepConfirm
	self.change(func(state *sidecarTeamWaitingState) {
		state.request, state.approvedId, state.refused = request, "", false
	})
}

// Opens the request of the person's own new device, as the approvals answered
// when it was opened there (SidecarApprovals.OpenDeviceAdmission): approvalId is
// that answer. What waits is read first, and Opening says how that goes; Refresh
// reads again. A device that waits no longer opens too, and says so. The screen's
// stop closes it, so an app asks each time the page shows.
func (self *SidecarTeamWaitingViewController) OpenDevice(approvalId string, sidecarId string) {
	approvalId = idTextOf(approvalId)
	sidecarId = idTextOf(sidecarId)
	self.do(func() {
		if request := self.current().request; approvalId == "" || request != nil && request.step == SidecarTeamStepSending {
			return
		}
		self.change(func(state *sidecarTeamWaitingState) {
			state.request, state.approvedId, state.refused = nil, "", false
			state.opening, state.openRead = &sidecarTeamAdmission{id: approvalId, sidecarId: sidecarId, mine: true}, sidecarRead{}
		})
		self.opener.ask(true)
	})
}

// Opens the device that OpenDevice waits for, now that what waits was read.
func (self *SidecarTeamWaitingViewController) openFound() {
	opening := self.current().opening
	if opening == nil {
		return
	}
	admission, known := self.queue.now(opening.id)
	if !known {
		return
	}
	self.change(func(state *sidecarTeamWaitingState) {
		state.opening, state.openRead = nil, sidecarRead{}
	})
	if admission != nil {
		self.open(&sidecarTeamWaitingRequest{admission: *admission})
		return
	}
	gone := &sidecarTeamWaitingRequest{admission: *opening, gone: true}
	self.open(gone)
	self.askAdmitted(gone)
}

// Leaves the request id, unless its approval is being sent.
func (self *SidecarTeamWaitingViewController) CloseRequest(id int64) {
	self.do(func() {
		if request := self.current().request; request != nil && request.id == id {
			self.closeRequest()
		}
	})
}

// Why the request cannot be approved now, "" where it can.
func (self *sidecarTeamWaitingState) requestReason() string {
	switch {
	case self.request.admitted:
		return SidecarTeamWaitingAdmitted
	case self.request.gone:
		return SidecarTeamWaitingGone
	}
	return self.request.admission.reason(self.facts != nil && self.facts.standing.offline)
}

// The person says that the device shows another number than the request id. The
// page warns, and nothing is signed or refused until they refuse it
// (OpenRefusal).
func (self *SidecarTeamWaitingViewController) SayMismatch(id int64) {
	self.do(func() {
		state := self.current()
		if !state.canApprove() || state.request.id != id {
			return
		}
		next := *state.request
		next.step, next.mismatched, next.refusing, next.err = SidecarTeamStepMismatch, true, false, nil
		self.setRequest(&next)
	})
}

// The page shows the person what the request id says of letting in a browser: what it
// can do (BrowserNoteId) and which ones it signs out (SignsOutNoteId), which its yes
// asks for. Nothing for any other device.
func (self *SidecarTeamWaitingViewController) SayBrowserNoteShown(id int64) {
	self.do(func() {
		if request := self.current().request; request != nil && request.id == id && request.admission.saysBefore() && !request.browserNoteShown {
			next := *request
			next.browserNoteShown = true
			self.setRequest(&next)
		}
	})
}

func (self *sidecarTeamWaitingState) canApprove() bool {
	return self.request != nil && !self.request.mismatched && self.request.step != SidecarTeamStepSending &&
		(self.request.browserNoteShown || !self.request.admission.saysBefore()) &&
		self.request.step != SidecarTeamStepRefuse && self.requestReason() == ""
}

// Why the person cannot refuse the open request's device here, "" where they can.
// The server has the last word: where the network keeps its own log, it refuses
// one who only invited the person.
func (self *sidecarTeamWaitingState) refuseReason() string {
	request := self.request
	switch {
	case request == nil:
		return ""
	case request.admitted:
		return SidecarTeamWaitingAdmitted
	case request.gone:
		return SidecarTeamWaitingGone
	case request.admission.signed:
		return SidecarTeamWaitingSigned
	case self.facts != nil && self.facts.standing.offline:
		return SidecarTeamNotOffline
	case request.admission.mine || request.admission.inviteId != "":
		return ""
	}
	if self.facts != nil {
		switch self.facts.standing.shownRole() {
		case SidecarTeamRoleOwner, SidecarTeamRoleAdmin, SidecarTeamRoleItAdmin:
			return ""
		}
	}
	return SidecarTeamWaitingOther
}

func (self *sidecarTeamWaitingState) canRefuse() bool {
	return self.request != nil && self.request.step != SidecarTeamStepSending && self.refuseReason() == ""
}

// Asks whether to refuse the device of the request id, which the person doesn't
// know or whose number is another one.
func (self *SidecarTeamWaitingViewController) OpenRefusal(id int64) {
	self.do(func() {
		state := self.current()
		if !state.canRefuse() || state.request.id != id {
			return
		}
		next := *state.request
		next.step, next.refusing, next.err = SidecarTeamStepRefuse, false, nil
		self.setRequest(&next)
	})
}

// Leaves the question whether to refuse the device. It still waits, and one that
// shows another number is warned of again and not approved.
func (self *SidecarTeamWaitingViewController) CancelRefusal(id int64) {
	self.do(func() {
		if request := self.current().request; request != nil && request.id == id && request.step == SidecarTeamStepRefuse {
			next := *request
			next.step = SidecarTeamStepConfirm
			if next.mismatched {
				next.step = SidecarTeamStepMismatch
			}
			self.setRequest(&next)
		}
	})
}

// Refuses the device of the request id, once: it leaves the Team's list and gets
// no access. This device checks first that the network let no such device in.
func (self *SidecarTeamWaitingViewController) Refuse(id int64) {
	self.do(func() {
		state := self.current()
		if !state.canRefuse() || state.request.id != id || state.request.step != SidecarTeamStepRefuse {
			return
		}
		sending := *state.request
		sending.step, sending.refusing, sending.err = SidecarTeamStepSending, true, nil
		self.setRequest(&sending)
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (struct{}, error) {
			return struct{}{}, self.source.refuse(ctx, sending.admission.sidecarId)
		}, func(_ struct{}, err error) {
			if err != nil {
				failed := sending
				failed.step, failed.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
				self.setRequest(&failed)
			} else {
				self.change(func(state *sidecarTeamWaitingState) {
					state.request, state.refused = nil, true
				})
			}
			self.queue.drop()
			self.list.refresh(false)
		})
	})
}

// Approves the request id, as the person says that the device shows its number:
// the device as it was shown, or none.
func (self *SidecarTeamWaitingViewController) Approve(id int64) {
	self.do(func() {
		state := self.current()
		if !state.canApprove() || state.request.id != id {
			return
		}
		sending := *state.request
		sending.step, sending.refusing, sending.err = SidecarTeamStepSending, false, nil
		self.setRequest(&sending)
		expected := sending.admission
		sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) ([]sidecarTeamAdmission, error) {
			admissions, err := self.source.admissions(ctx)
			if err != nil {
				return nil, err
			}
			if !slices.Contains(admissions, expected) {
				return admissions, &sidecarTeamError{code: SidecarTeamErrorChanged}
			}
			if err := self.source.approve(ctx, &expected); err != nil {
				return nil, err
			}
			// a read that fails says nothing of what was signed
			admissions, _ = self.source.admissions(ctx)
			return admissions, nil
		}, func(admissions []sidecarTeamAdmission, err error) {
			self.approved(&sending, err)
			if admissions == nil {
				self.queue.drop()
			} else {
				self.take(admissions)
			}
			self.list.refresh(false)
		})
	})
}

func (self *SidecarTeamWaitingViewController) approved(sent *sidecarTeamWaitingRequest, err error) {
	if err != nil {
		failed := *sent
		failed.step, failed.err = SidecarTeamStepFailed, sidecarTeamErrorOf(err)
		if failed.err.code == sidecarTeamViewNotUnlocked {
			failed.step, failed.err = SidecarTeamStepConfirm, nil
		}
		self.setRequest(&failed)
		return
	}
	approvedId := SidecarTeamApprovedColleague
	switch {
	case sent.admission.signatureCount+1 < sent.admission.signaturesNeeded:
		approvedId = SidecarTeamApprovedSigned
	case sent.admission.mine:
		approvedId = SidecarTeamApprovedOwn
	case sent.admission.inviteId != "":
		approvedId = SidecarTeamApprovedInvited
	}
	self.change(func(state *sidecarTeamWaitingState) {
		state.request, state.approvedId = nil, approvedId
	})
}

func (self *sidecarTeamWaitingState) requestSnapshot() *SidecarTeamWaitingRequest {
	if self.request == nil {
		return nil
	}
	row := self.request.admission.row(false)
	row.ReasonId = self.requestReason()
	request := &SidecarTeamWaitingRequest{
		Id:           self.request.id,
		Row:          row,
		SafetyNumber: NewStringList(),
		CanApprove:   self.canApprove(),
		ReadsId:      self.request.admission.reads(),

		BrowserNoteId:   self.request.admission.browserNoteId,
		BrowserNoteText: self.request.admission.browserNoteText,

		StateId:   self.request.step,
		CanRefuse: self.canRefuse(),
		Refusing:  self.request.refusing,
	}
	request.SafetyNumber.addAll(sidecarSafetyNumberGroups(self.request.admission.safetyNumber)...)
	request.setSignsOut(&self.request.admission)
	request.ErrorId, request.ErrorMessage = self.request.err.snapshot()
	return request
}

// The snapshot now, whole.
func (self *SidecarTeamWaitingViewController) GetSnapshot() *SidecarTeamWaitingSnapshot {
	return self.GetSnapshotSince(0)
}

// The snapshot now, its rows as what changed since the version the app holds.
func (self *SidecarTeamWaitingViewController) GetSnapshotSince(version int64) *SidecarTeamWaitingSnapshot {
	state, nowVersion, held := self.since(version)
	var heldWindow *sidecarWindow[SidecarTeamWaitingRow]
	if held != nil {
		heldWindow = &held.window
	}
	rows := &SidecarTeamWaitingRowList{}
	snapshot := &SidecarTeamWaitingSnapshot{
		Version:        nowVersion,
		Read:           sidecarTeamReadState(&state.read),
		List:           sidecarListWindowOf(&state.window, heldWindow, rows.Add),
		Rows:           rows,
		Request:        state.requestSnapshot(),
		ApprovedId:     state.approvedId,
		Refused:        state.refused,
		RefuseReasonId: state.refuseReason(),
	}
	if state.opening != nil {
		snapshot.Opening = sidecarTeamReadState(&state.openRead)
	}
	if state.facts != nil {
		snapshot.InvitedErrorId, snapshot.InvitedErrorMessage = state.facts.unread[sidecarTeamViewJoins].snapshot()
	}
	return snapshot
}

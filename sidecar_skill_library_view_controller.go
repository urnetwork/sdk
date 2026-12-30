//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_library_view_controller.go -- the skills that agents find on this
// device, and the report of the commands that ur bash is missing, in the settings
// (DESIGN-COMPUTE.md §60.4 and §61.4).
//
//   - The library comes once somebody on this device wants it, and stays up to date
//     by itself then. While it is on its way and the page is open, it is read again
//     until it is here.
//   - The skills and the report are read apart: one that fails doesn't hide the
//     other.
//   - A switch shows at once what the person set, and goes back when it was not
//     saved. What takes something away stays until it is gone.
//
// The skills of the signed release are another screen's
// (sidecar_skills_view_controller.go).

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Where the library is (SidecarSkillLibrarySnapshot.LibraryStateId).
const (
	SidecarSkillLibraryHere = "here"
	// it comes by itself
	SidecarSkillLibraryComing = "coming"
	// it comes once the connection costs nothing by the byte, as Wi-Fi
	SidecarSkillLibraryWaiting = "waiting"
	// it isn't on this device, where nobody wanted it yet or the person deleted it.
	// Turning it on brings it, and so does BringLibraryBack
	SidecarSkillLibraryDeleted = "deleted"
	// this device keeps none, as a browser: leave the library out
	SidecarSkillLibraryNone = "none"
)

// What the person did that went wrong (SidecarSkillLibrarySnapshot.ErrorActId).
const (
	SidecarSkillLibraryActSetOn       = "set_on"
	SidecarSkillLibraryActDelete      = "delete"
	SidecarSkillLibraryActBringBack   = "bring_back"
	SidecarSkillLibraryActUpdate      = "update"
	SidecarSkillLibraryActRemoveSkill = "remove_skill"
	SidecarSkillLibraryActSetReport   = "set_report"
)

// Why (SidecarSkillLibrarySnapshot.ErrorId), beside SidecarStaleOffline,
// SidecarViewNotBuilt, SidecarViewUpdateRequired and the SidecarVault* and
// SidecarStorage* values.
const (
	// only the person may, and this app was started by an agent
	SidecarSkillLibraryErrorNotAllowed = "not_allowed"
	// the skill or the session isn't here any more
	SidecarSkillLibraryErrorGone = "gone"
	// it went wrong, with the reason in the text
	SidecarSkillLibraryErrorFailed = "failed"
)

// Where the page's data comes from. Each read and act runs off the view's
// goroutine.
type sidecarSkillLibrarySource interface {
	sidecarViewMember
	skills(ctx context.Context) (*sidecarSkillLibraryRead, error)
	setLibraryOn(ctx context.Context, on bool) error
	// false deletes the library here, and true has it come again
	setKept(ctx context.Context, kept bool) error
	// looks for the newest and waits for it, by any connection
	update(ctx context.Context) error
	// one that is gone already is no error
	removeOwn(ctx context.Context, name string) error
	missing(ctx context.Context) (*sidecarMissingCommandsRead, error)
	setMissingOn(ctx context.Context, on bool) error
}

type sidecarSkillLibraryRead struct {
	on       bool
	library  sidecarSkillLibraryHeld
	ownNames []string
	// why the person's own can't be read now, "" where they were
	ownProblemText string
}

type sidecarSkillLibraryHeld struct {
	// a SidecarSkillLibrary* value, "" before it was read
	stateId      string
	skillCount   int
	madeAtMillis int64
	byteCount    int64
	// why the last look for one that isn't here failed
	problemText string
}

func (self *sidecarSkillLibraryHeld) isExpected() bool {
	return self.stateId == SidecarSkillLibraryComing || self.stateId == SidecarSkillLibraryWaiting
}

func (self *sidecarSkillLibraryHeld) isWanted() bool {
	return self.stateId == SidecarSkillLibraryHere || self.isExpected()
}

type sidecarMissingCommandsRead struct {
	on bool
	// nil for nothing
	waiting *SidecarMissingCommandsReport
	// the newest first
	sent []*SidecarMissingCommandsReport
}

type SidecarSkillLibraryListener interface {
	SkillLibraryChanged()
}

// One of the person's own skills, which every session on every device of theirs
// finds. Immutable.
type SidecarOwnSkill struct {
	// what RemoveOwnSkill takes
	Key string `json:"key"`
	// untrusted
	Name     string `json:"name"`
	Removing bool   `json:"removing"`
}

type SidecarOwnSkillList struct {
	exportedList[*SidecarOwnSkill]
}

func NewSidecarOwnSkillList() *SidecarOwnSkillList {
	return &SidecarOwnSkillList{
		exportedList: *newExportedList[*SidecarOwnSkill](),
	}
}

// A command that a script asked for and ur bash doesn't have. Immutable.
type SidecarMissingCommand struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

type SidecarMissingCommandList struct {
	exportedList[*SidecarMissingCommand]
}

func NewSidecarMissingCommandList() *SidecarMissingCommandList {
	return &SidecarMissingCommandList{
		exportedList: *newExportedList[*SidecarMissingCommand](),
	}
}

// All that one report says to URnetwork, word for word. Immutable.
type SidecarMissingCommandsReport struct {
	// 0 for the one that waits
	SentAtMillis int64 `json:"sent_at_millis"`
	// the most often missing first
	Commands *SidecarMissingCommandList `json:"commands"`
	// how often one was missing whose name isn't public: the name stays here
	OtherCount int `json:"other_count"`
}

type SidecarMissingCommandsReportList struct {
	exportedList[*SidecarMissingCommandsReport]
}

func NewSidecarMissingCommandsReportList() *SidecarMissingCommandsReportList {
	return &SidecarMissingCommandsReportList{
		exportedList: *newExportedList[*SidecarMissingCommandsReport](),
	}
}

// What the page draws. Immutable.
type SidecarSkillLibrarySnapshot struct {
	Version int64 `json:"version"`
	// of the library and the person's own skills
	Read *SidecarReadState `json:"read"`
	// a SidecarSkillLibrary* value, "" while there is no answer
	LibraryStateId string `json:"library_state_id"`
	// whether new sessions on this device use it. A session that is open has a
	// switch of its own
	LibraryOn       bool `json:"library_on"`
	CanSetLibraryOn bool `json:"can_set_library_on"`
	// of the library that is here, else 0
	SkillCount   int   `json:"skill_count"`
	MadeAtMillis int64 `json:"made_at_millis"`
	ByteCount    int64 `json:"byte_count"`
	// Why it isn't here yet, in words of the core's that are no part of the page's
	// own, "" for no reason but time
	ProblemText string `json:"problem_text"`
	// Offer DeleteLibrary, which ends a download too, BringLibraryBack and
	// UpdateLibrary, each with whether it is out
	CanDelete    bool `json:"can_delete"`
	Deleting     bool `json:"deleting"`
	CanBringBack bool `json:"can_bring_back"`
	BringingBack bool `json:"bringing_back"`
	CanUpdate    bool `json:"can_update"`
	Updating     bool `json:"updating"`
	// by name
	OwnSkills *SidecarOwnSkillList `json:"own_skills"`
	// Why the person's own skills can't be read now, "" where they can, in words of the
	// core's, untrusted: OwnSkills is then what was read before, none for never. It is of
	// their part alone, and is read again by itself
	OwnProblemText string `json:"own_problem_text"`

	// of the report of missing commands
	ReportRead *SidecarReadState `json:"report_read"`
	// whether new sessions on this device report them
	ReportOn       bool `json:"report_on"`
	CanSetReportOn bool `json:"can_set_report_on"`
	// what goes out next, nil for nothing. Turning the report off drops it
	ReportWaiting *SidecarMissingCommandsReport `json:"report_waiting"`
	// the newest first
	ReportsSent *SidecarMissingCommandsReportList `json:"reports_sent"`

	// The last act that went wrong, a SidecarSkillLibraryAct* value, "" for none, and
	// the Key of the skill it was about, "" for any other act
	ErrorActId string `json:"error_act_id"`
	ErrorKey   string `json:"error_key"`
	// a SidecarSkillLibraryError* value, or one of those named beside them
	ErrorId string `json:"error_id"`
	// the core's words, untrusted, for SidecarSkillLibraryErrorFailed
	ErrorText string `json:"error_text"`
}

// A switch, as it is saved and as the person set it.
type sidecarSkillLibrarySwitch struct {
	saved bool
	// what the person set last and is not saved yet, nil for nothing
	set *bool
}

func (self *sidecarSkillLibrarySwitch) on() bool {
	if self.set != nil {
		return *self.set
	}
	return self.saved
}

// The snapshot's state. Immutable.
type sidecarSkillLibraryState struct {
	read         sidecarRead
	library      sidecarSkillLibraryHeld
	libraryOn    sidecarSkillLibrarySwitch
	deleting     bool
	bringingBack bool
	updating     bool
	ownNames     []string
	ownProblem   string
	// those that are on their way out
	removingNames []string

	reportRead    sidecarRead
	reportOn      sidecarSkillLibrarySwitch
	reportWaiting *SidecarMissingCommandsReport
	reportsSent   *SidecarMissingCommandsReportList

	errorActId string
	errorKey   string
	errorId    string
	errorText  string
}

func (self *sidecarSkillLibraryState) canSetLibraryOn() bool {
	return (self.library.isWanted() || self.library.stateId == SidecarSkillLibraryDeleted) && !self.deleting
}

func (self *sidecarSkillLibraryState) canDelete() bool {
	return self.library.isWanted() && !self.deleting
}

func (self *sidecarSkillLibraryState) canBringBack() bool {
	return self.library.stateId == SidecarSkillLibraryDeleted && !self.bringingBack
}

// It comes by itself, so only one that is held up is worth asking for.
func (self *sidecarSkillLibraryState) canUpdate() bool {
	return (self.library.stateId == SidecarSkillLibraryWaiting || self.library.stateId == SidecarSkillLibraryComing && self.library.problemText != "") &&
		!self.updating && !self.deleting
}

func (self *sidecarSkillLibraryState) canSetReportOn() bool {
	return self.reportRead.hidden == "" && self.reportRead.answered
}

func (self *sidecarSkillLibraryState) clearError() {
	self.errorActId, self.errorKey, self.errorId, self.errorText = "", "", "", ""
}

// The tunables of the page.
type sidecarSkillLibrarySettings struct {
	// The time between two reads of a library that is on its way: soon enough that
	// the person sees it get there.
	RefreshInterval time.Duration
	// The same for the person's own skills, while they can't be read.
	OwnRetryInterval time.Duration
}

func defaultSidecarSkillLibrarySettings() *sidecarSkillLibrarySettings {
	return &sidecarSkillLibrarySettings{
		RefreshInterval:  3 * time.Second,
		OwnRetryInterval: 15 * time.Second,
	}
}

// It is safe for concurrent use.
type SidecarSkillLibraryViewController struct {
	*sidecarView[sidecarSkillLibraryState]
	source   sidecarSkillLibrarySource
	settings *sidecarSkillLibrarySettings

	// the rest is the view's goroutine's
	reader  *sidecarReader[sidecarSkillLibraryState, *sidecarSkillLibraryRead]
	reports *sidecarReader[sidecarSkillLibraryState, *sidecarMissingCommandsRead]
	// the pause before what isn't here yet is read again
	refreshes sidecarViewAsks
	// each kind apart: a download that is out holds up nothing else
	switches sidecarViewSends
	keeps    sidecarViewSends
	updates  sidecarViewSends
	removes  sidecarViewSends
}

// Opens the skills of this device and the report of missing commands, for the
// member signed in to api.
func (self *Sidecar) OpenSkillLibraryViewController(api *Api) *SidecarSkillLibraryViewController {
	return newSidecarSkillLibraryViewController(self.ctx, newSidecarSkillLibrarySource(self, api), defaultSidecarViewSettings(), defaultSidecarSkillLibrarySettings())
}

func newSidecarSkillLibraryViewController(ownerCtx context.Context, source sidecarSkillLibrarySource, viewSettings *sidecarViewSettings, settings *sidecarSkillLibrarySettings) *SidecarSkillLibraryViewController {
	self := &SidecarSkillLibraryViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarSkillLibraryState{reportsSent: NewSidecarMissingCommandsReportList()}, sidecarViewHooks[sidecarSkillLibraryState]{
		member: source,
		left: func(state *sidecarSkillLibraryState) {
			state.read.hidden = SidecarReadNotAllowed
			state.reportRead.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reader.ask(false)
			self.reports.ask(false)
		},
		forget: func(state *sidecarSkillLibraryState) {
			if state.read.hidden != "" {
				state.library, state.libraryOn, state.ownNames, state.ownProblem = sidecarSkillLibraryHeld{}, sidecarSkillLibrarySwitch{}, nil, ""
			}
			if state.reportRead.hidden != "" {
				state.reportOn, state.reportWaiting, state.reportsSent = sidecarSkillLibrarySwitch{}, nil, NewSidecarMissingCommandsReportList()
			}
		},
	})
	self.reader = &sidecarReader[sidecarSkillLibraryState, *sidecarSkillLibraryRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillLibraryState) *sidecarRead { return &state.read },
		read:   source.skills,
		set: func(state *sidecarSkillLibraryState, answer *sidecarSkillLibraryRead) bool {
			state.library, state.libraryOn.saved = answer.library, answer.on
			if state.ownProblem = answer.ownProblemText; state.ownProblem == "" {
				state.ownNames = answer.ownNames
			}
			return false
		},
		done: func(error) {
			if state := self.current(); state.library.isExpected() {
				self.refreshLater(self.settings.RefreshInterval)
			} else if state.ownProblem != "" {
				self.refreshLater(self.settings.OwnRetryInterval)
			}
		},
	}
	self.reports = &sidecarReader[sidecarSkillLibraryState, *sidecarMissingCommandsRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillLibraryState) *sidecarRead { return &state.reportRead },
		read:   source.missing,
		set: func(state *sidecarSkillLibraryState, answer *sidecarMissingCommandsRead) bool {
			state.reportOn.saved, state.reportWaiting = answer.on, answer.waiting
			state.reportsSent = NewSidecarMissingCommandsReportList()
			state.reportsSent.addAll(answer.sent...)
			return false
		},
	}
	return self
}

// The page reads by itself here, which is no use of the person's keychain.
func (self *SidecarSkillLibraryViewController) refreshLater(wait time.Duration) {
	self.asking(true, func() {
		sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
			return true, sidecarViewWait(ctx, wait)
		}, func(_ bool, err error) {
			if err == nil {
				self.reader.ask(false)
			}
		})
	})
}

func (self *SidecarSkillLibraryViewController) AddListener(listener SidecarSkillLibraryListener) Sub {
	return self.listen(listener.SkillLibraryChanged)
}

func (self *SidecarSkillLibraryViewController) GetSnapshot() *SidecarSkillLibrarySnapshot {
	return self.GetSnapshotSince(0)
}

func (self *SidecarSkillLibraryViewController) GetSnapshotSince(version int64) *SidecarSkillLibrarySnapshot {
	state, nowVersion, _ := self.since(version)
	ownSkills := NewSidecarOwnSkillList()
	for _, name := range state.ownNames {
		ownSkills.Add(&SidecarOwnSkill{Key: name, Name: sidecarViewLine(name), Removing: slices.Contains(state.removingNames, name)})
	}
	return &SidecarSkillLibrarySnapshot{
		Version: nowVersion, Read: state.read.snapshot(),
		LibraryStateId: state.library.stateId, LibraryOn: state.libraryOn.on(), CanSetLibraryOn: state.canSetLibraryOn(),
		SkillCount: state.library.skillCount, MadeAtMillis: state.library.madeAtMillis, ByteCount: state.library.byteCount, ProblemText: state.library.problemText,
		CanDelete: state.canDelete(), Deleting: state.deleting, CanBringBack: state.canBringBack(), BringingBack: state.bringingBack,
		CanUpdate: state.canUpdate(), Updating: state.updating, OwnSkills: ownSkills, OwnProblemText: state.ownProblem,
		ReportRead: state.reportRead.snapshot(), ReportOn: state.reportOn.on(), CanSetReportOn: state.canSetReportOn(),
		ReportWaiting: state.reportWaiting, ReportsSent: state.reportsSent,
		ErrorActId: state.errorActId, ErrorKey: state.errorKey, ErrorId: state.errorId, ErrorText: state.errorText,
	}
}

// Reads all of it again: the person's pull or Retry.
func (self *SidecarSkillLibraryViewController) Refresh() {
	self.do(func() {
		if !self.stopped {
			self.reader.ask(true)
			self.reports.ask(true)
		}
	})
}

// Takes back what the last act said.
func (self *SidecarSkillLibraryViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarSkillLibraryState) {
			state.clearError()
		})
	})
}

// Drops the read that is out, which may be of before an act, and reads again.
func sidecarSkillLibraryAgain[T any](reader *sidecarReader[sidecarSkillLibraryState, T]) {
	reader.drop()
	reader.ask(false)
}

// Does what the person asked for, one after another of its kind. begin sets that it
// is out, and end that it is not, and what is so now where it was done.
func (self *SidecarSkillLibraryViewController) act(
	actId string,
	key string,
	sends *sidecarViewSends,
	begin func(state *sidecarSkillLibraryState),
	write func(ctx context.Context) error,
	end func(state *sidecarSkillLibraryState, isDone bool),
	again func(),
) {
	self.change(func(state *sidecarSkillLibraryState) {
		state.clearError()
		begin(state)
	})
	sidecarViewSend(self.sidecarView, sends, func(ctx context.Context) (bool, error) {
		return true, write(ctx)
	}, func(_ bool, err error) {
		self.change(func(state *sidecarSkillLibraryState) {
			end(state, err == nil)
			switch {
			case err != nil:
				state.errorActId, state.errorKey = actId, key
				state.errorId, state.errorText = sidecarSkillLibraryErrorOf(err)
			case state.errorActId == actId && state.errorKey == key:
				// one before it failed, and this one is what the person wanted last
				state.clearError()
			}
		})
		again()
	})
}

func sidecarSkillLibraryErrorOf(err error) (id string, text string) {
	var readError *sidecarReadError
	switch {
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err), ""
	case sidecarIsOffline(err):
		return SidecarStaleOffline, ""
	case errors.As(err, &readError) && readError.id != "":
		return readError.id, ""
	}
	return SidecarSkillLibraryErrorFailed, sidecarViewLine(err.Error())
}

func (self *SidecarSkillLibraryViewController) setSwitch(
	actId string,
	on bool,
	switchOf func(state *sidecarSkillLibraryState) *sidecarSkillLibrarySwitch,
	write func(ctx context.Context, on bool) error,
	again func(),
) {
	if switchOf(self.current()).on() == on {
		return
	}
	set := &on
	self.act(actId, "", &self.switches, func(state *sidecarSkillLibraryState) {
		switchOf(state).set = set
	}, func(ctx context.Context) error {
		return write(ctx, on)
	}, func(state *sidecarSkillLibraryState, isDone bool) {
		held := switchOf(state)
		if isDone {
			held.saved = on
		}
		if held.set == set {
			held.set = nil
		}
	}, again)
}

// Sets whether new sessions on this device use the library. On brings it, where it
// isn't here yet.
func (self *SidecarSkillLibraryViewController) SetLibraryOn(on bool) {
	self.do(func() {
		if self.current().canSetLibraryOn() {
			self.setSwitch(SidecarSkillLibraryActSetOn, on, func(state *sidecarSkillLibraryState) *sidecarSkillLibrarySwitch {
				return &state.libraryOn
			}, self.source.setLibraryOn, self.readSkills)
		}
	})
}

// Sets whether new sessions on this device report the commands that ur bash is
// missing. Off drops what wasn't sent.
func (self *SidecarSkillLibraryViewController) SetReportOn(on bool) {
	self.do(func() {
		if self.current().canSetReportOn() {
			self.setSwitch(SidecarSkillLibraryActSetReport, on, func(state *sidecarSkillLibraryState) *sidecarSkillLibrarySwitch {
				return &state.reportOn
			}, self.source.setMissingOn, func() {
				sidecarSkillLibraryAgain(self.reports)
			})
		}
	})
}

func (self *SidecarSkillLibraryViewController) readSkills() {
	sidecarSkillLibraryAgain(self.reader)
}

// Takes the library off this device, or ends its download, until the person wants it
// back. Their own skills stay.
func (self *SidecarSkillLibraryViewController) DeleteLibrary() {
	self.do(func() {
		if !self.current().canDelete() {
			return
		}
		self.act(SidecarSkillLibraryActDelete, "", &self.keeps, func(state *sidecarSkillLibraryState) {
			state.deleting = true
		}, func(ctx context.Context) error {
			return self.source.setKept(ctx, false)
		}, func(state *sidecarSkillLibraryState, isDone bool) {
			state.deleting = false
			if isDone {
				// new sessions don't use one that isn't there
				state.libraryOn.saved = false
				state.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryDeleted}
			}
		}, self.readSkills)
	})
}

// Has the library come to this device, the first time or after it was deleted.
func (self *SidecarSkillLibraryViewController) BringLibraryBack() {
	self.do(func() {
		if !self.current().canBringBack() {
			return
		}
		self.act(SidecarSkillLibraryActBringBack, "", &self.keeps, func(state *sidecarSkillLibraryState) {
			state.bringingBack = true
		}, func(ctx context.Context) error {
			return self.source.setKept(ctx, true)
		}, func(state *sidecarSkillLibraryState, isDone bool) {
			state.bringingBack = false
			if isDone {
				state.library = sidecarSkillLibraryHeld{stateId: SidecarSkillLibraryComing}
			}
		}, self.readSkills)
	})
}

// Downloads a library that is held up now, by any connection: the person's Try
// again, or their word that it may cost them. It goes on when the page closes.
func (self *SidecarSkillLibraryViewController) UpdateLibrary() {
	self.do(func() {
		if !self.current().canUpdate() {
			return
		}
		self.act(SidecarSkillLibraryActUpdate, "", &self.updates, func(state *sidecarSkillLibraryState) {
			state.updating = true
		}, func(ctx context.Context) error {
			err := self.source.update(ctx)
			if state := self.current(); err != nil && (state.deleting || state.library.stateId == SidecarSkillLibraryDeleted) {
				// the person ended it
				return nil
			}
			return err
		}, func(state *sidecarSkillLibraryState, isDone bool) {
			state.updating = false
		}, self.readSkills)
	})
}

// Takes one of the person's own skills (SidecarOwnSkill.Key) away for good, on all
// their devices. The app asks them first: this is their word.
func (self *SidecarSkillLibraryViewController) RemoveOwnSkill(key string) {
	self.do(func() {
		state := self.current()
		if !slices.Contains(state.ownNames, key) || slices.Contains(state.removingNames, key) {
			return
		}
		without := func(names []string) []string {
			return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == key })
		}
		self.act(SidecarSkillLibraryActRemoveSkill, key, &self.removes, func(state *sidecarSkillLibraryState) {
			state.removingNames = append(slices.Clone(state.removingNames), key)
		}, func(ctx context.Context) error {
			return self.source.removeOwn(ctx, key)
		}, func(state *sidecarSkillLibraryState, isDone bool) {
			state.removingNames = without(state.removingNames)
			if isDone {
				state.ownNames = without(state.ownNames)
			}
		}, self.readSkills)
	})
}

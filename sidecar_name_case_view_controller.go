//go:build !ios_extension && !sidecar_page

package sdk

// sidecar_name_case_view_controller.go -- one case about a network name (DESIGN-NAMES.md sections 3 to 5;
// DESIGN-UI.md N5): what is asked, until when, the answer, the decision with its reasons and the appeal.
//
//   - The person reads their own side: their words, URnetwork's words to them, and of the other side the public links
//     alone. The server sends no more.
//   - One text field serves the answer and the appeal, whichever is open. It needs the box that says who reads it.
//   - A press is sent once under an id of its own. After a lost answer the same press may be sent again, and does
//     nothing twice.
//   - Somebody without an account opens their case with the key in their mail's link. It is a secret and is in no
//     snapshot.
//
// Every method is safe for concurrent use.

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

// Hears the snapshot change. On a Go thread, so hop to the UI's.
type SidecarNameCaseViewListener interface {
	NameCaseChanged()
}

// What the text field is for (SidecarNameCaseSnapshot.WritesId).
const (
	SidecarNameWritesNone = ""
	// the holder's answer, or what a claimant was asked for
	SidecarNameWritesAnswer = "answer"
	SidecarNameWritesAppeal = "appeal"
)

// The case as it is now. Immutable.
type SidecarNameCaseSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	Id      string            `json:"id"`
	// written by a person
	Name string `json:"name"`
	// SidecarNameCase* values
	KindId  string `json:"kind_id"`
	RoleId  string `json:"role_id"`
	StateId string `json:"state_id"`
	// the claim's ground and what it names, "" where the case has none
	GroundId   string `json:"ground_id"`
	Mark       string `json:"mark"`
	MarkOffice string `json:"mark_office"`
	MarkNumber string `json:"mark_number"`
	// what both sides see: pages, to open in the browser after a tap
	Links *StringList `json:"links"`
	// for a claimant whose own name it is: put this on the official page the claim links to; "" for none
	ProfileToken string `json:"profile_token"`

	OpenedAtMillis int64 `json:"opened_at_millis"`
	AnswerByMillis int64 `json:"answer_by_millis"`
	DecideByMillis int64 `json:"decide_by_millis"`
	AppealByMillis int64 `json:"appeal_by_millis"`

	// oldest first: those the search leaves
	Entries *SidecarNameCaseEntryList `json:"entries"`
	// all of them, a SidecarNameSize* value by their number, and the search
	EntryCount int64                `json:"entry_count"`
	SizeId     string               `json:"size_id"`
	Query      string               `json:"query"`
	Decision   *SidecarNameDecision `json:"decision"`
	Appeal     *SidecarNameAppeal   `json:"appeal"`

	// a SidecarNameWrites* value: what the text field is for now
	WritesId string `json:"writes_id"`
	// the characters left, and why the text can't go: SidecarNameErrorLink
	LeftOver    int64  `json:"left_over"`
	TextErrorId string `json:"text_error_id"`
	Accepted    bool   `json:"accepted"`
	CanSend     bool   `json:"can_send"`
	// empty the fields each time SentVersion rises
	SentVersion int64 `json:"sent_version"`
	// seven days more to answer, once
	CanExtend   bool `json:"can_extend"`
	Extended    bool `json:"extended"`
	CanWithdraw bool `json:"can_withdraw"`
	// a name that was given to a claimant who had no network waits until TakeByMillis, 0 for none. CanTake: whoever is
	// signed in can have it for their network now
	TakeByMillis int64 `json:"take_by_millis"`
	CanTake      bool  `json:"can_take"`

	Working      bool   `json:"working"`
	ErrorId      string `json:"error_id"`
	ErrorMessage string `json:"error_message"`
}

type SidecarNameCaseEntry struct {
	Id         string `json:"id"`
	TimeMillis int64  `json:"time_millis"`
	// SidecarNameCaseBy* and SidecarNameCaseEntry* values
	ById   string `json:"by_id"`
	KindId string `json:"kind_id"`
	// written by a person, "" where the kind says it all
	Text  string      `json:"text"`
	Links *StringList `json:"links"`
	// a SidecarNameStage* value, and whether it is the first shown of its stage: with medium and large its heading is over it
	StageId     string `json:"stage_id"`
	StartsStage bool   `json:"starts_stage"`
}

// A case's stages.
const (
	// until its holder was told
	SidecarNameStageClaim = "claim"
	// the holder's time to answer
	SidecarNameStageAnswer = "answer"
	// from the decision on
	SidecarNameStageDecision = "decision"
	// from the appeal on
	SidecarNameStageAppeal = "appeal"
)

type SidecarNameCaseEntryList struct {
	exportedList[*SidecarNameCaseEntry]
}

type SidecarNameDecision struct {
	// a SidecarNameDecision* value
	OutcomeId  string `json:"outcome_id"`
	Reason     string `json:"reason"`
	TimeMillis int64  `json:"time_millis"`
	// when the name moves, 0 where it stays, or moved already
	MoveAtMillis int64 `json:"move_at_millis"`
}

type SidecarNameAppeal struct {
	// SidecarNameCaseByYou or SidecarNameCaseByOther
	ById       string `json:"by_id"`
	Text       string `json:"text"`
	TimeMillis int64  `json:"time_millis"`
	// nil while another person reads it
	Decision *SidecarNameDecision `json:"decision"`
}

type sidecarNameCaseSource interface {
	read(ctx context.Context) (*nameApiCase, error)
	act(ctx context.Context, args *nameApiCaseActArgs) (*nameApiCase, error)
}

type sidecarNameCaseState struct {
	read  sidecarRead
	about *nameApiCase

	query       string
	length      int
	textErrorId string
	accepted    bool
	sentVersion int64
	working     bool
	err         *nameApiError
}

// The controller. Safe for concurrent use.
type SidecarNameCaseViewController struct {
	*sidecarView[sidecarNameCaseState]
	source   sidecarNameCaseSource
	settings *sidecarNamePageSettings
	random   func() (string, error)

	// the goroutine's own
	reader *sidecarReader[sidecarNameCaseState, *nameApiCase]
	sends  sidecarViewSends
	text   string
	links  string
	// the press whose answer was lost, to be sent again as the same one
	lost *nameApiCaseActArgs
}

// The case with caseId of whoever is signed in to this Api. caseKey is "" there, and the key of the link in the mail for
// somebody who claimed a name without an account. Close it with the page.
func (self *Api) OpenSidecarNameCaseViewController(caseId string, caseKey string) *SidecarNameCaseViewController {
	var member sidecarViewMember
	if caseKey == "" {
		member = newSidecarSupportFormMember(self)
	}
	return newSidecarNameCaseViewController(self.ctx, member, &sidecarNameCaseApi{api: self, caseId: caseId, caseKey: caseKey}, defaultSidecarNamePageSettings())
}

func newSidecarNameCaseViewController(ctx context.Context, member sidecarViewMember, source sidecarNameCaseSource, settings *sidecarNamePageSettings) *SidecarNameCaseViewController {
	self := &SidecarNameCaseViewController{source: source, settings: settings, random: sidecarNameRandom}
	self.sidecarView = newSidecarView(ctx, defaultSidecarViewSettings(), sidecarNameCaseState{}, sidecarViewHooks[sidecarNameCaseState]{
		member: member,
		left: func(state *sidecarNameCaseState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed, id: SidecarNameErrorNoCase}, time.Time{})
		},
		start: func() { self.reader.ask(true) },
	})
	self.reader = &sidecarReader[sidecarNameCaseState, *nameApiCase]{
		view:   self.sidecarView,
		readOf: func(state *sidecarNameCaseState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*nameApiCase, error) {
			nameCase, err := self.source.read(ctx)
			if err != nil {
				return nil, nameReadError(err)
			}
			return nameCase, nil
		},
		set: func(state *sidecarNameCaseState, nameCase *nameApiCase) bool {
			state.about = nameCase
			return false
		},
	}
	return self
}

func (self *SidecarNameCaseViewController) AddListener(listener SidecarNameCaseViewListener) Sub {
	return self.listen(listener.NameCaseChanged)
}

func (self *SidecarNameCaseViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// The fields as they are typed: the text, the links one to a line, and the box that says who reads it.
func (self *SidecarNameCaseViewController) SetText(text string, links string, accepted bool) {
	self.do(func() {
		if text != self.text || links != self.links {
			self.lost = nil
		}
		self.text, self.links = text, links
		self.change(func(state *sidecarNameCaseState) {
			state.length, state.accepted, state.textErrorId = utf8.RuneCountInString(strings.TrimSpace(text)), accepted, ""
			if _, ok := sidecarNameLinks(links); !ok {
				state.textErrorId = SidecarNameErrorLink
			}
		})
	})
}

// The search over the case's messages, for a long one.
func (self *SidecarNameCaseViewController) SetQuery(text string) {
	self.do(func() {
		self.change(func(state *sidecarNameCaseState) { state.query = strings.TrimSpace(text) })
	})
}

func (self *sidecarNameCaseState) writes() string {
	switch {
	case self.about == nil:
		return SidecarNameWritesNone
	case self.about.CanAnswer:
		return SidecarNameWritesAnswer
	case self.about.CanAppeal:
		return SidecarNameWritesAppeal
	}
	return SidecarNameWritesNone
}

func (self *sidecarNameCaseState) canSend(settings *sidecarNamePageSettings) bool {
	return self.writes() != SidecarNameWritesNone && !self.working && self.accepted && self.textErrorId == "" &&
		0 < self.length && self.length <= settings.TextMaxLength
}

// Sends the text as what the snapshot said it is, a SidecarNameWrites* value.
func (self *SidecarNameCaseViewController) Send(writesId string) {
	self.do(func() {
		state := self.current()
		if writesId == SidecarNameWritesNone || state.writes() != writesId || !state.canSend(self.settings) {
			return
		}
		links, _ := sidecarNameLinks(self.links)
		self.act(writesId, strings.TrimSpace(self.text), links)
	})
}

// Asks for seven days more to answer, which is given once.
func (self *SidecarNameCaseViewController) Extend() {
	self.do(func() {
		if state := self.current(); state.about != nil && state.about.CanExtend && !state.working {
			self.act("extend", "", nil)
		}
	})
}

// Takes the person's own claim back, after the app asked. The case closes.
func (self *SidecarNameCaseViewController) Withdraw() {
	self.do(func() {
		if state := self.current(); state.about != nil && state.about.CanWithdraw && !state.working {
			self.act("withdraw", "", nil)
		}
	})
}

// Gives the name that waits to the network that is signed in, after the app asked. Its present name goes.
func (self *SidecarNameCaseViewController) Take() {
	self.do(func() {
		if state := self.current(); state.about != nil && state.about.CanTake && !state.working {
			self.act("take", "", nil)
		}
	})
}

func (self *SidecarNameCaseViewController) act(act string, text string, links []string) {
	args := self.lost
	if args == nil || args.Act != act {
		actId, err := self.random()
		if err != nil {
			return
		}
		args = &nameApiCaseActArgs{Act: act, ActId: actId, Text: text, Links: links, DisclosureVersion: SidecarNamesDisclosureVersion}
	}
	self.lost = nil
	self.change(func(state *sidecarNameCaseState) { state.working, state.err = true, nil })
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (*nameApiCase, error) {
		return self.source.act(ctx, args)
	}, func(nameCase *nameApiCase, err error) {
		refusal := nameErrorOf(err)
		if refusal != nil && refusal.Code == SidecarNameErrorUnknown {
			self.lost = args
		}
		writes := act == SidecarNameWritesAnswer || act == SidecarNameWritesAppeal
		if refusal == nil && writes {
			self.text, self.links = "", ""
		}
		self.change(func(state *sidecarNameCaseState) {
			state.working, state.err = false, refusal
			if refusal == nil {
				state.about = nameCase
				if writes {
					state.length, state.accepted = 0, false
					state.sentVersion += 1
				}
			}
		})
		if refusal != nil {
			self.reader.ask(false)
		}
	})
}

func (self *SidecarNameCaseViewController) GetSnapshot() *SidecarNameCaseSnapshot {
	return self.GetSnapshotSince(0)
}

// The whole snapshot, whatever version the app holds.
func (self *SidecarNameCaseViewController) GetSnapshotSince(version int64) *SidecarNameCaseSnapshot {
	state, now, _ := self.since(version)
	return state.snapshot(now, self.settings)
}

func (self *sidecarNameCaseState) snapshot(version int64, settings *sidecarNamePageSettings) *SidecarNameCaseSnapshot {
	snapshot := &SidecarNameCaseSnapshot{
		Version: version, Read: self.read.snapshot(), Links: NewStringList(),
		Entries:  &SidecarNameCaseEntryList{exportedList: *newExportedList[*SidecarNameCaseEntry]()},
		WritesId: self.writes(), LeftOver: int64(settings.TextMaxLength - self.length), TextErrorId: self.textErrorId,
		Accepted: self.accepted, CanSend: self.canSend(settings), SentVersion: self.sentVersion, Working: self.working,
	}
	if self.err != nil {
		snapshot.ErrorId, snapshot.ErrorMessage = self.err.Code, self.err.Message
	}
	nameCase := self.about
	if nameCase == nil {
		return snapshot
	}
	snapshot.Id, snapshot.Name, snapshot.KindId, snapshot.RoleId, snapshot.StateId = nameCase.CaseId, nameCase.Name, nameCase.Kind, nameCase.Role, nameCase.State
	snapshot.GroundId, snapshot.Mark, snapshot.MarkOffice, snapshot.MarkNumber = nameCase.Ground, nameCase.Mark, nameCase.MarkOffice, nameCase.MarkNumber
	snapshot.Links = sidecarStringListOf(nameCase.Links)
	snapshot.ProfileToken = nameCase.ProfileToken
	snapshot.OpenedAtMillis, snapshot.AnswerByMillis = nameCase.CreateMs, nameCase.AnswerByMs
	snapshot.DecideByMillis, snapshot.AppealByMillis = nameCase.DecideByMs, nameCase.AppealByMs
	snapshot.CanExtend, snapshot.Extended = nameCase.CanExtend && !self.working, nameCase.Extended
	snapshot.CanWithdraw = nameCase.CanWithdraw && !self.working
	snapshot.TakeByMillis, snapshot.CanTake = nameCase.TakeByMs, nameCase.CanTake && !self.working
	snapshot.EntryCount, snapshot.SizeId, snapshot.Query = int64(len(nameCase.Entries)), sidecarNameSize(len(nameCase.Entries)), self.query
	query, stage, shownStage := strings.ToLower(self.query), SidecarNameStageClaim, ""
	for _, entry := range nameCase.Entries {
		switch {
		case nameCase.Appeal != nil && nameCase.Appeal.TimeMs <= entry.TimeMs:
			stage = SidecarNameStageAppeal
		case nameCase.Decision != nil && nameCase.Decision.TimeMs <= entry.TimeMs:
			stage = SidecarNameStageDecision
		case entry.Kind == SidecarNameCaseEntryNotice:
			stage = SidecarNameStageAnswer
		}
		if !strings.Contains(strings.ToLower(entry.Text+"\n"+strings.Join(entry.Links, "\n")), query) {
			continue
		}
		snapshot.Entries.Add(&SidecarNameCaseEntry{
			Id: entry.EntryId, TimeMillis: entry.TimeMs, ById: entry.By, KindId: entry.Kind, Text: entry.Text, Links: sidecarStringListOf(entry.Links),
			StageId: stage, StartsStage: stage != shownStage,
		})
		shownStage = stage
	}
	snapshot.Decision = nameCase.Decision.snapshot()
	if appeal := nameCase.Appeal; appeal != nil {
		snapshot.Appeal = &SidecarNameAppeal{ById: appeal.By, Text: appeal.Text, TimeMillis: appeal.TimeMs, Decision: appeal.Decision.snapshot()}
	}
	return snapshot
}

func (self *nameApiDecision) snapshot() *SidecarNameDecision {
	if self == nil {
		return nil
	}
	return &SidecarNameDecision{OutcomeId: self.Outcome, Reason: self.Reason, TimeMillis: self.TimeMs, MoveAtMillis: self.MoveMs}
}

type sidecarNameCaseApi struct {
	api     *Api
	caseId  string
	caseKey string
}

func (self *sidecarNameCaseApi) answer(result *nameApiCaseResult, err error) (*nameApiCase, error) {
	if err != nil {
		return nil, err
	}
	if result.Error != nil {
		return nil, result.Error
	}
	if result.Case == nil {
		return nil, &nameApiError{Code: SidecarNameErrorNoCase}
	}
	return result.Case, nil
}

func (self *sidecarNameCaseApi) read(ctx context.Context) (*nameApiCase, error) {
	return self.answer(nameApiPost(ctx, self.api, nameRouteCase, &nameApiCaseArgs{CaseId: self.caseId, CaseKey: self.caseKey}, &nameApiCaseResult{}))
}

func (self *sidecarNameCaseApi) act(ctx context.Context, args *nameApiCaseActArgs) (*nameApiCase, error) {
	sent := *args
	sent.CaseId, sent.CaseKey = self.caseId, self.caseKey
	return self.answer(nameApiPost(ctx, self.api, nameRouteCaseAct, &sent, &nameApiCaseResult{}))
}

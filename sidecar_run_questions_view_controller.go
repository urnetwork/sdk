//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_run_questions_view_controller.go -- what an agent asks the person in a run (DESIGN-UI.md's T32), and what each
// question came to.
//
// The list of what waits is the harness's: an event only says to read it again, and nothing can be answered that the
// last read did not hold. What the person chose is kept here until it is sent. It is sent once, for the question as it
// was shown. A question is never answered by silence, and never by this controller: a choice the run took by itself is
// shown as its own.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Where a question stands (SidecarRunQuestion.State). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarRunQuestionWaiting = "waiting"
	// the answer is on its way
	SidecarRunQuestionSending = "sending"
	// the person answered it, here or elsewhere
	SidecarRunQuestionAnswered = "answered"
	// the run took what it had recommended: nobody was there, or nobody answered in time
	SidecarRunQuestionDecided = "decided"
	// the agent settled it itself. Why says how
	SidecarRunQuestionWithdrawn = "withdrawn"
	SidecarRunQuestionCanceled  = "canceled"
)

// Why an answer was not taken (SidecarRunQuestion.FailedReason).
const (
	SidecarRunQuestionFailed  = "failed"
	SidecarRunQuestionOffline = "offline"
	// it is not the question that was shown, or it waits no more. What it is now is shown
	SidecarRunQuestionChanged = "changed"
)

// The most bytes of an answer the person writes, as the run takes it.
const SidecarRunQuestionOtherByteCount = 2048

// One choice. A model's text.
type SidecarRunQuestionOption struct {
	// for Choose. It is not the option's place: the recommended one is first
	Option      int    `json:"option"`
	Label       string `json:"label"`
	Description string `json:"description"`
	// "" for none. It may have several lines
	Preview     string `json:"preview"`
	Recommended bool   `json:"recommended"`
	Chosen      bool   `json:"chosen"`
}

type SidecarRunQuestionOptionList struct {
	exportedList[*SidecarRunQuestionOption]
}

func NewSidecarRunQuestionOptionList() *SidecarRunQuestionOptionList {
	return &SidecarRunQuestionOptionList{
		exportedList: *newExportedList[*SidecarRunQuestionOption](),
	}
}

// One thing asked. A model's text but Other, which the person writes in place of a choice.
type SidecarRunQuestionPart struct {
	Header   string `json:"header"`
	Question string `json:"question"`
	// more than one can be chosen
	Multiple    bool                          `json:"multiple"`
	Options     *SidecarRunQuestionOptionList `json:"options"`
	OtherChosen bool                          `json:"other_chosen"`
	Other       string                        `json:"other"`
}

type SidecarRunQuestionPartList struct {
	exportedList[*SidecarRunQuestionPart]
}

func NewSidecarRunQuestionPartList() *SidecarRunQuestionPartList {
	return &SidecarRunQuestionPartList{
		exportedList: *newExportedList[*SidecarRunQuestionPart](),
	}
}

// What one part came to: the labels chosen, or what the person wrote.
type SidecarRunQuestionAnswer struct {
	Header string      `json:"header"`
	Labels *StringList `json:"labels"`
	Other  string      `json:"other"`
}

type SidecarRunQuestionAnswerList struct {
	exportedList[*SidecarRunQuestionAnswer]
}

func NewSidecarRunQuestionAnswerList() *SidecarRunQuestionAnswerList {
	return &SidecarRunQuestionAnswerList{
		exportedList: *newExportedList[*SidecarRunQuestionAnswer](),
	}
}

// One card.
type SidecarRunQuestion struct {
	// the question's id, for its place in the run
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// a SidecarRunQuestion* state
	State string `json:"state"`
	// the enclave its agent runs in, "" for none
	Enclave string `json:"enclave"`
	// the run read outside content before it asked
	Tainted bool `json:"tainted"`
	// the agent goes on meanwhile with what the answer does not change
	Working        bool  `json:"working"`
	AskedAtMillis  int64 `json:"asked_at_millis"`
	DeadlineMillis int64 `json:"deadline_millis"`

	Parts *SidecarRunQuestionPartList `json:"parts"`
	// choosing an option sends it: there is one part, and one choice
	OneTap bool `json:"one_tap"`
	// each part has an answer that can be sent
	CanSend bool `json:"can_send"`
	// each part has a recommended choice, and they can be sent
	CanSendRecommended bool   `json:"can_send_recommended"`
	FailedReason       string `json:"failed_reason"`

	// what it came to. Empty while it waits, and for one that came to nothing
	Answers *SidecarRunQuestionAnswerList `json:"answers"`
	// of one withdrawn, in the model's words
	Why string `json:"why"`
}

type SidecarRunQuestionList struct {
	exportedList[*SidecarRunQuestion]
}

func NewSidecarRunQuestionList() *SidecarRunQuestionList {
	return &SidecarRunQuestionList{
		exportedList: *newExportedList[*SidecarRunQuestion](),
	}
}

// The run's questions. Immutable. Version rises with every change.
type SidecarRunQuestionsSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	AgentId string            `json:"agent_id"`
	RunId   string            `json:"run_id"`
	// as they were asked, the ones that wait among those settled
	Questions    *SidecarRunQuestionList `json:"questions"`
	WaitingCount int                     `json:"waiting_count"`
}

type SidecarRunQuestionsListener interface {
	RunQuestionsChanged()
}

// The tunables of the questions.
type sidecarRunQuestionsSettings struct {
	// The most settled questions kept, the newest. 40 is more than a long run asks, and small in memory.
	SettledCount int
	View         *sidecarViewSettings
}

func defaultSidecarRunQuestionsSettings() *sidecarRunQuestionsSettings {
	return &sidecarRunQuestionsSettings{
		SettledCount: 40,
		View:         defaultSidecarViewSettings(),
	}
}

type sidecarRunQuestionOption struct {
	label       string
	description string
	preview     string
}

type sidecarRunQuestionPart struct {
	header   string
	question string
	options  []sidecarRunQuestionOption
	multiple bool
	// the index of one, -1 for none
	recommended int
}

// A question as it was asked. Immutable.
type sidecarRunQuestionAsked struct {
	id    string
	runId string
	// all of it, to see that it is still the same
	content        string
	parts          []sidecarRunQuestionPart
	enclave        string
	attended       bool
	tainted        bool
	working        bool
	askedAtMillis  int64
	deadlineMillis int64
}

// The answer to one part: choices, as indexes of its options, or the person's own words.
type sidecarRunQuestionAnswer struct {
	choices []int
	isOther bool
	other   string
}

// What a question came to, as the harness told it.
type sidecarRunQuestionResult struct {
	id    string
	runId string
	// a SidecarRunQuestion* state, and for a decided one whether it was for the time
	state    string
	timedOut bool
	answers  []sidecarRunQuestionAnswer
	why      string
}

// What waits in an agent's run now.
type sidecarRunQuestionsRead struct {
	runId   string
	waiting []*sidecarRunQuestionAsked
}

// What a source tells as it happens. Any goroutine may call them.
type sidecarRunQuestionsWatch struct {
	asked func(question *sidecarRunQuestionAsked)
	came  func(result *sidecarRunQuestionResult)
	// the run may be another one, or something was missed
	changed func()
}

// The question waits no more, or it is not what was shown.
var errSidecarRunQuestionChanged = errors.New("the question changed since it was shown")

// Where the questions are.
type sidecarRunQuestionsSource interface {
	read(ctx context.Context, agentId string) (*sidecarRunQuestionsRead, error)
	// answers question if it still waits as it was asked, with one answer for each part
	answer(ctx context.Context, agentId string, question *sidecarRunQuestionAsked, answers []sidecarRunQuestionAnswer) error
	watch(agentId string, watch *sidecarRunQuestionsWatch) Sub
}

// A question and what the person did with it. Immutable: a change is another value.
type sidecarRunQuestionEntry struct {
	question *sidecarRunQuestionAsked
	version  int64
	// the last read held it
	waiting      bool
	sending      bool
	failedReason string
	draft        []sidecarRunQuestionAnswer
	result       *sidecarRunQuestionResult
}

func (self *sidecarRunQuestionEntry) shows() bool {
	return self.waiting || self.sending || self.result != nil
}

type sidecarRunQuestionsState struct {
	read    sidecarRead
	agentId string
	runId   string
	// in the order asked
	entries []*sidecarRunQuestionEntry
}

func (self *sidecarRunQuestionsState) entry(id string) (int, *sidecarRunQuestionEntry) {
	for i, entry := range self.entries {
		if entry.question.id == id {
			return i, entry
		}
	}
	return -1, nil
}

// The questions' controller. Safe for concurrent use.
type SidecarRunQuestionsViewController struct {
	*sidecarView[sidecarRunQuestionsState]
	source   sidecarRunQuestionsSource
	settings *sidecarRunQuestionsSettings

	// the rest is the view's goroutine's
	started         bool
	agentGeneration uint64
	watch           Sub
	news            sidecarViewPace
	reads           sidecarReader[sidecarRunQuestionsState, *sidecarRunQuestionsRead]
	sends           sidecarViewSends
	// of questions not known yet, by their ids
	early map[string]*sidecarRunQuestionResult
}

// What the run of an agent of this device asks, SetAgent's. It ends with Close, or with the Sidecar.
func (self *Sidecar) OpenRunQuestionsViewController(api *Api) *SidecarRunQuestionsViewController {
	return newSidecarRunQuestionsViewController(self.ctx, newSidecarRunQuestionsSource(self), newSidecarViewMember(self, api), defaultSidecarRunQuestionsSettings())
}

func newSidecarRunQuestionsViewController(
	ownerCtx context.Context,
	source sidecarRunQuestionsSource,
	member sidecarViewMember,
	settings *sidecarRunQuestionsSettings,
) *SidecarRunQuestionsViewController {
	self := &SidecarRunQuestionsViewController{
		source:   source,
		settings: settings,
		early:    map[string]*sidecarRunQuestionResult{},
	}
	opening := sidecarRunQuestionsState{read: sidecarRead{answered: true, empty: true}}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, opening, sidecarViewHooks[sidecarRunQuestionsState]{
		member: member,
		left: func(state *sidecarRunQuestionsState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			self.started = true
			self.follow()
		},
		stop: func() {
			if self.started {
				self.started = false
				self.unfollow()
			}
		},
	})
	self.reads = sidecarReader[sidecarRunQuestionsState, *sidecarRunQuestionsRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarRunQuestionsState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*sidecarRunQuestionsRead, error) {
			return self.source.read(ctx, self.current().agentId)
		},
		set: func(state *sidecarRunQuestionsState, read *sidecarRunQuestionsRead) bool {
			state.entries = self.merged(state.entries, read)
			state.runId = read.runId
			return !slices.ContainsFunc(state.entries, (*sidecarRunQuestionEntry).shows)
		},
		done: func(err error) {
			self.change(func(state *sidecarRunQuestionsState) {
				if state.read.hidden != "" {
					state.entries = nil
				}
			})
		},
	}
	return self
}

func (self *SidecarRunQuestionsViewController) AddListener(listener SidecarRunQuestionsListener) Sub {
	return self.listen(listener.RunQuestionsChanged)
}

// All that is shown. The questions are few and small, so they cross whole.
func (self *SidecarRunQuestionsViewController) GetSnapshot() *SidecarRunQuestionsSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarRunQuestionsSnapshot{
		Version:   version,
		Read:      state.read.snapshot(),
		AgentId:   state.agentId,
		RunId:     state.runId,
		Questions: NewSidecarRunQuestionList(),
	}
	for _, entry := range state.entries {
		if !entry.shows() {
			continue
		}
		if entry.waiting && !entry.sending {
			snapshot.WaitingCount += 1
		}
		snapshot.Questions.Add(entry.card())
	}
	return snapshot
}

func (self *sidecarRunQuestionEntry) card() *SidecarRunQuestion {
	card := &SidecarRunQuestion{
		Key:            self.question.id,
		Version:        self.version,
		State:          SidecarRunQuestionWaiting,
		Enclave:        self.question.enclave,
		Tainted:        self.question.tainted,
		Working:        self.question.working,
		AskedAtMillis:  self.question.askedAtMillis,
		DeadlineMillis: self.question.deadlineMillis,
		Parts:          NewSidecarRunQuestionPartList(),
		OneTap:         self.question.oneTap(),
		FailedReason:   self.failedReason,
		Answers:        NewSidecarRunQuestionAnswerList(),
	}
	canAnswer := self.waiting && !self.sending
	card.CanSend = canAnswer && self.question.takes(sidecarRunQuestionAnswersOf(self.draft))
	card.CanSendRecommended = canAnswer && self.question.recommended() != nil
	for i, part := range self.question.parts {
		draft := self.draft[i]
		shown := &SidecarRunQuestionPart{
			Header:      part.header,
			Question:    part.question,
			Multiple:    part.multiple,
			Options:     NewSidecarRunQuestionOptionList(),
			OtherChosen: draft.isOther,
			Other:       draft.other,
		}
		add := func(option int) {
			shown.Options.Add(&SidecarRunQuestionOption{
				Option:      option,
				Label:       part.options[option].label,
				Description: part.options[option].description,
				Preview:     part.options[option].preview,
				Recommended: option == part.recommended,
				Chosen:      !draft.isOther && slices.Contains(draft.choices, option),
			})
		}
		if 0 <= part.recommended {
			add(part.recommended)
		}
		for option := range part.options {
			if option != part.recommended {
				add(option)
			}
		}
		card.Parts.Add(shown)
	}
	switch {
	case self.result != nil:
		card.State = self.result.state
		card.Why = self.result.why
		for i, answer := range self.result.answers {
			if !answer.isOther && len(answer.choices) == 0 {
				// nothing was recommended, so nothing was taken
				continue
			}
			part := &self.question.parts[i]
			shown := &SidecarRunQuestionAnswer{Header: part.header, Labels: NewStringList(), Other: answer.other}
			for _, choice := range answer.choices {
				shown.Labels.Add(part.options[choice].label)
			}
			card.Answers.Add(shown)
		}
	case self.sending:
		card.State = SidecarRunQuestionSending
	}
	return card
}

// One part of one choice: there is nothing to send after it.
func (self *sidecarRunQuestionAsked) oneTap() bool {
	return len(self.parts) == 1 && !self.parts[0].multiple
}

// The answers a draft makes. Words typed and then not used are not one.
func sidecarRunQuestionAnswersOf(draft []sidecarRunQuestionAnswer) []sidecarRunQuestionAnswer {
	answers := slices.Clone(draft)
	for i := range answers {
		if !answers[i].isOther {
			answers[i].other = ""
		}
	}
	return answers
}

// Whether the run takes answers: one for each part, of choices it has, or of words.
func (self *sidecarRunQuestionAsked) takes(answers []sidecarRunQuestionAnswer) bool {
	if !self.attended || len(answers) != len(self.parts) {
		return false
	}
	for i, answer := range answers {
		if answer.isOther {
			if len(answer.choices) != 0 || !sidecarRunQuestionOtherValid(answer.other) {
				return false
			}
			continue
		}
		part := &self.parts[i]
		if len(answer.choices) == 0 || !part.multiple && len(answer.choices) != 1 || answer.other != "" {
			return false
		}
		for j, choice := range answer.choices {
			if choice < 0 || len(part.options) <= choice || slices.Contains(answer.choices[:j], choice) {
				return false
			}
		}
	}
	return true
}

func sidecarRunQuestionOtherValid(text string) bool {
	return strings.TrimSpace(text) != "" && len(text) <= SidecarRunQuestionOtherByteCount && utf8.ValidString(text) &&
		!strings.ContainsFunc(text, func(r rune) bool {
			return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
		})
}

// What is recommended for each part, nil where one has none.
func (self *sidecarRunQuestionAsked) recommended() []sidecarRunQuestionAnswer {
	answers := []sidecarRunQuestionAnswer{}
	for _, part := range self.parts {
		if part.recommended < 0 {
			return nil
		}
		answers = append(answers, sidecarRunQuestionAnswer{choices: []int{part.recommended}})
	}
	return answers
}

// Whether a result can be this question's. One that says the run chose by itself is held to what was recommended, so
// that a choice nobody made is never shown as one.
func (self *sidecarRunQuestionAsked) came(result *sidecarRunQuestionResult) bool {
	if result.id != self.id || result.runId != self.runId || result.why != "" && result.state != SidecarRunQuestionWithdrawn {
		return false
	}
	switch result.state {
	case SidecarRunQuestionAnswered:
		return self.takes(result.answers)
	case SidecarRunQuestionWithdrawn:
		return self.attended && result.why != "" && len(result.answers) == 0
	case SidecarRunQuestionCanceled:
		return self.attended && len(result.answers) == 0
	case SidecarRunQuestionDecided:
		if self.attended != result.timedOut || len(result.answers) != len(self.parts) {
			return false
		}
		for i, answer := range result.answers {
			choices := []int{}
			if recommended := self.parts[i].recommended; 0 <= recommended {
				choices = append(choices, recommended)
			}
			if answer.isOther || answer.other != "" || !slices.Equal(choices, answer.choices) {
				return false
			}
		}
		return true
	}
	return false
}

// Shows what the agent's run asks, "" for no agent.
func (self *SidecarRunQuestionsViewController) SetAgent(agentId string) {
	agentId = idTextOf(agentId)
	self.do(func() {
		if self.current().agentId == agentId {
			return
		}
		self.unfollow()
		self.agentGeneration += 1
		self.reads.answeredAt = time.Time{}
		clear(self.early)
		self.change(func(state *sidecarRunQuestionsState) {
			*state = sidecarRunQuestionsState{agentId: agentId}
			if agentId == "" {
				state.read.answer(true)
			}
		})
		if self.started {
			self.follow()
		}
	})
}

// Reads what waits again, for the person's Retry.
func (self *SidecarRunQuestionsViewController) Retry() {
	self.do(func() {
		if self.current().agentId == "" {
			return
		}
		self.reads.ask(true)
	})
}

// Chooses an option of a part of the question, or with chosen false takes it back. A part of one choice has the last
// one chosen. For a question of one tap it sends the answer.
func (self *SidecarRunQuestionsViewController) Choose(key string, part int, option int, chosen bool) {
	self.edit(key, part, func(asked *sidecarRunQuestionPart, draft sidecarRunQuestionAnswer) (sidecarRunQuestionAnswer, bool) {
		return asked.choose(draft, option, chosen)
	})
}

// The draft with an option chosen or taken back, and whether one was chosen.
func (self *sidecarRunQuestionPart) choose(draft sidecarRunQuestionAnswer, option int, chosen bool) (sidecarRunQuestionAnswer, bool) {
	if option < 0 || len(self.options) <= option || !chosen && draft.isOther {
		return draft, false
	}
	choices := []int{}
	if self.multiple && !draft.isOther {
		choices = slices.DeleteFunc(slices.Clone(draft.choices), func(choice int) bool { return choice == option })
	}
	if chosen {
		choices = append(choices, option)
		slices.Sort(choices)
	}
	// the person's words stay, to go back to
	return sidecarRunQuestionAnswer{choices: choices, other: draft.other}, chosen
}

// Answers a part with the person's own words in place of a choice, as they are typed, or with chosen false takes that
// back. The words stay either way.
func (self *SidecarRunQuestionsViewController) SetOther(key string, part int, chosen bool, text string) {
	self.edit(key, part, func(asked *sidecarRunQuestionPart, draft sidecarRunQuestionAnswer) (sidecarRunQuestionAnswer, bool) {
		return draft.withOther(chosen, text), false
	})
}

// The draft with the person's own words in place of its choices, or beside them.
func (self sidecarRunQuestionAnswer) withOther(chosen bool, text string) sidecarRunQuestionAnswer {
	if !chosen {
		return sidecarRunQuestionAnswer{choices: self.choices, other: text}
	}
	return sidecarRunQuestionAnswer{isOther: true, other: text}
}

// Changes the draft of a part of a question that waits. isChoice sends it for a question of one tap.
func (self *SidecarRunQuestionsViewController) edit(
	key string,
	part int,
	change func(asked *sidecarRunQuestionPart, draft sidecarRunQuestionAnswer) (answer sidecarRunQuestionAnswer, isChoice bool),
) {
	self.do(func() {
		_, entry := self.current().entry(key)
		if entry == nil || !entry.waiting || entry.sending || part < 0 || len(entry.question.parts) <= part {
			return
		}
		answer, isChoice := change(&entry.question.parts[part], entry.draft[part])
		next := *entry
		next.draft = slices.Clone(entry.draft)
		next.draft[part] = answer
		self.set(&next)
		if isChoice && entry.question.oneTap() {
			self.send(key, func(entry *sidecarRunQuestionEntry) []sidecarRunQuestionAnswer { return entry.draft })
		}
	})
}

// Sends what the person chose and wrote, if each part has an answer.
func (self *SidecarRunQuestionsViewController) Send(key string) {
	self.do(func() {
		self.send(key, func(entry *sidecarRunQuestionEntry) []sidecarRunQuestionAnswer { return entry.draft })
	})
}

// Sends what is recommended for each part, which the app shows before the person asks for it.
func (self *SidecarRunQuestionsViewController) SendRecommended(key string) {
	self.do(func() {
		self.send(key, func(entry *sidecarRunQuestionEntry) []sidecarRunQuestionAnswer { return entry.question.recommended() })
	})
}

func (self *SidecarRunQuestionsViewController) send(key string, answersOf func(entry *sidecarRunQuestionEntry) []sidecarRunQuestionAnswer) {
	state := self.current()
	_, entry := state.entry(key)
	if entry == nil || !entry.waiting || entry.sending {
		return
	}
	answers := sidecarRunQuestionAnswersOf(answersOf(entry))
	if !entry.question.takes(answers) {
		return
	}
	sending := *entry
	sending.sending = true
	sending.failedReason = ""
	self.set(&sending)
	question, agentId, agentGeneration := entry.question, state.agentId, self.agentGeneration
	sidecarViewSend(self.sidecarView, &self.sends, func(ctx context.Context) (bool, error) {
		return true, self.source.answer(ctx, agentId, question, answers)
	}, func(_ bool, err error) {
		if agentGeneration != self.agentGeneration {
			return
		}
		_, entry := self.current().entry(key)
		if entry != nil && entry.question == question {
			next := *entry
			next.sending = false
			switch {
			case next.result != nil:
				// told already
			case err == nil:
				next.waiting = false
				next.result = &sidecarRunQuestionResult{id: question.id, runId: question.runId, state: SidecarRunQuestionAnswered, answers: answers}
			case errors.Is(err, errSidecarRunQuestionChanged):
				next.failedReason = SidecarRunQuestionChanged
			case sidecarIsOffline(err):
				next.failedReason = SidecarRunQuestionOffline
			default:
				next.failedReason = SidecarRunQuestionFailed
			}
			self.set(&next)
		}
		if self.started {
			self.reads.ask(false)
		}
	})
}

// Puts entry in the place of the one of its question, or last.
func (self *SidecarRunQuestionsViewController) set(entry *sidecarRunQuestionEntry) {
	entry.version += 1
	self.change(func(state *sidecarRunQuestionsState) {
		entries := slices.Clone(state.entries)
		if i, _ := state.entry(entry.question.id); 0 <= i {
			entries[i] = entry
		} else {
			entries = append(entries, entry)
		}
		state.entries = self.kept(entries)
	})
}

// The entries without those that can show no more, and with the newest of the settled ones alone.
func (self *SidecarRunQuestionsViewController) kept(entries []*sidecarRunQuestionEntry) []*sidecarRunQuestionEntry {
	settledCount := 0
	for _, entry := range entries {
		if !entry.waiting && !entry.sending {
			settledCount += 1
		}
	}
	return slices.DeleteFunc(entries, func(entry *sidecarRunQuestionEntry) bool {
		if entry.waiting || entry.sending || settledCount <= self.settings.SettledCount {
			return false
		}
		settledCount -= 1
		return true
	})
}

// Follows the agent and reads what waits, in that order, so that no question falls between them.
func (self *SidecarRunQuestionsViewController) follow() {
	state := self.current()
	if state.agentId == "" {
		return
	}
	agentGeneration := self.agentGeneration
	told := func(action func()) {
		self.do(func() {
			if self.started && agentGeneration == self.agentGeneration && self.checkMember() {
				action()
				sidecarViewPaced(self.sidecarView, &self.news, func() {
					if self.started {
						self.reads.ask(false)
					}
				})
			}
		})
	}
	self.watch = self.source.watch(state.agentId, &sidecarRunQuestionsWatch{
		asked:   func(question *sidecarRunQuestionAsked) { told(func() { self.asked(question) }) },
		came:    func(result *sidecarRunQuestionResult) { told(func() { self.came(result) }) },
		changed: func() { told(func() {}) },
	})
	self.reads.ask(false)
}

func (self *SidecarRunQuestionsViewController) unfollow() {
	if self.watch != nil {
		self.watch.Close()
		self.watch = nil
	}
	self.reads.drop()
}

// A question was asked. It shows once a read holds it, or with what it came to.
func (self *SidecarRunQuestionsViewController) asked(question *sidecarRunQuestionAsked) {
	state := self.current()
	if state.runId != "" && state.runId != question.runId {
		// the read tells which run it is now
		return
	}
	_, entry := state.entry(question.id)
	switch {
	case entry == nil:
		entry = newSidecarRunQuestionEntry(question)
	case entry.question.content == question.content && entry.question.enclave == "" && question.enclave != "":
		// a read does not say the enclave
		next := *entry
		next.question = question
		entry = &next
	default:
		return
	}
	if result := self.early[question.id]; result != nil {
		delete(self.early, question.id)
		if question.came(result) {
			entry.result, entry.waiting = result, false
		}
	}
	self.set(entry)
}

func newSidecarRunQuestionEntry(question *sidecarRunQuestionAsked) *sidecarRunQuestionEntry {
	return &sidecarRunQuestionEntry{question: question, draft: make([]sidecarRunQuestionAnswer, len(question.parts))}
}

// A question came to something.
func (self *SidecarRunQuestionsViewController) came(result *sidecarRunQuestionResult) {
	_, entry := self.current().entry(result.id)
	switch {
	case entry == nil:
		if len(self.early) < self.settings.SettledCount {
			self.early[result.id] = result
		}
	case entry.result == nil && entry.question.came(result):
		next := *entry
		next.result, next.waiting, next.failedReason = result, false, ""
		self.set(&next)
	}
}

// The entries held and what read says waits now. One that was settled does not wait again, whatever an older read says.
func (self *SidecarRunQuestionsViewController) merged(held []*sidecarRunQuestionEntry, read *sidecarRunQuestionsRead) []*sidecarRunQuestionEntry {
	entries := []*sidecarRunQuestionEntry{}
	for _, entry := range held {
		if entry.question.runId != read.runId {
			continue
		}
		i := slices.IndexFunc(read.waiting, func(question *sidecarRunQuestionAsked) bool { return question.id == entry.question.id })
		waits := 0 <= i && entry.result == nil
		switch {
		case waits && read.waiting[i].content != entry.question.content:
			// another question under its id: what was chosen was not for it
			next := newSidecarRunQuestionEntry(read.waiting[i])
			next.version = entry.version + 1
			next.waiting = true
			next.failedReason = entry.failedReason
			entry = next
		case waits != entry.waiting:
			next := *entry
			next.waiting = waits
			next.version += 1
			entry = &next
		}
		entries = append(entries, entry)
	}
	for _, question := range read.waiting {
		isHeld := slices.ContainsFunc(entries, func(entry *sidecarRunQuestionEntry) bool { return entry.question.id == question.id })
		if isHeld {
			continue
		}
		entry := newSidecarRunQuestionEntry(question)
		entry.version = 1
		entry.waiting = true
		if result := self.early[question.id]; result != nil {
			delete(self.early, question.id)
			if question.came(result) {
				entry.result, entry.waiting = result, false
			}
		}
		entries = append(entries, entry)
	}
	slices.SortStableFunc(entries, func(a *sidecarRunQuestionEntry, b *sidecarRunQuestionEntry) int {
		return int(max(-1, min(1, a.question.askedAtMillis-b.question.askedAtMillis)))
	})
	return self.kept(entries)
}

//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_mentor_view_controller.go -- the more powerful model that helps a
// smaller one (DESIGN-UI T28, and the mentor of T31): of one agent, or the
// member's default for cheaper models.
//
//   - The suggested pair is the core's, from the signed picker, with a figure only
//     where one was measured.
//   - A choice is one tap. It waits for the person only when the mentor's provider
//     is told of the work under another privacy label than the agent's own: that
//     provider's disclosure is then shown whole and accepted by itself.
//   - What a choice was made on is read again before it is saved, and must be what
//     was shown: the agent, its model, the mentor, its label and its price.
//
// A program's mentor is part of its models: SidecarModelPickerViewController.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Keep these untyped so gomobile exports them on every app platform.
const (
	// no mentor, for Choose and in SidecarMentorSnapshot.Mentor
	SidecarMentorNone = "none"
	// what a mentor's provider could see (SidecarReviewAsk.Kind)
	SidecarReviewAskMentor = "mentor"
)

var errSidecarMentorMoved = errors.New("the agent or its models are not those the choice was made on")

// An agent whose mentor is set.
type sidecarMentorAgent struct {
	name  string
	model string
	task  string
}

// Where the choice is read and saved. Each method runs off the view's goroutine.
type sidecarMentorSource interface {
	sidecarViewMember
	// the agent of an open session, nil for none with that id
	agent(ctx context.Context, agentId string) (*sidecarMentorAgent, error)
	mentors(ctx context.Context) (*sidecar.HarnessMentors, error)
	// the models of a type of task, with those that can't be picked
	picker(ctx context.Context, task string) (*sidecar.InferPicker, error)
	setMentor(ctx context.Context, agent string, model string, acknowledged bool) error
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
}

type SidecarMentorListener interface {
	MentorChanged()
}

// A mentor the core suggests for the agent's model. Immutable.
type SidecarMentorSuggestion struct {
	// for Choose
	Model string `json:"model"`
	// how much more finished work the pair gives, "19×", "" for no figure. Say
	// projected beside it until it was measured
	Tag       string `json:"tag"`
	Projected bool   `json:"projected"`
	// why, and what is true of the GPUs of the machines the model runs on; and the
	// pair's figures where it was measured. All in the core's words
	Reason string `json:"reason"`
	Tests  string `json:"tests"`
	Price  string `json:"price"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
}

// What a choice comes to. Immutable.
type SidecarMentorTerms struct {
	// "none" for no mentor
	Model string `json:"model"`
	Price string `json:"price"`
	// the privacy labels of the mentor and of the agent's own model, "" for the
	// default, which pairs only models of one label
	Label       string `json:"label"`
	WorkerLabel string `json:"worker_label"`
	// their privacy tiers, SidecarModelTier* values, "" where nothing says one
	TierId       string `json:"tier_id"`
	WorkerTierId string `json:"worker_tier_id"`

	read *sidecarMentorRead
}

// What the page draws. Immutable.
type SidecarMentorSnapshot struct {
	Version int64 `json:"version"`
	// empty never: a page with no mentor says "none"
	Read *SidecarReadState `json:"read"`
	// the agent's name and model, "" for the member's default
	Agent  string `json:"agent"`
	Worker string `json:"worker"`
	// of the choice below, for Choose
	Revision int64 `json:"revision"`
	// the mentor's model, "none" where there is none by choice, "" for an agent
	// that has none of its own and follows DefaultMentor
	Mentor string `json:"mentor"`
	// the member's default, "none" for none
	DefaultMentor string `json:"default"`
	// what is true of the GPUs of the machines that the mentor in force runs on, the
	// default where the agent follows it, for a line under its name. "" for none
	MentorNote string `json:"mentor_note"`
	// nil for no suggestion, and where it is the mentor already
	Suggestion *SidecarMentorSuggestion `json:"suggestion"`
	// the choice that waits to be accepted, nil for none
	Terms  *SidecarMentorTerms `json:"terms"`
	Review *SidecarReview      `json:"review"`
}

// One reading of all a choice is made on. Immutable.
type sidecarMentorRead struct {
	agent   *sidecarMentorAgent
	mentors *sidecar.HarnessMentors
	picker  *sidecar.InferPicker
}

// The snapshot's state. Immutable.
type sidecarMentorState struct {
	read sidecarRead
	// nil before it was read
	held     *sidecarMentorRead
	revision int64
	review   sidecarReviewState[SidecarMentorTerms]
}

type SidecarMentorViewController struct {
	*sidecarView[sidecarMentorState]
	source  sidecarMentorSource
	agentId string

	// the choice that is made, "" for none
	asked    string
	reader   *sidecarReader[sidecarMentorState, *sidecarMentorRead]
	reviewer *sidecarReviewer[sidecarMentorState, SidecarMentorTerms]
}

// Opens the default mentor of the member signed in to api.
func (self *Sidecar) OpenMentorViewController(api *Api) *SidecarMentorViewController {
	return self.OpenAgentMentorViewController(api, "")
}

// Opens the mentor of the agent of an open session, by its id.
func (self *Sidecar) OpenAgentMentorViewController(api *Api, agentId string) *SidecarMentorViewController {
	agentId = idTextOf(agentId)
	return newSidecarMentorViewController(self.ctx, newSidecarMentorSource(self, api), agentId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarMentorViewController(
	ownerCtx context.Context,
	source sidecarMentorSource,
	agentId string,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarMentorViewController {
	self := &SidecarMentorViewController{source: source, agentId: agentId}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarMentorState{}, sidecarViewHooks[sidecarMentorState]{
		member: source,
		left: func(state *sidecarMentorState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reviewer.start()
			self.reader.ask(false)
		},
		stop: func() { self.reviewer.stop() },
	})
	self.reader = &sidecarReader[sidecarMentorState, *sidecarMentorRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarMentorState) *sidecarRead { return &state.read },
		read:   self.readAll,
		set: func(state *sidecarMentorState, read *sidecarMentorRead) bool {
			if state.held == nil || !state.held.same(read) {
				state.revision += 1
			}
			state.held = read
			return false
		},
	}
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarMentorState, SidecarMentorTerms]{
		settings: settings,
		stateOf:  func(state *sidecarMentorState) *sidecarReviewState[SidecarMentorTerms] { return &state.review },
		review:   self.readTerms,
		act:      self.save,
		reviewed: func(review *sidecarHeldReview[SidecarMentorTerms], err error) {
			if err == nil && len(review.asks) == 0 {
				// there is nothing to accept: the tap was the choice
				self.reviewer.actOn(self.current().review.version)
			}
		},
		disclosures: source.disclosures,
	})
	return self
}

func (self *SidecarMentorViewController) AddListener(listener SidecarMentorListener) Sub {
	return self.listen(listener.MentorChanged)
}

func (self *SidecarMentorViewController) GetSnapshot() *SidecarMentorSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarMentorSnapshot{
		Version: version, Read: state.read.snapshot(), Revision: state.revision, DefaultMentor: SidecarMentorNone, Terms: state.review.shown,
		Review: state.review.snapshot(state.read.answered, true),
	}
	if held := state.held; held != nil {
		if held.agent != nil {
			snapshot.Agent, snapshot.Worker = sidecarShownText(held.agent.name), sidecarShownText(held.agent.model)
		}
		snapshot.DefaultMentor = held.defaultMentor()
		snapshot.Mentor = held.mentor()
		snapshot.MentorNote = held.mentorNote()
		snapshot.Suggestion = held.suggestion()
	}
	return snapshot
}

// Reads the choice again, or the text of a disclosure that could not be read.
func (self *SidecarMentorViewController) Refresh() {
	self.do(func() {
		if self.current().review.textsUnread {
			self.reviewer.readTexts()
		} else {
			self.reader.ask(true)
		}
	})
}

// Pairs a model of the suggestion or the picker, or "none", with what the page of
// revision showed. It is done at once, unless a disclosure must be accepted
// first.
func (self *SidecarMentorViewController) Choose(revision int64, model string) {
	self.do(func() {
		state := self.current()
		if state.held == nil || state.revision != revision || state.review.acting || state.review.reviewing ||
			model != SidecarMentorNone && !sidecarModelNameFits(model) {
			return
		}
		self.reviewer.giveUp("")
		self.asked = model
		self.reviewer.ask()
	})
}

// Accepts the disclosure a choice waits for, or takes that back.
func (self *SidecarMentorViewController) Accept(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.reviewer.accept(reviewVersion, key, accepted)
	})
}

// Saves the choice that waited.
func (self *SidecarMentorViewController) Save(reviewVersion int64) {
	self.do(func() {
		self.reviewer.actOn(reviewVersion)
	})
}

// Leaves the choice that waits: the mentor in force stands.
func (self *SidecarMentorViewController) Back() {
	self.do(self.reviewer.back)
}

func (self *SidecarMentorViewController) readAll(ctx context.Context) (*sidecarMentorRead, error) {
	read := &sidecarMentorRead{}
	task := string(sidecar.PickerChat)
	if self.agentId != "" {
		agent, err := self.source.agent(ctx, self.agentId)
		if err != nil {
			return nil, err
		}
		if agent == nil || sidecarPlainText(agent.name) == "" {
			// a session with no name of its own can't have a mentor of its own
			return nil, &sidecarReadError{state: SidecarReadUnavailable}
		}
		read.agent = agent
		if sidecar.PickerTask(agent.task).Label() != "" {
			task = agent.task
		}
	}
	var err error
	if read.mentors, err = self.source.mentors(ctx); err != nil {
		return nil, err
	}
	if read.mentors == nil {
		return nil, errSidecarReview
	}
	// the mentor is there without the models, with nothing to pick
	read.picker, _ = self.source.picker(ctx, task)
	return read, ctx.Err()
}

func (self *sidecarMentorRead) name() string {
	if self.agent == nil {
		return ""
	}
	return self.agent.name
}

func (self *sidecarMentorRead) defaultMentor() string {
	if model := sidecarPlainText(self.mentors.Default); model != "" {
		return model
	}
	return SidecarMentorNone
}

func (self *sidecarMentorRead) mentor() string {
	if self.agent == nil {
		return self.defaultMentor()
	}
	return sidecarPlainText(self.mentors.Agents[self.agent.name])
}

// The row of a single model that may be picked, by one of its names; nil for none.
func (self *sidecarMentorRead) row(model string) *sidecar.InferPickerRow {
	if self.picker == nil {
		return nil
	}
	for _, row := range self.picker.Rows {
		if row != nil && row.Mentor == nil && !strings.Contains(row.Id, "+") && sidecarMentorRowFits(row) &&
			(row.Id == model || row.Worker.Name == model || slices.Contains(row.Worker.Names, model)) {
			return row
		}
	}
	return nil
}

// Whether a signed row can be picked: no session, no task taken whole, and
// nothing that rules it out.
func sidecarMentorRowFits(row *sidecar.InferPickerRow) bool {
	fits := func(entry *sidecar.InferModelsEntry) bool {
		return entry.Signed && entry.Attached == nil && entry.Unavailable == "" && entry.RefusedBy == ""
	}
	return row.Worker != nil && fits(row.Worker) && (row.Mentor == nil || fits(row.Mentor)) && !row.WholeTask && row.Disabled == "" && !row.Tag.Disabled
}

// The agent's own model, nil when it can't be picked now, or for the default.
func (self *sidecarMentorRead) worker() *sidecar.InferPickerRow {
	if self.agent == nil {
		return nil
	}
	return self.row(self.agent.model)
}

// The model of a mentor for this agent, nil for one it can't have.
func (self *sidecarMentorRead) candidate(model string) *sidecar.InferPickerRow {
	row := self.row(model)
	if row == nil {
		return nil
	}
	if self.agent != nil {
		worker := self.worker()
		if worker == nil || worker.Worker.Name == row.Worker.Name || worker.Worker.Label == "" || row.Worker.Label == "" {
			return nil
		}
	}
	return row
}

// What is true of the GPUs of the machines that the mentor in force runs on.
func (self *sidecarMentorRead) mentorNote() string {
	model := self.mentor()
	if model == "" {
		model = self.defaultMentor()
	}
	return sidecarShownText(sidecarMentorRowNote(self.row(model)))
}

// The same of a row's machines, "" for none and for no row.
func sidecarMentorRowNote(row *sidecar.InferPickerRow) string {
	if row == nil {
		return ""
	}
	return sidecar.AttestGpuNotesText(row.GpuNotes())
}

// The pair the signed picker suggests for the agent's model. A combination whose
// second model is no mentor, or that isn't listed as a pair of the two, is none.
func (self *sidecarMentorRead) suggestion() *SidecarMentorSuggestion {
	worker := self.worker()
	if worker == nil || worker.SuggestedMentor == nil {
		return nil
	}
	id := worker.SuggestedMentor.Combination
	workerName, mentorName, ok := strings.Cut(id, "+mentor:")
	pair := self.picker.Entry(id)
	if !ok || workerName != worker.Id || strings.Contains(mentorName, "+") || pair == nil || pair.Mentor == nil || !sidecarMentorRowFits(pair) ||
		pair.Worker.Name != worker.Worker.Name || pair.Mentor.Name != mentorName && !slices.Contains(pair.Mentor.Names, mentorName) {
		return nil
	}
	mentor := self.candidate(pair.Mentor.Name)
	if mentor == nil || mentor.Worker.Name == self.mentor() {
		return nil
	}
	suggestion := &SidecarMentorSuggestion{
		Model: mentor.Worker.Name, Tag: sidecarShownText(strings.TrimSuffix(pair.Tag.Display, " · projected")), Projected: pair.Tag.Projected,
		Reason: sidecarShownText(sidecarModelFacts(worker.SuggestedMentor.Reason, sidecarMentorRowNote(mentor))), Price: sidecarShownText(mentor.Price),
		TierId: sidecarModelTierIdOf(mentor.Tier),
	}
	if !pair.Tag.Projected && pair.Tag.Measured != "" && !worker.Tag.Projected && worker.Tag.Measured != "" && worker.Tag.Source == pair.Tag.Source {
		suggestion.Tests = sidecarShownText(worker.SuggestedMentor.Tests)
	}
	return suggestion
}

// Whether a choice made on one reading is of the other. The picker's downloads
// and measures of other models change nothing of it.
func (self *sidecarMentorRead) same(other *sidecarMentorRead) bool {
	return (self.agent == nil) == (other.agent == nil) && (self.agent == nil || *self.agent == *other.agent) && self.mentor() == other.mentor() &&
		self.defaultMentor() == other.defaultMentor() && sidecarMentorRowSame(self.worker(), other.worker()) &&
		sidecarEncodedSame(self.suggestion(), other.suggestion())
}

func sidecarMentorRowSame(row *sidecar.InferPickerRow, other *sidecar.InferPickerRow) bool {
	if row == nil || other == nil {
		return row == other
	}
	return row.Price == other.Price && row.Tier == other.Tier && row.Worker.Name == other.Worker.Name && row.Worker.Label == other.Worker.Label &&
		row.Worker.DisclosureId == other.Worker.DisclosureId && sidecarMentorRowNote(row) == sidecarMentorRowNote(other) && sidecarEncodedSame(row.Worker.Remote, other.Worker.Remote)
}

func sidecarEncodedSame(value any, other any) bool {
	encoded, err := json.Marshal(value)
	otherEncoded, otherErr := json.Marshal(other)
	return err == nil && otherErr == nil && string(encoded) == string(otherEncoded)
}

// What the choice asked for comes to, on what was read.
func (self *SidecarMentorViewController) readTerms() func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarMentorTerms], error) {
	model, held := self.asked, self.current().held
	if model == "" || held == nil {
		return nil
	}
	return func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarMentorTerms], error) {
		return self.termsOf(ctx, held, model)
	}
}

func (self *SidecarMentorViewController) termsOf(ctx context.Context, read *sidecarMentorRead, model string) (*sidecarHeldReview[SidecarMentorTerms], error) {
	review := &sidecarHeldReview[SidecarMentorTerms]{shown: &SidecarMentorTerms{Model: SidecarMentorNone, read: read}}
	if model == SidecarMentorNone {
		return review, nil
	}
	mentor := read.candidate(model)
	if mentor == nil {
		return nil, errSidecarReview
	}
	terms := review.shown
	terms.Model, terms.Price, terms.TierId = mentor.Worker.Name, sidecarShownText(mentor.Price), sidecarModelTierIdOf(mentor.Tier)
	if read.agent == nil {
		return review, nil
	}
	terms.Label, terms.WorkerLabel = string(mentor.Worker.Label), string(read.worker().Worker.Label)
	terms.WorkerTierId = sidecarModelTierIdOf(read.worker().Tier)
	if terms.Label != terms.WorkerLabel {
		// the version is of the text the person will read
		texts := self.source.disclosures(ctx, []string{mentor.Worker.DisclosureId})
		if len(texts) != 1 || texts[0] == nil || texts[0].Id != mentor.Worker.DisclosureId {
			return nil, errSidecarReview
		}
		review.ask(SidecarReviewAskMentor, sidecarShownText(read.name()), texts[0].Id, texts[0].TextVersion)
	}
	return review, nil
}

func (self *SidecarMentorViewController) save(review *sidecarHeldReview[SidecarMentorTerms]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	terms, asks := review.shown, review.asks
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		read, err := self.readAll(ctx)
		if err != nil {
			return nil, err
		}
		now, err := self.termsOf(ctx, read, terms.Model)
		if err != nil {
			return nil, err
		}
		if !terms.read.same(read) || !sidecarReviewAsksSame(asks, now.asks) || terms.Price != now.shown.Price || terms.Label != now.shown.Label ||
			terms.Model != SidecarMentorNone && !sidecarMentorRowSame(terms.read.candidate(terms.Model), read.candidate(terms.Model)) {
			// what changed is shown before another choice
			self.do(func() { self.reader.ask(false) })
			return nil, errSidecarMentorMoved
		}
		if !self.source.current() {
			return nil, errSidecarViewLeft
		}
		if err := self.source.setMentor(ctx, read.name(), terms.Model, 0 < len(asks)); err != nil {
			return nil, err
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.reviewer.giveUp("")
			self.change(func(state *sidecarMentorState) {
				state.held = state.held.with(terms.Model)
				state.revision += 1
			})
			self.reader.ask(false)
		}}, nil
	}
}

// The reading with another mentor, as the next one will have it.
func (self *sidecarMentorRead) with(model string) *sidecarMentorRead {
	read := *self
	mentors := &sidecar.HarnessMentors{Default: self.mentors.Default, Agents: map[string]string{}}
	for name, mentor := range self.mentors.Agents {
		mentors.Agents[name] = mentor
	}
	switch {
	case self.agent != nil:
		mentors.Agents[self.agent.name] = model
	case model == SidecarMentorNone:
		mentors.Default = ""
	default:
		mentors.Default = model
	}
	read.mentors = mentors
	return &read
}

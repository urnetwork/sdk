//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_reviewer_view_controller.go -- who reviews a run's work before it is
// delivered (DESIGN-UI T69): for the member's unattended runs, one agent, one
// program, or a template that is not installed yet.
//
// Asking for a choice changes nothing. The core answers with a quote: what the
// reviewer sees, the most a check can cost, and the disclosure of its provider.
// The person accepts exactly that. The quote is asked for again before it is
// saved, and one that changed in any part is refused.

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Whose reviewer a page sets. At most one of agent, program and isDraft.
type sidecarReviewerTarget struct {
	// a name
	agent string
	// an id
	program string
	isDraft bool
}

// Where the choice is read and saved. Each method runs off the view's goroutine.
type sidecarReviewerSource interface {
	sidecarViewMember
	// the member's default and its agents (sidecar.HarnessReviewers)
	reviewers(ctx context.Context) ([]byte, error)
	// one program's page
	program(ctx context.Context, programId string) ([]byte, error)
	// the quote of a choice (sidecar.HarnessReviewerPreview)
	quote(ctx context.Context, target sidecarReviewerTarget, model string) ([]byte, error)
	setReviewer(ctx context.Context, target sidecarReviewerTarget, model string, quote string) error
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
}

type SidecarReviewerListener interface {
	ReviewerChanged()
}

// A choice of reviewer. Immutable.
type SidecarReviewerChoice struct {
	On bool `json:"on"`
	// "auto", or the name of a model
	Model string `json:"model"`
}

func (self *SidecarReviewerChoice) model() string {
	if self.On {
		return self.Model
	}
	return SidecarReviewerNone
}

// What a choice comes to, whole on the screen before it is accepted. Immutable.
type SidecarReviewerTerms struct {
	Choice *SidecarReviewerChoice `json:"choice"`
	// the core's own words of what the choice does, in English
	Summary string `json:"summary"`
	// the most one check can cost; a run holds two
	CheckNanoUsd int64 `json:"check_nano_usd"`
	// the reviewer's privacy label, "" where it is the worker's
	Label string `json:"label"`
	// the reviewer's privacy tier, a SidecarModelTier* value, "" for "auto" and
	// where nothing says one
	TierId string `json:"tier_id"`

	quote string
}

// What the page draws. Immutable.
type SidecarReviewerSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the choice in force. Nil for an agent with none of its own, which follows the
	// default, and for a template before one is chosen
	Choice *SidecarReviewerChoice `json:"choice"`
	// what is reviewed now, nil for none
	Terms  *SidecarReviewerTerms `json:"terms"`
	Review *SidecarReview        `json:"review"`
	// of a template's choice, once it is accepted: what
	// SidecarTemplatesViewController.SetReviewer takes. "" for none
	AcceptedModel string `json:"accepted_model"`
	AcceptedQuote string `json:"accepted_quote"`
}

// The snapshot's state. Immutable.
type sidecarReviewerState struct {
	read          sidecarRead
	choice        *SidecarReviewerChoice
	review        sidecarReviewState[SidecarReviewerTerms]
	acceptedModel string
	acceptedQuote string
}

type SidecarReviewerViewController struct {
	*sidecarView[sidecarReviewerState]
	source sidecarReviewerSource
	target sidecarReviewerTarget

	// the choice that is reviewed, "" for none
	asked    string
	reader   *sidecarReader[sidecarReviewerState, *SidecarReviewerChoice]
	reviewer *sidecarReviewer[sidecarReviewerState, SidecarReviewerTerms]
}

// Opens the reviewer of the unattended runs of the member signed in to api.
func (self *Sidecar) OpenReviewerViewController(api *Api) *SidecarReviewerViewController {
	return self.openReviewer(api, sidecarReviewerTarget{}, "")
}

// Opens the reviewer of one agent, by its name.
func (self *Sidecar) OpenAgentReviewerViewController(api *Api, agent string) *SidecarReviewerViewController {
	return self.openReviewer(api, sidecarReviewerTarget{agent: agent}, "")
}

// Opens the reviewer of one program.
func (self *Sidecar) OpenProgramReviewerViewController(api *Api, programId string) *SidecarReviewerViewController {
	programId = idTextOf(programId)
	return self.openReviewer(api, sidecarReviewerTarget{program: programId}, "")
}

// Opens the reviewer of a template that is not installed: nothing is saved, and
// the accepted choice goes to the template. model is the one it has now, "" for
// none chosen.
func (self *Sidecar) OpenTemplateReviewerViewController(api *Api, model string) *SidecarReviewerViewController {
	return self.openReviewer(api, sidecarReviewerTarget{isDraft: true}, model)
}

func (self *Sidecar) openReviewer(api *Api, target sidecarReviewerTarget, model string) *SidecarReviewerViewController {
	return newSidecarReviewerViewController(self.ctx, newSidecarReviewerSource(self, api), target, model, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarReviewerViewController(
	ownerCtx context.Context,
	source sidecarReviewerSource,
	target sidecarReviewerTarget,
	model string,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarReviewerViewController {
	self := &SidecarReviewerViewController{source: source, target: target}
	state := sidecarReviewerState{}
	if target.isDraft {
		// there is nothing to read
		state.read.answer(false)
		if sidecarReviewerModelFits(model) {
			state.choice = &SidecarReviewerChoice{On: model != SidecarReviewerNone, Model: model}
			if !state.choice.On {
				state.choice.Model = SidecarReviewerAuto
			}
		}
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, state, sidecarViewHooks[sidecarReviewerState]{
		member: source,
		left: func(state *sidecarReviewerState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reviewer.start()
			if !target.isDraft {
				self.reader.ask(false)
			}
		},
		// a price that left the screen is not one to accept later
		stop: func() {
			self.reviewer.stop()
			self.leave()
		},
	})
	self.reader = &sidecarReader[sidecarReviewerState, *SidecarReviewerChoice]{
		view:   self.sidecarView,
		readOf: func(state *sidecarReviewerState) *sidecarRead { return &state.read },
		read:   self.readChoice,
		set: func(state *sidecarReviewerState, choice *SidecarReviewerChoice) bool {
			state.choice = choice
			return false
		},
	}
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarReviewerState, SidecarReviewerTerms]{
		settings:    settings,
		stateOf:     func(state *sidecarReviewerState) *sidecarReviewState[SidecarReviewerTerms] { return &state.review },
		review:      self.readTerms,
		act:         self.save,
		disclosures: source.disclosures,
	})
	return self
}

func (self *SidecarReviewerViewController) AddListener(listener SidecarReviewerListener) Sub {
	return self.listen(listener.ReviewerChanged)
}

func (self *SidecarReviewerViewController) GetSnapshot() *SidecarReviewerSnapshot {
	state, version, _ := self.since(0)
	return &SidecarReviewerSnapshot{
		Version: version, Read: state.read.snapshot(), Choice: state.choice, Terms: state.review.shown, Review: state.review.snapshot(state.read.answered, true),
		AcceptedModel: state.acceptedModel, AcceptedQuote: state.acceptedQuote,
	}
}

func sidecarReviewerModelFits(model string) bool {
	return model == SidecarReviewerAuto || model == SidecarReviewerNone || sidecarModelNameFits(model)
}

// Reads the choice again, or the text of a disclosure that could not be read.
func (self *SidecarReviewerViewController) Refresh() {
	self.do(func() {
		switch state := self.current(); {
		case state.review.textsUnread:
			self.reviewer.readTexts()
		case !self.target.isDraft:
			self.reader.ask(true)
		}
	})
}

// Asks what a choice comes to: "auto", "none" for no review, or a model. It
// changes nothing. A choice that is asked for while another is shown takes its
// place.
func (self *SidecarReviewerViewController) Choose(model string) {
	self.do(func() {
		if state := self.current(); !state.read.answered || state.review.acting || !sidecarReviewerModelFits(model) {
			return
		}
		self.leave()
		self.asked = model
		self.change(func(state *sidecarReviewerState) {
			state.acceptedModel, state.acceptedQuote = "", ""
		})
		self.reviewer.ask()
	})
}

// Accepts one of the review's asks, or takes that back.
func (self *SidecarReviewerViewController) Accept(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.reviewer.accept(reviewVersion, key, accepted)
	})
}

// Saves the choice as it is shown.
func (self *SidecarReviewerViewController) Save(reviewVersion int64) {
	self.do(func() {
		self.reviewer.actOn(reviewVersion)
	})
}

// Leaves what is reviewed: the choice in force stands.
func (self *SidecarReviewerViewController) Back() {
	self.do(self.leave)
}

func (self *SidecarReviewerViewController) leave() {
	if state := self.current().review; !state.acting && (state.shown != nil || state.reviewing || state.problem != "") {
		self.reviewer.giveUp("")
	}
}

func (self *SidecarReviewerViewController) readChoice(ctx context.Context) (*SidecarReviewerChoice, error) {
	if self.target.program != "" {
		encoded, err := self.source.program(ctx, self.target.program)
		if err != nil {
			return nil, err
		}
		choice := newSidecarStandingReviewer(newSidecarJsonObject(encoded).object("delivery_reviewer"))
		if choice == nil {
			// the program's, or this core's: no choice is told, so none can be made
			return nil, &sidecarReadError{state: SidecarReadUnavailable}
		}
		return choice, nil
	}
	encoded, err := self.source.reviewers(ctx)
	if err != nil {
		return nil, err
	}
	reviewers := newSidecarJsonObject(encoded)
	if self.target.agent == "" {
		choice := newSidecarReviewerChoice(reviewers.object("default"))
		if choice == nil {
			return nil, errSidecarReview
		}
		return choice, nil
	}
	if agents := reviewers.object("agents"); agents.has(self.target.agent) {
		choice := newSidecarReviewerChoice(agents.object(self.target.agent))
		if choice == nil {
			return nil, errSidecarReview
		}
		return choice, nil
	}
	return nil, nil
}

// The core's choice (sidecar.HarnessReviewer), nil for one that does not say both
// its parts: an older daemon's silence is no "off".
func newSidecarReviewerChoice(object sidecarJsonObject) *SidecarReviewerChoice {
	model, _ := object.text("model")
	var on *bool
	if json.Unmarshal(object["on"], &on) != nil || on == nil || model == SidecarReviewerNone || !sidecarReviewerModelFits(model) {
		return nil
	}
	return &SidecarReviewerChoice{On: *on, Model: model}
}

// The choice a program's page tells (sidecar.ProgramStandingReviewer).
func newSidecarStandingReviewer(object sidecarJsonObject) *SidecarReviewerChoice {
	switch choice, _ := object.text("choice"); choice {
	case SidecarReviewerNone:
		return &SidecarReviewerChoice{Model: SidecarReviewerAuto}
	case SidecarReviewerAuto:
		return &SidecarReviewerChoice{On: true, Model: SidecarReviewerAuto}
	case SidecarReviewerNamed:
		if model, _ := object.text("model"); sidecarModelNameFits(model) {
			return &SidecarReviewerChoice{On: true, Model: model}
		}
	}
	return nil
}

// The quote of the choice asked for.
func (self *SidecarReviewerViewController) readTerms() func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarReviewerTerms], error) {
	model := self.asked
	if model == "" {
		return nil
	}
	return func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarReviewerTerms], error) {
		return self.readQuote(ctx, model)
	}
}

func (self *SidecarReviewerViewController) readQuote(ctx context.Context, model string) (*sidecarHeldReview[SidecarReviewerTerms], error) {
	encoded, err := self.source.quote(ctx, self.target, model)
	if err != nil {
		return nil, err
	}
	object := newSidecarJsonObject(encoded)
	choice := newSidecarReviewerChoice(object.object("choice"))
	quote, _ := object.text("quote")
	summary, _ := object.text("summary")
	check, checkRead := object.count("worst_case_nano_usd")
	if choice == nil || choice.model() != model || object.flag("template") != self.target.isDraft || !sidecarDigestFits(quote) ||
		strings.TrimSpace(summary) == "" || sidecarShownText(summary) != summary || !checkRead {
		return nil, errSidecarReview
	}
	terms := &SidecarReviewerTerms{Choice: choice, Summary: summary, CheckNanoUsd: check, quote: quote}
	if tier, isText := object.text("tier"); isText && choice.On && choice.Model != SidecarReviewerAuto {
		terms.TierId = sidecarModelTierIdOf(sidecar.ModelTier(tier))
	}
	review := &sidecarHeldReview[SidecarReviewerTerms]{shown: terms}
	if object.has("disclosure") && !object.null("disclosure") {
		disclosure := object.object("disclosure")
		id, _ := disclosure.text("id")
		label, _ := disclosure.text("label")
		version, _ := disclosure.count("version")
		if named, _ := disclosure.text("model"); model == SidecarReviewerAuto || model == SidecarReviewerNone || named != model || sidecarPlainText(id) == "" ||
			!sidecarLabelKnown(label) || version < 1 || 1<<32-1 < version {
			return nil, errSidecarReview
		}
		terms.Label = label
		review.ask(SidecarReviewAskReviewer, self.target.agent, id, version)
	}
	return review, nil
}

// Saves the quote that was shown, once the core gives the very same one again.
func (self *SidecarReviewerViewController) save(review *sidecarHeldReview[SidecarReviewerTerms]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	terms, asks := review.shown, review.asks
	model := terms.Choice.model()
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		now, err := self.readQuote(ctx, model)
		if err != nil {
			return nil, err
		}
		if !sidecarReviewerTermsSame(terms, now.shown) || !sidecarReviewAsksSame(asks, now.asks) {
			return nil, errSidecarReview
		}
		if !self.source.current() {
			return nil, errSidecarViewLeft
		}
		if !self.target.isDraft {
			if err := self.source.setReviewer(ctx, self.target, model, terms.quote); err != nil {
				return nil, err
			}
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.change(func(state *sidecarReviewerState) {
				state.choice = terms.Choice
				if self.target.isDraft {
					state.acceptedModel, state.acceptedQuote = model, terms.quote
				}
			})
			if !self.target.isDraft {
				self.reader.ask(false)
			}
		}}, nil
	}
}

func sidecarReviewerTermsSame(terms *SidecarReviewerTerms, other *SidecarReviewerTerms) bool {
	return *terms.Choice == *other.Choice && terms.Summary == other.Summary && terms.CheckNanoUsd == other.CheckNanoUsd && terms.Label == other.Label &&
		terms.quote == other.quote
}

// Whether two reviews ask for the same disclosures, in the same versions.
func sidecarReviewAsksSame(asks []*SidecarReviewAsk, others []*SidecarReviewAsk) bool {
	return slices.EqualFunc(asks, others, func(ask *SidecarReviewAsk, other *SidecarReviewAsk) bool { return ask.Key == other.Key })
}

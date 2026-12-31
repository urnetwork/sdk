//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_archive_view_controller.go -- a program's file or share
// (DESIGN-UI T15, T16): the whole program, or a smaller one that a model makes
// for a goal; what leaves with it; and the file, or the link. A controller is
// opened for one act on one program and ends with its sheet.
//
//   - Opening asks for the review of the whole program with no history: a review
//     writes nothing, so the sheet opens on what would leave.
//   - A smaller program is three acts in a row, each reviewed: the model is asked
//     once, its proposal is edited, accepted or discarded, and only what was
//     accepted can be exported or shared. A proposal cost a model's work, and one
//     whose decision failed is gone: nothing is sent again by itself.
//   - History the model may read is not history that leaves. Each choice is its
//     own.
//   - A share is for the network's members until the person says otherwise. Opening
//     it to any account takes the history out, so that strangers get it only by a
//     press of its own after.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// What a controller is for (SidecarProgramArchiveSnapshot.Act). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarProgramExport = "export"
	SidecarProgramShare  = "share"
)

// The longest goal, and the longest description of an import, in characters (sidecar.ProgramSettings.DescriptionMaxCharCount).
const (
	sidecarProgramGoalCharCount        = 2000
	sidecarProgramDescriptionCharCount = 2000
)

// Where a program's file comes from. Each method runs off the view's goroutine.
type sidecarProgramArchiveSource interface {
	sidecarViewMember
	// the core's review of the editor's options, its proposal for them once
	// reviewed, and a decision on one
	reviewEditor(ctx context.Context, options []byte) ([]byte, error)
	propose(ctx context.Context, options []byte) ([]byte, error)
	decide(ctx context.Context, token string, decision string, instructions map[string]string, plans map[string]string) ([]byte, error)
	// records that the person accepted exactly this version of a disclosure
	acknowledge(ctx context.Context, disclosureId string, version int64) error
	// the review of what would leave, and the act on it: path is of a file, ""
	// for a share
	review(ctx context.Context, programId string, options []byte) ([]byte, error)
	act(ctx context.Context, token string, path string) ([]byte, error)
	// whether the program was imported from another tool, which has no description of its own
	isImport(ctx context.Context, programId string) (bool, error)
	// the names of the member's devices by id, what could be read of them
	deviceNames(ctx context.Context) map[string]string
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
	// the view closed
	close()
}

type SidecarProgramArchiveListener interface {
	ProgramArchiveChanged()
}

// What the sheet draws. Immutable.
type SidecarProgramArchiveSnapshot struct {
	Version   int64  `json:"version"`
	Act       string `json:"act"`
	ProgramId string `json:"program_id"`

	// the whole program, else a smaller one for the goal
	ForGoal bool `json:"for_goal"`
	// as it was typed
	Goal         string `json:"goal"`
	AllowHistory bool   `json:"allow_history"`
	// the review of the model that makes it, whose act asks for the proposal, and
	// what it says, nil before
	Editor      *SidecarReview             `json:"editor"`
	EditorTerms *SidecarProgramEditorTerms `json:"editor_terms"`
	// nil before there is one. Deciding: an edit, an acceptance or a discard is on
	// its way. ProposalProblem is a SidecarReviewProblem* value
	Proposal        *SidecarProgramProposal `json:"proposal"`
	Deciding        bool                    `json:"deciding"`
	ProposalProblem string                  `json:"proposal_problem"`

	// the whole program's history leaves with it
	History bool `json:"history"`
	// of a share: whom its link is asked for, a SidecarShare* audience, and those a
	// person can pick from, the narrowest first. Both stay while a choice is reviewed
	// again. "" and none once the review named one that this version doesn't know:
	// the sheet then says nothing of who can open the link. What a share is for is
	// said by Contents.Audience alone
	Audience  string      `json:"audience"`
	Audiences *StringList `json:"audiences"`
	// of a share of a whole import: the person can say what it does (SetDescription), which is optional and which anyone
	// with the link reads. Description is as it was typed, and DescriptionOverCount by how many characters it is too long,
	// 0 where it fits
	TakesDescription     bool   `json:"takes_description"`
	Description          string `json:"description"`
	DescriptionOverCount int64  `json:"description_over_count"`
	// the review of what leaves, and what does, nil before
	Review   *SidecarReview          `json:"review"`
	Contents *SidecarProgramContents `json:"contents"`
	// how large the file is that was written; 0 before
	WrittenByteCount int64 `json:"written_byte_count"`
	// on ur.io, the name its page takes that file by, once; "" before, and in an app
	WrittenFile string `json:"written_file"`
}

// The snapshot's state. Immutable.
type sidecarProgramArchiveState struct {
	forGoal      bool
	goal         string
	allowHistory bool
	editor       sidecarReviewState[SidecarProgramEditorTerms]
	proposal     *SidecarProgramProposal
	deciding     bool
	problem      string

	history          bool
	isImport         bool
	description      string
	audience         string
	audiences        *StringList
	review           sidecarReviewState[SidecarProgramContents]
	writtenByteCount int64
	writtenFile      string
}

type SidecarProgramArchiveViewController struct {
	*sidecarView[sidecarProgramArchiveState]
	source    sidecarProgramArchiveSource
	act       string
	programId string

	editor   *sidecarReviewer[sidecarProgramArchiveState, SidecarProgramEditorTerms]
	reviewer *sidecarReviewer[sidecarProgramArchiveState, SidecarProgramContents]

	// the proposal shown, nil for none, and how many there were
	held          *sidecarHeldProposal
	proposalCount int64
	expiries      sidecarViewAsks
	decisions     sidecarViewSends

	// the files with no text that were chosen
	binary []string
	// where the file goes
	path   string
	opened bool
}

// Opens the export of a program to a file, or its share as a link, for the
// member signed in to api.
func (self *Sidecar) OpenProgramExportViewController(api *Api, programId string) *SidecarProgramArchiveViewController {
	programId = idTextOf(programId)
	source := newSidecarProgramArchiveSource(self, api, SidecarProgramExport, programId)
	return newSidecarProgramArchiveViewController(self.ctx, source, SidecarProgramExport, programId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func (self *Sidecar) OpenProgramShareViewController(api *Api, programId string) *SidecarProgramArchiveViewController {
	programId = idTextOf(programId)
	source := newSidecarProgramArchiveSource(self, api, SidecarProgramShare, programId)
	return newSidecarProgramArchiveViewController(self.ctx, source, SidecarProgramShare, programId, defaultSidecarViewSettings(), defaultSidecarReviewSettings())
}

func newSidecarProgramArchiveViewController(
	ownerCtx context.Context,
	source sidecarProgramArchiveSource,
	act string,
	programId string,
	viewSettings *sidecarViewSettings,
	settings *sidecarReviewSettings,
) *SidecarProgramArchiveViewController {
	self := &SidecarProgramArchiveViewController{
		source:    source,
		act:       act,
		programId: programId,
	}
	form := sidecarProgramArchiveState{audiences: NewStringList()}
	if act == SidecarProgramShare {
		form.audience = SidecarShareTeam
	}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, form, sidecarViewHooks[sidecarProgramArchiveState]{
		member: source,
		left: func(state *sidecarProgramArchiveState) {
			state.review.problem = SidecarReviewProblemNotAllowed
		},
		start: self.start,
		stop: func() {
			self.editor.stop()
			self.reviewer.stop()
		},
	})
	self.editor = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarProgramArchiveState, SidecarProgramEditorTerms]{
		settings: settings,
		stateOf: func(state *sidecarProgramArchiveState) *sidecarReviewState[SidecarProgramEditorTerms] {
			return &state.editor
		},
		review:      self.readEditor,
		act:         self.propose,
		disclosures: source.disclosures,
	})
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarProgramArchiveState, SidecarProgramContents]{
		settings: settings,
		stateOf: func(state *sidecarProgramArchiveState) *sidecarReviewState[SidecarProgramContents] {
			return &state.review
		},
		review:      self.readContents,
		act:         self.send,
		reviewed:    self.reviewed,
		disclosures: source.disclosures,
	})
	context.AfterFunc(self.ctx, source.close)
	return self
}

func (self *SidecarProgramArchiveViewController) AddListener(listener SidecarProgramArchiveListener) Sub {
	return self.listen(listener.ProgramArchiveChanged)
}

func (self *SidecarProgramArchiveViewController) GetSnapshot() *SidecarProgramArchiveSnapshot {
	state, version, _ := self.since(0)
	return &SidecarProgramArchiveSnapshot{
		Version:          version,
		Act:              self.act,
		ProgramId:        self.programId,
		ForGoal:          state.forGoal,
		Goal:             state.goal,
		AllowHistory:     state.allowHistory,
		Editor:           state.editor.snapshot(state.goalFits(), true),
		EditorTerms:      state.editor.shown,
		Proposal:         state.proposal,
		Deciding:         state.deciding,
		ProposalProblem:  state.problem,
		History:          state.history,
		Audience:         state.audience,
		Audiences:        state.audiences,
		Review:           state.review.snapshot(state.isWhole(), true),
		Contents:         state.review.shown,
		WrittenByteCount: state.writtenByteCount,
		WrittenFile:      state.writtenFile,

		TakesDescription:     state.takesDescription(),
		Description:          state.description,
		DescriptionOverCount: state.descriptionOverCount(),
	}
}

// Whether what leaves is said, so that it can be reviewed.
func (self *sidecarProgramArchiveState) isWhole() bool {
	return (!self.forGoal || self.proposal != nil && self.proposal.Accepted) && self.descriptionOverCount() == 0
}

// Whether what the person says of the program goes with it: the core takes it for an import that is shared whole, with no
// history beside it. What was typed stays while it doesn't.
func (self *sidecarProgramArchiveState) takesDescription() bool {
	return self.isImport && !self.forGoal && !self.history
}

func (self *sidecarProgramArchiveState) descriptionOverCount() int64 {
	if !self.takesDescription() {
		return 0
	}
	return int64(max(0, len([]rune(strings.TrimSpace(self.description)))-sidecarProgramDescriptionCharCount))
}

func (self *sidecarProgramArchiveState) goalFits() bool {
	return self.forGoal && self.proposal == nil && strings.TrimSpace(self.goal) != "" && len([]rune(self.goal)) <= sidecarProgramGoalCharCount
}

func (self *SidecarProgramArchiveViewController) start() {
	self.editor.start()
	self.reviewer.start()
	if self.held != nil {
		self.watchExpiry()
	}
	if !self.opened {
		self.opened = true
		self.reviewer.ask()
	}
}

// Reads the review again after one that failed or was over, or a disclosure's
// text.
func (self *SidecarProgramArchiveViewController) Refresh() {
	self.do(func() {
		switch state := self.current(); {
		case state.editor.textsUnread:
			self.editor.readTexts()
		case state.review.shown == nil && !state.review.reviewing:
			self.reviewer.ask()
		}
	})
}

// Whether nothing was sent that the choices of the sheet are bound to.
func (self *SidecarProgramArchiveViewController) open() bool {
	state := self.current()
	return !state.editor.acting && !state.deciding && self.reviewer.open()
}

// Chooses the whole program, or a smaller one for a goal.
func (self *SidecarProgramArchiveViewController) SetForGoal(forGoal bool) {
	self.do(func() {
		if self.current().forGoal == forGoal || !self.open() {
			return
		}
		self.dropProposal("")
		self.editor.giveUp("")
		self.reviewer.giveUp("")
		self.change(func(state *sidecarProgramArchiveState) {
			state.forGoal = forGoal
		})
		if !forGoal {
			self.reviewer.ask()
		}
	})
}

// The goal as it is typed, and whether the model may read the program's history
// for it. A review of the goal before is given up.
func (self *SidecarProgramArchiveViewController) SetGoal(goal string) {
	self.do(func() {
		if self.current().goal != goal && self.held == nil && self.open() {
			self.editor.giveUp("")
			self.change(func(state *sidecarProgramArchiveState) {
				state.goal = goal
				state.problem = ""
			})
		}
	})
}

func (self *SidecarProgramArchiveViewController) SetAllowHistory(allow bool) {
	self.do(func() {
		if self.current().allowHistory != allow && self.held == nil && self.open() {
			self.editor.giveUp("")
			self.change(func(state *sidecarProgramArchiveState) {
				state.allowHistory = allow
				state.problem = ""
			})
		}
	})
}

func (self *sidecarProgramArchiveState) editorOptions() sidecarJsonObject {
	options := sidecarJsonObject{}
	options.setText("goal", self.goal)
	options.setValue("allow_history", self.allowHistory)
	return options
}

// Asks which model would make the smaller program, and what its provider sees.
// It runs nothing.
func (self *SidecarProgramArchiveViewController) ReviewEditor() {
	self.do(func() {
		if state := self.current(); state.goalFits() && state.editor.shown == nil && !state.editor.reviewing {
			self.change(func(state *sidecarProgramArchiveState) {
				state.problem = ""
			})
			self.editor.ask()
		}
	})
}

func (self *SidecarProgramArchiveViewController) readEditor() func(ctx context.Context, now time.Time) (*sidecarHeldEditor, error) {
	state := self.current()
	if !state.goalFits() {
		return nil
	}
	options := state.editorOptions()
	return func(ctx context.Context, now time.Time) (*sidecarHeldEditor, error) {
		encoded, err := self.source.reviewEditor(ctx, options.encode())
		if err != nil {
			return nil, err
		}
		return newSidecarProgramEditorReview(encoded, self.programId, options, now)
	}
}

// Accepts what the editor's review asks, or takes that back.
func (self *SidecarProgramArchiveViewController) AcceptEditor(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.editor.accept(reviewVersion, key, accepted)
	})
}

// Asks the model for the smaller program, once.
func (self *SidecarProgramArchiveViewController) Propose(reviewVersion int64) {
	self.do(func() {
		self.editor.actOn(reviewVersion)
	})
}

func (self *SidecarProgramArchiveViewController) propose(review *sidecarHeldEditor) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	options := self.current().editorOptions()
	options.setText("editor_review", review.token)
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		for _, ask := range review.asks {
			if err := self.source.acknowledge(ctx, ask.disclosureId, ask.disclosureVersion); err != nil {
				return nil, err
			}
		}
		encoded, err := self.source.propose(ctx, options.encode())
		if err != nil {
			return nil, err
		}
		proposal, err := newSidecarProgramProposal(encoded, self.programId, review.shown, nil, false, time.Now())
		if err != nil {
			return nil, err
		}
		return &sidecarReviewOutcome{
			stage: SidecarReviewStageDone,
			then:  func() { self.showProposal(proposal) },
		}, nil
	}
}

func (self *SidecarProgramArchiveViewController) showProposal(proposal *sidecarHeldProposal) {
	self.proposalCount += 1
	proposal.shown.Version = self.proposalCount
	self.held = proposal
	self.change(func(state *sidecarProgramArchiveState) {
		state.proposal = proposal.shown
		state.deciding = false
		state.problem = ""
	})
	self.watchExpiry()
}

// Lets the proposal go, and the editor's review with it: the goal stands.
func (self *SidecarProgramArchiveViewController) dropProposal(problem string) {
	self.held = nil
	self.expiries.drop()
	self.change(func(state *sidecarProgramArchiveState) {
		state.proposal = nil
		state.deciding = false
		state.problem = problem
	})
}

func (self *SidecarProgramArchiveViewController) watchExpiry() {
	held := self.held
	sidecarViewAsk(self.sidecarView, &self.expiries, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(held.expiresAt.Add(-self.editor.settings.ExpiryMargin)))
	}, func(_ bool, err error) {
		if err == nil && self.held != nil && self.held.token == held.token && !self.current().deciding && self.reviewer.open() {
			self.editor.giveUp("")
			self.reviewer.giveUp("")
			self.dropProposal(SidecarReviewProblemExpired)
		}
	})
}

// Whether the proposal of version is the one shown, and can still be decided.
func (self *SidecarProgramArchiveViewController) shows(proposalVersion int64) bool {
	return self.held != nil && self.held.shown.Version == proposalVersion && !self.current().deciding
}

// Replaces one agent's instructions. The proposal comes back whole, as another.
func (self *SidecarProgramArchiveViewController) EditProposal(proposalVersion int64, agent string, instructions string) {
	self.do(func() {
		known := self.held != nil && slices.ContainsFunc(self.held.shown.Agents.getAll(), func(one *SidecarProposalAgent) bool {
			return one.Name == agent && !one.LeftOut && one.Instructions != instructions
		})
		if self.shows(proposalVersion) && !self.held.shown.Accepted && known {
			self.decide("edit", map[string]string{agent: instructions}, nil)
		}
	})
}

// Accepts that one agent runs on the personal plan named, or takes that back.
func (self *SidecarProgramArchiveViewController) AcceptPlan(proposalVersion int64, agent string, accepted bool) {
	self.do(func() {
		if self.shows(proposalVersion) && !self.held.shown.Accepted {
			self.held = self.held.withPlan(agent, accepted)
			self.change(func(state *sidecarProgramArchiveState) {
				state.proposal = self.held.shown
			})
		}
	})
}

// Saves the smaller program. What leaves with it is reviewed after.
func (self *SidecarProgramArchiveViewController) AcceptProposal(proposalVersion int64) {
	self.do(func() {
		if self.shows(proposalVersion) && self.held.shown.CanAccept {
			self.decide("accept", nil, self.held.plans())
		}
	})
}

func (self *SidecarProgramArchiveViewController) DiscardProposal(proposalVersion int64) {
	self.do(func() {
		if self.shows(proposalVersion) && !self.held.shown.Accepted {
			self.decide("discard", nil, nil)
		}
	})
}

func (self *SidecarProgramArchiveViewController) decide(decision string, instructions map[string]string, plans map[string]string) {
	held := self.held
	terms := self.current().editor.shown
	self.change(func(state *sidecarProgramArchiveState) {
		state.deciding = true
	})
	sidecarViewSend(self.sidecarView, &self.decisions, func(ctx context.Context) (*sidecarHeldProposal, error) {
		if !time.Now().Before(held.expiresAt) {
			return nil, errSidecarReviewExpired
		}
		encoded, err := self.source.decide(ctx, held.token, decision, instructions, plans)
		if err != nil {
			return nil, err
		}
		if decision == "discard" {
			if object := newSidecarJsonObject(encoded); !object.flag("discarded") || object.flag("accepted") {
				return nil, errSidecarReview
			}
			return nil, nil
		}
		return newSidecarProgramProposal(encoded, self.programId, terms, held, decision == "accept", time.Now())
	}, func(next *sidecarHeldProposal, err error) {
		if next != nil {
			self.showProposal(next)
			return
		}
		problem := ""
		if err != nil {
			// the core turned the handle over or let it go: this one is spent
			problem = sidecarReviewProblem(err, SidecarReviewProblemActFailed)
		}
		self.editor.giveUp("")
		self.dropProposal(problem)
	})
}

// Chooses a piece of history that leaves with the accepted proposal's file.
func (self *SidecarProgramArchiveViewController) SetCitation(proposalVersion int64, key string, included bool) {
	self.do(func() {
		if !self.shows(proposalVersion) || !self.held.shown.Accepted || !self.reviewer.open() {
			return
		}
		self.reviewer.giveUp("")
		self.held = self.held.withCitation(key, included)
		self.change(func(state *sidecarProgramArchiveState) {
			state.proposal = self.held.shown
		})
	})
}

// Whether the whole program's history leaves with it. What leaves is reviewed
// again.
func (self *SidecarProgramArchiveViewController) SetHistory(history bool) {
	self.do(func() {
		if state := self.current(); state.history != history && !state.forGoal && self.open() {
			self.binary = nil
			self.change(func(state *sidecarProgramArchiveState) {
				state.history = history
			})
			self.reviewer.ask()
		}
	})
}

// What the person says of the import, as it is typed. The review before is given up, since the link's page shows it: ask
// with Review once it is typed.
func (self *SidecarProgramArchiveViewController) SetDescription(description string) {
	self.do(func() {
		if state := self.current(); state.description != description && state.takesDescription() && self.open() {
			self.reviewer.giveUp("")
			self.change(func(state *sidecarProgramArchiveState) {
				state.description = description
			})
		}
	})
}

// Whom the link is for, one of the snapshot's Audiences. What leaves is reviewed again,
// for any account with no history in it: that takes a press of its own after.
func (self *SidecarProgramArchiveViewController) SetAudience(audience string) {
	self.do(func() {
		state := self.current()
		if state.audience == audience || state.review.shown == nil || !state.review.shown.Audiences.Contains(audience) || !self.open() {
			return
		}
		if audience == SidecarShareAnyone {
			self.binary = nil
			if self.held != nil {
				for _, citation := range self.held.shown.Citations.getAll() {
					self.held = self.held.withCitation(citation.Key, false)
				}
			}
		}
		self.change(func(state *sidecarProgramArchiveState) {
			state.audience = audience
			if audience == SidecarShareAnyone {
				state.history = false
				if self.held != nil {
					state.proposal = self.held.shown
				}
			}
		})
		self.reviewer.ask()
	})
}

// The audiences to pick from are those of the last review. A share for any account
// that the core would not review is for the members again: the network's setting may
// allow no more, and the next review says so. Of an audience that this version
// doesn't know the sheet keeps no choice at all.
func (self *SidecarProgramArchiveViewController) reviewed(review *sidecarHeldContents, err error) {
	if self.act != SidecarProgramShare {
		return
	}
	self.change(func(state *sidecarProgramArchiveState) {
		switch {
		case err == nil:
			state.audience, state.audiences = review.shown.Audience, review.shown.Audiences
			state.isImport = review.shown.isImport
		case errors.Is(err, errSidecarShareAudience):
			state.audience, state.audiences = "", NewStringList()
		case state.audience == SidecarShareAnyone:
			state.audience = SidecarShareTeam
		}
	})
}

// Whether one file that no scan can read leaves too. What leaves is reviewed
// again.
func (self *SidecarProgramArchiveViewController) SetBinary(reviewVersion int64, key string, included bool) {
	self.do(func() {
		if !self.reviewer.shows(reviewVersion) {
			return
		}
		chosen := []string{}
		changed := false
		for _, file := range self.current().review.shown.Binary.getAll() {
			fileIncluded := file.Included
			if file.Key == key && file.Included != included {
				fileIncluded = included
				changed = true
			}
			if fileIncluded {
				chosen = append(chosen, file.Key)
			}
		}
		if changed {
			self.binary = chosen
			self.reviewer.ask()
		}
	})
}

// Asks the core what would leave: the whole program as it was chosen, or the
// accepted proposal with the history chosen for it.
func (self *SidecarProgramArchiveViewController) Review() {
	self.do(func() {
		if state := self.current(); state.review.shown == nil && !state.review.reviewing && !state.deciding {
			self.reviewer.ask()
		}
	})
}

func (self *SidecarProgramArchiveViewController) readContents() func(ctx context.Context, now time.Time) (*sidecarHeldContents, error) {
	state := self.current()
	programId := self.programId
	options := sidecarJsonObject{}
	history := state.history
	if !state.isWhole() {
		return nil
	}
	if state.forGoal {
		if self.held == nil || !self.held.shown.Accepted {
			return nil
		}
		programId = self.held.programId
		citations := []string{}
		for _, citation := range self.held.shown.Citations.getAll() {
			if citation.Included {
				citations = append(citations, citation.Key)
			}
		}
		slices.Sort(citations)
		history = 0 < len(citations)
		options.setText("proposal", self.held.token)
		options.setValue("citations", citations)
	}
	options.setValue("history", history)
	if self.act == SidecarProgramShare {
		audience := state.audience
		if audience == "" {
			// the narrowest, as a sheet opens
			audience = SidecarShareTeam
		}
		options.setText("audience", audience)
		if description := strings.TrimSpace(state.description); description != "" && state.takesDescription() {
			options.setText("description", description)
		}
	}
	readsKind := self.act == SidecarProgramShare && !state.forGoal
	if history && 0 < len(self.binary) {
		options.setValue("binary", self.binary)
	}
	return func(ctx context.Context, now time.Time) (*sidecarHeldContents, error) {
		encoded, err := self.source.review(ctx, programId, options.encode())
		if err != nil {
			return nil, err
		}
		held, err := newSidecarProgramContents(encoded, programId, self.act == SidecarProgramShare, options, now)
		if err == nil && readsKind {
			// one whose kind can't be read is shared as it is, with no description of the person's
			held.shown.isImport, _ = self.source.isImport(ctx, programId)
		}
		if err == nil && 0 < held.shown.Servers.Len() {
			names := self.source.deviceNames(ctx)
			for _, server := range held.shown.Servers.getAll() {
				server.Name = names[server.Key]
			}
		}
		return held, err
	}
}

// Writes what the review of version says to path, where no file stands. The app
// moves it to the place the person picked. A page gives no path: its Worker names
// the file.
func (self *SidecarProgramArchiveViewController) Export(reviewVersion int64, path string) {
	self.do(func() {
		if self.act == SidecarProgramExport && (path != "") == sidecarProgramFileHasPath {
			self.path = path
			self.reviewer.actOn(reviewVersion)
		}
	})
}

// Shares what the review of version says.
func (self *SidecarProgramArchiveViewController) Share(reviewVersion int64) {
	self.do(func() {
		if self.act == SidecarProgramShare {
			self.reviewer.actOn(reviewVersion)
		}
	})
}

func (self *SidecarProgramArchiveViewController) send(review *sidecarHeldContents) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	path := self.path
	programId := self.programId
	if self.held != nil {
		programId = self.held.programId
	}
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		encoded, err := self.source.act(ctx, review.token, path)
		if err != nil {
			return nil, err
		}
		if self.act == SidecarProgramShare {
			stage, warning, err := review.shown.shareOutcome(encoded)
			if err != nil {
				return nil, err
			}
			shown := *review.shown
			shown.Warning = warning
			return &sidecarReviewOutcome{stage: stage, then: func() {
				self.change(func(state *sidecarProgramArchiveState) {
					state.review.shown = &shown
				})
			}}, nil
		}
		object := newSidecarJsonObject(encoded)
		writtenProgramId, _ := object.id("program_id")
		byteCount, _ := object.count("byte_count")
		writtenFile, _ := object.text("written_file")
		if writtenProgramId != programId || byteCount == 0 || writtenFile != "" && !sidecarPageFileNameFits(writtenFile) {
			return nil, errSidecarReview
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.change(func(state *sidecarProgramArchiveState) {
				state.writtenByteCount = byteCount
				state.writtenFile = writtenFile
			})
		}}, nil
	}
}

// Goes back one step: from what leaves to the accepted proposal, or from the
// editor's review to the goal. A share that waits for an approval goes on there.
func (self *SidecarProgramArchiveViewController) Back() {
	self.do(func() {
		state := self.current()
		if !state.forGoal || state.deciding {
			return
		}
		if state.proposal != nil {
			self.reviewer.back()
		} else {
			self.editor.back()
		}
	})
}

// Sets a field to a value that encodes.
func (self sidecarJsonObject) setValue(name string, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	self[name] = encoded
}

//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_skill_import_view_controller.go -- one of the member's imports, and what
// can be done with it (DESIGN-UI T57, T58): talk, stop, start again, open a pull
// request, raise its month, keep it despite a warning, update and remove it.
//
//   - Each act is two steps: what it would do is read and shown, and exactly that is
//     sent. The import is read again before both, and one that is not the one on the
//     screen, to its machine and its files, ends the act.
//   - An act is sent once. What it came to is what the core says after it: a new
//     limit is never the one that was typed.
//   - Talk opens the import's own session. It sends nothing in it.
//   - A warning that can't be read again stays, for as long as it is of this import.

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/urnetwork/connect"
)

// Where an import comes from, and the acts on it. Each method runs off the view's
// goroutine.
type sidecarSkillImportSource interface {
	sidecarViewMember
	featured(ctx context.Context) ([]byte, error)
	installed(ctx context.Context, name string) ([]byte, error)
	warning(ctx context.Context, name string) ([]byte, error)
	reviewUpdate(ctx context.Context, request []byte) ([]byte, error)
	reviewRemoval(ctx context.Context, name string) ([]byte, error)
	update(ctx context.Context, request []byte) ([]byte, error)
	// stops, starts again, proposes a pull request, or raises the month
	control(ctx context.Context, request []byte) ([]byte, error)
	remove(ctx context.Context, request []byte) error
	keep(ctx context.Context, request []byte) error
	// opens the import's session, and says where it is
	talk(ctx context.Context, request []byte) (*sidecarSkillTalk, error)
	disclosures(ctx context.Context, ids []string) []*SidecarDisclosureText
	acknowledge(ctx context.Context, disclosureId string, version int64) error
}

// The session of an import that a person opened.
type sidecarSkillTalk struct {
	agentId string
	// what a page opens the thread by, "" in an app
	harnessId string
	runId     string
}

type SidecarSkillImportListener interface {
	SkillImportChanged()
}

// What can be done with an import (Ask, SidecarSkillTerms.Act). Keep these untyped
// so gomobile exports them on every app platform.
const (
	SidecarSkillActStop  = "stop"
	SidecarSkillActRetry = "retry"
	// open the pull request of a branch
	SidecarSkillActPull = "pull"
	// raise this month's limit
	SidecarSkillActRaise = "raise"
	// keep it despite its warning
	SidecarSkillActKeep   = "keep"
	SidecarSkillActUpdate = "update"
	SidecarSkillActRemove = "remove"
)

// What an act would do, whole. Immutable.
type SidecarSkillTerms struct {
	Act string `json:"act"`
	// the import, and its version
	Name   string `json:"name"`
	Commit string `json:"commit"`
	// of a pull request; nil for any other act
	Pull *SidecarSkillPull `json:"pull"`
	// of a raise: the month, what is spent, its limit and the one asked for
	Period          string `json:"period"`
	SpentNanoUsd    int64  `json:"spent_nano_usd"`
	LimitNanoUsd    int64  `json:"limit_nano_usd"`
	NewLimitNanoUsd int64  `json:"new_limit_nano_usd"`
	// of keeping it
	Warning *SidecarSkillWarning `json:"warning"`
	Update  *SidecarSkillUpdate  `json:"update"`

	action *sidecarSkillAction
	digest string
}

// What came of an act. Immutable.
type SidecarSkillActResult struct {
	Act string `json:"act"`
	// a raise that waits for its approval: the limit stands until then
	IsPending bool `json:"is_pending"`
}

// What the page draws. Immutable.
type SidecarSkillImportSnapshot struct {
	Version int64 `json:"version"`
	// of the import
	Read *SidecarReadState `json:"read"`
	// nil before it is read
	Import *SidecarSkillImport `json:"import"`
	// what it can reach, whole; nil when it could not be read
	Reach *SidecarDisclosureText `json:"reach"`
	// it was removed: there is no page
	IsRemoved bool `json:"is_removed"`

	// the act that is open, a SidecarSkillAct* value, "" for none
	Act string `json:"act"`
	// the limit of a raise as it is typed, in USD
	LimitText string `json:"limit_text"`
	LimitFits bool   `json:"limit_fits"`
	// nil before the review
	Terms  *SidecarSkillTerms `json:"terms"`
	Review *SidecarReview     `json:"review"`
	// a file of an update, nil for none open
	File *SidecarSkillFileText `json:"file"`
	// nil before an act was made
	Result *SidecarSkillActResult `json:"result"`

	// the session is being opened, or could not be
	Talking    bool `json:"talking"`
	TalkFailed bool `json:"talk_failed"`
	// the agent to show, "" for none: CloseTalk once it is shown
	TalkAgentId string `json:"talk_agent_id"`
	// on ur.io the harness and the run that OpenHarnessThreadViewController takes beside
	// it. "" in an app, which shows the agent by its id
	TalkHarnessId string `json:"talk_harness_id"`
	TalkRunId     string `json:"talk_run_id"`
}

// The snapshot's state. Immutable.
type sidecarSkillImportState struct {
	read      sidecarRead
	item      *SidecarSkillImport
	reach     *SidecarDisclosureText
	isRemoved bool

	act       string
	limitText string
	review    sidecarReviewState[SidecarSkillTerms]
	file      *SidecarSkillFileText
	result    *SidecarSkillActResult

	talking    bool
	talkFailed bool
	// the zero value for none. Immutable
	talk sidecarSkillTalk
}

// An import as a page reads it.
type sidecarSkillImportRead struct {
	item  *SidecarSkillImport
	reach *SidecarDisclosureText
}

type SidecarSkillImportViewController struct {
	*sidecarView[sidecarSkillImportState]
	source   sidecarSkillImportSource
	name     string
	settings *sidecarSkillSettings

	// between Start and Stop
	shown     bool
	reader    *sidecarReader[sidecarSkillImportState, *sidecarSkillImportRead]
	refreshes sidecarViewAsks
	// the commit the release has of it, "" while it is not known
	releases      sidecarViewAsks
	releaseCommit string

	// the branch of a pull request that is asked for, by its key
	branchKey string
	reviewer  *sidecarReviewer[sidecarSkillImportState, SidecarSkillTerms]
	files     sidecarViewAsks
	talks     sidecarViewSends
}

// Opens an import, by its key, for the member signed in to api.
func (self *Sidecar) OpenSkillImportViewController(api *Api, name string) *SidecarSkillImportViewController {
	return newSidecarSkillImportViewController(
		self.ctx, newSidecarSkillImportSource(self, api), name, defaultSidecarViewSettings(), defaultSidecarReviewSettings(), defaultSidecarSkillSettings(),
	)
}

func newSidecarSkillImportViewController(
	ownerCtx context.Context,
	source sidecarSkillImportSource,
	name string,
	viewSettings *sidecarViewSettings,
	reviewSettings *sidecarReviewSettings,
	settings *sidecarSkillSettings,
) *SidecarSkillImportViewController {
	self := &SidecarSkillImportViewController{source: source, name: name, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarSkillImportState{}, sidecarViewHooks[sidecarSkillImportState]{
		member: source,
		left: func(state *sidecarSkillImportState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			self.reviewer.start()
			if file := self.current().file; file != nil && file.Loading {
				self.readFile(file.File)
			}
			self.shown = true
			self.read(false)
		},
		stop: func() {
			self.shown = false
			self.reviewer.stop()
		},
	})
	self.reader = &sidecarReader[sidecarSkillImportState, *sidecarSkillImportRead]{
		view:   self.sidecarView,
		readOf: func(state *sidecarSkillImportState) *sidecarRead { return &state.read },
		read:   self.readImport,
		set: func(state *sidecarSkillImportState, read *sidecarSkillImportRead) bool {
			self.setImport(state, read)
			return false
		},
	}
	self.reviewer = newSidecarReviewer(self.sidecarView, sidecarReviewerConfig[sidecarSkillImportState, SidecarSkillTerms]{
		settings:    reviewSettings,
		stateOf:     func(state *sidecarSkillImportState) *sidecarReviewState[SidecarSkillTerms] { return &state.review },
		review:      self.readTerms,
		act:         self.act,
		disclosures: source.disclosures,
	})
	return self
}

func (self *SidecarSkillImportViewController) AddListener(listener SidecarSkillImportListener) Sub {
	return self.listen(listener.SkillImportChanged)
}

func (self *SidecarSkillImportViewController) GetSnapshot() *SidecarSkillImportSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarSkillImportSnapshot{
		Version: version, Read: state.read.snapshot(), Import: state.item, Reach: state.reach, IsRemoved: state.isRemoved,
		Act: state.act, LimitText: state.limitText, Terms: state.review.shown, File: state.file, Result: state.result,
		Talking: state.talking, TalkFailed: state.talkFailed, TalkAgentId: state.talk.agentId, TalkHarnessId: state.talk.harnessId, TalkRunId: state.talk.runId,
	}
	_, snapshot.LimitFits = state.newLimit()
	snapshot.Review = state.review.snapshot(state.act != "" && (state.act != SidecarSkillActRaise || snapshot.LimitFits), true)
	return snapshot
}

// The limit that is typed, false for one that raises nothing.
func (self *sidecarSkillImportState) newLimit() (int64, bool) {
	limit, ok := parseSidecarUsd(self.limitText)
	return limit, ok && self.item != nil && self.item.LimitNanoUsd < limit
}

// Reads again what could not be read: the import, or the text of a disclosure.
func (self *SidecarSkillImportViewController) Refresh() {
	self.do(func() {
		state := self.current()
		if state.isRemoved {
			return
		}
		if state.review.textsUnread {
			self.reviewer.readTexts()
		}
		self.read(true)
	})
}

// Reads the import, while it is there and shown.
func (self *SidecarSkillImportViewController) read(asked bool) {
	if self.shown && !self.current().isRemoved {
		self.reader.ask(asked)
	}
}

// The import as it is now, by its name.
func (self *SidecarSkillImportViewController) readInstalled(ctx context.Context) (*SidecarSkillImport, error) {
	encoded, err := self.source.installed(ctx, self.name)
	if err != nil {
		return nil, err
	}
	imports, ok := newSidecarSkillImports(encoded)
	if !ok || len(imports) != 1 || imports[0].Name != self.name {
		return nil, &sidecarReadError{}
	}
	return imports[0], nil
}

func (self *SidecarSkillImportViewController) readImport(ctx context.Context) (*sidecarSkillImportRead, error) {
	item, err := self.readInstalled(ctx)
	if err != nil {
		return nil, err
	}
	item.Warning, err = readSidecarSkillWarning(ctx, self.source, item.reference)
	if err != nil {
		held, _, _ := self.since(0)
		if held.item == nil || !held.item.reference.same(item.reference) {
			return nil, err
		}
		item.Warning = held.item.Warning
	}
	read := &sidecarSkillImportRead{item: item}
	for _, text := range self.source.disclosures(ctx, []string{sidecarSkillReachDisclosureId}) {
		if text != nil && text.Id == sidecarSkillReachDisclosureId {
			read.reach = text
		}
	}
	return read, nil
}

func (self *SidecarSkillImportViewController) setImport(state *sidecarSkillImportState, read *sidecarSkillImportRead) {
	if read.reach != nil {
		state.reach = read.reach
	}
	self.setItem(state, read.item)
	if read.item.Values.IsFeatured && self.releaseCommit == "" {
		self.do(self.readRelease)
	}
	if read.item.moves() {
		self.do(self.refreshLater)
	}
}

func (self *SidecarSkillImportViewController) setItem(state *sidecarSkillImportState, item *SidecarSkillImport) {
	item.HasUpdate = item.Values.IsFeatured && self.releaseCommit != "" && self.releaseCommit != item.Values.Commit
	state.item = item
}

func (self *SidecarSkillImportViewController) refreshLater() {
	sidecarViewAsk(self.sidecarView, &self.refreshes, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.RefreshInterval)
	}, func(_ bool, err error) {
		if err == nil {
			self.read(false)
		}
	})
}

// Whether the release has another version. Without an answer nothing is said.
func (self *SidecarSkillImportViewController) readRelease() {
	if self.releases.asking() {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.releases, func(ctx context.Context) ([]*SidecarSkill, error) {
		// for the version alone, so one without a price will do
		return readSidecarSkills(ctx, self.source, SidecarInstallNotYet)
	}, func(skills []*SidecarSkill, err error) {
		i := slices.IndexFunc(skills, func(skill *SidecarSkill) bool { return skill.Name == self.name })
		if err != nil || i < 0 || self.current().item == nil {
			return
		}
		self.releaseCommit = skills[i].Commit
		item := *self.current().item
		self.change(func(state *sidecarSkillImportState) {
			self.setItem(state, &item)
		})
	})
}

// Opens an act. All but a raise are reviewed at once; key is the branch of a pull
// request, "" for any other.
func (self *SidecarSkillImportViewController) Ask(act string, key string) {
	self.do(func() {
		state := self.current()
		if state.isRemoved || state.review.acting || state.item == nil || !state.item.can(act, key) {
			return
		}
		self.branchKey = key
		self.leaveAct()
		self.change(func(state *sidecarSkillImportState) {
			state.act = act
			state.result = nil
		})
		if act != SidecarSkillActRaise {
			self.reviewer.ask()
		}
	})
}

func (self *SidecarSkillImport) can(act string, key string) bool {
	switch act {
	case SidecarSkillActStop, SidecarSkillActRetry, SidecarSkillActRaise:
		return key == "" && self.action(act, "") != nil
	case SidecarSkillActPull:
		return key != "" && self.action(act, key) != nil
	case SidecarSkillActKeep:
		return self.Warning != nil
	case SidecarSkillActUpdate, SidecarSkillActRemove:
		return true
	}
	return false
}

func (self *SidecarSkillImportViewController) leaveAct() {
	self.files.drop()
	self.reviewer.giveUp("")
	self.change(func(state *sidecarSkillImportState) {
		state.act = ""
		state.limitText = ""
		state.file = nil
	})
}

// Closes the act, unless it is being made, with what came of it.
func (self *SidecarSkillImportViewController) CloseAct() {
	self.do(func() {
		if !self.current().review.acting {
			self.leaveAct()
			self.change(func(state *sidecarSkillImportState) {
				state.result = nil
			})
		}
	})
}

// The new limit of a raise as it is typed, in USD.
func (self *SidecarSkillImportViewController) SetLimit(text string) {
	self.do(func() {
		if self.current().act != SidecarSkillActRaise || !self.reviewer.open() || self.current().limitText == text {
			return
		}
		self.reviewer.giveUp("")
		self.change(func(state *sidecarSkillImportState) {
			state.limitText = text
		})
	})
}

// Reviews the raise, or again an act whose review failed.
func (self *SidecarSkillImportViewController) Review() {
	self.do(func() {
		if state := self.current(); state.act != "" && state.review.shown == nil && !state.review.reviewing && self.reviewer.open() {
			self.reviewer.ask()
		}
	})
}

// The import on the screen as it is now: an error once it is another.
func (self *SidecarSkillImportViewController) readSame(ctx context.Context, shown *SidecarSkillImport) (*SidecarSkillImport, error) {
	now, err := self.readInstalled(ctx)
	if err != nil {
		return nil, err
	}
	if !now.reference.same(shown.reference) {
		return nil, errSidecarReview
	}
	return now, nil
}

// The action that was shown, as the import has it now. A raise is also of the same
// month, limit and spend.
func (self *SidecarSkillImport) sameAction(shown *SidecarSkillImport, action *sidecarSkillAction) bool {
	now := self.action(action.act, action.digest)
	return now != nil && sidecarJsonSame(now.wire.encode(), action.wire.encode()) && (action.act != SidecarSkillActRaise ||
		self.Period == shown.Period && self.LimitNanoUsd == shown.LimitNanoUsd && self.SpentNanoUsd == shown.SpentNanoUsd)
}

func (self *SidecarSkillImportViewController) readTerms() func(ctx context.Context, now time.Time) (*sidecarHeldReview[SidecarSkillTerms], error) {
	state := self.current()
	shown, act := state.item, state.act
	if shown == nil || act == "" {
		return nil
	}
	terms := &SidecarSkillTerms{Act: act, Name: shown.Name, Commit: shown.Values.Commit}
	switch act {
	case SidecarSkillActStop, SidecarSkillActRetry, SidecarSkillActPull, SidecarSkillActRaise:
		if terms.action = shown.action(act, self.branchKey); terms.action == nil {
			return nil
		}
		terms.digest = terms.action.digest
		terms.Pull = terms.action.pull
		if act == SidecarSkillActRaise {
			limit, ok := state.newLimit()
			if !ok {
				return nil
			}
			terms.Period, terms.SpentNanoUsd, terms.LimitNanoUsd, terms.NewLimitNanoUsd = shown.Period, shown.SpentNanoUsd, shown.LimitNanoUsd, limit
		}
	}
	held := &sidecarHeldReview[SidecarSkillTerms]{shown: terms}
	return func(ctx context.Context, _ time.Time) (*sidecarHeldReview[SidecarSkillTerms], error) {
		now, err := self.readSame(ctx, shown)
		if err != nil {
			return nil, err
		}
		switch act {
		case SidecarSkillActKeep:
			terms.Warning, err = self.readWarning(ctx, now)
		case SidecarSkillActRemove:
			terms.digest, err = self.readRemoval(ctx, now)
		case SidecarSkillActUpdate:
			var object sidecarJsonObject
			if object, err = self.readUpdate(ctx, sidecarSkillRequestOf(now.Name)); err != nil {
				return nil, err
			}
			var ok bool
			if terms.Update, ok = newSidecarSkillUpdate(object, now, ""); !ok {
				return nil, errSidecarReview
			}
			err = self.askUpdate(ctx, held)
		default:
			if !now.sameAction(shown, terms.action) {
				err = errSidecarReview
			}
		}
		if err != nil {
			return nil, err
		}
		return held, nil
	}
}

// The warning of an import, which it must have.
func (self *SidecarSkillImportViewController) readWarning(ctx context.Context, item *SidecarSkillImport) (*SidecarSkillWarning, error) {
	warning, err := readSidecarSkillWarning(ctx, self.source, item.reference)
	if err == nil && warning == nil {
		err = errSidecarReview
	}
	return warning, err
}

// The digest of what a removal takes away: this import on its own machine.
func (self *SidecarSkillImportViewController) readRemoval(ctx context.Context, item *SidecarSkillImport) (string, error) {
	encoded, err := self.source.reviewRemoval(ctx, item.Name)
	if err != nil {
		return "", err
	}
	object := newSidecarJsonObject(encoded)
	name, _ := object.text("name")
	commit, _ := object.text("commit")
	digest := object.exactText("digest")
	if name != item.Name || commit != item.Values.Commit || !object.same(item.reference.wire, "enclave") || !sidecarDigestFits(digest) {
		return "", errSidecarReview
	}
	return digest, nil
}

func (self *SidecarSkillImportViewController) readUpdate(ctx context.Context, request sidecarJsonObject) (sidecarJsonObject, error) {
	encoded, err := self.source.reviewUpdate(ctx, request.encode())
	if err != nil {
		return nil, err
	}
	return newSidecarJsonObject(encoded), nil
}

// What an update asks: the disclosures, where it needs them, and its licences.
func (self *SidecarSkillImportViewController) askUpdate(ctx context.Context, held *sidecarHeldReview[SidecarSkillTerms]) error {
	update := held.shown.Update
	reach, asking, err := readSidecarSkillDisclosures(ctx, self.source, update.After.Offer.Provider)
	if err != nil {
		return err
	}
	update.After.Reach = reach
	askSidecarSkillDisclosures(held, asking)
	if update.needsLicence {
		held.asks = append(held.asks, &SidecarReviewAsk{Key: SidecarReviewAskLicence, Kind: SidecarReviewAskLicence, Agents: NewStringList()})
	}
	return nil
}

// Opens a file of the update of version: what changes in it, line by line.
func (self *SidecarSkillImportViewController) OpenFile(reviewVersion int64, key string) {
	self.do(func() {
		if !self.reviewer.shows(reviewVersion) || self.current().review.shown.Update == nil {
			return
		}
		if file := self.current().review.shown.Update.file(key); file != nil {
			self.readFile(file)
		}
	})
}

func (self *SidecarSkillImportViewController) readFile(file *SidecarSkillFile) {
	terms, shown := self.current().review.shown, self.current().item
	self.change(func(state *sidecarSkillImportState) {
		state.file = &SidecarSkillFileText{File: file, Loading: true, Lines: NewSidecarDiffLineList()}
	})
	sidecarViewAsk(self.sidecarView, &self.files, func(ctx context.Context) (*SidecarSkillFileText, error) {
		request := sidecarSkillRequestOf(terms.Name)
		request.setText("reviewed", terms.Update.digest)
		request.setText("path", file.Key)
		object, err := self.readUpdate(ctx, request)
		if err != nil {
			return nil, err
		}
		update, ok := newSidecarSkillUpdate(object, shown, file.Key)
		if !ok || update.digest != terms.Update.digest {
			return nil, errSidecarReview
		}
		text, ok := newSidecarSkillFileText(object.object("file"), file)
		if !ok {
			return nil, &sidecarReadError{}
		}
		return text, nil
	}, func(text *SidecarSkillFileText, err error) {
		if err != nil {
			text = &SidecarSkillFileText{File: file, Failed: true, Lines: NewSidecarDiffLineList()}
		}
		self.change(func(state *sidecarSkillImportState) {
			state.file = text
		})
	})
}

func (self *SidecarSkillImportViewController) CloseFile() {
	self.do(func() {
		self.files.drop()
		self.change(func(state *sidecarSkillImportState) {
			state.file = nil
		})
	})
}

// Accepts one of a review's asks, or takes that back.
func (self *SidecarSkillImportViewController) Accept(reviewVersion int64, key string, accepted bool) {
	self.do(func() {
		self.reviewer.accept(reviewVersion, key, accepted)
	})
}

// Does what the review of version shows, once everything it asks is accepted.
func (self *SidecarSkillImportViewController) Confirm(reviewVersion int64) {
	self.do(func() {
		self.reviewer.actOn(reviewVersion)
	})
}

// What an act left of the import, nil for one that is read again.
type sidecarSkillActed struct {
	item      *SidecarSkillImport
	isRemoved bool
	isPending bool
}

func (self *SidecarSkillImportViewController) act(review *sidecarHeldReview[SidecarSkillTerms]) func(ctx context.Context) (*sidecarReviewOutcome, error) {
	shown, terms, asks := self.current().item, review.shown, review.asks
	if shown == nil {
		return nil
	}
	return func(ctx context.Context) (*sidecarReviewOutcome, error) {
		var acted *sidecarSkillActed
		now, err := self.readSame(ctx, shown)
		if err == nil {
			acted, err = self.actOn(ctx, now, shown, terms, asks)
		}
		if err != nil {
			// the page may be old: that is why most acts are refused
			self.do(func() { self.read(false) })
			return nil, err
		}
		return &sidecarReviewOutcome{stage: SidecarReviewStageDone, then: func() {
			self.change(func(state *sidecarSkillImportState) {
				state.result = &SidecarSkillActResult{Act: terms.Act, IsPending: acted.isPending}
				state.isRemoved = acted.isRemoved
				state.file = nil
				if acted.item != nil {
					acted.item.Warning = state.item.Warning
					self.setItem(state, acted.item)
				}
			})
			self.read(false)
		}}, nil
	}
}

// Does what terms say to the import, which is still the one that was shown.
func (self *SidecarSkillImportViewController) actOn(ctx context.Context, item *SidecarSkillImport, shown *SidecarSkillImport, terms *SidecarSkillTerms, asks []*SidecarReviewAsk) (*sidecarSkillActed, error) {
	switch terms.Act {
	case SidecarSkillActKeep:
		return self.keep(ctx, item, terms)
	case SidecarSkillActRemove:
		request := sidecarSkillRequestOf(terms.Name)
		request.setText("reviewed", terms.digest)
		return &sidecarSkillActed{isRemoved: true}, self.source.remove(ctx, request.encode())
	case SidecarSkillActUpdate:
		return self.update(ctx, item, terms, asks)
	}
	return self.control(ctx, item, shown, terms)
}

func (self *SidecarSkillImportViewController) keep(ctx context.Context, item *SidecarSkillImport, terms *SidecarSkillTerms) (*sidecarSkillActed, error) {
	warning, err := self.readWarning(ctx, item)
	if err != nil {
		return nil, err
	}
	if *warning != *terms.Warning {
		return nil, errSidecarReview
	}
	request := sidecarSkillRequestOf(terms.Name)
	request.setText("reviewed", warning.digest)
	request.setText("reason", warning.Reason)
	return &sidecarSkillActed{}, self.source.keep(ctx, request.encode())
}

func (self *SidecarSkillImportViewController) update(ctx context.Context, item *SidecarSkillImport, terms *SidecarSkillTerms, asks []*SidecarReviewAsk) (*sidecarSkillActed, error) {
	update := terms.Update
	if err := acceptSidecarSkillDisclosures(ctx, self.source, asks, update.After.Offer.Provider); err != nil {
		return nil, err
	}
	request := sidecarSkillRequestOf(terms.Name)
	request.setText("reviewed", update.digest)
	if update.needsLicence {
		// one of the review's asks: the act does not come here without it
		request.setValue("licence_reviewed", true)
	}
	encoded, err := self.source.update(ctx, request.encode())
	if err != nil {
		return nil, err
	}
	after, ok := newSidecarSkillImport(newSidecarJsonObject(encoded), false)
	if !ok || !update.After.reference.isInstalledAs(after.reference) || after.reference.wire.same(item.reference.wire, "enclave") || after.Phase != SidecarSkillPhaseReady {
		return nil, errSidecarReview
	}
	return &sidecarSkillActed{item: after}, nil
}

func (self *SidecarSkillImportViewController) control(ctx context.Context, item *SidecarSkillImport, shown *SidecarSkillImport, terms *SidecarSkillTerms) (*sidecarSkillActed, error) {
	if !item.sameAction(shown, terms.action) {
		return nil, errSidecarReview
	}
	isRaise := terms.Act == SidecarSkillActRaise
	request := sidecarSkillRequestOf(terms.Name)
	request.setText("action", terms.Act)
	request.setText("review", terms.digest)
	if isRaise {
		request.setValue("amount_nano_usd", terms.NewLimitNanoUsd)
	}
	encoded, err := self.source.control(ctx, request.encode())
	if err != nil {
		return nil, err
	}
	after, ok := newSidecarSkillImport(newSidecarJsonObject(encoded), isRaise)
	if !ok || !after.reference.same(item.reference) {
		return nil, errSidecarReview
	}
	if !isRaise {
		return &sidecarSkillActed{item: after}, nil
	}
	acted := &sidecarSkillActed{}
	limit := terms.NewLimitNanoUsd
	switch after.raiseOutcome {
	case "done":
	case "approval_pending":
		acted.isPending = true
		limit = terms.LimitNanoUsd
	default:
		return nil, errSidecarReview
	}
	// the answer and the import itself say the same, or it is not known what came of it
	if acted.item, err = self.readSame(ctx, item); err != nil {
		return nil, err
	}
	for _, one := range []*SidecarSkillImport{after, acted.item} {
		if one.LimitNanoUsd != limit || one.Period != terms.Period || one.action(SidecarSkillActRaise, terms.digest) != nil {
			return nil, errSidecarReview
		}
	}
	return acted, nil
}

// Opens the import's session. It is the one of the review on the screen, or none.
func (self *SidecarSkillImportViewController) Talk() {
	self.do(func() {
		shown := self.current().item
		if shown == nil || !shown.CanTalk || self.current().talking {
			return
		}
		self.change(func(state *sidecarSkillImportState) {
			state.talking = true
			state.talkFailed = false
			state.talk = sidecarSkillTalk{}
		})
		sidecarViewSend(self.sidecarView, &self.talks, func(ctx context.Context) (sidecarSkillTalk, error) {
			now, err := self.readSame(ctx, shown)
			if err != nil {
				return sidecarSkillTalk{}, err
			}
			if !now.CanTalk || now.talkReview != shown.talkReview || now.talkSession != shown.talkSession {
				return sidecarSkillTalk{}, errSidecarReview
			}
			request := sidecarSkillRequestOf(shown.Name)
			request.setText("session", shown.talkSession)
			request.setText("review", shown.talkReview)
			talk, err := self.source.talk(ctx, request.encode())
			if err != nil {
				return sidecarSkillTalk{}, err
			}
			if id, err := connect.ParseId(talk.agentId); err != nil || id == (connect.Id{}) || id.String() != talk.agentId {
				return sidecarSkillTalk{}, errors.New("the session has no agent")
			}
			return *talk, nil
		}, func(talk sidecarSkillTalk, err error) {
			self.change(func(state *sidecarSkillImportState) {
				state.talking = false
				state.talkFailed = err != nil
				state.talk = talk
			})
			if err != nil {
				self.read(false)
			}
		})
	})
}

// The app shows the session's agent now.
func (self *SidecarSkillImportViewController) CloseTalk() {
	self.do(func() {
		self.change(func(state *sidecarSkillImportState) {
			state.talk = sidecarSkillTalk{}
			state.talkFailed = false
		})
	})
}

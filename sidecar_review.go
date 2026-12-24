//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_review.go -- the course of an act that a person reviews before it is
// done: a schedule, a share, an export, an import, trust, a template, a change of
// settings (DESIGN-UI T14 to T18, T51 to T59, T69). A screen's controller has its
// form and what its review shows; the course is this one for them all.
//
//   - The core holds the review and gives a handle for it. No app sees the
//     handle: it acts on the version of the review it drew, and one that moved,
//     was edited, or expired is refused.
//   - Every disclosure a review names is shown whole, in the version named, and
//     accepted by itself. One whose text can't be read can't be accepted, and
//     the act waits.
//   - An act is sent once. After a failure the review is gone, since the core may
//     have used it, and the person reviews again. Only an act that waits for an
//     approval elsewhere is asked after with the same handle, which files nothing
//     twice.

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"
)

// Where the act is (SidecarReview.Stage). Keep these untyped so gomobile exports
// them on every app platform.
const (
	SidecarReviewStageForm   = "form"
	SidecarReviewStageReview = "review"
	// approved here, and waiting for an approval on another device
	SidecarReviewStagePending = "pending"
	SidecarReviewStageDone    = "done"
)

// What went wrong last (SidecarReview.Problem), "" for nothing. An act that takes the
// browser's key can also say SidecarSaveNoKey or SidecarSaveNotConfirmed.
const (
	// the core gave no review of the form, or one that is not of it
	SidecarReviewProblemRefused = "refused"
	// the review was too old to act on. The form stands: review again
	SidecarReviewProblemExpired = "expired"
	// the act failed, or its answer never came. It is not sent again by itself
	SidecarReviewProblemActFailed = "act_failed"
	SidecarReviewProblemOffline   = "offline"
	// nothing here can review it, or this person may not
	SidecarReviewProblemUnavailable = "unavailable"
	SidecarReviewProblemNotAllowed  = "not_allowed"
	// nobody can do it yet, on any device, as SidecarInstallNotYet says. Another
	// review would say the same, so none is offered
	SidecarReviewProblemNotYet = "not_yet"
	// and a SidecarVault* value, while there is nowhere to keep what the act makes
)

var (
	errSidecarReview        = errors.New("the review is not of what was asked, or is not one this version reads")
	errSidecarReviewExpired = errors.New("the review is over")
)

// Something the person accepts by itself before the act (SidecarReviewAsk.Kind).
const (
	// what a provider of an agent's model could see
	SidecarReviewAskModel = "model"
	// what a provider of its independent reviewer could see
	SidecarReviewAskReviewer = "reviewer"
	// what a provider of the model that drafts for its template could see
	SidecarReviewAskDrafts = "drafts"
	// what a provider of the model that edits a program for a goal could see
	SidecarReviewAskEditor = "editor"
	// a run may finish the branches listed
	SidecarReviewAskFinish = "finish"
)

// Immutable.
type SidecarReviewAsk struct {
	// for Accept
	Key  string `json:"key"`
	Kind string `json:"kind"`
	// the names of the agents it is about, untrusted; none for one of no agent
	Agents *StringList `json:"agents"`
	// the whole text to show before the switch. Nil for one with no disclosure,
	// and while the text of exactly the version named could not be read: Unread
	// then, and it can't be accepted
	Disclosure *SidecarDisclosureText `json:"disclosure"`
	Unread     bool                   `json:"unread"`
	Accepted   bool                   `json:"accepted"`

	// the disclosure the core named
	disclosureId      string
	disclosureVersion int64
}

type SidecarReviewAskList struct {
	exportedList[*SidecarReviewAsk]
}

func NewSidecarReviewAskList() *SidecarReviewAskList {
	return &SidecarReviewAskList{
		exportedList: *newExportedList[*SidecarReviewAsk](),
	}
}

// Where an act is, beside what its screen shows of the review. Immutable.
type SidecarReview struct {
	// of the review shown, for Accept and Act, which refuse any other; 0 for none
	Version int64 `json:"version"`
	// a SidecarReviewStage* and a SidecarReviewProblem* value
	Stage   string `json:"stage"`
	Problem string `json:"problem"`
	// the device Problem is about, by its name; "" for none, and for one with no
	// name that can be read
	ProblemDeviceName string `json:"problem_device_name"`
	// a review or an act is on its way
	Reviewing bool `json:"reviewing"`
	Acting    bool `json:"acting"`
	// the form can be reviewed, and the review acted on
	CanReview bool `json:"can_review"`
	CanAct    bool `json:"can_act"`
	// 0 for one that doesn't end by itself
	ExpiresAtMillis int64 `json:"expires_at_millis"`
	// each accepted by itself, all of them before the act
	Asks *SidecarReviewAskList `json:"asks"`
	// a disclosure's text could not be read: Refresh reads it again
	TextsUnread bool `json:"texts_unread"`
}

// The tunables of a review.
type sidecarReviewSettings struct {
	// The time between two looks at an act that waits for an approval on another
	// device: soon enough that the sheet ends as the person puts that device
	// down.
	PendingInterval time.Duration
	// A review is given up this long before the core's own time for it, so that
	// an act does not arrive just after.
	ExpiryMargin time.Duration
}

func defaultSidecarReviewSettings() *sidecarReviewSettings {
	return &sidecarReviewSettings{
		PendingInterval: 3 * time.Second,
		ExpiryMargin:    2 * time.Second,
	}
}

// A review as a controller holds it: what is shown, and the core's handle, which
// no app sees. R is what the screen shows of it.
type sidecarHeldReview[R any] struct {
	token string
	// zero for one that doesn't end by itself
	expiresAt time.Time
	shown     *R
	asks      []*SidecarReviewAsk
}

// The review of an object with its handle and its end, false without one of them
// or once it is over.
func newSidecarHeldReview[R any](object sidecarJsonObject, now time.Time) (*sidecarHeldReview[R], bool) {
	token, _ := object.text("review_id")
	expiresAt, _ := object.millis("expires")
	return &sidecarHeldReview[R]{token: token, expiresAt: time.UnixMilli(expiresAt)}, token != "" && now.UnixMilli() < expiresAt
}

func (self *sidecarHeldReview[R]) accepted() bool {
	return !slices.ContainsFunc(self.asks, func(ask *SidecarReviewAsk) bool { return !ask.Accepted })
}

// Asks for the disclosure of a kind once, whichever agents it is about.
func (self *sidecarHeldReview[R]) ask(kind string, agent string, disclosureId string, version int64) {
	i := slices.IndexFunc(self.asks, func(ask *SidecarReviewAsk) bool {
		return ask.Kind == kind && ask.disclosureId == disclosureId && ask.disclosureVersion == version
	})
	if i < 0 {
		i = len(self.asks)
		self.asks = append(self.asks, &SidecarReviewAsk{
			Key:  kind + " " + disclosureId + " " + strconv.FormatInt(version, 10),
			Kind: kind, Agents: NewStringList(), Unread: true, disclosureId: disclosureId, disclosureVersion: version,
		})
	}
	if agent != "" {
		self.asks[i].Agents.Add(agent)
	}
}

// The disclosures the asks name, by id, each once.
func (self *sidecarHeldReview[R]) disclosureIds() []string {
	ids := []string{}
	for _, ask := range self.asks {
		if ask.disclosureId != "" && !slices.Contains(ids, ask.disclosureId) {
			ids = append(ids, ask.disclosureId)
		}
	}
	return ids
}

// Sets the texts read for the asks: only that of exactly the version the review
// names, since the person accepts what that version says. An ask whose words
// changed is asked again.
func (self *sidecarHeldReview[R]) setTexts(texts []*SidecarDisclosureText) {
	asks := []*SidecarReviewAsk{}
	for _, held := range self.asks {
		ask := *held
		if ask.disclosureId != "" {
			ask.Disclosure = nil
			for _, text := range texts {
				if text != nil && text.Id == ask.disclosureId && text.TextVersion == ask.disclosureVersion && text.Summary != "" {
					ask.Disclosure = text
				}
			}
			ask.Unread = ask.Disclosure == nil
			ask.Accepted = ask.Accepted && ask.Disclosure != nil && ask.Disclosure.sameText(held.Disclosure)
		}
		asks = append(asks, &ask)
	}
	self.asks = asks
}

// The part of a screen's state that is its review. Immutable.
type sidecarReviewState[R any] struct {
	// "" for the form
	stage   string
	problem string
	// see SidecarReview.ProblemDeviceName
	problemDeviceName string
	reviewing         bool
	acting            bool
	textsUnread       bool

	// the review shown, 0 and nil for none
	version         int64
	expiresAtMillis int64
	shown           *R
	asks            []*SidecarReviewAsk
}

// The review to show. whole is whether the form can be reviewed, and ready
// whether nothing but the asks is missing for the act.
func (self *sidecarReviewState[R]) snapshot(whole bool, ready bool) *SidecarReview {
	review := &SidecarReview{
		Version: self.version, Stage: self.stage, Problem: self.problem, ProblemDeviceName: self.problemDeviceName, Reviewing: self.reviewing, Acting: self.acting,
		ExpiresAtMillis: self.expiresAtMillis, Asks: NewSidecarReviewAskList(), TextsUnread: self.textsUnread,
	}
	if review.Stage == "" {
		review.Stage = SidecarReviewStageForm
	}
	review.Asks.addAll(self.asks...)
	review.CanReview = whole && review.Stage == SidecarReviewStageForm && !self.reviewing && self.problem != SidecarReviewProblemNotYet
	review.CanAct = ready && review.Stage == SidecarReviewStageReview && !self.reviewing && !self.acting && self.shown != nil &&
		!slices.ContainsFunc(self.asks, func(ask *SidecarReviewAsk) bool { return !ask.Accepted })
	return review
}

// What an act came to.
type sidecarReviewOutcome struct {
	// SidecarReviewStagePending or SidecarReviewStageDone
	stage string
	// puts what came of it in the view, on its goroutine; nil for nothing
	then func()
}

type sidecarReviewerConfig[S any, R any] struct {
	settings *sidecarReviewSettings
	stateOf  func(state *S) *sidecarReviewState[R]
	// what reads the core's review of the form as it is now, and what does the act
	// of a review. Each is asked for on the view's goroutine and runs off it; nil
	// when something is missing
	review func() func(ctx context.Context, now time.Time) (*sidecarHeldReview[R], error)
	act    func(review *sidecarHeldReview[R]) func(ctx context.Context) (*sidecarReviewOutcome, error)
	// told on the view's goroutine of each review once it is shown, or with an error
	// once the form is back; nil for a screen that needs no word of it
	reviewed func(review *sidecarHeldReview[R], err error)
	// the disclosures of ids, whole, in the person's language, without those that
	// could not be read
	disclosures func(ctx context.Context, ids []string) []*SidecarDisclosureText
}

// The course of a screen's act. Its methods run on the view's goroutine.
type sidecarReviewer[S any, R any] struct {
	sidecarReviewerConfig[S, R]
	view *sidecarView[S]

	// between Start and Stop
	shown bool
	// the review shown, nil for none, and how many there were
	held        *sidecarHeldReview[R]
	reviewCount int64

	reviews  sidecarViewAsks
	texts    sidecarViewAsks
	expiries sidecarViewAsks
	waits    sidecarViewAsks
	acts     sidecarViewSends
}

func newSidecarReviewer[S any, R any](view *sidecarView[S], config sidecarReviewerConfig[S, R]) *sidecarReviewer[S, R] {
	return &sidecarReviewer[S, R]{sidecarReviewerConfig: config, view: view}
}

func (self *sidecarReviewer[S, R]) state() *sidecarReviewState[R] {
	return self.stateOf(self.view.current())
}

func (self *sidecarReviewer[S, R]) change(change func(state *sidecarReviewState[R])) {
	self.view.change(func(state *S) {
		change(self.stateOf(state))
	})
}

// The view shows: what a Stop ended goes on.
func (self *sidecarReviewer[S, R]) start() {
	self.shown = true
	switch state := self.state(); {
	case state.reviewing:
		self.ask()
	case self.held != nil && state.stage == SidecarReviewStageReview:
		self.watchExpiry()
		if state.textsUnread {
			self.readTexts()
		}
	case state.stage == SidecarReviewStagePending && !state.acting:
		self.wait()
	}
}

func (self *sidecarReviewer[S, R]) stop() {
	self.shown = false
}

// Whether the form may still change: not once its act was sent.
func (self *sidecarReviewer[S, R]) open() bool {
	state := self.state()
	return !state.acting && state.stage != SidecarReviewStagePending && state.stage != SidecarReviewStageDone
}

// Asks the core for its review of the form.
func (self *sidecarReviewer[S, R]) ask() {
	read := self.review()
	if read == nil {
		return
	}
	self.change(func(state *sidecarReviewState[R]) {
		state.reviewing = true
		state.problem, state.problemDeviceName = "", ""
	})
	type answer struct {
		review *sidecarHeldReview[R]
		texts  []*SidecarDisclosureText
	}
	sidecarViewAsk(self.view, &self.reviews, func(ctx context.Context) (*answer, error) {
		review, err := read(ctx, time.Now().Add(self.settings.ExpiryMargin))
		if err != nil {
			return nil, err
		}
		answer := &answer{review: review}
		if ids := review.disclosureIds(); 0 < len(ids) {
			// with the review, so the sheet comes whole
			answer.texts = self.disclosures(ctx, ids)
		}
		return answer, nil
	}, func(answer *answer, err error) {
		if err != nil {
			self.fail(err, SidecarReviewProblemRefused)
			if self.reviewed != nil {
				self.reviewed(nil, err)
			}
			return
		}
		self.reviewCount += 1
		self.held = answer.review
		self.held.setTexts(answer.texts)
		self.watchExpiry()
		self.change(func(state *sidecarReviewState[R]) {
			state.stage = SidecarReviewStageReview
			state.reviewing = false
			state.version = self.reviewCount
			state.shown = self.held.shown
			if !self.held.expiresAt.IsZero() {
				state.expiresAtMillis = self.held.expiresAt.UnixMilli()
			}
		})
		self.showAsks()
		if self.reviewed != nil {
			self.reviewed(self.held, nil)
		}
	})
}

func sidecarReviewProblem(err error, problem string) string {
	if reason := sidecarSaveKeyReason(err); reason != "" {
		return reason
	}
	var readError *sidecarReadError
	switch {
	case errors.Is(err, errSidecarReviewExpired):
		return SidecarReviewProblemExpired
	case errors.Is(err, errSidecarViewLeft):
		return SidecarReviewProblemNotAllowed
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case sidecarIsOffline(err):
		return SidecarReviewProblemOffline
	case !errors.As(err, &readError):
		return problem
	case readError.id == SidecarInstallNotYet:
		return SidecarReviewProblemNotYet
	case readError.state == SidecarReadUnavailable:
		return SidecarReviewProblemUnavailable
	case readError.state == SidecarReadNotAllowed:
		return SidecarReviewProblemNotAllowed
	}
	return problem
}

func (self *sidecarReviewer[S, R]) readTexts() {
	review := self.held
	if review == nil {
		return
	}
	ids := review.disclosureIds()
	sidecarViewAsk(self.view, &self.texts, func(ctx context.Context) ([]*SidecarDisclosureText, error) {
		return self.disclosures(ctx, ids), nil
	}, func(texts []*SidecarDisclosureText, err error) {
		if err == nil && self.held == review && !self.state().acting {
			review.setTexts(texts)
			self.showAsks()
		}
	})
}

func (self *sidecarReviewer[S, R]) showAsks() {
	asks := self.held.asks
	self.change(func(state *sidecarReviewState[R]) {
		state.asks = asks
		state.textsUnread = slices.ContainsFunc(asks, func(ask *SidecarReviewAsk) bool { return ask.Unread })
	})
}

// Whether the review of version is the one shown, and can still be answered.
func (self *sidecarReviewer[S, R]) shows(version int64) bool {
	state := self.state()
	return self.held != nil && state.version == version && state.stage == SidecarReviewStageReview && !state.acting && !state.reviewing
}

// Accepts one of a review's asks, or takes that back.
func (self *sidecarReviewer[S, R]) accept(version int64, key string, accepted bool) {
	if !self.shows(version) {
		return
	}
	asks := []*SidecarReviewAsk{}
	for _, held := range self.held.asks {
		ask := *held
		if ask.Key == key {
			ask.Accepted = accepted && !ask.Unread
		}
		asks = append(asks, &ask)
	}
	self.held.asks = asks
	self.showAsks()
}

// Goes back to the form, which stands. An act that waits elsewhere goes on
// there.
func (self *sidecarReviewer[S, R]) back() {
	if !self.state().acting {
		self.giveUp("")
	}
}

// Gives the review up, and what was asked for: the form stands.
func (self *sidecarReviewer[S, R]) giveUp(problem string) {
	self.giveUpFor(problem, "")
}

// Gives it up for err, which is problem where nothing else is known of it.
func (self *sidecarReviewer[S, R]) fail(err error, problem string) {
	self.giveUpFor(sidecarReviewProblem(err, problem), sidecarStorageDeviceName(err))
}

func (self *sidecarReviewer[S, R]) giveUpFor(problem string, deviceName string) {
	self.held = nil
	self.reviews.drop()
	self.texts.drop()
	self.expiries.drop()
	self.waits.drop()
	self.change(func(state *sidecarReviewState[R]) {
		*state = sidecarReviewState[R]{problem: problem, problemDeviceName: deviceName}
	})
}

// Gives the review up at its time.
func (self *sidecarReviewer[S, R]) watchExpiry() {
	review := self.held
	if review.expiresAt.IsZero() {
		return
	}
	sidecarViewAsk(self.view, &self.expiries, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(review.expiresAt.Add(-self.settings.ExpiryMargin)))
	}, func(_ bool, err error) {
		// one that is being acted on is the core's to refuse
		if err == nil && self.held == review && !self.state().acting && self.state().stage == SidecarReviewStageReview {
			self.giveUp(SidecarReviewProblemExpired)
		}
	})
}

// Does what the review of version says, once everything it asks is accepted.
func (self *sidecarReviewer[S, R]) actOn(version int64) {
	if !self.shows(version) || !self.held.accepted() {
		return
	}
	if !self.held.expiresAt.IsZero() && !time.Now().Before(self.held.expiresAt.Add(-self.settings.ExpiryMargin)) {
		self.giveUp(SidecarReviewProblemExpired)
		return
	}
	self.send()
}

func (self *sidecarReviewer[S, R]) send() {
	review := self.held
	act := self.act(review)
	if act == nil {
		return
	}
	self.change(func(state *sidecarReviewState[R]) {
		state.acting = true
		state.problem, state.problemDeviceName = "", ""
	})
	sidecarViewSend(self.view, &self.acts, act, func(outcome *sidecarReviewOutcome, err error) {
		if self.held != review {
			return
		}
		if err != nil {
			self.fail(err, SidecarReviewProblemActFailed)
			return
		}
		self.change(func(state *sidecarReviewState[R]) {
			state.acting = false
			state.stage = outcome.stage
		})
		if outcome.then != nil {
			outcome.then()
		}
		if outcome.stage == SidecarReviewStagePending {
			self.wait()
		} else {
			self.expiries.drop()
		}
	})
}

// Looks after a while whether the approval was given, while the view is shown.
func (self *sidecarReviewer[S, R]) wait() {
	if !self.shown {
		return
	}
	review := self.held
	sidecarViewAsk(self.view, &self.waits, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, self.settings.PendingInterval)
	}, func(_ bool, err error) {
		if err == nil && self.held == review {
			self.send()
		}
	})
}

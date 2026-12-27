//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_network_shares_view_controller.go -- Account > Bridge > Shared with other networks: what this network lets another
// one use, and what others let this one use (sidecar_network_shares.go has what is drawn).
//
// Four yeses by people make a share: the giver's invite, the taker's accept, the giver's turning on, and the taker's use on
// each device. None is an agent's. Every act that changes something is shown first, and runs only by the Revision of what was
// shown: an old one does nothing. Turning on is asked about what the core reads for it then, and exactly that is sent back.
//
// An invite's code is a secret. It is held while Invite or Look is open, and Stop and Close let go of it.

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
)

var sidecarNetworkShareLifetimeIds = []string{
	SidecarNetworkShareLifetimeHour, SidecarNetworkShareLifetimeDay, SidecarNetworkShareLifetimeWeek, SidecarNetworkShareLifetimeMonth,
}

// The tunables of the page.
type sidecarNetworkSharesSettings struct {
	View *sidecarViewSettings
	// How soon an act that waits for an approval is tried again, where nothing tells of the approval.
	WaitInterval time.Duration
}

func defaultSidecarNetworkSharesSettings() *sidecarNetworkSharesSettings {
	return &sidecarNetworkSharesSettings{View: defaultSidecarViewSettings(), WaitInterval: 10 * time.Second}
}

// What one read found. Its rows have no Version, no ActIds and no IsActing yet, and are only read.
type sidecarNetworkSharesReading struct {
	given     []*SidecarNetworkShare
	taken     []*SidecarNetworkShare
	isCut     bool
	blockedId string
}

// Something that can be shared.
type sidecarNetworkShareCandidate struct {
	// as a draft shows it, by its key
	target SidecarNetworkShareTarget
	// the source's own word for it
	source any
}

type sidecarNetworkShareInvited struct {
	code         string
	endsAtMillis int64
}

// What a code offers.
type sidecarNetworkShareOffer struct {
	networkId    string
	networkName  string
	targets      []*SidecarNetworkShareTarget
	endsAtMillis int64
	// why this network can't take it, a SidecarNetworkShareLook* value, "" where it can
	refusedId string
	// what the accept sends back
	digest string
}

// What turning a share on would do now.
type sidecarNetworkSharePreview struct {
	networkId   string
	targets     []*SidecarNetworkShareTarget
	checkNumber string
	// the other network accepted it
	isReady bool
	// what turning on sends back, the source's own
	source any
}

// Why nothing was done, or not yet. Every other error of an act leaves open what it did.
type sidecarNetworkShareRefusal struct {
	// a SidecarNetworkShareOutcome* value, or SidecarNetworkShareLookOwn for a look
	outcomeId string
	// the approval it waits for: the same act again goes on after a yes
	approvalId string
}

func (self *sidecarNetworkShareRefusal) Error() string {
	return "network share: " + self.outcomeId
}

// Where the shares are. Safe for concurrent use. Each act is the person's own: they confirmed it on the screen, and in a
// browser with their passkey besides.
type sidecarNetworkSharesSource interface {
	// calls changed, on any goroutine, for what may have changed the shares
	follow(changed func()) Sub
	read(ctx context.Context) (*sidecarNetworkSharesReading, error)
	candidates(ctx context.Context) ([]*sidecarNetworkShareCandidate, error)
	invite(ctx context.Context, picked []*sidecarNetworkShareCandidate) (*sidecarNetworkShareInvited, error)
	look(ctx context.Context, code string) (*sidecarNetworkShareOffer, error)
	accept(ctx context.Context, code string, digest string) error
	preview(ctx context.Context, key string) (*sidecarNetworkSharePreview, error)
	turnOn(ctx context.Context, key string, preview *sidecarNetworkSharePreview, lifetimeId string) error
	use(ctx context.Context, key string) error
	// ends it from this side, or withdraws its invite, or drops the line of one that is over
	end(ctx context.Context, key string) error
}

// The parts of the state that a screen acts on. Each is immutable: a change is another value.
type sidecarNetworkShareDraft struct {
	revision   int64
	candidates []*sidecarNetworkShareCandidate
	isReading  bool
	picked     map[string]bool
	query      string
	isMaking   bool
}

type sidecarNetworkShareLook struct {
	revision    int64
	stateId     string
	code        string
	offer       *sidecarNetworkShareOffer
	isAccepting bool
}

type sidecarNetworkShareReview struct {
	revision   int64
	actId      string
	share      *SidecarNetworkShare
	lifetimeId string
	// turn_on alone, nil while it is read
	preview *sidecarNetworkSharePreview
}

type sidecarNetworkSharesState struct {
	read sidecarRead
	// immutable rows: one that didn't change is the same value
	given     []*SidecarNetworkShare
	taken     []*SidecarNetworkShare
	isCut     bool
	blockedId string

	selectedKey  string
	selected     *SidecarNetworkShare
	selectedGone bool

	draft   *sidecarNetworkShareDraft
	invite  *SidecarNetworkShareInvite
	look    *sidecarNetworkShareLook
	review  *sidecarNetworkShareReview
	waiting *SidecarNetworkShareWaiting
	notice  *SidecarNetworkShareNotice
}

// An act on a share that waits for an approval.
type sidecarNetworkShareWait struct {
	actId string
	share *SidecarNetworkShare
	run   func(ctx context.Context) error
	// it is tried now, or a try is due
	isRunning bool
	isTimed   bool
}

// The page's controller. Safe for concurrent use.
type SidecarNetworkSharesViewController struct {
	*sidecarView[sidecarNetworkSharesState]
	source   sidecarNetworkSharesSource
	settings *sidecarNetworkSharesSettings

	// the rest is the view's goroutine's
	news   sidecarViewPace
	reader sidecarReader[sidecarNetworkSharesState, *sidecarNetworkSharesReading]
	// what can be shared, what a code offers, and what turning on would do
	candidates sidecarViewAsks
	looks      sidecarViewAsks
	previews   sidecarViewAsks
	acts       sidecarViewSends
	// the versions and revisions given so far
	versionCount  int64
	revisionCount int64
	// the shares that an act runs on, by key
	acting map[string]bool
	wait   *sidecarNetworkShareWait
}

func newSidecarNetworkSharesViewController(
	ownerCtx context.Context,
	source sidecarNetworkSharesSource,
	member sidecarViewMember,
	settings *sidecarNetworkSharesSettings,
) *SidecarNetworkSharesViewController {
	self := &SidecarNetworkSharesViewController{source: source, settings: settings, acting: map[string]bool{}}
	self.sidecarView = newSidecarView(ownerCtx, settings.View, sidecarNetworkSharesState{}, sidecarViewHooks[sidecarNetworkSharesState]{
		member: member,
		left: func(state *sidecarNetworkSharesState) {
			state.read = sidecarRead{hidden: SidecarReadNotAllowed}
		},
		start: func() {
			sidecarViewFollow(self.sidecarView, &self.news, source.follow, self.refresh)
			self.refresh()
		},
		stop: func() {
			self.reader.drop()
			self.candidates.drop()
			self.looks.drop()
			self.previews.drop()
		},
		forget: func(state *sidecarNetworkSharesState) {
			// a code doesn't outlive the screen, and a question isn't answered by whoever opens the page next
			state.invite, state.look, state.review = nil, nil, nil
			if state.read.hidden != "" {
				state.given, state.taken, state.isCut, state.blockedId = nil, nil, false, ""
				state.selected, state.draft, state.waiting, state.notice = nil, nil, nil, nil
			}
		},
	})
	self.reader = sidecarReader[sidecarNetworkSharesState, *sidecarNetworkSharesReading]{
		view:   self.sidecarView,
		readOf: func(state *sidecarNetworkSharesState) *sidecarRead { return &state.read },
		read:   source.read,
		set:    self.set,
		done:   func(err error) { self.reviewNow() },
	}
	return self
}

// Calls listener once for the changes of the snapshot that come together, until
// the answer closes.
func (self *SidecarNetworkSharesViewController) AddListener(listener SidecarNetworkSharesListener) Sub {
	return self.listen(listener.NetworkSharesChanged)
}

// Reads what is shown again, quietly, and tries the act that waits.
func (self *SidecarNetworkSharesViewController) refresh() {
	self.reader.ask(false)
	if draft := self.current().draft; draft != nil && !draft.isMaking {
		self.readCandidates()
	}
	self.goOn()
}

func (self *SidecarNetworkSharesViewController) revise() int64 {
	self.revisionCount += 1
	return self.revisionCount
}

// Sets an answer in state. For the state's change.
func (self *SidecarNetworkSharesViewController) set(state *sidecarNetworkSharesState, reading *sidecarNetworkSharesReading) (empty bool) {
	state.blockedId, state.isCut = reading.blockedId, reading.isCut
	settled := func(held []*SidecarNetworkShare, read []*SidecarNetworkShare) []*SidecarNetworkShare {
		shares := make([]*SidecarNetworkShare, 0, len(read))
		for _, share := range read {
			shares = append(shares, self.settled(share, sidecarNetworkShareIn(held, share.Key), reading.blockedId))
		}
		return shares
	}
	state.given, state.taken = settled(state.given, reading.given), settled(state.taken, reading.taken)
	if state.blockedId != "" {
		state.draft, state.look = nil, nil
	}
	state.selectNow(true)
	if notice := state.notice; notice != nil && notice.OutcomeId == SidecarNetworkShareOutcomeUnsure && notice.Share != nil && !reading.isCut {
		if outcomeId := sidecarNetworkShareDone(notice.ActId, state.shareOf(notice.Share.Key)); outcomeId != "" {
			state.notice = &SidecarNetworkShareNotice{OutcomeId: outcomeId, ActId: notice.ActId, Share: notice.Share}
		}
	}
	return len(state.given) == 0 && len(state.taken) == 0 && !reading.isCut
}

// read as the page has it, and the held value itself when nothing changed.
func (self *SidecarNetworkSharesViewController) settled(read *SidecarNetworkShare, held *SidecarNetworkShare, blockedId string) *SidecarNetworkShare {
	next := *read
	next.IsActing = self.acting[read.Key]
	next.ActIds = NewStringList()
	next.ActIds.addAll(sidecarNetworkShareActs(read, blockedId)...)
	if held != nil {
		next.Version = held.Version
		if held.equals(&next) {
			return held
		}
	}
	self.versionCount += 1
	next.Version = self.versionCount
	return &next
}

// What is offered on a share, in this order.
func sidecarNetworkShareActs(share *SidecarNetworkShare, blockedId string) []string {
	actIds := []string{}
	isGiven := share.SideId == SidecarNetworkShareSideGiven
	switch share.StateId {
	case SidecarNetworkShareStateInvited, SidecarNetworkShareStateInvitedElsewhere:
		actIds = append(actIds, SidecarNetworkShareActWithdraw)
	case SidecarNetworkShareStateAccepted:
		actIds = append(actIds, SidecarNetworkShareActTurnOn, SidecarNetworkShareActWithdraw)
	case SidecarNetworkShareStateReady:
		actIds = append(actIds, SidecarNetworkShareActUse, SidecarNetworkShareActEnd)
	case SidecarNetworkShareStateRefused:
		actIds = append(actIds, SidecarNetworkShareActRemove)
	case SidecarNetworkShareStateEnded:
		if share.ReasonId == SidecarNetworkShareReasonEndedHere {
			// it is over, and leaves the list by itself unless the person has to confirm the rest
			if share.needsPerson {
				actIds = append(actIds, SidecarNetworkShareActEnd)
			}
			break
		}
		if isGiven && share.ReasonId == SidecarNetworkShareReasonTime {
			actIds = append(actIds, SidecarNetworkShareActTurnOn)
		}
		actIds = append(actIds, SidecarNetworkShareActRemove)
	default:
		// on, unfinished, waiting, paused, and one that this version doesn't know: it can always be ended
		actIds = append(actIds, SidecarNetworkShareActEnd)
	}
	return slices.DeleteFunc(actIds, func(actId string) bool {
		switch blockedId {
		case "":
			return false
		case SidecarNetworkSharesBlockedNotAdmin:
			// each device asks for itself, and all else is an admin's
			return actId != SidecarNetworkShareActUse
		case SidecarNetworkSharesBlockedDevice:
			return true
		}
		// ending is never held back by a plan
		return actId == SidecarNetworkShareActTurnOn
	})
}

// What came of an act whose answer never came, by how the share stands after it, nil for none; "" where that doesn't say.
func sidecarNetworkShareDone(actId string, share *SidecarNetworkShare) string {
	switch actId {
	case SidecarNetworkShareActTurnOn:
		if share != nil && share.StateId == SidecarNetworkShareStateOn {
			return SidecarNetworkShareOutcomeOn
		}
	case SidecarNetworkShareActUse:
		if share != nil && share.StateId == SidecarNetworkShareStateOn {
			return SidecarNetworkShareOutcomeUsing
		}
	case SidecarNetworkShareActEnd, SidecarNetworkShareActWithdraw, SidecarNetworkShareActRemove:
		if share == nil {
			return sidecarNetworkShareOutcomeOf(actId)
		}
	}
	return ""
}

// What an act that was done says.
func sidecarNetworkShareOutcomeOf(actId string) string {
	switch actId {
	case SidecarNetworkShareActTurnOn:
		return SidecarNetworkShareOutcomeOn
	case SidecarNetworkShareActUse:
		return SidecarNetworkShareOutcomeUsing
	case SidecarNetworkShareActWithdraw:
		return SidecarNetworkShareOutcomeWithdrawn
	case SidecarNetworkShareActRemove:
		return SidecarNetworkShareOutcomeRemoved
	}
	return SidecarNetworkShareOutcomeEnded
}

// Reads the shares again: the person's Retry or pull.
func (self *SidecarNetworkSharesViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Opens the page of one share, "" to leave it.
func (self *SidecarNetworkSharesViewController) Select(key string) {
	self.do(func() {
		self.change(func(state *sidecarNetworkSharesState) {
			state.selectedKey = key
			state.selectNow(state.read.answered)
		})
	})
}

// For the state's change.
func (self *sidecarNetworkSharesState) selectNow(answered bool) {
	self.selected = self.shareOf(self.selectedKey)
	self.selectedGone = self.selectedKey != "" && self.selected == nil && answered
}

// Closes the sheets, with a code that one of them held. For the state's change.
func (self *sidecarNetworkSharesState) closeSheets() {
	self.draft, self.invite, self.look, self.review = nil, nil, nil, nil
}

func (self *SidecarNetworkSharesViewController) DismissNotice() {
	self.do(func() {
		self.change(func(state *sidecarNetworkSharesState) { state.notice = nil })
	})
}

// Begins a new share with nothing picked.
func (self *SidecarNetworkSharesViewController) StartShare() {
	self.StartShareOf("")
}

// Begins a new share of one device, service or subnet, by the Key of its row on Bridge. One that can't be shared leaves
// nothing picked.
func (self *SidecarNetworkSharesViewController) StartShareOf(key string) {
	self.do(func() {
		if self.current().blockedId != "" {
			return
		}
		draft := &sidecarNetworkShareDraft{revision: self.revise(), isReading: true, picked: map[string]bool{}}
		if key != "" {
			draft.picked[key] = true
		}
		self.looks.drop()
		self.previews.drop()
		self.change(func(state *sidecarNetworkSharesState) {
			state.closeSheets()
			state.draft, state.notice = draft, nil
		})
		self.readCandidates()
	})
}

// Changes the draft that is open, under a new Revision where what is picked changed.
func (self *SidecarNetworkSharesViewController) redraft(change func(draft *sidecarNetworkShareDraft)) {
	self.change(func(state *sidecarNetworkSharesState) {
		if state.draft == nil {
			return
		}
		next := *state.draft
		next.picked = maps.Clone(next.picked)
		change(&next)
		if !maps.Equal(next.picked, state.draft.picked) {
			next.revision = self.revise()
		} else {
			next.picked = state.draft.picked
		}
		state.draft = &next
	})
}

func (self *SidecarNetworkSharesViewController) readCandidates() {
	sidecarViewAsk(self.sidecarView, &self.candidates, self.source.candidates, func(candidates []*sidecarNetworkShareCandidate, err error) {
		draft := self.current().draft
		switch {
		case draft == nil || draft.isMaking:
			return
		case err != nil && draft.isReading:
			self.change(func(state *sidecarNetworkSharesState) {
				state.draft = nil
				state.notice = &SidecarNetworkShareNotice{OutcomeId: sidecarNetworkShareFailed(err)}
			})
			return
		case err != nil:
			// what was read stays, and the core judges the invite
			return
		}
		self.redraft(func(draft *sidecarNetworkShareDraft) {
			draft.candidates, draft.isReading = candidates, false
			maps.DeleteFunc(draft.picked, func(key string, _ bool) bool {
				return !slices.ContainsFunc(candidates, func(candidate *sidecarNetworkShareCandidate) bool { return candidate.target.Key == key })
			})
		})
	})
}

// Picks a candidate of the draft, or leaves it out.
func (self *SidecarNetworkSharesViewController) SetTarget(key string, on bool) {
	self.do(func() {
		self.redraft(func(draft *sidecarNetworkShareDraft) {
			offered := slices.ContainsFunc(draft.candidates, func(candidate *sidecarNetworkShareCandidate) bool { return candidate.target.Key == key })
			switch {
			case draft.isMaking:
			case on && offered:
				draft.picked[key] = true
			case !on:
				delete(draft.picked, key)
			}
		})
	})
}

// Shows the candidates that have every word of query, "" for all. What is picked stays picked.
func (self *SidecarNetworkSharesViewController) SetTargetQuery(query string) {
	self.do(func() {
		self.redraft(func(draft *sidecarNetworkShareDraft) { draft.query = query })
	})
}

// Leaves the draft with nothing made.
func (self *SidecarNetworkSharesViewController) CancelShare() {
	self.do(func() {
		if draft := self.current().draft; draft == nil || draft.isMaking {
			return
		}
		self.candidates.drop()
		self.change(func(state *sidecarNetworkSharesState) { state.draft = nil })
	})
}

// Makes the invite of what is picked, by the draft's Revision. Nothing for another one.
func (self *SidecarNetworkSharesViewController) MakeInvite(revision int64) {
	self.do(func() {
		draft := self.current().draft
		if draft == nil || draft.revision != revision || draft.isMaking || draft.isReading || len(draft.picked) == 0 {
			return
		}
		picked := []*sidecarNetworkShareCandidate{}
		targets := NewSidecarNetworkShareTargetList()
		for _, candidate := range draft.candidates {
			if draft.picked[candidate.target.Key] {
				picked = append(picked, candidate)
				targets.Add(candidate.target.copied())
			}
		}
		self.candidates.drop()
		self.redraft(func(draft *sidecarNetworkShareDraft) { draft.isMaking = true })
		self.change(func(state *sidecarNetworkSharesState) { state.notice = nil })
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecarNetworkShareInvited, error) {
			return self.source.invite(ctx, picked)
		}, func(invited *sidecarNetworkShareInvited, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			self.change(func(state *sidecarNetworkSharesState) {
				if err != nil {
					if state.draft != nil {
						next := *state.draft
						next.isMaking = false
						state.draft = &next
					}
					state.notice = &SidecarNetworkShareNotice{OutcomeId: sidecarNetworkShareFailed(err)}
					return
				}
				state.closeSheets()
				state.notice = &SidecarNetworkShareNotice{OutcomeId: SidecarNetworkShareOutcomeInvited}
				if !self.stopped {
					state.invite = &SidecarNetworkShareInvite{Code: invited.code, EndsAtMillis: invited.endsAtMillis, Targets: targets}
				}
			})
			self.readAfter()
		})
	})
}

// The code of the invite that was just made, "" for none. On ur.io only the key origin's own frame may ask for it: the
// page's snapshot doesn't have it, for a page's script holds no secret.
func (self *SidecarNetworkSharesViewController) InviteCode() string {
	if invite := self.current().invite; invite != nil && self.checkMember() {
		return invite.Code
	}
	return ""
}

// Lets go of the code: it isn't shown again.
func (self *SidecarNetworkSharesViewController) CloseInvite() {
	self.do(func() {
		self.change(func(state *sidecarNetworkSharesState) { state.invite = nil })
	})
}

// Shows what an invite's code offers. It claims nothing, and the other network isn't told. On ur.io the code is typed in the
// key origin's own frame, and the page gets what it offers alone.
func (self *SidecarNetworkSharesViewController) Look(code string) {
	self.do(func() {
		if state := self.current(); state.blockedId != "" || state.look != nil && state.look.isAccepting {
			return
		}
		code := strings.TrimSpace(code)
		look := &sidecarNetworkShareLook{revision: self.revise(), stateId: SidecarNetworkShareLookReading, code: code}
		self.candidates.drop()
		self.previews.drop()
		self.change(func(state *sidecarNetworkSharesState) {
			state.closeSheets()
			state.look, state.notice = look, nil
		})
		sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (*sidecarNetworkShareOffer, error) {
			return self.source.look(ctx, code)
		}, func(offer *sidecarNetworkShareOffer, err error) {
			if self.current().look != look {
				return
			}
			next := &sidecarNetworkShareLook{revision: self.revise()}
			outcomeId := ""
			if err != nil {
				outcomeId = sidecarNetworkShareFailed(err)
			}
			switch outcomeId {
			case "":
				next.offer, next.code, next.stateId = offer, code, SidecarNetworkShareLookReady
				if offer.refusedId != "" {
					next.stateId = offer.refusedId
				}
			case SidecarNetworkShareOutcomeNoCode, SidecarNetworkShareLookOwn:
				next.stateId = outcomeId
			case SidecarNetworkShareOutcomeOffline, SidecarNetworkShareOutcomeUnsure:
				// a look changes nothing, so an answer that didn't come is only that
				next.stateId = SidecarNetworkShareLookOffline
			default:
				next = nil
			}
			self.change(func(state *sidecarNetworkSharesState) {
				state.look = next
				if next == nil {
					state.notice = &SidecarNetworkShareNotice{OutcomeId: outcomeId}
				}
			})
		})
	})
}

// Leaves what the code offers, with nothing accepted.
func (self *SidecarNetworkSharesViewController) CancelLook() {
	self.do(func() {
		if look := self.current().look; look == nil || look.isAccepting {
			return
		}
		self.looks.drop()
		self.change(func(state *sidecarNetworkSharesState) { state.look = nil })
	})
}

// Accepts what Look shows, by its Revision. Nothing for another one.
func (self *SidecarNetworkSharesViewController) Accept(revision int64) {
	self.do(func() {
		look := self.current().look
		if look == nil || look.revision != revision || look.isAccepting || look.stateId != SidecarNetworkShareLookReady {
			return
		}
		self.change(func(state *sidecarNetworkSharesState) {
			next := *look
			next.isAccepting = true
			state.look, state.notice = &next, nil
		})
		sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
			return true, self.source.accept(ctx, look.code, look.offer.digest)
		}, func(_ bool, err error) {
			if errors.Is(err, errSidecarViewLeft) {
				return
			}
			outcomeId := SidecarNetworkShareOutcomeAccepted
			if err != nil {
				outcomeId = sidecarNetworkShareFailed(err)
			}
			self.change(func(state *sidecarNetworkSharesState) {
				state.notice = &SidecarNetworkShareNotice{OutcomeId: outcomeId}
				if state.look == nil || state.look.revision != revision {
					return
				}
				switch outcomeId {
				case SidecarNetworkShareOutcomeOffline, SidecarNetworkShareOutcomeNotConfirmed:
					// nothing was done, and the same yes may be given again
					again := *look
					state.look = &again
				default:
					state.look = nil
				}
			})
			self.readAfter()
		})
	})
}

// Asks before an act on a share, a SidecarNetworkShareAct* value of its ActIds. It changes nothing.
func (self *SidecarNetworkSharesViewController) Ask(key string, actId string) {
	self.do(func() {
		share := self.current().shareOf(key)
		if share == nil || !share.offers(actId) || self.acting[key] {
			return
		}
		self.candidates.drop()
		self.looks.drop()
		self.ask(share, actId, SidecarNetworkShareLifetimeWeek)
	})
}

func (self *SidecarNetworkSharesViewController) ask(share *SidecarNetworkShare, actId string, lifetimeId string) {
	review := &sidecarNetworkShareReview{revision: self.revise(), actId: actId, share: share}
	if actId == SidecarNetworkShareActTurnOn {
		review.lifetimeId = lifetimeId
	}
	self.previews.drop()
	self.change(func(state *sidecarNetworkSharesState) {
		state.closeSheets()
		state.review, state.notice = review, nil
	})
	if actId != SidecarNetworkShareActTurnOn {
		return
	}
	sidecarViewAsk(self.sidecarView, &self.previews, func(ctx context.Context) (*sidecarNetworkSharePreview, error) {
		return self.source.preview(ctx, share.Key)
	}, func(preview *sidecarNetworkSharePreview, err error) {
		held := self.current().review
		if held == nil || held.share != share || held.actId != actId {
			return
		}
		if err == nil && (!preview.isReady || preview.networkId != share.NetworkId) {
			// another network has it than the one whose name the question says
			err = &sidecarNetworkShareRefusal{outcomeId: SidecarNetworkShareOutcomeChanged}
		}
		if err != nil {
			self.change(func(state *sidecarNetworkSharesState) {
				state.review = nil
				state.notice = &SidecarNetworkShareNotice{OutcomeId: sidecarNetworkShareFailed(err), ActId: actId, Share: share}
			})
			self.reader.ask(false)
			return
		}
		next := *held
		next.preview, next.revision = preview, self.revise()
		self.change(func(state *sidecarNetworkSharesState) { state.review = &next })
	})
}

// The question is about the share as it stands now: one that changed is asked about anew, and one that no longer offers the
// act isn't asked about. After each read.
func (self *SidecarNetworkSharesViewController) reviewNow() {
	state := self.current()
	review := state.review
	if review == nil {
		return
	}
	switch share := state.shareOf(review.share.Key); {
	case share == review.share:
	case share == nil || !share.offers(review.actId):
		self.previews.drop()
		self.change(func(state *sidecarNetworkSharesState) {
			state.review = nil
			state.notice = &SidecarNetworkShareNotice{OutcomeId: SidecarNetworkShareOutcomeChanged, ActId: review.actId, Share: review.share}
		})
	default:
		self.ask(share, review.actId, review.lifetimeId)
	}
}

// Picks how long the share works, in the question before it is turned on: a SidecarNetworkShareLifetime* value.
func (self *SidecarNetworkSharesViewController) SetLifetime(lifetimeId string) {
	self.do(func() {
		review := self.current().review
		if review == nil || review.actId != SidecarNetworkShareActTurnOn || review.lifetimeId == lifetimeId ||
			!slices.Contains(sidecarNetworkShareLifetimeIds, lifetimeId) {
			return
		}
		next := *review
		next.lifetimeId, next.revision = lifetimeId, self.revise()
		self.change(func(state *sidecarNetworkSharesState) { state.review = &next })
	})
}

// Leaves the question with nothing done.
func (self *SidecarNetworkSharesViewController) CancelReview() {
	self.do(func() {
		self.previews.drop()
		self.change(func(state *sidecarNetworkSharesState) { state.review = nil })
	})
}

// Does what the open question asks about, by its Revision. Nothing for another one, nor while it is read.
func (self *SidecarNetworkSharesViewController) Confirm(revision int64) {
	self.do(func() {
		review := self.current().review
		if review == nil || review.revision != revision || review.isReading() || self.acting[review.share.Key] {
			return
		}
		key := review.share.Key
		wait := &sidecarNetworkShareWait{actId: review.actId, share: review.asked()}
		switch review.actId {
		case SidecarNetworkShareActTurnOn:
			wait.run = func(ctx context.Context) error {
				return self.source.turnOn(ctx, key, review.preview, review.lifetimeId)
			}
		case SidecarNetworkShareActUse:
			wait.run = func(ctx context.Context) error { return self.source.use(ctx, key) }
		default:
			wait.run = func(ctx context.Context) error { return self.source.end(ctx, key) }
		}
		if self.wait != nil && self.wait.share.Key == key {
			// another act on the share takes the place of the one that waits
			self.wait = nil
		}
		self.change(func(state *sidecarNetworkSharesState) {
			state.review, state.notice = nil, nil
			if self.wait == nil {
				state.waiting = nil
			}
		})
		self.run(wait)
	})
}

// Runs an act, which waits for an approval, is done, or was refused. Tried again while it waits, it does so unseen.
func (self *SidecarNetworkSharesViewController) run(wait *sidecarNetworkShareWait) {
	key := wait.share.Key
	isAgain := self.wait == wait
	wait.isRunning = true
	if !isAgain {
		self.acting[key] = true
		self.renew(key)
	}
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, wait.run(ctx)
	}, func(_ bool, err error) {
		wait.isRunning = false
		if !isAgain {
			delete(self.acting, key)
		}
		switch {
		case errors.Is(err, errSidecarViewLeft):
			return
		case isAgain && self.wait != wait:
			// another act took its place meanwhile, and says what came of it
			return
		case !isAgain:
			self.renew(key)
		}
		refusal := (*sidecarNetworkShareRefusal)(nil)
		if errors.As(err, &refusal) && (refusal.approvalId != "" || isAgain && refusal.outcomeId == SidecarNetworkShareOutcomeOffline) {
			// one act waits at a time: the one before it is tried again when the person asks for it
			self.wait = wait
			if refusal.approvalId != "" {
				self.change(func(state *sidecarNetworkSharesState) {
					state.waiting = &SidecarNetworkShareWaiting{ApprovalId: refusal.approvalId, ActId: wait.actId, Key: key}
				})
			}
			self.goOnLater(wait)
			return
		}
		outcomeId := sidecarNetworkShareOutcomeOf(wait.actId)
		if err != nil {
			outcomeId = sidecarNetworkShareFailed(err)
		}
		if isAgain {
			self.wait = nil
		}
		self.change(func(state *sidecarNetworkSharesState) {
			if self.wait == nil {
				state.waiting = nil
			}
			state.notice = &SidecarNetworkShareNotice{OutcomeId: outcomeId, ActId: wait.actId, Share: wait.share}
		})
		self.readAfter()
	})
}

// Tries the act that waits for an approval again: it goes on after a yes, and says so after a no.
func (self *SidecarNetworkSharesViewController) goOn() {
	if wait := self.wait; wait != nil && !wait.isRunning && !self.stopped {
		self.run(wait)
	}
}

func (self *SidecarNetworkSharesViewController) goOnLater(wait *sidecarNetworkShareWait) {
	if wait.isTimed {
		return
	}
	wait.isTimed = true
	go func() {
		if sidecarViewWait(self.ctx, self.settings.WaitInterval) != nil {
			return
		}
		self.do(func() {
			wait.isTimed = false
			if self.wait == wait {
				self.goOn()
			}
		})
	}()
}

// A read from now on: one that began before an act may not have what it did.
func (self *SidecarNetworkSharesViewController) readAfter() {
	if !self.stopped {
		self.reader.drop()
		self.reader.ask(false)
	}
}

// Shows the row of key with whether an act runs on it.
func (self *SidecarNetworkSharesViewController) renew(key string) {
	self.change(func(state *sidecarNetworkSharesState) {
		for _, shares := range []*[]*SidecarNetworkShare{&state.given, &state.taken} {
			if i := slices.IndexFunc(*shares, func(share *SidecarNetworkShare) bool { return share.Key == key }); 0 <= i {
				*shares = slices.Clone(*shares)
				(*shares)[i] = self.settled((*shares)[i], (*shares)[i], state.blockedId)
			}
		}
		state.selectNow(state.read.answered)
	})
}

// What an error of the source says: a SidecarNetworkShareOutcome* value, or SidecarNetworkShareLookOwn.
func sidecarNetworkShareFailed(err error) string {
	var refusal *sidecarNetworkShareRefusal
	if errors.As(err, &refusal) && refusal.outcomeId != "" {
		return refusal.outcomeId
	}
	return SidecarNetworkShareOutcomeUnsure
}

func (self *sidecarNetworkShareReview) isReading() bool {
	return self.actId == SidecarNetworkShareActTurnOn && self.preview == nil
}

// The share as the question shows it: turning on is asked about what the core read for it.
func (self *sidecarNetworkShareReview) asked() *SidecarNetworkShare {
	share := self.share.copied()
	if self.preview != nil {
		share.CheckNumber = self.preview.checkNumber
		share.Targets = sidecarNetworkShareTargetsOf(self.preview.targets)
	}
	return share
}

func (self *sidecarNetworkSharesState) shareOf(key string) *SidecarNetworkShare {
	if share := sidecarNetworkShareIn(self.given, key); share != nil {
		return share
	}
	return sidecarNetworkShareIn(self.taken, key)
}

func sidecarNetworkShareIn(shares []*SidecarNetworkShare, key string) *SidecarNetworkShare {
	for _, share := range shares {
		if key != "" && share.Key == key {
			return share
		}
	}
	return nil
}

func (self *SidecarNetworkShare) offers(actId string) bool {
	return actId != "" && slices.Contains(self.ActIds.getAll(), actId)
}

func (self *SidecarNetworkShare) equals(other *SidecarNetworkShare) bool {
	return sidecarViewEqual(self, other)
}

// A value of its own for an app, which could write to it. nil for nil.
func (self *SidecarNetworkShare) copied() *SidecarNetworkShare {
	if self == nil {
		return nil
	}
	copied := *self
	copied.Targets = sidecarNetworkShareTargetsOf(self.Targets.getAll())
	copied.ActIds = NewStringList()
	copied.ActIds.addAll(self.ActIds.getAll()...)
	return &copied
}

func (self *SidecarNetworkShareTarget) copied() *SidecarNetworkShareTarget {
	copied := *self
	return &copied
}

func sidecarNetworkShareTargetsOf(targets []*SidecarNetworkShareTarget) *SidecarNetworkShareTargetList {
	list := NewSidecarNetworkShareTargetList()
	for _, target := range targets {
		list.Add(target.copied())
	}
	return list
}

// The page as it is now, never nil.
func (self *SidecarNetworkSharesViewController) GetSnapshot() *SidecarNetworkSharesSnapshot {
	state, version, _ := self.since(0)
	return state.snapshot(version)
}

// The page as it is now, nil when it is still the one of version.
func (self *SidecarNetworkSharesViewController) GetSnapshotSince(version int64) *SidecarNetworkSharesSnapshot {
	state, now, _ := self.since(version)
	if now == version {
		return nil
	}
	return state.snapshot(now)
}

func (self *sidecarNetworkSharesState) snapshot(version int64) *SidecarNetworkSharesSnapshot {
	snapshot := &SidecarNetworkSharesSnapshot{
		Version:      version,
		Read:         self.read.snapshot(),
		MayShare:     self.read.answered && self.blockedId == "",
		BlockedId:    self.blockedId,
		Given:        NewSidecarNetworkShareList(),
		Taken:        NewSidecarNetworkShareList(),
		GivenCount:   int64(len(self.given)),
		TakenCount:   int64(len(self.taken)),
		IsCut:        self.isCut,
		Selected:     self.selected.copied(),
		SelectedGone: self.selectedGone,
	}
	for _, share := range self.given {
		snapshot.Given.Add(share.copied())
	}
	for _, share := range self.taken {
		snapshot.Taken.Add(share.copied())
	}
	if self.draft != nil {
		snapshot.Draft = self.draft.snapshot()
	}
	if self.invite != nil {
		snapshot.Invite = &SidecarNetworkShareInvite{EndsAtMillis: self.invite.EndsAtMillis, Targets: sidecarNetworkShareTargetsOf(self.invite.Targets.getAll())}
		if sidecarNetworkShareCodeInSnapshot {
			snapshot.Invite.Code = self.invite.Code
		}
	}
	if look := self.look; look != nil {
		snapshot.Look = &SidecarNetworkShareLook{
			Revision: look.revision, StateId: look.stateId, Targets: NewSidecarNetworkShareTargetList(), IsAccepting: look.isAccepting,
		}
		if offer := look.offer; offer != nil {
			snapshot.Look.NetworkId, snapshot.Look.NetworkName = offer.networkId, offer.networkName
			snapshot.Look.Targets, snapshot.Look.EndsAtMillis = sidecarNetworkShareTargetsOf(offer.targets), offer.endsAtMillis
		}
	}
	if review := self.review; review != nil {
		snapshot.Review = &SidecarNetworkShareReview{
			Revision: review.revision, ActId: review.actId, Share: review.asked(), Lifetimes: NewStringList(), LifetimeId: review.lifetimeId,
			IsReading: review.isReading(),
		}
		switch review.actId {
		case SidecarNetworkShareActTurnOn:
			snapshot.Review.Lifetimes.addAll(sidecarNetworkShareLifetimeIds...)
			snapshot.Review.ServersLearnId = SidecarNetworkShareServersLearnTurnOn
		case SidecarNetworkShareActUse:
			snapshot.Review.ServersLearnId = SidecarNetworkShareServersLearnUse
		}
	}
	if self.waiting != nil {
		waiting := *self.waiting
		snapshot.Waiting = &waiting
	}
	if self.notice != nil {
		snapshot.Notice = &SidecarNetworkShareNotice{OutcomeId: self.notice.OutcomeId, ActId: self.notice.ActId, Share: self.notice.Share.copied()}
	}
	return snapshot
}

func (self *sidecarNetworkShareDraft) snapshot() *SidecarNetworkShareDraft {
	snapshot := &SidecarNetworkShareDraft{
		Revision: self.revision, Candidates: NewSidecarNetworkShareTargetList(), SizeId: sidecarSizeOf(len(self.candidates)), Query: self.query,
		CanMake: 0 < len(self.picked) && !self.isReading && !self.isMaking, IsMaking: self.isMaking, IsReading: self.isReading,
	}
	if !self.isReading {
		snapshot.PickedCount = int64(len(self.picked))
	}
	if self.query != "" {
		snapshot.SizeId = SidecarSizeLarge
	}
	words := strings.Fields(strings.ToLower(self.query))
	for _, candidate := range self.candidates {
		if !candidate.target.matches(words) {
			continue
		}
		target := candidate.target.copied()
		target.IsOn = self.picked[target.Key]
		snapshot.Candidates.Add(target)
	}
	return snapshot
}

// Whether the target has every one of words.
func (self *SidecarNetworkShareTarget) matches(words []string) bool {
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(strings.Join([]string{self.Name, self.DeviceName, self.Address, self.Protocol, self.Ports}, "\n"))
	return !slices.ContainsFunc(words, func(word string) bool { return !strings.Contains(text, word) })
}

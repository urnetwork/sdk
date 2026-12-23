//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_deliveries_view_controller.go -- the deliveries that did not pass their
// review and wait for the person (DESIGN-UI T71), and when to say so in a system
// notification.
//
//   - An answer goes to the very request that was shown. One that changed since,
//     in anything it says, refuses it and is shown again.
//   - A notification holds nothing of a delivery: not what, to whom, or by which
//     run. It is due while one waits here, and is over with the last of them.
//   - A delivery is dropped by the core seven days after it was made. It leaves
//     this list then, whether or not the core was heard.

import (
	"context"
	"errors"
	"slices"
	"time"
)

var errSidecarDeliveryGone = errors.New("the delivery is not the one that was shown")

// What became of the person's answer (SidecarDelivery.Problem), "" for nothing.
const (
	// the request changed before the answer reached it, and is shown as it is now
	SidecarDeliveryProblemChanged = "changed"
	// the answer failed, or what it came to is not known
	SidecarDeliveryProblemFailed  = "failed"
	SidecarDeliveryProblemOffline = "offline"
)

// A delivery that waits, as its source gives it. Immutable.
type sidecarHeldDelivery struct {
	key   string
	runId string
	// the whole request, as the core rendered it
	text string
	// nil from an older core, which gives the text alone
	review    *SidecarDeliveryReview
	raisedAt  time.Time
	canSend   bool
	canRefuse bool
	// the request itself, for the source alone
	item any
}

// Whether the person would read the same in both.
func (self *sidecarHeldDelivery) same(other *sidecarHeldDelivery) bool {
	return self.key == other.key && self.runId == other.runId && self.text == other.text && self.raisedAt.Equal(other.raisedAt) &&
		self.canSend == other.canSend && self.canRefuse == other.canRefuse && self.review.encoding() == other.review.encoding()
}

// Where the deliveries are read and answered. Each method but follow runs off the
// view's goroutine.
type sidecarDeliveriesSource interface {
	sidecarViewMember
	deliveries(ctx context.Context) ([]*sidecarHeldDelivery, error)
	decide(ctx context.Context, delivery *sidecarHeldDelivery, send bool) error
	// tells that the deliveries may have changed, until the answer closes
	follow(changed func()) Sub
}

type SidecarDeliveriesListener interface {
	DeliveriesChanged()
}

// A delivery that waits for the person. Immutable.
type SidecarDelivery struct {
	Key string `json:"key"`
	// of what is shown, for Send and Refuse, which refuse any other
	Revision int64 `json:"revision"`
	// what opens the run (T10)
	RunId string `json:"run_id"`
	// what is sent, why it did not pass, and the result. Nil from an older core:
	// Text is then all there is
	Review *SidecarDeliveryReview `json:"review"`
	// the whole request, a tap away. It holds the run's and a model's words
	Text            string `json:"text"`
	CreatedAtMillis int64  `json:"created_at_millis"`
	ExpiresAtMillis int64  `json:"expires_at_millis"`
	CanSend         bool   `json:"can_send"`
	CanRefuse       bool   `json:"can_refuse"`
	// an answer is on its way
	Acting bool `json:"acting"`
	// a SidecarDeliveryProblem* value
	Problem string `json:"problem"`
}

type SidecarDeliveryList struct {
	exportedList[*SidecarDelivery]
}

func NewSidecarDeliveryList() *SidecarDeliveryList {
	return &SidecarDeliveryList{
		exportedList: *newExportedList[*SidecarDelivery](),
	}
}

// What the page and the notifier draw. Immutable.
type SidecarDeliveriesSnapshot struct {
	Version    int64                `json:"version"`
	Read       *SidecarReadState    `json:"read"`
	Deliveries *SidecarDeliveryList `json:"deliveries"`

	// Whether a notification is due now, and when the system takes it away should
	// the app not live to do so. It names nothing of a delivery. NoticeId rises with
	// each new delivery: make a sound for one that is new, and none when it is only
	// shown again
	HasNotice         bool  `json:"has_notice"`
	NoticeId          int64 `json:"notice_id"`
	NoticeUntilMillis int64 `json:"notice_until_millis"`
}

// The tunables of the deliveries.
type sidecarDeliveriesSettings struct {
	// The time after which the core drops a delivery (sidecar.DeliveryReviewApproval)
	// that does not say its own.
	Lifetime time.Duration
}

func defaultSidecarDeliveriesSettings() *sidecarDeliveriesSettings {
	return &sidecarDeliveriesSettings{
		Lifetime: 7 * 24 * time.Hour,
	}
}

// A delivery with where its answer is. Immutable.
type sidecarDeliveryState struct {
	held      *sidecarHeldDelivery
	revision  int64
	expiresAt time.Time
	acting    bool
	problem   string
}

// The snapshot's state. Immutable.
type sidecarDeliveriesState struct {
	read       sidecarRead
	deliveries []*sidecarDeliveryState
	noticeId   int64
}

type SidecarDeliveriesViewController struct {
	*sidecarView[sidecarDeliveriesState]
	source   sidecarDeliveriesSource
	settings *sidecarDeliveriesSettings

	revisionCount int64
	reader        *sidecarReader[sidecarDeliveriesState, []*sidecarHeldDelivery]
	expiries      sidecarViewAsks
	acts          sidecarViewSends
}

// Opens the deliveries that wait for the member signed in to api, on this device.
func (self *Sidecar) OpenDeliveriesViewController(api *Api) *SidecarDeliveriesViewController {
	return newSidecarDeliveriesViewController(self.ctx, newSidecarDeliveriesSource(self, api), defaultSidecarViewSettings(), defaultSidecarDeliveriesSettings())
}

func newSidecarDeliveriesViewController(
	ownerCtx context.Context,
	source sidecarDeliveriesSource,
	viewSettings *sidecarViewSettings,
	settings *sidecarDeliveriesSettings,
) *SidecarDeliveriesViewController {
	self := &SidecarDeliveriesViewController{source: source, settings: settings}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, sidecarDeliveriesState{}, sidecarViewHooks[sidecarDeliveriesState]{
		member: source,
		left: func(state *sidecarDeliveriesState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: func() {
			if self.checkMember() {
				self.keep(source.follow(func() {
					self.do(func() { self.reader.ask(false) })
				}))
			}
			self.reader.ask(false)
			self.watchExpiry()
		},
	})
	self.reader = &sidecarReader[sidecarDeliveriesState, []*sidecarHeldDelivery]{
		view:   self.sidecarView,
		readOf: func(state *sidecarDeliveriesState) *sidecarRead { return &state.read },
		read:   source.deliveries,
		set:    self.set,
	}
	return self
}

func (self *SidecarDeliveriesViewController) AddListener(listener SidecarDeliveriesListener) Sub {
	return self.listen(listener.DeliveriesChanged)
}

func (self *SidecarDeliveriesViewController) GetSnapshot() *SidecarDeliveriesSnapshot {
	state, version, _ := self.since(0)
	snapshot := &SidecarDeliveriesSnapshot{Version: version, Read: state.read.snapshot(), Deliveries: NewSidecarDeliveryList(), NoticeId: state.noticeId}
	for _, one := range state.deliveries {
		snapshot.Deliveries.Add(&SidecarDelivery{
			Key: one.held.key, Revision: one.revision, RunId: one.held.runId, Review: one.held.review, Text: one.held.text,
			CreatedAtMillis: one.held.raisedAt.UnixMilli(), ExpiresAtMillis: one.expiresAt.UnixMilli(),
			CanSend: one.held.canSend && !one.acting, CanRefuse: one.held.canRefuse && !one.acting, Acting: one.acting, Problem: one.problem,
		})
		snapshot.NoticeUntilMillis = max(snapshot.NoticeUntilMillis, one.expiresAt.UnixMilli())
	}
	snapshot.HasNotice = 0 < len(state.deliveries)
	return snapshot
}

// Reads the deliveries again, for the person's pull or Retry.
func (self *SidecarDeliveriesViewController) Refresh() {
	self.do(func() { self.reader.ask(true) })
}

// Sets the deliveries that were read, newest first.
func (self *SidecarDeliveriesViewController) set(state *sidecarDeliveriesState, held []*sidecarHeldDelivery) bool {
	now := time.Now()
	deliveries := []*sidecarDeliveryState{}
	for _, one := range held {
		expiresAt := one.raisedAt.Add(self.settings.Lifetime)
		if one.review != nil && 0 < one.review.ExpiresMillis && one.review.ExpiresMillis < expiresAt.UnixMilli() {
			expiresAt = time.UnixMilli(one.review.ExpiresMillis)
		}
		if one.key == "" || one.raisedAt.UnixMilli() <= 0 || now.Before(one.raisedAt) || !now.Before(expiresAt) {
			continue
		}
		next := &sidecarDeliveryState{held: one, expiresAt: expiresAt}
		i := slices.IndexFunc(state.deliveries, func(before *sidecarDeliveryState) bool { return before.held.key == one.key })
		switch {
		case i < 0:
			state.noticeId += 1
			self.revisionCount += 1
			next.revision = self.revisionCount
		case state.deliveries[i].held.same(one):
			// what was read holds the request the answer needs, and the page what it said
			next.revision, next.acting, next.problem = state.deliveries[i].revision, state.deliveries[i].acting, state.deliveries[i].problem
		default:
			self.revisionCount += 1
			next.revision, next.problem = self.revisionCount, SidecarDeliveryProblemChanged
		}
		deliveries = append(deliveries, next)
	}
	slices.SortStableFunc(deliveries, func(a *sidecarDeliveryState, b *sidecarDeliveryState) int {
		return b.held.raisedAt.Compare(a.held.raisedAt)
	})
	state.deliveries = deliveries
	// once they are shown
	self.do(self.watchExpiry)
	return len(deliveries) == 0
}

// Takes each delivery away at its time.
func (self *SidecarDeliveriesViewController) watchExpiry() {
	next := time.Time{}
	for _, one := range self.current().deliveries {
		if next.IsZero() || one.expiresAt.Before(next) {
			next = one.expiresAt
		}
	}
	if next.IsZero() {
		self.expiries.drop()
		return
	}
	sidecarViewAsk(self.sidecarView, &self.expiries, func(ctx context.Context) (bool, error) {
		return true, sidecarViewWait(ctx, time.Until(next))
	}, func(_ bool, err error) {
		if err != nil {
			return
		}
		now := time.Now()
		self.change(func(state *sidecarDeliveriesState) {
			state.deliveries = slices.DeleteFunc(slices.Clone(state.deliveries), func(one *sidecarDeliveryState) bool { return !now.Before(one.expiresAt) })
			state.read.empty = state.read.answered && len(state.deliveries) == 0
		})
		self.watchExpiry()
	})
}

// Sends the delivery all the same, as it is shown in the revision.
func (self *SidecarDeliveriesViewController) Send(key string, revision int64) {
	self.do(func() { self.decide(key, revision, true) })
}

// Drops the delivery, as it is shown in the revision.
func (self *SidecarDeliveriesViewController) Refuse(key string, revision int64) {
	self.do(func() { self.decide(key, revision, false) })
}

func (self *SidecarDeliveriesViewController) decide(key string, revision int64, send bool) {
	state := self.current()
	i := slices.IndexFunc(state.deliveries, func(one *sidecarDeliveryState) bool { return one.held.key == key && one.revision == revision })
	if i < 0 || state.deliveries[i].acting || state.read.hidden != "" {
		return
	}
	held := state.deliveries[i].held
	if send && !held.canSend || !send && !held.canRefuse {
		return
	}
	self.setActing(key, true, "")
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, self.source.decide(ctx, held, send)
	}, func(_ bool, err error) {
		problem := ""
		switch {
		case errors.Is(err, errSidecarDeliveryGone):
			problem = SidecarDeliveryProblemChanged
		case err != nil && sidecarIsOffline(err):
			problem = SidecarDeliveryProblemOffline
		case err != nil:
			problem = SidecarDeliveryProblemFailed
		}
		if err != nil {
			self.setActing(key, false, problem)
		}
		// an answered one stays as it is, with nothing to tap, until the core says it is gone
		self.reader.ask(false)
	})
}

func (self *SidecarDeliveriesViewController) setActing(key string, acting bool, problem string) {
	self.change(func(state *sidecarDeliveriesState) {
		deliveries := slices.Clone(state.deliveries)
		for i, one := range deliveries {
			if one.held.key == key {
				next := *one
				next.acting, next.problem = acting, problem
				deliveries[i] = &next
			}
		}
		state.deliveries = deliveries
	})
}

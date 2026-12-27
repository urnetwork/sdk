//go:build !ios_extension && !js

// The network's compute balance for the apps (DESIGN-COMPUTE §15.3, §9; BAL-M12-19): Compute(), gomobile-safe, its
// structures JSON text, over the local core's ComputeClient (the root's compute_client.go) in process, or, on the
// remote backend, over ur daemon's compute methods (the root's compute_daemon.go, the ones `ur compute` calls), so a
// desktop app shows what its daemon holds and both answer the same JSON.
//
//	Balance()               the balance, held, the state, auto-renew, whether the person may buy and whether sales
//	                        are open (Q-BAL-13); remote: compute.balance
//	Tiers, Paygo            live catalog, network plans, usage and limits
//	Providers()             direct providers and the questions the person may answer
//	Overruns(requestJson)   visible charges past their reservations and provider decisions
//	AnswerOverrun(provider, answer)
//	                        keep, stop or resume the provider shown in the app
//	ChargeMismatches()      the charges that disagree with this device's own count, and each one's dispute (§6.7);
//	                        remote: compute.mismatches
//	Charges(requestJson)    a page of charges, every id named on this device; remote: compute.charges
//	Statement(requestJson)  §9.13's statement of a month and its lots, its ids named on this device; remote:
//	                        compute.statement
//	SetApi(api)             the app's own Api, whose sign-in api asks for on a network whose log is on its own devices,
//	                        for every call above and below but Balance (sidecar_compute_sign_in.go)
//	Subscribe, BuyCredits   a monthly tier, a card checkout or a crypto invoice
//	StorePurchase(api, market, purchaseJson)
//	                        a StoreKit transaction or a Play purchase reported through the app's own Api with the
//	                        network's credential (POST /subscription/verify-apple-transaction or verify-play-purchase),
//	                        as Pro's are, under sdk/purchase_report.go's contract; nothing of the daemon's
//	Redeem(code)            a promotion code, the person's own act in the app's UI: the redemption's lot, or the
//	                        refusal's reason; remote: the Confirm method compute.redeem, sent confirmed
//	Upsell, Request, Reserve the sheet, Ask your admin and a month for an enclave
//	RaiseBudget(requestJson)
//	                        kind 21 filed for the person to approve (§16.3): done, approval_pending with the
//	                        approval's id, or uncertain; remote: compute.budget.raise
//	Spend(requestJson)      §9.13's spend view, its ids named on this device; remote: compute.spend
//	AddListener(listener)   invalidates balance and spend after a change and at each refresh interval while held.
//	                        Reads compute.balance to see booked charges and Stripe settlements.
//
// A refusal api answered with a code reads, for the methods that answer JSON, as {"refusal": {"code",
// "retry_after_ms"}}, the daemon's own shape, with no error, so an app shows the code's fix whichever backend it runs
// on; Checkout and Request, which answer no JSON, answer it as an error that names the code alone. Terms and
// AcceptTerms are BAL-M13-03's, in sidecar_compute_terms.go.
//
// The store purchase's contract (sdk/purchase_report.go): the app persists the proof before it reports, reports it
// again after the answer's retry_after_ms while the status is not terminal, and only then finalizes: finish() on the
// App Store's transaction, an acknowledgment of a Play subscription, and nothing for a Play consumable, which the server
// consumes (§9.5). A purchase of another network is finalized only once the server says that network was credited for it:
// until then the store's transaction is all there is of the payment, so it stays open and is reported again. The app sets the purchase's appAccountToken (Play: its obfuscated account id) to the network's id
// beforehand, so the credit lands in that network (§15.3). The Api is the app's own, holding the network's credential,
// which never enters the Sidecar (I-6), so it is passed on each call.
//
// Nothing here runs in the VPN extension. Safe for concurrent use.

package sdk

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Signals that the app should read the compute balance and spend again, after a change or on a scheduled refresh.
// Calls run on a Go thread.
type SidecarComputeListener interface {
	OnComputeChanged()
}

type sidecarComputeSettings struct {
	RefreshInterval time.Duration
	RefreshTimeout  time.Duration
	// How long one call with the person's own sign-in may take (sidecar_compute_sign_in.go).
	SignInTimeout time.Duration
}

func defaultSidecarComputeSettings() *sidecarComputeSettings {
	return &sidecarComputeSettings{
		RefreshInterval: 30 * time.Second,
		RefreshTimeout:  sidecar.DefaultComputeClientSettings().RequestTimeout,
		SignInTimeout:   sidecar.DefaultComputeClientSettings().RequestTimeout,
	}
}

// The network's compute balance for the apps: its credits, purchases, auto-renew, budgets and where credits went. Made
// once per Sidecar, at Compute()'s first call; safe for concurrent use.
type SidecarCompute struct {
	// the Sidecar's ctx and backends, which its methods call
	args     *sidecarComputeArgs
	settings *sidecarComputeSettings
	clock    sidecar.Clock
	owner    *Sidecar

	stateLock sync.Mutex
	closed    bool
	listeners map[*sidecarComputeListen]struct{}
	watch     *sidecarComputeWatch
	// hear that the balance moved, and start no watch
	movedListeners *connect.CallbackList[func()]
	// Counts the balance reads in the order they were sent.
	balanceRead uint64
	// What the newest answer says of a suspended network's hosted files.
	storageNotice     sidecarComputeStorageNotice
	changeEpoch       uint64
	changing          int
	providerQuestions map[string]sidecar.ComputeProviderStatus
	reviews           map[sidecar.ComputeTier]*sidecar.ComputeTierReview
	// The app's own Api, which holds the person's sign-in, and what api last said that may buy (sidecar_compute_sign_in.go).
	api         *Api
	signInRight *sidecarComputeSignInRight
}

// The wrapper over args. It runs under the Sidecar's stateLock, so it only builds.
func newSidecarCompute(args *sidecarComputeArgs) *SidecarCompute {
	return &SidecarCompute{
		args:      args,
		settings:  defaultSidecarComputeSettings(),
		clock:     sidecar.RealClock{},
		listeners: map[*sidecarComputeListen]struct{}{},

		movedListeners: connect.NewCallbackList[func()](),
	}
}

// Hears of an app action that changed the balance, and of what a watch finds moved while a page runs one. It asks for no
// read of its own, so it can stand for as long as the app does.
func (self *SidecarCompute) listenMoved(moved func()) Sub {
	movedId := self.movedListeners.Add(moved)
	return newSub(func() { self.movedListeners.Remove(movedId) })
}

func (self *SidecarCompute) tellMoved() {
	for _, moved := range self.movedListeners.Get() {
		trace(moved)
	}
}

type sidecarComputeListen struct {
	listener SidecarComputeListener
}

type sidecarComputeWatch struct {
	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}
	done   chan struct{}
	// A completed app action awaiting delivery, guarded by SidecarCompute.stateLock.
	changed bool
}

// Starts refreshing when the first listener is added. Close the returned subscription to remove this listener.
func (self *SidecarCompute) AddListener(listener SidecarComputeListener) Sub {
	sub, err := traceWithReturn(func() Sub {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if listener == nil || (self.args.local == nil && self.args.remote == nil) || !self.listenerOpenWithLock(self.ctx()) {
			return newSub(func() {})
		}
		listen := &sidecarComputeListen{listener: listener}
		self.listeners[listen] = struct{}{}
		if self.watch == nil {
			ctx, cancel := context.WithCancel(self.ctx())
			watch := &sidecarComputeWatch{ctx: ctx, cancel: cancel, wake: make(chan struct{}, 1), done: make(chan struct{})}
			self.watch = watch
			go self.refresh(watch)
		}
		return newSub(func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			delete(self.listeners, listen)
			if len(self.listeners) == 0 && self.watch != nil {
				self.watch.cancel()
				self.watch = nil
			}
		})
	})
	if err != nil {
		return newSub(func() {})
	}
	return sub
}

// Fences listener admission at the owner's public close flag. Compute takes its own lock first. Sidecar.Close
// releases the owner lock before closing the wrapper, and Compute releases both locks before calling a listener.
func (self *SidecarCompute) listenerOpenWithLock(ctx context.Context) bool {
	if self.closed || ctx.Err() != nil {
		return false
	}
	if owner := self.owner; owner != nil {
		owner.stateLock.Lock()
		closed := owner.closed
		owner.stateLock.Unlock()
		if closed {
			return false
		}
	}
	return ctx.Err() == nil
}

// Ends listener delivery, including when a callback closes its own Sidecar.
func (self *SidecarCompute) close() {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.closed = true
	clear(self.listeners)
	if self.watch != nil {
		self.watch.cancel()
		self.watch = nil
	}
}

// Keeps a balance sample taken during an action from publishing that action's result. A scheduled invalidation can
// still be delivered while the action runs. A completed action wakes the watcher to observe its result.
func (self *SidecarCompute) beginChange() func(bool) {
	func() {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.changing++
		self.changeEpoch++
	}()
	return func(changed bool) {
		func() {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.changing--
			if self.watch != nil {
				self.watch.changed = self.watch.changed || changed
				select {
				case self.watch.wake <- struct{}{}:
				default:
				}
			}
		}()
		if changed {
			self.tellMoved()
		}
	}
}

type sidecarComputeSelection struct {
	network             string
	identityRevision    uint64
	statusFirstRevision uint64
}

// Pins the followed network as well as the revisions that can move its identity while a read is in flight.
func (self *sidecarRemoteBackend) computeSelection() sidecarComputeSelection {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	network := self.followedWithLock()
	if self.closed || network == nil {
		return sidecarComputeSelection{}
	}
	selection := sidecarComputeSelection{network: network.String(), identityRevision: self.identityRevision}
	if self.networkId == nil {
		selection.statusFirstRevision = self.statusFirstRevision
	}
	return selection
}

type sidecarComputeSnapshot struct {
	sidecarComputeSelection
	utcDay  string
	balance [sha256.Size]byte
}

// Reads the existing balance on both backends. Booking moves the account's version even when its status does not
// change. The UTC day also moves the spend window when the ledger has no new entry.
func (self *SidecarCompute) refreshSnapshot(ctx context.Context) (sidecarComputeSnapshot, bool) {
	var snapshot sidecarComputeSnapshot
	client, remote, err := self.backend()
	if err != nil {
		return snapshot, false
	}
	ctx, cancel := context.WithTimeout(ctx, self.settings.RefreshTimeout)
	defer cancel()
	var balance *sidecar.ComputeBalance
	if remote != nil {
		selection := func() sidecarComputeSelection { return sidecarComputeSelection{network: sidecarSupportNetwork(remote)} }
		if backend, ok := remote.(*sidecarRemoteBackend); ok {
			selection = backend.computeSelection
			if selection().network == "" {
				if err := backend.refresh(ctx); err != nil {
					return snapshot, false
				}
			}
		}
		snapshot.sidecarComputeSelection = selection()
		if snapshot.network == "" {
			return snapshot, false
		}
		reply := &struct {
			sidecar.ComputeBalance
			Refusal *sidecarComputeRefusal `json:"refusal"`
		}{}
		params := &sidecarControlComputeParams{Network: snapshot.network}
		if err := remote.call(ctx, sidecarControlMethodComputeBalance, params, false, reply); err != nil || reply.Refusal != nil || reply.State == "" {
			return snapshot, false
		}
		if selection() != snapshot.sidecarComputeSelection {
			return snapshot, false
		}
		balance = &reply.ComputeBalance
	} else {
		identity := self.args.local.Identity()
		if identity == nil {
			return snapshot, false
		}
		balance, err = client.Balance(ctx)
		if current := self.args.local.Identity(); err != nil || current == nil || current.NetworkId != identity.NetworkId ||
			current.SidecarId != identity.SidecarId || current.Generation != identity.Generation {
			return snapshot, false
		}
		snapshot.network = identity.NetworkId.String()
	}
	encoded, err := json.Marshal(balance)
	if err != nil || ctx.Err() != nil {
		return snapshot, false
	}
	snapshot.balance = sha256.Sum256(encoded)
	snapshot.utcDay = self.clock.Now().UTC().Format(time.DateOnly)
	return snapshot, true
}

// Samples once for a baseline and again after app actions. A scheduled refresh invalidates the view, including while
// an action is still running. An action wake keeps the deadline so a due refresh can report the same settled result.
func (self *SidecarCompute) refresh(watch *sidecarComputeWatch) {
	defer close(watch.done)
	var previous sidecarComputeSnapshot
	var known bool
	interval := self.settings.RefreshInterval
	refreshAt := self.clock.Now().Add(interval)
	var tick <-chan time.Time
	var scheduled bool
	for watch.ctx.Err() == nil {
		select {
		case <-watch.wake:
		default:
		}
		epoch, read := func() (uint64, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			return self.changeEpoch, self.watch == watch && self.changing == 0
		}()
		var snapshot sidecarComputeSnapshot
		var ok bool
		if read {
			snapshot, ok = self.refreshSnapshot(watch.ctx)
		}
		if interval > 0 && !scheduled {
			select {
			case <-tick:
				scheduled = true
			default:
				scheduled = !self.clock.Now().Before(refreshAt)
			}
			if scheduled {
				tick = nil
			}
		}
		changed, sampled, due := func() (bool, bool, bool) {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			if self.watch != watch || watch.ctx.Err() != nil {
				return false, false, false
			}
			sampled := read && epoch == self.changeEpoch
			// A read crossed by an already-completed action is sampled again on its wake. A pending action cannot
			// postpone a due invalidation, which also covers any other actions that have already completed.
			due := scheduled && (sampled || 0 < self.changing)
			if !sampled && !due {
				return false, false, false
			}
			changed := watch.changed
			watch.changed = false
			return changed, sampled, due
		}()
		moved := sampled && ok && known && snapshot != previous
		if sampled && (ok || changed) {
			previous, known = snapshot, ok
		}
		if due {
			// An invalidation without a sample already asks the app to refresh. The next read establishes a baseline.
			if !sampled {
				known = false
			}
			refreshAt = refreshAt.Add(interval)
			now := self.clock.Now()
			if !now.Before(refreshAt) {
				refreshAt = now.Add(interval)
			}
			scheduled = false
		}
		if due || changed || moved {
			self.tell(watch)
		}
		if moved {
			self.tellMoved()
		}
		if interval > 0 && tick == nil && !scheduled && watch.ctx.Err() == nil {
			tick = self.clock.After(refreshAt.Sub(self.clock.Now()))
		}
		select {
		case <-watch.ctx.Done():
			return
		case <-watch.wake:
		case <-tick:
			tick = nil
			scheduled = true
		}
	}
}

// Delivers outside the state lock so a listener may read compute or close itself.
func (self *SidecarCompute) tell(watch *sidecarComputeWatch) {
	listeners := func() []*sidecarComputeListen {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		listeners := make([]*sidecarComputeListen, 0, len(self.listeners))
		for listen := range self.listeners {
			listeners = append(listeners, listen)
		}
		return listeners
	}()
	for _, listen := range listeners {
		trace(func() {
			active := func() bool {
				self.stateLock.Lock()
				defer self.stateLock.Unlock()
				_, held := self.listeners[listen]
				return held && self.watch == watch && self.listenerOpenWithLock(watch.ctx)
			}()
			if active {
				listen.listener.OnComputeChanged()
			}
		})
	}
}

// The daemon's compute methods, as compute_daemon.go names them; TestComputeControlWireMatchesTheDaemon holds them to
// that source on the legs that build it.
const (
	sidecarControlMethodComputeBalance       = "compute.balance"
	sidecarControlMethodComputeCheckout      = "compute.checkout"
	sidecarControlMethodComputeRedeem        = "compute.redeem"
	sidecarControlMethodComputeOverruns      = "compute.overruns"
	sidecarControlMethodComputeAnswerOverrun = "compute.overruns.answer"
	sidecarControlMethodComputeMismatches    = "compute.mismatches"
	sidecarControlMethodComputeCharges       = "compute.charges"
	sidecarControlMethodComputeStatement     = "compute.statement"
	sidecarControlMethodComputeSpend         = "compute.spend"
	sidecarControlMethodComputeStatement     = "compute.statement"
	sidecarControlMethodComputeBudgetRaise   = "compute.budget.raise"
)

// The stores StorePurchase reports to, as §9.4 names their markets.
const (
	sidecarComputeMarketAppStore   = "app_store"
	sidecarComputeMarketGooglePlay = "google_play"
)

// The params the daemon's methods take, as compute_daemon.go names them; the daemon reads params strictly.
type sidecarControlComputeParams struct {
	Network string `json:"network,omitempty"`
}

type sidecarControlComputeRedeemParams struct {
	Network string `json:"network,omitempty"`
	Code    string `json:"code"`
}

type sidecarControlComputeChargesParams struct {
	Network string `json:"network,omitempty"`
	Cursor  string `json:"cursor,omitempty"`
	// What api answered the person's own sign-in for this read; empty for one the daemon sends itself.
	Answer json.RawMessage `json:"answer,omitempty"`
}

type sidecarControlComputeStatementParams struct {
	Network string `json:"network,omitempty"`
	Month   string `json:"month"`
	// What api answered the person's own sign-in for this read; empty for one the daemon sends itself.
	Answer json.RawMessage `json:"answer,omitempty"`
}

type sidecarControlComputeStatementParams struct {
	Network string `json:"network,omitempty"`
	Month   string `json:"month"`
	Lots    bool   `json:"lots,omitempty"`
}

type sidecarControlComputeSpendParams struct {
	Network string `json:"network,omitempty"`
	By      string `json:"by,omitempty"`
	// What api answered the person's own sign-in for this read; empty for one the daemon sends itself.
	Answer json.RawMessage `json:"answer,omitempty"`
}

// The local core's compute client, or the remote backend to call; one of them.
func (self *SidecarCompute) backend() (*sidecar.ComputeClient, sidecarBackend, error) {
	switch {
	case self.args.local != nil:
		client, err := self.args.local.ComputeClient()
		return client, nil, err
	case self.args.remote != nil:
		return nil, self.args.remote, nil
	}
	return nil, nil, errSidecarComputeNoCore
}

// The Sidecar's context, which its Close ends; a Sidecar made with none, as a test makes one, never ends.
func (self *SidecarCompute) ctx() context.Context {
	if self.args.ctx != nil {
		return self.args.ctx
	}
	return context.Background()
}

// The refusal reply err carries, where api answered it with a code; nil otherwise.
func sidecarComputeRefusalOf(err error) *sidecarComputeRefusalReply {
	var apiErr *sidecar.SidecarApiError
	if errors.As(err, &apiErr) && apiErr.Code != "" {
		return &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{Code: apiErr.Code, RetryAfterMs: apiErr.RetryAfterMs, MaxNanoUsd: apiErr.MaxNanoUsd}}
	}
	// a daemon's, which carries what api answered it
	var refused *sidecarComputeRefusalError
	if errors.As(err, &refused) {
		return &sidecarComputeRefusalReply{Refusal: &sidecarComputeRefusal{
			Code: refused.code, RetryAfterMs: uint32(min(max(refused.retryMillis, 0), math.MaxUint32)), MaxNanoUsd: refused.maxNanoUsd,
		}}
	}
	return nil
}

// A local answer as JSON: the value, a refusal reply where api refused with a code, or the error.
func sidecarComputeJson(value any, err error) (string, error) {
	if refusal := sidecarComputeRefusalOf(err); refusal != nil {
		value = refusal
	} else if err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// A remote call's answer as JSON, as the daemon wrote it.
func (self *SidecarCompute) remoteJson(remote sidecarBackend, method string, params any, confirmed bool) (string, error) {
	return sidecarComputeRemoteJson(self.ctx(), remote, method, params, confirmed)
}

func sidecarComputeRemoteJson(ctx context.Context, remote sidecarBackend, method string, params any, confirmed bool) (string, error) {
	var result json.RawMessage
	if err := remote.call(ctx, method, params, confirmed, &result); err != nil {
		return "", err
	}
	return string(result), nil
}

// The network's balance as the person may see it, JSON (§9.7, §9.10).
func (self *SidecarCompute) Balance() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.balance(self.ctx())
	})
}

func (self *SidecarCompute) balance(ctx context.Context) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	read, epoch := func() (uint64, uint64) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.balanceRead++
		return self.balanceRead, self.changeEpoch
	}()
	var answer string
	var scope sidecarComputeStorageScope
	available := true
	if remote != nil {
		selection := func() sidecarComputeSelection {
			if backend, ok := remote.(*sidecarRemoteBackend); ok {
				return backend.computeSelection()
			}
			return sidecarComputeSelection{network: sidecarSupportNetwork(remote)}
		}
		before := selection()
		generation := remote.generation()
		answer, err = sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeBalance, &sidecarControlComputeParams{Network: before.network}, false)
		if err == nil && (before != selection() || generation != remote.generation()) {
			return "", errSidecarComputeNoCore
		}
		state, _ := remote.state()
		available = before.network != "" && state == sidecarRemoteStateOnline
		scope = sidecarComputeStorageScope{sidecarComputeSelection: before, generation: generation}
	} else {
		if identity := self.args.local.Identity(); identity != nil {
			scope.network, scope.generation = identity.NetworkId.String(), identity.Generation
		}
		answer, err = sidecarComputeJson(client.BalanceView(ctx))
	}
	if err != nil {
		return "", err
	}
	if available {
		self.observeStorage(scope, read, answer)
	}
	answer = self.balanceSignedIn(ctx, answer)
	current := func() bool {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return available && self.listenerOpenWithLock(self.ctx()) && self.changing == 0 && epoch == self.changeEpoch && self.storageDueWithLock(scope)
	}()
	return sidecarComputeStorageWarningJson(answer, self.clock.Now(), current)
}

// Charges' request.
type sidecarComputeChargesRequest struct {
	// The page's cursor, as the last page answered it; empty for the first.
	Cursor string `json:"cursor,omitempty"`
}

// A page of the charges the person may see, JSON, every id named on this device (§9.10, §9.13).
func (self *SidecarCompute) Charges(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarComputeChargesRequest{}
		if err := sidecarComputeDecode(requestJson, request); err != nil {
			return "", err
		}
		return self.charges(self.ctx(), request.Cursor)
	})
}

// Statement's request.
type sidecarComputeStatementRequest struct {
	// YYYY-MM, a UTC month.
	Month string `json:"month"`
}

// A UTC month's statement, JSON (§9.13): its charges by day, kind, model, enclave, member and agent, each row's typed
// units with its cache writes among them (§50.11), and the lots bought or redeemed, every id named on this device. A
// month in another form is refused before anything is asked.
func (self *SidecarCompute) Statement(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarComputeStatementRequest{}
		if err := sidecarComputeDecode(requestJson, request); err != nil {
			return "", err
		}
		if _, err := time.Parse("2006-01", request.Month); err != nil {
			return "", errSidecarComputeRequest
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		return self.readView(self.ctx(), func(ctx context.Context, answer json.RawMessage) (string, error) {
			if remote != nil {
				return sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeStatement, &sidecarControlComputeStatementParams{
					Network: sidecarSupportNetwork(remote), Month: request.Month, Answer: answer,
				}, false)
			}
			return sidecarComputeJson(client.Statement(ctx, request.Month))
		}, func(networkId sidecar.Id) (*sidecar.AdminCommand, error) {
			return sidecar.ComputeStatementCommand(networkId, request.Month)
		})
	})
}

func (self *SidecarCompute) charges(ctx context.Context, cursor string) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	return self.readView(ctx, func(ctx context.Context, answer json.RawMessage) (string, error) {
		if remote != nil {
			return sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeCharges, &sidecarControlComputeChargesParams{
				Network: sidecarSupportNetwork(remote), Cursor: cursor, Answer: answer,
			}, false)
		}
		return sidecarComputeJson(client.Charges(ctx, cursor))
	}, func(networkId sidecar.Id) (*sidecar.AdminCommand, error) {
		return sidecar.ComputeChargesCommand(networkId, cursor)
	})
}

// The credits added up to the end of a month, with the device's own word.
func (self *SidecarCompute) credits(ctx context.Context, month string) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	if remote != nil {
		return sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeStatement, &sidecarControlComputeStatementParams{Network: sidecarSupportNetwork(remote), Month: month, Lots: true}, false)
	}
	return sidecarComputeJson(client.StatementLots(ctx, month))
}

// A one-time card checkout opens in the person's browser. A tier can
// charge immediately and must go through Subscribe after review.
func (self *SidecarCompute) Checkout(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if !computeCheckoutValid(requestJson) {
			return "", errSidecarComputeRequest
		}
		args := &sidecar.ComputeCheckoutArgs{}
		if err := sidecarComputeDecode(requestJson, args); err != nil {
			return "", err
		}
		if args.Tier != 0 || args.AutoRenew != "" {
			return "", errSidecarComputeRequest
		}
		checkout, err := self.checkout(self.ctx(), args, nil)
		if err != nil {
			return "", err
		}
		return checkout.Url, nil
	})
}

// For a remote app carry the exact reviewed subscription to the
// daemon. A card checkout has neither a tier nor a confirmation. The
// answer has a url, or none for a tier changed in place.
func (self *SidecarCompute) checkout(ctx context.Context, args *sidecar.ComputeCheckoutArgs, plans *sidecar.ComputeTiers) (*sidecar.ComputeCheckout, error) {
	client, remote, err := self.backend()
	if err != nil {
		return nil, err
	}
	var checkout *sidecar.ComputeCheckout
	if remote != nil {
		var review *sidecar.ComputeTierReview
		if args.Tier != 0 {
			review = plans.Review(args.Tier)
			if review == nil {
				return nil, errSidecarComputeRequest
			}
		}
		params := &struct {
			Review  *sidecar.ComputeTierReview `json:"review,omitempty"`
			Network string                     `json:"network,omitempty"`
			*sidecar.ComputeCheckoutArgs
		}{Network: sidecarSupportNetwork(remote), ComputeCheckoutArgs: args, Review: review}
		answer, err := sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeCheckout, params, review != nil)
		if err != nil {
			return nil, err
		}
		if refusal := sidecarComputeRemoteRefusal(answer); refusal != nil {
			checkout, err = self.checkoutSignedIn(ctx, refusal, args)
		} else {
			checkout = &sidecar.ComputeCheckout{}
			err = json.Unmarshal([]byte(answer), checkout)
		}
		if err != nil {
			return nil, sidecarComputeErrorOf(err)
		}
	} else {
		if args.Tier != 0 {
			review := plans.Review(args.Tier)
			network := self.args.local.NetworkId()
			if review == nil || network == nil || *network != review.NetworkId {
				return nil, errSidecarComputeRequest
			}
		}
		checkout, err = client.Checkout(ctx, args)
		if refusal := sidecarComputeRefusalOf(err); refusal != nil {
			checkout, err = self.checkoutSignedIn(ctx, refusal.Refusal, args)
		}
		if err != nil {
			return nil, sidecarComputeErrorOf(err)
		}
	}
	if checkout.Changed && args.Tier != 0 {
		return &sidecar.ComputeCheckout{Changed: true}, nil
	}
	if checkout.Url == "" {
		return nil, fmt.Errorf("%w: the checkout has no url", errSidecarComputeRequest)
	}
	return checkout, nil
}

// The checkout api refused the device, opened with the person's own sign-in where api takes that.
func (self *SidecarCompute) checkoutSignedIn(ctx context.Context, refusal *sidecarComputeRefusal, args *sidecar.ComputeCheckoutArgs) (*sidecar.ComputeCheckout, error) {
	body, err := self.actSignedIn(ctx, refusal, "/compute/checkout", args)
	if err != nil {
		return nil, err
	}
	return sidecar.ReadComputeCheckout(body, args.Tier)
}

// err for a method that answers no JSON: a refusal's text names its code alone.
func sidecarComputeErrorOf(err error) error {
	if refusal := sidecarComputeRefusalOf(err); refusal != nil {
		return sidecarComputeRefusalErrorOf(refusal.Refusal)
	}
	return err
}

// A promotion code redeemed for this network (§9.11): the person's own act in the app's UI, after they typed the code.
// JSON: the redemption's lot, its credit and the day it lapses, or {"refusal": {"code"}} with the code's reason
// (code_unknown, code_ended, code_redeemed, redeemed_recently, paid_lot_required, daily_limit, balance_cap,
// rate_limited). The code is never logged.
func (self *SidecarCompute) Redeem(code string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		finish := self.beginChange()
		changed := false
		defer func() { finish(changed) }()
		if remote != nil {
			// the Confirm method, sent confirmed: the person typed the code in the app's UI
			answer, err := self.remoteJson(remote, sidecarControlMethodComputeRedeem, &sidecarControlComputeRedeemParams{Network: sidecarSupportNetwork(remote), Code: code}, true)
			if refusal := sidecarComputeRemoteRefusal(answer); err == nil && refusal != nil {
				redemption, err := self.redeemSignedIn(self.ctx(), refusal, code)
				changed = err == nil
				return sidecarComputeJson(redemption, err)
			}
			changed = err == nil
			return answer, err
		}
		redemption, err := client.Redeem(self.ctx(), code)
		if refusal := sidecarComputeRefusalOf(err); refusal != nil {
			redemption, err = self.redeemSignedIn(self.ctx(), refusal.Refusal, code)
		}
		changed = err == nil
		return sidecarComputeJson(redemption, err)
	})
}

// The redemption api refused the device, made with the person's own sign-in where api takes that.
func (self *SidecarCompute) redeemSignedIn(ctx context.Context, refusal *sidecarComputeRefusal, code string) (*sidecar.ComputeRedemption, error) {
	body, err := self.actSignedIn(ctx, refusal, "/compute/promo/redeem", map[string]string{"code": code})
	if err != nil {
		return nil, err
	}
	return sidecar.ReadComputeRedemption(body)
}

// A raise of an agent's or a gateway grant's budget for a day, a month or a run, filed as kind 21 for the person to
// approve on an approval-capable device (§16.3): JSON, done once the broker kept the approved raise, approval_pending with
// the approval's id, or uncertain while it isn't known yet whether the limit was raised. A caller that waits asks again
// with that id as approval_id, and hears what became of it, a denial too; a request without one asks the person anew once
// a raise ended or was denied. Refused before anything is filed while kind 21's effect is not in this build (BAL-M12-16).
func (self *SidecarCompute) RaiseBudget(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		args := &sidecar.ComputeBudgetRaiseArgs{}
		if err := sidecarComputeDecode(requestJson, args); err != nil {
			return "", err
		}
		client, remote, err := self.backend()
		if err != nil {
			return "", err
		}
		if remote != nil {
			params := &struct {
				Network string `json:"network,omitempty"`
				*sidecar.ComputeBudgetRaiseArgs
			}{Network: sidecarSupportNetwork(remote), ComputeBudgetRaiseArgs: args}
			return self.remoteJson(remote, sidecarControlMethodComputeBudgetRaise, params, false)
		}
		return sidecarComputeJson(client.RaiseBudget(sidecar.WithPersonStart(self.ctx(), sidecar.SidecarActionComputeBudgetRaise), args))
	})
}

// Spend's request.
type sidecarComputeSpendRequest struct {
	// provider, model, enclave, member or agent; empty for none.
	By string `json:"by,omitempty"`
}

// §9.13's spend view, JSON: each service's total since the network's first charge and its recent UTC days, with the
// window's bounds, net of refunds, and broken down by the request's dimension. The local app requests 30 days and
// names each id from this device's signed sources. The paired daemon supplies its own view.
// The plans array belongs to the viewer's own local record. It has no
// amount and never contributes to lines or the API's charge totals.
func (self *SidecarCompute) Spend(requestJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		request := &sidecarComputeSpendRequest{}
		if err := sidecarComputeDecode(requestJson, request); err != nil {
			return "", err
		}
		by, err := sidecar.ParseComputeSpendBy(request.By)
		if err != nil {
			return "", errSidecarComputeRequest
		}
		return self.spend(self.ctx(), by)
	})
}

func (self *SidecarCompute) spend(ctx context.Context, by sidecar.ComputeSpendBy) (string, error) {
	client, remote, err := self.backend()
	if err != nil {
		return "", err
	}
	return self.readView(ctx, func(ctx context.Context, answer json.RawMessage) (string, error) {
		if remote == nil {
			return client.SpendRecentJSON(ctx, by)
		}
		reply, err := sidecarComputeRemoteJson(ctx, remote, sidecarControlMethodComputeSpend, &sidecarControlComputeSpendParams{
			Network: sidecarSupportNetwork(remote), By: string(by), Answer: answer,
		}, false)
		if err != nil {
			return "", err
		}
		// QD-2179. Only this device's admitted core may name a local
		// saving. Keep ordinary legacy and refusal bytes intact.
		var fields map[string]json.RawMessage
		if json.Unmarshal([]byte(reply), &fields) != nil || fields == nil || fields["saved_by_waiting_nano_usd"] != nil {
			return "", errors.New("compute: the paired spend reply contains no usable device view")
		}
		return reply, nil
	}, func(networkId sidecar.Id) (*sidecar.AdminCommand, error) {
		return sidecar.ComputeSpendCommand(networkId, by)
	})
}

// The app's Api calls a store purchase's report takes: *Api's, which hold the network's credential.
type sidecarComputeStoreApi interface {
	VerifyAppleTransactionSyncWithContext(ctx context.Context, args *VerifyAppleTransactionArgs) (*VerifyStorePurchaseResult, error)
	VerifyPlayPurchaseSyncWithContext(ctx context.Context, args *VerifyPlayPurchaseArgs) (*VerifyStorePurchaseResult, error)
}

// A store purchase's report, as the app hands it.
type sidecarComputeStorePurchase struct {
	// app_store: the StoreKit transaction's JWS (Transaction.jwsRepresentation).
	SignedTransaction string `json:"signed_transaction,omitempty"`
	// google_play: the product the app believes it bought, its purchase token and, optionally, the package.
	ProductId     string `json:"product_id,omitempty"`
	PurchaseToken string `json:"purchase_token,omitempty"`
	PackageName   string `json:"package_name,omitempty"`
	// google_play: a consumable, which the server consumes, rather than a subscription, which the app acknowledges.
	Consumable bool `json:"consumable,omitempty"`
	// How many reports of this proof went before, from 0: the next retry's wait is PurchaseReportBackoffMillis's.
	Attempt int32 `json:"attempt,omitempty"`
}

// What StorePurchase answers.
type sidecarComputeStorePurchaseAnswer struct {
	Market string `json:"market"`
	// One of PurchaseReportStatus*.
	Status string `json:"status"`
	// IsPurchaseReportTerminal's: the report loop ends. false too for wrong_network while the server does not hold the
	// purchase for the network it belongs to.
	Terminal bool `json:"terminal"`
	// What to do with the store now: keep, finish, acknowledge or none.
	Finalize string `json:"finalize"`
	// While not terminal, how long to wait before the next report.
	RetryAfterMs int64 `json:"retry_after_ms"`
}

// Reports a store purchase of compute credit (§9.5, §14.3, D-BAL-8) through api, the app's own, with the network's
// credential, as Pro's purchases report: market is app_store or google_play and purchaseJson its proof. JSON: the
// status, whether it is terminal, what to do with the store now and, while not terminal, when to report again. A
// transport failure is an error, never terminal: keep the proof and report again (sdk/purchase_report.go).
func (self *SidecarCompute) StorePurchase(api *Api, market string, purchaseJson string) (string, error) {
	return traceWithReturnError(func() (string, error) {
		if api == nil {
			return "", fmt.Errorf("%w: the app's Api reports a purchase", errSidecarComputeRequest)
		}
		finish := self.beginChange()
		credited := false
		defer func() { finish(credited) }()
		answer, err := sidecarComputeStorePurchaseReport(self.ctx(), api, market, purchaseJson)
		if err != nil {
			return "", err
		}
		credited = answer.Status == PurchaseReportStatusCredited
		return sidecarComputeJson(answer, nil)
	})
}

// StorePurchase over any Api the report's calls take.
func sidecarComputeStorePurchaseReport(ctx context.Context, api sidecarComputeStoreApi, market string, purchaseJson string) (*sidecarComputeStorePurchaseAnswer, error) {
	purchase := &sidecarComputeStorePurchase{}
	if err := sidecarComputeDecode(purchaseJson, purchase); err != nil {
		return nil, err
	}
	answer := &sidecarComputeStorePurchaseAnswer{Market: market}
	var result *VerifyStorePurchaseResult
	var err error
	switch market {
	case sidecarComputeMarketAppStore:
		if purchase.SignedTransaction == "" || purchase.PurchaseToken != "" {
			return nil, errSidecarComputeRequest
		}
		result, err = api.VerifyAppleTransactionSyncWithContext(ctx, &VerifyAppleTransactionArgs{SignedTransaction: purchase.SignedTransaction})
	case sidecarComputeMarketGooglePlay:
		if purchase.PurchaseToken == "" || purchase.ProductId == "" || purchase.SignedTransaction != "" {
			return nil, errSidecarComputeRequest
		}
		result, err = api.VerifyPlayPurchaseSyncWithContext(ctx, &VerifyPlayPurchaseArgs{
			PackageName: purchase.PackageName, ProductId: purchase.ProductId, PurchaseToken: purchase.PurchaseToken,
		})
	default:
		return nil, errSidecarComputeRequest
	}
	if err != nil {
		return nil, err
	}
	if result == nil || result.Status == "" {
		return nil, fmt.Errorf("%w: the report's answer names no status", errSidecarComputeRequest)
	}
	answer.Status = result.Status
	answer.Terminal = IsPurchaseReportTerminal(result.Status) && (result.Status != PurchaseReportStatusWrongNetwork || result.Held)
	switch {
	case !answer.Terminal:
		answer.Finalize = SidecarComputeFinalizeKeep
		answer.RetryAfterMs = PurchaseReportBackoffMillis(purchase.Attempt)
	case market == sidecarComputeMarketAppStore:
		// a terminal answer of any kind: finish, so StoreKit stops redelivering it
		answer.Finalize = SidecarComputeFinalizeFinish
	case purchase.Consumable || result.Status == PurchaseReportStatusInvalid:
		answer.Finalize = SidecarComputeFinalizeNone
	default:
		answer.Finalize = SidecarComputeFinalizeAcknowledge
	}
	return answer, nil
}

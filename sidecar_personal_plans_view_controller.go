//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_personal_plans_view_controller.go -- the person's own ChatGPT and Grok
// plans (DESIGN-UI A6; COMPUTE §30.4 to §30.10): what is connected on this
// device, whether its limit is reached, what may use it, and the steps of
// connecting and disconnecting one.
//
// A sign-in stays on the device it was made on, so the page is of this device
// alone: a second phone or computer connects by itself.
//
// One step is open at a time. Each shows a text or a question whole, and
// Proceed names the revision of what was shown: when anything of it has moved,
// nothing is sent and the step shows what it is now. A sign-in ends with Cancel
// and with Close, and not with Stop, since the company's page covers the app.
//
// No login, callback or code is held here, but for the address and the code
// that the company made to be shown.

import (
	"context"
	"errors"
	"time"
)

type SidecarPersonalPlansViewListener interface {
	// The snapshot changed. Called on a Go thread.
	PersonalPlansViewChanged()
}

// The plans, by the key of their row.
// Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarPersonalPlanChatGpt = "chatgpt"
	SidecarPersonalPlanGrok    = "grok"
)

// Where a plan stands (SidecarPersonalPlanRow.State).
const (
	SidecarPersonalPlanNotConnected = "not_connected"
	SidecarPersonalPlanActive       = "active"
	// its limit is reached, until ResetMillis where the company said when
	SidecarPersonalPlanLimited = "limited"
	// the company takes the login no more: Connect signs in again
	SidecarPersonalPlanRejected = "rejected"
	// the account has no plan that the company lets other apps use
	SidecarPersonalPlanNotEligible = "not_eligible"
	// the company lets URnetwork use no plan now, whoever's it is
	SidecarPersonalPlanRefused = "refused"
	// the network's rules turned the plan off
	SidecarPersonalPlanOff = "off"
)

// What can be done to a plan (SidecarPersonalPlanStep.Act).
const (
	SidecarPersonalPlanConnect = "connect"
	// signs in with another account in place of the one there is
	SidecarPersonalPlanAnother    = "another"
	SidecarPersonalPlanDisconnect = "disconnect"
	// lets another app of this computer use the plan
	SidecarPersonalPlanAllow = "allow"
	// waits for a limit to pass, or asks
	SidecarPersonalPlanWait = "wait"
	// lets work that starts without the person use the plan
	SidecarPersonalPlanBackground = "background"
	// asks the company again before Sidecar would by itself
	SidecarPersonalPlanTryAgain = "try_again"
)

// What the open step shows (SidecarPersonalPlanStep.Kind).
const (
	// a question before the act, which Proceed answers
	SidecarPersonalPlanStepConfirm = "confirm"
	// a warning, in Text, whole
	SidecarPersonalPlanStepNotice = "notice"
	// the plan's disclosure, whole
	SidecarPersonalPlanStepDisclosure = "disclosure"
	// the act is on its way
	SidecarPersonalPlanStepSending = "sending"
	// the company's page is open in the system's sign-in browser
	SidecarPersonalPlanStepBrowser = "browser"
	// Code is to be typed at Address, before ExpireMillis
	SidecarPersonalPlanStepCode = "code"
	// the person signed in to another account: NewAccount in place of Account
	SidecarPersonalPlanStepAccount = "account"
	// it worked: "You're using your ChatGPT plan", once, until Proceed
	SidecarPersonalPlanStepConnected = "connected"
)

// Why the last act was not done (SidecarPersonalPlansSnapshot.ErrorId), or why a
// plan can't be connected here (SidecarPersonalPlanRow.ConnectError).
const (
	// this app has no return address for the company's page
	SidecarPersonalPlanErrorNoReturn = "no_return_address"
	// a web page can't sign in to it: connect it in an app or with ur
	SidecarPersonalPlanErrorOtherDevice = "other_device"
	// the company doesn't take URnetwork's sign-ins now
	SidecarPersonalPlanErrorCompanyRefused = "company_refused"
	// the account has no plan that the company lets other apps use
	SidecarPersonalPlanErrorNotEligible = "not_eligible"
	// the person signed in, and left out that URnetwork may use the plan
	SidecarPersonalPlanErrorNoPermission = "no_permission"
	// no other account takes over while a limit is reached
	SidecarPersonalPlanErrorLimited = "limited"
	SidecarPersonalPlanErrorOffline = "offline"
	// what was shown is not so any more: nothing was sent
	SidecarPersonalPlanErrorChanged = "changed"
	SidecarPersonalPlanErrorExpired = "expired"
	// the person, or the company, said no there
	SidecarPersonalPlanErrorDenied = "denied"
	// the company's page was closed, or did not open
	SidecarPersonalPlanErrorClosed = "closed"
	// another sign-in was begun on this computer, which ended this one
	SidecarPersonalPlanErrorReplaced = "replaced"
	// this computer's ur is another member's
	SidecarPersonalPlanErrorOtherMember = "other_member"
	// the network's rules turned the plan off
	SidecarPersonalPlanErrorOff = "off"
	// the login is gone from this device, and the company could not be told: the
	// person removes URnetwork in their account's settings there. Beside the step
	// SidecarPersonalPlanStepConnected it is of the account before the new one
	SidecarPersonalPlanErrorNotEnded = "not_ended"
	SidecarPersonalPlanErrorRefused  = "refused"
	// and a SidecarVault* or SidecarStorage* value, while it can't be saved for that
	SidecarPersonalPlanErrorFailed = "failed"
)

// The tunables of the plans' page.
type sidecarPersonalPlansViewSettings struct {
	view *sidecarViewSettings
}

func defaultSidecarPersonalPlansViewSettings() *sidecarPersonalPlansViewSettings {
	return &sidecarPersonalPlansViewSettings{
		view: defaultSidecarViewSettings(),
	}
}

// Why a source did not do an act.
type sidecarPersonalPlanError struct {
	// a SidecarPersonalPlanError* value, "" when the person ended it
	id string
}

func (self *sidecarPersonalPlanError) Error() string {
	return "plans: " + self.id
}

// Where the page reads and writes. Its errors are sidecarReadError for a read
// and sidecarPersonalPlanError for an act.
type sidecarPersonalPlansSource interface {
	sidecarViewMember
	plans(ctx context.Context) (*sidecarPersonalPlans, error)
	// That the person saw the disclosure whole and went on.
	acknowledge(ctx context.Context, disclosure *sidecarPlanDisclosure) error
	// Signs in, ending with ctx. Each page the company needs goes to show: one
	// that the app opens in its sign-in browser, a code to type, or another
	// account to agree to, which show answers. another signs in as if the device
	// had known no account of the plan. SidecarPersonalPlanErrorNotEnded comes
	// with a new login that is kept, and is of the account it took the place of.
	signIn(ctx context.Context, plan string, another bool, show func(ctx context.Context, page *sidecarPersonalPlanPage) (agreed bool, err error)) error
	disconnect(ctx context.Context, plan string) error
	setLimitWait(ctx context.Context, plan string, wait bool) error
	setBackground(ctx context.Context, plan string, on bool) error
	tryAgain(ctx context.Context, plan string) error
	setAllowed(ctx context.Context, plan string, harness string, allowed bool) error
	listen(changed func()) Sub
}

type sidecarPersonalPlans struct {
	// ChatGPT and Grok, each whether connected or not
	logins []*sidecarPersonalPlan
}

type sidecarPersonalPlan struct {
	plan   string
	tierId string
	state  string
	// the account that is connected here, or else the last one that was
	account      string
	knownAccount string
	resetMillis  int64
	retryMillis  int64
	waitAtLimit  bool
	background   bool
	usageUrl     string
	disclosure   *sidecarPlanDisclosure
	// what Grok shows before anything else, "" for the others
	notice string
	// why it can't be connected on this device, "" when it can
	connectError string
	allowed      []*sidecarPlanAllowed
}

// The text of a plan's disclosure, as it is acknowledged.
type sidecarPlanDisclosure struct {
	id       string
	version  int64
	revision int64
	locale   string
	summary  string
	exposed  []string
	private  []string
	// the person acknowledged this version
	accepted bool
}

func (self *sidecarPlanDisclosure) digest() string {
	if self == nil {
		return ""
	}
	return sidecarDigestOf(self.id, self.version, self.revision, self.locale, self.summary, self.exposed, self.private)
}

// Whether another app of this computer may use a plan.
type sidecarPlanAllowed struct {
	harness string
	name    string
	allowed bool
	// what the person is warned of before it is allowed
	warning string
}

// What the company asks for during a sign-in. One of these.
type sidecarPersonalPlanPage struct {
	// a code to type at address
	code         string
	address      string
	expireMillis int64
	// the account that stands, and another that was signed in to
	account    string
	newAccount string
	// opens the page in the app's sign-in browser, and returns once it ended
	open func(ctx context.Context) error
	// in its place on a desktop: opens the page in the person's own browser, as often as they ask, while the
	// company's answer goes to `ur daemon`
	openAgain func() bool
}

// The step that is open. Compared by value.
type sidecarPersonalPlanStep struct {
	kind string
	act  string
	plan string
	// the app that is allowed
	harness string

	code         string
	address      string
	expireMillis int64
	account      string
	newAccount   string
	// a SidecarSignInPage* value
	signInPageId string

	// it shows something else than it did: say so
	changed bool
}

type sidecarPersonalPlansState struct {
	read sidecarRead
	// nil before the first answer
	plans *sidecarPersonalPlans

	// nil for none
	step *sidecarPersonalPlanStep

	errorAct  string
	errorPlan string
	errorId   string
}

func (self *sidecarPersonalPlansState) plan(plan string) *sidecarPersonalPlan {
	if self.plans == nil {
		return nil
	}
	for _, login := range self.plans.logins {
		if login.plan == plan {
			return login
		}
	}
	return nil
}

func (self *sidecarPersonalPlansState) clearError() {
	self.errorAct, self.errorPlan, self.errorId = "", "", ""
}

// Whether an act fits where the plan stands. One the network turned off can only
// be disconnected.
func (self *sidecarPersonalPlan) takes(act string) bool {
	switch act {
	case SidecarPersonalPlanConnect:
		return self.connectError == "" && (self.state == SidecarPersonalPlanNotConnected || self.state == SidecarPersonalPlanRejected)
	case SidecarPersonalPlanAnother:
		// not at a limit: a plan's end is no reason to go on with another account
		return self.connectError == "" && (self.connected() && self.state != SidecarPersonalPlanLimited ||
			self.state == SidecarPersonalPlanNotConnected && self.knownAccount != "")
	case SidecarPersonalPlanDisconnect:
		return self.connected() || self.state == SidecarPersonalPlanOff && self.account != ""
	case SidecarPersonalPlanTryAgain:
		return self.state == SidecarPersonalPlanLimited || self.state == SidecarPersonalPlanNotEligible || self.state == SidecarPersonalPlanRefused
	case SidecarPersonalPlanWait, SidecarPersonalPlanBackground:
		return self.connected()
	}
	return false
}

// Whether this device holds a login of the plan, and the network lets it be used.
func (self *sidecarPersonalPlan) connected() bool {
	switch self.state {
	case SidecarPersonalPlanActive, SidecarPersonalPlanLimited, SidecarPersonalPlanRejected, SidecarPersonalPlanNotEligible, SidecarPersonalPlanRefused:
		return true
	}
	return false
}

// The switch of an app on this computer, nil when it is not one that can be
// turned.
func (self *sidecarPersonalPlan) allowedHere(harness string) *sidecarPlanAllowed {
	if self.state != SidecarPersonalPlanActive && self.state != SidecarPersonalPlanLimited {
		return nil
	}
	for _, allowed := range self.allowed {
		if allowed.harness == harness {
			return allowed
		}
	}
	return nil
}

// Names all that a step shows, "" for one that only waits.
func (self *sidecarPersonalPlansState) stepRevision() string {
	step := self.step
	if step == nil {
		return ""
	}
	switch step.kind {
	case SidecarPersonalPlanStepSending, SidecarPersonalPlanStepBrowser, SidecarPersonalPlanStepCode:
		return ""
	}
	shown := []any{step.kind, step.act, step.plan, step.harness, step.account, step.newAccount, step.address}
	if plan := self.plan(step.plan); plan != nil {
		shown = append(shown, plan.state, plan.account)
		switch step.kind {
		case SidecarPersonalPlanStepNotice:
			shown = append(shown, plan.notice)
		case SidecarPersonalPlanStepDisclosure:
			shown = append(shown, plan.disclosure.digest())
		}
		if allowed := plan.allowedHere(step.harness); allowed != nil {
			shown = append(shown, allowed.warning, allowed.allowed)
		}
	}
	return sidecarDigestOf(shown...)
}

// The plans' page. It is safe for concurrent use.
type SidecarPersonalPlansViewController struct {
	*sidecarView[sidecarPersonalPlansState]

	settings *sidecarPersonalPlansViewSettings
	source   sidecarPersonalPlansSource

	reader sidecarReader[sidecarPersonalPlansState, *sidecarPersonalPlans]
	// one act at a time: a sign-in that was cancelled ends before the next
	acts sidecarViewSends

	// the sign-in that runs: its answers count while it is this one
	attempt int64
	cancel  context.CancelFunc
	// where the person's answer about another account goes, nil when none is asked
	agree chan bool
	// opens the company's page again, nil while the sign-in has none that can be
	openAgain func() bool
}

// Opens the page of the person's own plans.
func (self *Sidecar) OpenPersonalPlansViewController(api *Api) *SidecarPersonalPlansViewController {
	return newSidecarPersonalPlansViewController(self.ctx, newSidecarPersonalPlansSource(self, api), defaultSidecarPersonalPlansViewSettings())
}

func newSidecarPersonalPlansViewController(ctx context.Context, source sidecarPersonalPlansSource, settings *sidecarPersonalPlansViewSettings) *SidecarPersonalPlansViewController {
	self := &SidecarPersonalPlansViewController{settings: settings, source: source}
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarPersonalPlansState{}, sidecarViewHooks[sidecarPersonalPlansState]{
		member: source,
		left: func(state *sidecarPersonalPlansState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
		},
		start: self.start,
	})
	self.reader = sidecarReader[sidecarPersonalPlansState, *sidecarPersonalPlans]{
		view:   self.sidecarView,
		readOf: func(state *sidecarPersonalPlansState) *sidecarRead { return &state.read },
		read:   source.plans,
		set: func(state *sidecarPersonalPlansState, plans *sidecarPersonalPlans) bool {
			state.reviewAfter(func() {
				state.plans = plans
			})
			// the plans always show, connected or not
			return false
		},
	}
	return self
}

// Sets something newly read, and what it means for the step that is open: it
// closes when the login it is about is another, and says that it changed when
// its text is.
func (self *sidecarPersonalPlansState) reviewAfter(set func()) {
	step := self.step
	if step == nil {
		set()
		return
	}
	var login sidecarPersonalPlan
	if plan := self.plan(step.plan); plan != nil {
		login = *plan
	}
	before := self.stepRevision()
	set()
	switch step.kind {
	case SidecarPersonalPlanStepSending, SidecarPersonalPlanStepBrowser, SidecarPersonalPlanStepCode, SidecarPersonalPlanStepAccount,
		SidecarPersonalPlanStepConnected:
		return
	}
	now := self.plan(step.plan)
	if now == nil || now.state != login.state || now.account != login.account || !now.takesStep(step) {
		self.step = nil
		return
	}
	if self.stepRevision() != before {
		next := *step
		next.changed = true
		self.step = &next
	}
}

func (self *sidecarPersonalPlan) takesStep(step *sidecarPersonalPlanStep) bool {
	if step.act == SidecarPersonalPlanAllow {
		allowed := self.allowedHere(step.harness)
		return allowed != nil && !allowed.allowed
	}
	return self.takes(step.act) && !(step.act == SidecarPersonalPlanBackground && self.background)
}

func (self *sidecarPersonalPlansState) failed(step *sidecarPersonalPlanStep, errorId string) {
	self.errorAct, self.errorPlan, self.errorId = step.act, step.plan, errorId
}

func (self *SidecarPersonalPlansViewController) AddListener(listener SidecarPersonalPlansViewListener) Sub {
	return self.listen(listener.PersonalPlansViewChanged)
}

func (self *SidecarPersonalPlansViewController) start() {
	self.keep(self.source.listen(func() {
		self.do(func() {
			self.readAll(false)
		})
	}))
	self.readAll(false)
}

func (self *SidecarPersonalPlansViewController) readAll(asked bool) {
	self.reader.ask(asked)
}

// Reads what is shown again, for the person's Retry or pull.
func (self *SidecarPersonalPlansViewController) Refresh() {
	self.do(func() {
		self.readAll(true)
	})
}

// Takes back what the last act said.
func (self *SidecarPersonalPlansViewController) ClearError() {
	self.do(func() {
		self.change(func(state *sidecarPersonalPlansState) {
			state.clearError()
		})
	})
}

func (self *SidecarPersonalPlansViewController) setStep(step *sidecarPersonalPlanStep) {
	self.change(func(state *sidecarPersonalPlansState) {
		state.step = step
		state.clearError()
	})
}

// -- the plans (A6)

// Begins to connect a plan on this device, or to sign in again: its notice, if it
// has one, then its disclosure.
func (self *SidecarPersonalPlansViewController) Connect(plan string) {
	self.do(func() {
		self.begin(plan, SidecarPersonalPlanConnect)
	})
}

// Begins to connect a plan with another account. The one that is connected stays
// until the person has seen both names and gone on.
func (self *SidecarPersonalPlansViewController) ConnectAnother(plan string) {
	self.do(func() {
		self.begin(plan, SidecarPersonalPlanAnother)
	})
}

// Asks before a plan's login on this device is ended.
func (self *SidecarPersonalPlansViewController) Disconnect(plan string) {
	self.do(func() {
		self.begin(plan, SidecarPersonalPlanDisconnect)
	})
}

func (self *SidecarPersonalPlansViewController) begin(plan string, act string) {
	state := self.current()
	login := state.plan(plan)
	if state.step != nil || login == nil || !login.takes(act) {
		return
	}
	if act == SidecarPersonalPlanConnect || act == SidecarPersonalPlanAnother {
		self.setStep(login.firstStep(act))
	} else {
		self.setStep(&sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepConfirm, act: act, plan: plan})
	}
}

// What is shown first of a sign-in.
func (self *sidecarPersonalPlan) firstStep(act string) *sidecarPersonalPlanStep {
	step := &sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepDisclosure, act: act, plan: self.plan}
	if self.notice != "" {
		step.kind = SidecarPersonalPlanStepNotice
	}
	return step
}

// Waits for a plan's limit to pass by itself, without asking the person.
func (self *SidecarPersonalPlansViewController) SetLimitWait(plan string, wait bool) {
	self.do(func() {
		login := self.current().plan(plan)
		if login == nil || !login.takes(SidecarPersonalPlanWait) || login.waitAtLimit == wait || self.current().step != nil {
			return
		}
		self.send(&sidecarPersonalPlanStep{act: SidecarPersonalPlanWait, plan: plan}, func(ctx context.Context) error {
			return self.source.setLimitWait(ctx, plan, wait)
		})
	})
}

// Lets schedules, incoming mail and other work that starts without the person use
// their plan, once they agreed (a step), or no more, at once.
func (self *SidecarPersonalPlansViewController) SetBackground(plan string, on bool) {
	self.do(func() {
		state := self.current()
		login := state.plan(plan)
		if state.step != nil || login == nil || !login.takes(SidecarPersonalPlanBackground) || login.background == on {
			return
		}
		step := &sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepConfirm, act: SidecarPersonalPlanBackground, plan: plan}
		if on {
			self.setStep(step)
			return
		}
		self.send(step, func(ctx context.Context) error {
			return self.source.setBackground(ctx, plan, false)
		})
	})
}

// Asks the company again at once, for a person who knows that their limit is over
// or that their account changed.
func (self *SidecarPersonalPlansViewController) TryAgain(plan string) {
	self.do(func() {
		login := self.current().plan(plan)
		if login == nil || !login.takes(SidecarPersonalPlanTryAgain) || self.current().step != nil {
			return
		}
		self.send(&sidecarPersonalPlanStep{act: SidecarPersonalPlanTryAgain, plan: plan}, func(ctx context.Context) error {
			return self.source.tryAgain(ctx, plan)
		})
	})
}

// Lets an app of this computer use a plan, once the person has read the warning
// (a step), or no more, at once.
func (self *SidecarPersonalPlansViewController) SetAllowed(plan string, harness string, allowed bool) {
	self.do(func() {
		state := self.current()
		login := state.plan(plan)
		if state.step != nil || login == nil {
			return
		}
		here := login.allowedHere(harness)
		if here == nil || here.allowed == allowed {
			return
		}
		step := &sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepNotice, act: SidecarPersonalPlanAllow, plan: plan, harness: harness}
		if allowed {
			self.setStep(step)
			return
		}
		self.send(step, func(ctx context.Context) error {
			return self.source.setAllowed(ctx, plan, harness, false)
		})
	})
}

// -- the steps

// Goes on from the open step, by its Revision: past a notice or a disclosure, or
// with the act a question was about.
func (self *SidecarPersonalPlansViewController) Proceed(revision string) {
	self.do(func() {
		state := self.current()
		step := state.step
		if step == nil {
			return
		}
		now := state.stepRevision()
		if now == "" {
			return
		}
		if step.kind == SidecarPersonalPlanStepConnected {
			self.leaveConnected()
			return
		}
		if revision != now {
			self.change(func(state *sidecarPersonalPlansState) {
				next := *step
				next.changed = true
				state.step = &next
			})
			return
		}
		if step.kind == SidecarPersonalPlanStepAccount {
			if self.agree != nil {
				self.agree <- true
				self.agree = nil
				next := *step
				next.kind = SidecarPersonalPlanStepSending
				self.setStep(&next)
			}
			return
		}
		login := *state.plan(step.plan)
		switch {
		case step.act == SidecarPersonalPlanAllow:
			self.send(step, func(ctx context.Context) error {
				if err := self.checkLogin(ctx, &login); err != nil {
					return err
				}
				return self.source.setAllowed(ctx, step.plan, step.harness, true)
			})
		case step.act == SidecarPersonalPlanDisconnect:
			self.send(step, func(ctx context.Context) error {
				if err := self.checkLogin(ctx, &login); err != nil {
					return err
				}
				return self.source.disconnect(ctx, step.plan)
			})
		case step.act == SidecarPersonalPlanBackground:
			self.send(step, func(ctx context.Context) error {
				if err := self.checkLogin(ctx, &login); err != nil {
					return err
				}
				return self.source.setBackground(ctx, step.plan, true)
			})
		case step.kind == SidecarPersonalPlanStepNotice:
			self.setStep(&sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepDisclosure, act: step.act, plan: step.plan})
		default:
			self.signIn(step, &login)
		}
	})
}

// Leaves the open step. A sign-in that waits ends. An act that was sent runs to
// its answer.
func (self *SidecarPersonalPlansViewController) Cancel() {
	self.do(self.leaveStep)
}

func (self *SidecarPersonalPlansViewController) leaveStep() {
	step := self.current().step
	if step == nil {
		return
	}
	if self.cancel == nil && step.kind == SidecarPersonalPlanStepSending {
		return
	}
	self.endSignIn()
	if step.kind == SidecarPersonalPlanStepConnected {
		self.leaveConnected()
		return
	}
	self.setStep(nil)
}

// Closes the step that says it worked. What was told beside it stays until the
// next act: the account before the new one may still be to end at the company.
func (self *SidecarPersonalPlansViewController) leaveConnected() {
	self.change(func(state *sidecarPersonalPlansState) {
		state.step = nil
	})
}

func (self *SidecarPersonalPlansViewController) endSignIn() {
	if self.cancel != nil {
		self.cancel()
	}
	self.attempt += 1
	self.cancel, self.agree, self.openAgain = nil, nil, nil
}

// Sends an act, shown as on its way, then reads what it made.
func (self *SidecarPersonalPlansViewController) send(step *sidecarPersonalPlanStep, act func(ctx context.Context) error) {
	sending := *step
	sending.kind, sending.changed = SidecarPersonalPlanStepSending, false
	self.setStep(&sending)
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, act(ctx)
	}, func(_ bool, err error) {
		self.sent(&sending, err)
	})
}

func (self *SidecarPersonalPlansViewController) sent(step *sidecarPersonalPlanStep, err error) {
	self.change(func(state *sidecarPersonalPlansState) {
		state.step = nil
		if errorId := sidecarPersonalPlanErrorOf(err); errorId != "" {
			state.failed(step, errorId)
		}
	})
	self.readAll(false)
}

// What an error of an act tells, "" for none.
func sidecarPersonalPlanErrorOf(err error) string {
	var planError *sidecarPersonalPlanError
	switch {
	case err == nil, errors.Is(err, errSidecarViewLeft), errors.Is(err, context.Canceled):
		return ""
	case errors.As(err, &planError):
		return planError.id
	case sidecarVaultWaiting(err) != "":
		return sidecarVaultWaiting(err)
	case sidecarIsOffline(err):
		return SidecarPersonalPlanErrorOffline
	}
	return SidecarPersonalPlanErrorFailed
}

// Whether a login is still the one that was shown: ur or another window may have
// replaced it, and an act would end that one.
func (self *SidecarPersonalPlansViewController) checkLogin(ctx context.Context, shown *sidecarPersonalPlan) error {
	plans, err := self.source.plans(ctx)
	if err != nil {
		return err
	}
	now := (&sidecarPersonalPlansState{plans: plans}).plan(shown.plan)
	if now == nil || now.state != shown.state || now.account != shown.account || now.notice != shown.notice ||
		now.disclosure.digest() != shown.disclosure.digest() {
		return &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorChanged}
	}
	return nil
}

// Signs in, past the notice and the disclosure that were shown.
func (self *SidecarPersonalPlansViewController) signIn(step *sidecarPersonalPlanStep, login *sidecarPersonalPlan) {
	sending := *step
	sending.kind, sending.changed = SidecarPersonalPlanStepSending, false
	self.setStep(&sending)
	self.endSignIn()
	attempt := self.attempt
	// it ends at Cancel and at Close, and not while the app is behind the
	// company's page
	signInCtx, cancel := context.WithCancel(self.ctx)
	self.cancel = cancel
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		defer cancel()
		if err := self.checkLogin(signInCtx, login); err != nil {
			return false, err
		}
		if err := self.source.acknowledge(signInCtx, login.disclosure); err != nil {
			return false, err
		}
		// the text, the notice or the account may have moved meanwhile
		if err := self.checkLogin(signInCtx, login); err != nil {
			return false, err
		}
		return true, self.source.signIn(signInCtx, step.plan, step.act == SidecarPersonalPlanAnother, func(ctx context.Context, page *sidecarPersonalPlanPage) (bool, error) {
			return self.showPage(ctx, attempt, &sending, page)
		})
	}, func(_ bool, err error) {
		if attempt != self.attempt {
			// the person left it
			self.readAll(false)
			return
		}
		self.cancel, self.agree, self.openAgain = nil, nil, nil
		self.sent(&sending, err)
		if err == nil && (login.state == SidecarPersonalPlanNotConnected || step.act == SidecarPersonalPlanAnother) ||
			sidecarPersonalPlanErrorOf(err) == SidecarPersonalPlanErrorNotEnded {
			// beside what is told of the account before the new one
			self.change(func(state *sidecarPersonalPlansState) {
				state.step = &sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepConnected, act: step.act, plan: step.plan}
			})
		}
	})
}

// Shows a page of the sign-in that runs, off the view's goroutine.
func (self *SidecarPersonalPlansViewController) showPage(ctx context.Context, attempt int64, sending *sidecarPersonalPlanStep, page *sidecarPersonalPlanPage) (bool, error) {
	next := *sending
	agree := make(chan bool, 1)
	switch {
	case page.newAccount != "":
		next.kind, next.account, next.newAccount = SidecarPersonalPlanStepAccount, page.account, page.newAccount
	case page.code != "":
		next.kind, next.code, next.address, next.expireMillis = SidecarPersonalPlanStepCode, page.code, page.address, page.expireMillis
	default:
		next.kind = SidecarPersonalPlanStepBrowser
		if page.openAgain != nil {
			next.signInPageId = sidecarSignInPageOf(page.openAgain())
		}
	}
	self.do(func() {
		if attempt != self.attempt {
			return
		}
		if next.kind == SidecarPersonalPlanStepAccount {
			self.agree = agree
		}
		self.openAgain = page.openAgain
		self.setStep(&next)
	})
	switch next.kind {
	case SidecarPersonalPlanStepAccount:
		select {
		case agreed := <-agree:
			return agreed, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	case SidecarPersonalPlanStepBrowser:
		if page.openAgain != nil {
			return true, nil
		}
		return true, page.open(ctx)
	}
	return true, nil
}

// Opens the company's page once more, for a person who closed it or whose browser
// never showed it: the same sign-in's, never another.
func (self *SidecarPersonalPlansViewController) OpenPageAgain() {
	self.do(func() {
		open, attempt := self.openAgain, self.attempt
		if open == nil {
			return
		}
		go func() {
			signInPageId := sidecarSignInPageOf(open())
			self.do(func() {
				step := self.current().step
				if attempt != self.attempt || step == nil || step.kind != SidecarPersonalPlanStepBrowser {
					return
				}
				next := *step
				next.signInPageId = signInPageId
				self.setStep(&next)
			})
		}()
	})
}

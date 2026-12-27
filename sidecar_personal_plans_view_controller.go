//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_personal_plans_view_controller.go -- the person's own ChatGPT, Grok
// and Google AI plans (DESIGN-UI A6 and T61; COMPUTE §30.4 to §30.10, §46.6 to
// §46.12): what is connected, how far its limit is, which other apps may use it,
// and the steps of connecting, replacing and disconnecting one.
//
// One step is open at a time. Each shows a text or a question whole, and
// Proceed names the revision of what was shown: when anything of it has moved,
// nothing is sent and the step shows what it is now. A sign-in ends with Cancel
// and with Close, and not with Stop, since the company's page covers the app.
//
// No login, callback or code is held here, but for the address and the code
// that the company made to be shown. The code that Google shows passes through
// SendCode once.

import (
	"context"
	"errors"
	"slices"
	"strings"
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
	// its logins are the machines' that Antigravity runs on
	SidecarPersonalPlanGoogle = "google"
)

// Where a plan stands (SidecarPersonalPlanRow.State).
const (
	SidecarPersonalPlanNotConnected = "not_connected"
	SidecarPersonalPlanActive       = "active"
	// its limit is reached, until ResetMillis
	SidecarPersonalPlanLimited = "limited"
	// the company takes the login no more: Replace signs in again
	SidecarPersonalPlanRejected = "rejected"
	// the network's rules turned the plan off
	SidecarPersonalPlanOff = "off"
	// another of the person's devices holds the login, and none has given this
	// one a copy yet
	SidecarPersonalPlanWaiting = "waiting"
)

// Where a machine's Antigravity stands (SidecarPlanMachineRow.State).
const (
	SidecarPlanMachineNotFound  = "not_found"
	SidecarPlanMachineTooOld    = "too_old"
	SidecarPlanMachineSignedOut = "signed_out"
	// signed out by a restart of the enclave
	SidecarPlanMachineRestarted   = "restarted"
	SidecarPlanMachineSignedIn    = "signed_in"
	SidecarPlanMachineStopped     = "stopped"
	SidecarPlanMachineUnavailable = "unavailable"
)

// What can be done, to a plan or to a machine (SidecarPersonalPlanStep.Act).
const (
	SidecarPersonalPlanConnect    = "connect"
	SidecarPersonalPlanReplace    = "replace"
	SidecarPersonalPlanDisconnect = "disconnect"
	// lets another app of this computer use the plan
	SidecarPersonalPlanAllow = "allow"
	// waits for a limit to pass, or asks
	SidecarPersonalPlanWait = "wait"

	SidecarPlanMachineSignIn     = "sign_in"
	SidecarPlanMachineSetup      = "set_up"
	SidecarPlanMachineDisconnect = "disconnect_machine"
	SidecarPlanMachineSandboxOn  = "sandbox_on"
	SidecarPlanMachineSandboxOff = "sandbox_off"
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
	// Address is to be opened and signed in at, and the code it shows sent with
	// SendCode
	SidecarPersonalPlanStepRelay = "relay"
)

// Why the last act was not done (SidecarPersonalPlansSnapshot.ErrorId), or why a
// plan can't be connected here (SidecarPersonalPlanRow.ConnectError).
const (
	// this build signs in to no plan yet
	SidecarPersonalPlanErrorNotReleased = "not_released"
	// this app has no return address for the company's page
	SidecarPersonalPlanErrorNoReturn = "no_return_address"
	SidecarPersonalPlanErrorOffline  = "offline"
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
	// the login still stands at the company: Disconnect again
	SidecarPersonalPlanErrorNotEnded = "not_ended"
	// only a device that holds the login can end it
	SidecarPersonalPlanErrorNoCopy = "no_copy"
	// no code of the form Google shows
	SidecarPersonalPlanErrorCode   = "code_invalid"
	SidecarPersonalPlanErrorTooOld = "too_old"
	// the enclave restarted, or is stopped
	SidecarPersonalPlanErrorRestarted = "restarted"
	SidecarPersonalPlanErrorStopped   = "stopped"
	SidecarPersonalPlanErrorRefused   = "refused"
	// and a SidecarVault* or SidecarStorage* value, while it can't be saved for that
	SidecarPersonalPlanErrorFailed = "failed"
)

// The tunables of the plans' page.
type sidecarPersonalPlansViewSettings struct {
	view *sidecarViewSettings
	// Machines shown before MoreMachines is asked for: more than the 100 that
	// are shown whole, in groups.
	MachinePageCount int
	// The longest code Google shows.
	CodeMaxByteCount int
}

func defaultSidecarPersonalPlansViewSettings() *sidecarPersonalPlansViewSettings {
	return &sidecarPersonalPlansViewSettings{
		view:             defaultSidecarViewSettings(),
		MachinePageCount: 100,
		CodeMaxByteCount: 1024,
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
	machines(ctx context.Context) ([]*sidecarPlanMachine, error)
	// That the person saw the disclosure whole and went on.
	acknowledge(ctx context.Context, disclosure *sidecarPlanDisclosure) error
	// Signs in, ending with ctx. Each page the company needs goes to show: one
	// that the app opens in its sign-in browser, a code to type, or another
	// account to agree to, which show answers.
	signIn(ctx context.Context, plan string, replace bool, show func(ctx context.Context, page *sidecarPersonalPlanPage) (agreed bool, err error)) error
	disconnect(ctx context.Context, plan string) error
	setLimitWait(ctx context.Context, plan string, wait bool) error
	setAllowed(ctx context.Context, plan string, harness string, allowed bool) error
	// Does act on a machine, whose sign-in address is answered when it needs a
	// code. The code is sent with SidecarPlanMachineSignIn.
	machineAct(ctx context.Context, act string, machineId string, code string) (address string, err error)
	listen(changed func()) Sub
}

type sidecarPersonalPlans struct {
	// ChatGPT and Grok, each whether connected or not
	logins []*sidecarPersonalPlan
	google *sidecarPersonalPlan
	// what the connected machines offer, by machine
	offers []*sidecarPlanOffer
}

type sidecarPersonalPlan struct {
	plan        string
	tierId      string
	state       string
	account     string
	resetMillis int64
	waitAtLimit bool
	disclosure  *sidecarPlanDisclosure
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

// Whether an app of a computer may use a plan.
type sidecarPlanAllowed struct {
	deviceId   string
	deviceName string
	// this computer, whose switches are here
	here    bool
	harness string
	name    string
	allowed bool
	// what the person is warned of before it is allowed here
	warning string
}

type sidecarPlanMachine struct {
	machineId string
	name      string
	local     bool
	enclave   bool
	// of an enclave: another one after each start
	incarnation string
	state       string
	version     string
	account     string
	plan        string
	canSetUp    bool
	sandbox     bool
}

func (self *sidecarPlanMachine) digest() string {
	return sidecarDigestOf(*self)
}

type sidecarPlanOffer struct {
	machineId   string
	machineName string
	enclave     bool
	incarnation string
	version     string
	account     string
	plan        string
	models      []string
	limits      []sidecarPlanLimit
	credits     bool
	workspace   bool
	sandbox     bool
	// when the machine said it
	updatedMillis int64
}

// Whether an offer is of the login that a machine has now: a name is no proof.
func (self *sidecarPlanOffer) of(machine *sidecarPlanMachine) bool {
	return machine.state == SidecarPlanMachineSignedIn && self.machineId == machine.machineId && self.machineName == machine.name &&
		self.enclave == machine.enclave && self.incarnation == machine.incarnation && self.version == machine.version &&
		self.account == machine.account && (machine.plan == "" || machine.plan == self.plan) && self.sandbox == machine.sandbox
}

type sidecarPlanLimit struct {
	group  string
	window string
	// the share left, in basis points
	leftBasisPoints int64
	resetMillis     int64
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
	// the machine, as it was when the step opened
	machineId string
	machine   string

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

	// the page of the machines (T61)
	machinesOpen  bool
	machinesRead  sidecarRead
	machines      []*sidecarPlanMachine
	machineQuery  string
	machinesShown int

	// nil for none
	step *sidecarPersonalPlanStep

	errorAct     string
	errorPlan    string
	errorMachine string
	errorId      string
}

func (self *sidecarPersonalPlansState) plan(plan string) *sidecarPersonalPlan {
	if self.plans == nil {
		return nil
	}
	if plan == SidecarPersonalPlanGoogle {
		return self.plans.google
	}
	for _, login := range self.plans.logins {
		if login.plan == plan {
			return login
		}
	}
	return nil
}

func (self *sidecarPersonalPlansState) machine(machineId string) *sidecarPlanMachine {
	for _, machine := range self.machines {
		if machine.machineId == machineId {
			return machine
		}
	}
	return nil
}

func (self *sidecarPersonalPlansState) clearError() {
	self.errorAct, self.errorPlan, self.errorMachine, self.errorId = "", "", "", ""
}

// Whether an act fits where the plan stands. One the network turned off can only
// be disconnected.
func (self *sidecarPersonalPlan) takes(act string) bool {
	switch act {
	case SidecarPersonalPlanConnect:
		return self.connectError == "" && (self.state == SidecarPersonalPlanNotConnected || self.state == SidecarPersonalPlanWaiting ||
			self.plan == SidecarPersonalPlanGoogle && self.state != SidecarPersonalPlanOff)
	case SidecarPersonalPlanReplace:
		return self.connectError == "" && self.replaceable()
	case SidecarPersonalPlanDisconnect:
		return self.replaceable() || self.plan != SidecarPersonalPlanGoogle && self.state == SidecarPersonalPlanOff && self.account != ""
	}
	return false
}

func (self *sidecarPersonalPlan) replaceable() bool {
	if self.plan == SidecarPersonalPlanGoogle {
		// each of its machines is disconnected by itself
		return false
	}
	return self.state == SidecarPersonalPlanActive || self.state == SidecarPersonalPlanLimited || self.state == SidecarPersonalPlanRejected
}

// The switch of an app on this computer, nil when it is not one that can be
// turned.
func (self *sidecarPersonalPlan) allowedHere(harness string) *sidecarPlanAllowed {
	if self.state != SidecarPersonalPlanActive && self.state != SidecarPersonalPlanLimited {
		return nil
	}
	for _, allowed := range self.allowed {
		if allowed.here && allowed.harness == harness {
			return allowed
		}
	}
	return nil
}

func (self *sidecarPlanMachine) takes(act string) bool {
	switch act {
	case SidecarPlanMachineSignIn:
		return self.state == SidecarPlanMachineSignedOut || self.state == SidecarPlanMachineRestarted
	case SidecarPlanMachineSetup:
		return self.enclave && self.canSetUp && (self.state == SidecarPlanMachineNotFound || self.state == SidecarPlanMachineTooOld)
	case SidecarPlanMachineDisconnect:
		return self.state == SidecarPlanMachineSignedIn
	case SidecarPlanMachineSandboxOn:
		return self.state == SidecarPlanMachineSignedIn && !self.sandbox
	case SidecarPlanMachineSandboxOff:
		return self.state == SidecarPlanMachineSignedIn && self.sandbox
	}
	return false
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
	if machine := self.machine(step.machineId); machine != nil {
		shown = append(shown, machine.digest())
	}
	return sidecarDigestOf(shown...)
}

// The plans' page. It is safe for concurrent use.
type SidecarPersonalPlansViewController struct {
	*sidecarView[sidecarPersonalPlansState]

	settings *sidecarPersonalPlansViewSettings
	source   sidecarPersonalPlansSource

	reader        sidecarReader[sidecarPersonalPlansState, *sidecarPersonalPlans]
	machineReader sidecarReader[sidecarPersonalPlansState, []*sidecarPlanMachine]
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
	self.sidecarView = newSidecarView(ctx, settings.view, sidecarPersonalPlansState{machinesShown: settings.MachinePageCount}, sidecarViewHooks[sidecarPersonalPlansState]{
		member: source,
		left: func(state *sidecarPersonalPlansState) {
			state.read.fail(&sidecarReadError{state: SidecarReadNotAllowed}, time.Time{})
			state.machinesRead = state.read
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
			// the three plans always show, connected or not
			return false
		},
	}
	self.machineReader = sidecarReader[sidecarPersonalPlansState, []*sidecarPlanMachine]{
		view:   self.sidecarView,
		readOf: func(state *sidecarPersonalPlansState) *sidecarRead { return &state.machinesRead },
		read:   source.machines,
		set: func(state *sidecarPersonalPlansState, machines []*sidecarPlanMachine) bool {
			machines = slices.Clone(machines)
			slices.SortStableFunc(machines, compareSidecarPlanMachines)
			state.reviewAfter(func() {
				state.machines = machines
			})
			// its disclosure first, once there are machines to go on to
			if google := state.plan(SidecarPersonalPlanGoogle); state.step == nil && google != nil && !google.disclosure.accepted {
				state.step = google.firstStep(SidecarPersonalPlanConnect)
			}
			return len(machines) == 0
		},
	}
	return self
}

// The machines that are signed in first, then those nearest to it.
var sidecarPlanMachineOrder = []string{
	SidecarPlanMachineSignedIn, SidecarPlanMachineRestarted, SidecarPlanMachineSignedOut, SidecarPlanMachineTooOld,
	SidecarPlanMachineNotFound, SidecarPlanMachineStopped, SidecarPlanMachineUnavailable,
}

func compareSidecarPlanMachines(a *sidecarPlanMachine, b *sidecarPlanMachine) int {
	order := slices.Index(sidecarPlanMachineOrder, a.state) - slices.Index(sidecarPlanMachineOrder, b.state)
	switch {
	case order != 0:
		return order
	case a.local != b.local:
		if a.local {
			return -1
		}
		return 1
	}
	return strings.Compare(a.name+a.machineId, b.name+b.machineId)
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
	machine := self.machine(step.machineId)
	before := self.stepRevision()
	set()
	switch step.kind {
	case SidecarPersonalPlanStepSending, SidecarPersonalPlanStepBrowser, SidecarPersonalPlanStepCode, SidecarPersonalPlanStepAccount:
		return
	case SidecarPersonalPlanStepRelay:
		now := self.machine(step.machineId)
		if now == nil || machine != nil && now.incarnation != machine.incarnation || !now.takes(SidecarPlanMachineSignIn) {
			self.step = nil
			if now == nil || now.state != SidecarPlanMachineSignedIn {
				self.failed(step, SidecarPersonalPlanErrorChanged)
			}
		}
		return
	}
	if step.machineId != "" {
		if now := self.machine(step.machineId); now == nil || !now.takes(step.act) || machine != nil && now.incarnation != machine.incarnation {
			self.step = nil
			return
		}
	} else {
		now := self.plan(step.plan)
		if now == nil || now.state != login.state && step.plan != SidecarPersonalPlanGoogle || now.account != login.account || !now.takesStep(step) {
			self.step = nil
			return
		}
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
	return self.takes(step.act)
}

func (self *sidecarPersonalPlansState) failed(step *sidecarPersonalPlanStep, errorId string) {
	self.errorAct, self.errorPlan, self.errorMachine, self.errorId = step.act, step.plan, step.machineId, errorId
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
	if self.current().machinesOpen {
		self.machineReader.ask(asked)
	}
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

// Begins to connect a plan: its notice, if it has one, then its disclosure.
// Google's opens the machines (T61).
func (self *SidecarPersonalPlansViewController) Connect(plan string) {
	self.do(func() {
		if plan == SidecarPersonalPlanGoogle {
			self.openMachines()
			return
		}
		self.begin(plan, SidecarPersonalPlanConnect)
	})
}

// Asks before a plan's login is ended everywhere and another is signed in to.
func (self *SidecarPersonalPlansViewController) Replace(plan string) {
	self.do(func() {
		self.begin(plan, SidecarPersonalPlanReplace)
	})
}

// Asks before a plan's login is ended everywhere.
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
	if act == SidecarPersonalPlanConnect {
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
		if login == nil || login.plan == SidecarPersonalPlanGoogle || login.account == "" || login.waitAtLimit == wait || self.current().step != nil {
			return
		}
		self.send(&sidecarPersonalPlanStep{act: SidecarPersonalPlanWait, plan: plan}, func(ctx context.Context) error {
			return self.source.setLimitWait(ctx, plan, wait)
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
		if now == "" || step.kind == SidecarPersonalPlanStepRelay {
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
		if step.machineId != "" {
			self.sendMachine(step.act, state.machine(step.machineId))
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
		case step.kind == SidecarPersonalPlanStepConfirm:
			self.setStep(login.firstStep(step.act))
		case step.kind == SidecarPersonalPlanStepNotice:
			self.setStep(&sidecarPersonalPlanStep{kind: SidecarPersonalPlanStepDisclosure, act: step.act, plan: step.plan})
		case step.plan == SidecarPersonalPlanGoogle:
			self.acceptGoogle(step, login.disclosure)
		default:
			self.signIn(step, &login)
		}
	})
}

// Shows the machines, once the person went on past what is said of them.
func (self *SidecarPersonalPlansViewController) acceptGoogle(step *sidecarPersonalPlanStep, disclosure *sidecarPlanDisclosure) {
	sending := *step
	sending.kind, sending.changed = SidecarPersonalPlanStepSending, false
	self.setStep(&sending)
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (bool, error) {
		return true, self.source.acknowledge(ctx, disclosure)
	}, func(_ bool, err error) {
		if err == nil {
			self.change(func(state *sidecarPersonalPlansState) {
				if google := state.plan(SidecarPersonalPlanGoogle); google != nil && google.disclosure.digest() == disclosure.digest() {
					accepted, next, plans := *google.disclosure, *google, *state.plans
					accepted.accepted = true
					next.disclosure, plans.google = &accepted, &next
					state.plans = &plans
				}
			})
		}
		self.sent(&sending, err)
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
	self.setStep(nil)
	if step.plan == SidecarPersonalPlanGoogle && step.kind == SidecarPersonalPlanStepDisclosure {
		// there is nothing to show without it
		self.closeMachines()
	}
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

// Whether a login is still the one that was shown: another device may have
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
		return true, self.source.signIn(signInCtx, step.plan, step.act == SidecarPersonalPlanReplace, func(ctx context.Context, page *sidecarPersonalPlanPage) (bool, error) {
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

// -- the machines of a Google AI plan (T61)

func (self *SidecarPersonalPlansViewController) openMachines() {
	state := self.current()
	google := state.plan(SidecarPersonalPlanGoogle)
	if state.step != nil || google == nil || !google.takes(SidecarPersonalPlanConnect) {
		return
	}
	self.change(func(state *sidecarPersonalPlansState) {
		state.machinesOpen = true
		state.machineQuery, state.machinesShown = "", self.settings.MachinePageCount
	})
	self.machineReader.ask(false)
}

// Closes the page of the machines, and what is open on it.
func (self *SidecarPersonalPlansViewController) CloseMachines() {
	self.do(self.closeMachines)
}

func (self *SidecarPersonalPlansViewController) closeMachines() {
	self.machineReader.asks.drop()
	self.change(func(state *sidecarPersonalPlansState) {
		state.machinesOpen, state.machinesRead, state.machines, state.machineQuery = false, sidecarRead{}, nil, ""
		if state.step != nil && state.step.plan == SidecarPersonalPlanGoogle && state.step.kind != SidecarPersonalPlanStepSending {
			state.step = nil
		}
	})
}

// Shows the machines whose name, account or version has every word of query, ""
// for all.
func (self *SidecarPersonalPlansViewController) SetMachineQuery(query string) {
	self.do(func() {
		self.change(func(state *sidecarPersonalPlansState) {
			state.machineQuery, state.machinesShown = query, self.settings.MachinePageCount
		})
	})
}

func (self *SidecarPersonalPlansViewController) LoadMoreMachines() {
	self.do(func() {
		self.change(func(state *sidecarPersonalPlansState) {
			state.machinesShown += self.settings.MachinePageCount
		})
	})
}

// Begins an act on a machine (SidecarPlanMachine* acts). A sign-in starts at
// once. The others ask first.
func (self *SidecarPersonalPlansViewController) AskMachine(machineKey string, act string) {
	self.do(func() {
		state := self.current()
		machine := state.machine(machineKey)
		google := state.plan(SidecarPersonalPlanGoogle)
		if state.step != nil || machine == nil || !machine.takes(act) || google == nil || !google.disclosure.accepted {
			return
		}
		if act == SidecarPlanMachineSignIn {
			self.sendMachine(act, machine)
			return
		}
		self.setStep(&sidecarPersonalPlanStep{
			kind: SidecarPersonalPlanStepConfirm, act: act, plan: SidecarPersonalPlanGoogle, machineId: machine.machineId, machine: machine.name,
		})
	})
}

func (self *SidecarPersonalPlansViewController) sendMachine(act string, machine *sidecarPlanMachine) {
	self.changeMachine(act, machine, "", func(now *sidecarPlanMachine) bool {
		return now.digest() == machine.digest()
	})
}

// Sends the code that Google shows after the sign-in of the relay step. It goes
// once: when it is refused, the person signs in again.
func (self *SidecarPersonalPlansViewController) SendCode(code string) {
	self.do(func() {
		state := self.current()
		step := state.step
		if step == nil || step.kind != SidecarPersonalPlanStepRelay {
			return
		}
		code := strings.TrimSpace(code)
		machine := state.machine(step.machineId)
		if machine == nil || !sidecarPlanCodeValid(code, self.settings.CodeMaxByteCount) {
			self.change(func(state *sidecarPersonalPlansState) {
				state.failed(step, SidecarPersonalPlanErrorCode)
			})
			return
		}
		self.changeMachine(SidecarPlanMachineSignIn, machine, code, func(now *sidecarPlanMachine) bool {
			return now.incarnation == machine.incarnation && now.takes(SidecarPlanMachineSignIn)
		})
	})
}

func sidecarPlanCodeValid(code string, maxByteCount int) bool {
	if code == "" || maxByteCount < len(code) {
		return false
	}
	for _, c := range []byte(code) {
		if c <= ' ' || '~' < c {
			return false
		}
	}
	return true
}

// Reads the machine again, checks that it is as it was shown, then acts on it.
func (self *SidecarPersonalPlansViewController) changeMachine(act string, machine *sidecarPlanMachine, code string, same func(now *sidecarPlanMachine) bool) {
	sending := &sidecarPersonalPlanStep{
		kind: SidecarPersonalPlanStepSending, act: act, plan: SidecarPersonalPlanGoogle, machineId: machine.machineId, machine: machine.name,
	}
	self.setStep(sending)
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (string, error) {
		machines, err := self.source.machines(ctx)
		if err != nil {
			return "", err
		}
		i := slices.IndexFunc(machines, func(now *sidecarPlanMachine) bool { return now.machineId == machine.machineId })
		if i < 0 || !same(machines[i]) {
			return "", &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorChanged}
		}
		return self.source.machineAct(ctx, act, machine.machineId, code)
	}, func(address string, err error) {
		if err != nil || address == "" || !self.current().machinesOpen {
			self.sent(sending, err)
			return
		}
		relay := *sending
		relay.kind, relay.act, relay.address = SidecarPersonalPlanStepRelay, SidecarPlanMachineSignIn, address
		self.setStep(&relay)
		if act != SidecarPlanMachineSignIn {
			// set up: a read that is out may be from before it
			self.machineReader.asks.drop()
			self.machineReader.ask(false)
		}
	})
}

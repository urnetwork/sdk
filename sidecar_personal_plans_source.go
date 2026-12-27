//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_personal_plans_source.go -- the page of the person's plans over
// Sidecar.Plans, in process or through the daemon (sidecar_plans.go,
// sidecar_plans_google.go), and the disclosures.

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"

	"github.com/urnetwork/sidecar"
)

// Bound to the network the Sidecar was enrolled in when the page opened.
type sidecarPersonalPlansCoreSource struct {
	*sidecarNetworkMember
	login *SidecarPlans
	// who is signed in to this app, zero while nobody is
	memberId sidecar.Id
}

func newSidecarPersonalPlansSource(owner *Sidecar, api *Api) sidecarPersonalPlansSource {
	member := newSidecarNetworkMember(owner, api)
	return &sidecarPersonalPlansCoreSource{sidecarNetworkMember: member, login: owner.Plans(), memberId: sidecarViewMemberId(member.signedIn)}
}

// The other apps that a plan can be allowed for, by the harness of their grant.
var sidecarPersonalPlanApps = []struct {
	harness string
	name    string
}{
	{harness: sidecar.HarnessModelsCodex, name: "Codex"},
	{harness: sidecar.HarnessModelsClaudeCode, name: "Claude Code"},
}

func (self *sidecarPersonalPlansCoreSource) plans(ctx context.Context) (*sidecarPersonalPlans, error) {
	word, err := self.login.list(ctx)
	if err != nil {
		return nil, sidecarPersonalPlansReadError(err)
	}
	views := []*sidecar.PlanView{}
	if err := json.Unmarshal([]byte(word), &views); err != nil {
		return nil, err
	}
	disclosures, err := self.owner.personalPlanDisclosures(ctx)
	if err != nil {
		return nil, sidecarPersonalPlansReadError(err)
	}
	if disclosures.Unavailable != "" || disclosures.PolicyVersion == 0 {
		// what a plan does is not known yet, so none can be connected
		return nil, &sidecarReadError{id: disclosures.Unavailable}
	}
	plans, err := sidecarPersonalPlansOf(views, disclosures, self.login.GrokNotice())
	if err != nil {
		return nil, err
	}
	for _, login := range plans.logins {
		if login.plan == SidecarPersonalPlanChatGpt && login.connectError == "" && !self.login.canReturn() {
			login.connectError = SidecarPersonalPlanErrorNoReturn
		}
	}
	if self.login.hasGateway() {
		self.addAppsHere(plans, views)
	}
	self.nameDevices(plans)
	tierIds := self.modelTierIds(ctx)
	for _, plan := range append(slices.Clone(plans.logins), plans.google) {
		plan.tierId = tierIds.of(sidecarModelTierFamilyPlan, plan.plan)
	}
	return plans, nil
}

// The switches of this computer, before those another one reports.
func (self *sidecarPersonalPlansCoreSource) addAppsHere(plans *sidecarPersonalPlans, views []*sidecar.PlanView) {
	for _, login := range plans.logins {
		i := slices.IndexFunc(views, func(view *sidecar.PlanView) bool { return view.Id == login.plan })
		if i < 0 {
			continue
		}
		here := []*sidecarPlanAllowed{}
		for _, app := range sidecarPersonalPlanApps {
			warning, err := sidecar.PlanGatewayWarning(login.plan, app.harness)
			if err != nil {
				continue
			}
			here = append(here, &sidecarPlanAllowed{
				here: true, harness: app.harness, name: app.name, warning: warning, allowed: slices.Contains(views[i].Harnesses, app.harness),
			})
		}
		login.allowed = append(here, login.allowed...)
	}
}

// Names the computers that report their switches, by the person's own list of
// their devices. One that is not in it stays without a name.
func (self *sidecarPersonalPlansCoreSource) nameDevices(plans *sidecarPersonalPlans) {
	var names map[string]string
	for _, login := range plans.logins {
		for _, allowed := range login.allowed {
			if allowed.here {
				continue
			}
			if names == nil {
				names = self.owner.personalPlanDeviceNames()
			}
			allowed.deviceName = names[allowed.deviceId]
		}
	}
}

// The plans of a whole answer. One that does not hold together is not shown:
// what it says of a login decides what is ended.
func sidecarPersonalPlansOf(views []*sidecar.PlanView, disclosures *sidecar.ComputeDisclosureList, grokNotice string) (*sidecarPersonalPlans, error) {
	plans := &sidecarPersonalPlans{google: &sidecarPersonalPlan{plan: SidecarPersonalPlanGoogle, state: SidecarPersonalPlanNotConnected}}
	byPlan := map[string]*sidecarPersonalPlan{}
	for _, plan := range []string{SidecarPersonalPlanChatGpt, SidecarPersonalPlanGrok} {
		login := &sidecarPersonalPlan{plan: plan, state: SidecarPersonalPlanNotConnected}
		byPlan[plan] = login
		plans.logins = append(plans.logins, login)
	}
	if grokNotice == "" || sidecarShownText(grokNotice) != grokNotice {
		return nil, errSidecarPersonalPlans
	}
	byPlan[SidecarPersonalPlanGrok].notice = grokNotice
	seen := map[string]bool{}
	for _, view := range views {
		if view == nil {
			return nil, errSidecarPersonalPlans
		}
		if view.Id == SidecarPersonalPlanGoogle {
			if offer := sidecarPlanOfferOf(view); offer != nil && !seen[offer.machineId] {
				seen[offer.machineId] = true
				plans.offers = append(plans.offers, offer)
				plans.google.state = SidecarPersonalPlanActive
			}
			continue
		}
		login := byPlan[view.Id]
		if login == nil || seen[view.Id] {
			return nil, errSidecarPersonalPlans
		}
		seen[view.Id] = true
		if err := login.setView(view); err != nil {
			return nil, err
		}
	}
	for _, login := range append(slices.Clone(plans.logins), plans.google) {
		if err := login.setDisclosure(disclosures); err != nil {
			return nil, err
		}
	}
	return plans, nil
}

var errSidecarPersonalPlans = errors.New("plans: the answer does not hold together")

func (self *sidecarPersonalPlan) setView(view *sidecar.PlanView) error {
	switch view.State {
	case sidecar.ConnectionStateActive:
		self.state = SidecarPersonalPlanActive
	case sidecar.ConnectionStateRejected:
		self.state = SidecarPersonalPlanRejected
	case sidecar.ConnectionStateLimited:
		self.state = SidecarPersonalPlanLimited
	case sidecar.ConnectionStateOff, sidecar.ConnectionStateSuspended:
		self.state = SidecarPersonalPlanOff
	default:
		return errSidecarPersonalPlans
	}
	if (view.Limit != nil) != (view.State == sidecar.ConnectionStateLimited) || view.Limit != nil && (view.Limit.Plan != view.Id || view.Limit.ResetAtMs < 0) {
		return errSidecarPersonalPlans
	}
	if view.Limit != nil {
		self.resetMillis = view.Limit.ResetAtMs
	}
	if view.Waiting != "" && self.state != SidecarPersonalPlanOff {
		self.state = SidecarPersonalPlanWaiting
	}
	self.account, self.waitAtLimit = sidecarShownText(view.Account), view.WaitAtLimit
	reported := map[sidecar.Id]bool{}
	for _, report := range view.Reports {
		if report.DeviceId == (sidecar.Id{}) || reported[report.DeviceId] {
			return errSidecarPersonalPlans
		}
		reported[report.DeviceId] = true
		on := 0
		for _, app := range sidecarPersonalPlanApps {
			allowed := slices.Contains(report.Harnesses, app.harness)
			if allowed {
				on += 1
			}
			self.allowed = append(self.allowed, &sidecarPlanAllowed{deviceId: report.DeviceId.String(), harness: app.harness, name: app.name, allowed: allowed})
		}
		if on != len(report.Harnesses) {
			// one that is on and is not shown would be a switch nobody sees
			return errSidecarPersonalPlans
		}
	}
	return nil
}

// The plan's disclosure. A plan the network's policy has none for is off: no
// sign-in to it starts, and a login that stands can still be ended.
func (self *sidecarPersonalPlan) setDisclosure(disclosures *sidecar.ComputeDisclosureList) error {
	for _, view := range disclosures.Disclosures {
		if view == nil || view.Id != "plan:"+self.plan {
			continue
		}
		if self.disclosure != nil || view.Version == 0 || view.Locale == "" || view.Summary == "" {
			return errSidecarPersonalPlans
		}
		self.disclosure = &sidecarPlanDisclosure{
			id: view.Id, version: int64(view.Version), revision: int64(view.Revision), locale: view.Locale, summary: view.Summary,
			exposed: view.Exposed, private: view.Private, accepted: view.Acknowledged == view.Version,
		}
	}
	if self.disclosure == nil {
		self.connectError = SidecarPersonalPlanErrorOff
		if self.state == SidecarPersonalPlanNotConnected {
			self.state = SidecarPersonalPlanOff
		}
	}
	return nil
}

// What a machine offers, nil for an offer that is not whole: the machine still
// shows, with nothing said of its models and limits.
func sidecarPlanOfferOf(view *sidecar.PlanView) *sidecarPlanOffer {
	managed := view.Managed
	if managed == nil || view.State != sidecar.ConnectionStateActive || managed.Session != "plan:google" || managed.Harness != "agy" || managed.Kind != "managed" ||
		managed.Unavailable != "" || managed.MachineId == (sidecar.Id{}) || managed.Account == "" || managed.UpdatedAtMs <= 0 {
		return nil
	}
	offer := &sidecarPlanOffer{
		machineId: managed.MachineId.String(), machineName: sidecarShownText(managed.ManagedHost), enclave: managed.Enclave,
		version: sidecarShownText(managed.Version), account: sidecarShownText(managed.Account), plan: sidecarShownText(managed.Plan),
		credits: managed.Credits, workspace: managed.Workspace, sandbox: managed.SandboxEnabled, updatedMillis: managed.UpdatedAtMs,
	}
	if managed.Enclave {
		offer.incarnation = managed.Incarnation.String()
	}
	for _, model := range managed.Models {
		name := sidecarShownText(model.Name)
		if model.Id == "" || name == "" {
			return nil
		}
		offer.models = append(offer.models, name)
	}
	for _, limit := range managed.Limits {
		if limit.Group == "" || limit.Window == "" || !(0 <= limit.Left && limit.Left <= 1) {
			return nil
		}
		offer.limits = append(offer.limits, sidecarPlanLimit{
			group: sidecarShownText(limit.Group), window: sidecarShownText(limit.Window), leftBasisPoints: sidecarPlanLeftOf(limit.Left),
			resetMillis: limit.Resets.UnixMilli(),
		})
	}
	return offer
}

// A share in basis points, rounded down: a limit is never shown with more left
// than it has. A share that is whole in basis points stays so.
func sidecarPlanLeftOf(left float64) int64 {
	return int64(math.Floor(left*10000 + 1e-6))
}

func (self *sidecarPersonalPlansCoreSource) machines(ctx context.Context) ([]*sidecarPlanMachine, error) {
	views, err := self.login.machineViews(ctx)
	if err != nil {
		return nil, sidecarPersonalPlansReadError(err)
	}
	machines := []*sidecarPlanMachine{}
	for _, view := range views {
		machine := &sidecarPlanMachine{
			machineId: view.MachineId, name: view.ManagedHost, local: view.Local, enclave: view.Enclave, incarnation: view.Incarnation,
			state: view.State, version: view.Version, account: view.Account, plan: view.Plan, canSetUp: view.CanSetup, sandbox: view.SandboxEnabled,
		}
		if view.Restarted && machine.state == SidecarPlanMachineSignedOut {
			machine.state = SidecarPlanMachineRestarted
		}
		machines = append(machines, machine)
	}
	return machines, nil
}

func (self *sidecarPersonalPlansCoreSource) acknowledge(ctx context.Context, disclosure *sidecarPlanDisclosure) error {
	if disclosure == nil {
		return &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorOff}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return sidecarPersonalPlanActError(self.owner.AckDisclosureShown(disclosure.id, disclosure.version, disclosure.revision, disclosure.locale))
}

func (self *sidecarPersonalPlansCoreSource) signIn(ctx context.Context, plan string, replace bool, show func(ctx context.Context, page *sidecarPersonalPlanPage) (agreed bool, err error)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	host := self.owner.planConnectHost()
	opener := self.owner.pageOpenerNow()
	ask := &sidecarPlanSignIn{plan: plan, replace: replace, accepted: true, memberId: self.memberId}
	return sidecarPersonalPlanActError(self.login.signinPresented(ctx, ask, func(page *sidecar.PlanPresentation) (string, error) {
		if page.Url == "" && page.Standing != "" && page.New != "" {
			agreed, err := show(ctx, &sidecarPersonalPlanPage{account: sidecarShownText(page.Standing), newAccount: sidecarShownText(page.New)})
			if err != nil || !agreed {
				return "", sidecar.ErrConnectDeclined
			}
			return "replace", nil
		}
		if page.UserCode != "" {
			if !sidecarPlanAddress(page.Url) {
				return "", sidecar.ErrPlanSigninRefused
			}
			// the company is asked for the answer meanwhile
			_, err := show(ctx, &sidecarPersonalPlanPage{code: sidecarShownText(page.UserCode), address: page.Url, expireMillis: page.ExpiresAtMs})
			return "", err
		}
		if self.remote != nil && opener != nil {
			if !sidecarPlanAddress(page.Url) {
				return "", sidecar.ErrPlanSigninRefused
			}
			// the daemon takes the company's answer on its own loopback, and waits for it from here
			_, err := show(ctx, &sidecarPersonalPlanPage{openAgain: func() bool { return opener.OpenPage(page.Url) }})
			return "", err
		}
		if host == nil {
			return "", sidecar.ErrPlanSigninPlatform
		}
		answer := ""
		_, err := show(ctx, &sidecarPersonalPlanPage{open: func(ctx context.Context) error {
			var err error
			answer, err = sidecarPresentPlan(host, page)
			return err
		}})
		return answer, err
	}))
}

func (self *sidecarPersonalPlansCoreSource) disconnect(ctx context.Context, plan string) error {
	return sidecarPersonalPlanActError(self.login.change(ctx, plan, false, false))
}

func (self *sidecarPersonalPlansCoreSource) setLimitWait(ctx context.Context, plan string, wait bool) error {
	return sidecarPersonalPlanActError(self.login.change(ctx, plan, true, wait))
}

func (self *sidecarPersonalPlansCoreSource) setAllowed(ctx context.Context, plan string, harness string, allowed bool) error {
	warning := ""
	if allowed {
		// the step showed it, and the page sends no act on one that changed
		var err error
		if warning, err = sidecar.PlanGatewayWarning(plan, harness); err != nil {
			return sidecarPersonalPlanActError(err)
		}
	}
	return sidecarPersonalPlanActError(self.login.setGateway(ctx, plan, harness, allowed, warning))
}

func (self *sidecarPersonalPlansCoreSource) machineAct(ctx context.Context, act string, machineId string, code string) (string, error) {
	method := map[string]string{
		SidecarPlanMachineSignIn:     sidecar.DaemonMethodPlanConnect,
		SidecarPlanMachineSetup:      sidecar.DaemonMethodPlanSetup,
		SidecarPlanMachineDisconnect: sidecar.DaemonMethodPlanDisconnect,
		SidecarPlanMachineSandboxOn:  sidecar.DaemonMethodPlanSandbox,
		SidecarPlanMachineSandboxOff: sidecar.DaemonMethodPlanSandbox,
	}[act]
	if method == "" {
		return "", &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorRefused}
	}
	var sandbox *bool
	if method == sidecar.DaemonMethodPlanSandbox {
		on := act == SidecarPlanMachineSandboxOn
		sandbox = &on
	}
	challenge, err := self.login.googlePlanChallenge(ctx, method, machineId, code, sandbox)
	if err != nil || challenge == nil {
		return "", sidecarPersonalPlanActError(err)
	}
	return challenge.Url, nil
}

// What an error of a read shows.
func sidecarPersonalPlansReadError(err error) error {
	switch {
	case errors.Is(err, errSidecarRemoteOffline):
		return &sidecarReadError{offline: true}
	case errors.Is(err, errSidecarModelsNoCore), errors.Is(err, sidecar.ErrPlanSigninDark), errors.Is(err, sidecar.ErrPlanOff):
		return &sidecarReadError{state: SidecarReadUnavailable}
	case errors.Is(err, sidecar.ErrPlanSigninRefused):
		// a tagged, delegated or suspended device is no person's
		return &sidecarReadError{state: SidecarReadNotAllowed}
	}
	return err
}

// What an error of an act tells the person, nil for none.
func sidecarPersonalPlanActError(err error) error {
	if err == nil {
		return nil
	}
	for _, told := range []struct {
		err error
		id  string
	}{
		{err: sidecar.ErrPlanSigninDark, id: SidecarPersonalPlanErrorNotReleased},
		{err: sidecar.ErrPlanSigninPlatform, id: SidecarPersonalPlanErrorNoReturn},
		{err: sidecar.ErrPlanSigninExpired, id: SidecarPersonalPlanErrorExpired},
		{err: sidecar.ErrPlanSigninLapsed, id: SidecarPersonalPlanErrorExpired},
		{err: sidecar.ErrPlanSigninDenied, id: SidecarPersonalPlanErrorDenied},
		{err: sidecar.ErrPlanSigninFailed, id: SidecarPersonalPlanErrorDenied},
		{err: sidecar.ErrConnectDeclined, id: SidecarPersonalPlanErrorClosed},
		{err: sidecar.ErrConnectReplaced, id: SidecarPersonalPlanErrorReplaced},
		{err: sidecar.ErrSidecarOtherMember, id: SidecarPersonalPlanErrorOtherMember},
		{err: sidecar.ErrPlanNotRevoked, id: SidecarPersonalPlanErrorNotEnded},
		{err: sidecar.ErrPlanEndNoCopy, id: SidecarPersonalPlanErrorNoCopy},
		{err: sidecar.ErrPlanWaitingForDevice, id: SidecarPersonalPlanErrorNoCopy},
		{err: sidecar.ErrPlanOff, id: SidecarPersonalPlanErrorOff},
		{err: sidecar.ErrPlanNotConnected, id: SidecarPersonalPlanErrorChanged},
		{err: sidecar.ErrDisclosureChanged, id: SidecarPersonalPlanErrorChanged},
		{err: sidecar.ErrGooglePlanVersion, id: SidecarPersonalPlanErrorTooOld},
		{err: sidecar.ErrGooglePlanRestart, id: SidecarPersonalPlanErrorRestarted},
		{err: sidecar.ErrGooglePlanStopped, id: SidecarPersonalPlanErrorStopped},
		{err: sidecar.ErrGooglePlanMachine, id: SidecarPersonalPlanErrorChanged},
		{err: sidecar.ErrPlanTierRefused, id: SidecarPersonalPlanErrorDenied},
		{err: sidecar.ErrPlanLoginStands, id: SidecarPersonalPlanErrorChanged},
		{err: sidecar.ErrPlanLoginChanged, id: SidecarPersonalPlanErrorChanged},
		{err: sidecar.ErrPlanSigninSpent, id: SidecarPersonalPlanErrorExpired},
		{err: sidecar.ErrPlanAccountMismatch, id: SidecarPersonalPlanErrorRefused},
		{err: sidecar.ErrPlanDiscovery, id: SidecarPersonalPlanErrorRefused},
		{err: sidecar.ErrPlanSigninRedirect, id: SidecarPersonalPlanErrorRefused},
		{err: sidecar.ErrPlanSigninRefused, id: SidecarPersonalPlanErrorRefused},
	} {
		if errors.Is(err, told.err) {
			return &sidecarPersonalPlanError{id: told.id}
		}
	}
	var disclosure *sidecar.DisclosureRequiredError
	var notice *sidecar.PlanNoticeRequiredError
	if errors.As(err, &disclosure) || errors.As(err, &notice) {
		return &sidecarPersonalPlanError{id: SidecarPersonalPlanErrorChanged}
	}
	return err
}

func (self *sidecarPersonalPlansCoreSource) listen(changed func()) Sub {
	listening := &sidecarPersonalPlansListening{changed: changed}
	planSub := self.login.AddListener(listening)
	eventSub := self.owner.AddEventListener(listening)
	return newSub(func() {
		planSub.Close()
		eventSub.Close()
	})
}

type sidecarPersonalPlansListening struct {
	changed func()
}

func (self *sidecarPersonalPlansListening) PlansChanged() {
	self.changed()
}

func (self *sidecarPersonalPlansListening) PlanLimit(eventJson string) {
	self.changed()
}

func (self *sidecarPersonalPlansListening) SidecarEventReceived(event *SidecarEvent) {
	switch sidecar.SidecarEventKind(event.Kind) {
	case sidecar.SidecarEventPlanReplace, sidecar.SidecarEventComputePolicyChanged:
		// a login that the company takes no more, or other rules for the plans
		self.changed()
	}
}

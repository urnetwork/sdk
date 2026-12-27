//go:build !ios_extension && (!js || sidecar_page)

// Personal plans on A6 and T23. The SDK presents only the account view,
// holds a one-use acknowledgment for the Grok warning and drives a system
// browser or the daemon's own loopback. It never stores a callback or token.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"runtime"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The private-use scheme that ChatGPT's page comes back to a phone by, as
// network.ur:/cb/chatgpt: ur.network reversed, the apps' own (RFC 8252 section
// 7.1). Android's manifest and iOS's Info.plist register it, and no other
// address is taken. Untyped, so gomobile exports it.
const SidecarPlanAppScheme = "network.ur"

// The scheme of a build for goos: a phone's. A desktop's page comes back to the
// loopback of the core that asked, the daemon's or the app's own, and ur.io
// starts no sign-in.
func sidecarPlanAppScheme(goos string) string {
	switch goos {
	case "android", "ios":
		return SidecarPlanAppScheme
	}
	return ""
}

// Whether a core inside an app for goos takes a page's answer on its own
// loopback: a computer's does.
func sidecarPlanLoopsBack(goos string) bool {
	return goos == "darwin" || goos == "windows" || goos == "linux"
}

// A subscription to the person's account changes and newly seen limits.
type SidecarPlansListener interface {
	PlansChanged()
	PlanLimit(eventJson string)
}

// One controller per Sidecar. Each host and backend call runs outside its
// state lock. Its context closes with the owning Sidecar.
type SidecarPlans struct {
	machines  *connect.CallbackList[SidecarPlanMachineListener]
	owner     *Sidecar
	args      *sidecarComputeArgs
	ctx       context.Context
	cancel    context.CancelFunc
	listeners *connect.CallbackList[SidecarPlansListener]
	// a phone's return address (sidecarPlanAppScheme), "" elsewhere
	scheme string
	// this build's own core takes a page's answer itself (sidecarPlanLoopsBack)
	loopsBack      bool
	stateLock      sync.Mutex
	noticeAccepted bool
	signingIn      string
	stopSignin     context.CancelFunc
	warning        string
	limits         map[string]int64
}

// The constructor only allocates. Sidecar holds its lock while calling it.
func newSidecarPlans(args *sidecarComputeArgs, owner *Sidecar) *SidecarPlans {
	parent := args.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	return &SidecarPlans{machines: connect.NewCallbackList[SidecarPlanMachineListener](), scheme: sidecarPlanAppScheme(runtime.GOOS), loopsBack: sidecarPlanLoopsBack(runtime.GOOS), args: args, owner: owner, ctx: ctx, cancel: cancel, listeners: connect.NewCallbackList[SidecarPlansListener](), limits: map[string]int64{}}
}

// End an active sign-in or read.
func (self *SidecarPlans) close() { self.cancel() }

// A presentation on a system browser. A host error can contain callback
// values, so the caller receives only the fixed cancellation reason.
func sidecarPresentPlan(host SidecarConnectHost, page *sidecar.PlanPresentation) (string, error) {
	if host == nil || page == nil {
		return "", sidecar.ErrPlanSigninRefused
	}
	if page.Standing != "" && page.New != "" && page.Url == "" {
		human := &sidecar.PlanPresentation{Id: page.Id, Standing: page.Standing, New: page.New}
		request, _ := json.Marshal(human)
		answer, err := host.Open(string(request))
		if err != nil {
			return "", sidecar.ErrConnectDeclined
		}
		return answer, nil
	}
	if !sidecarPlanAddress(page.Url) {
		return "", sidecar.ErrPlanSigninRefused
	}
	request, err := json.Marshal(page)
	if err != nil {
		return "", sidecar.ErrPlanSigninRefused
	}
	answer, err := host.Open(string(request))
	if err != nil {
		return "", sidecar.ErrConnectDeclined
	}
	return answer, nil
}

// Whether a page of a company is one that a browser may be sent to.
func sidecarPlanAddress(address string) bool {
	target, err := url.Parse(address)
	return err == nil && target.Scheme == "https" && target.Hostname() != "" && target.User == nil
}

// Re-encode both backends through the same public type. Unknown output
// fields from a newer daemon cannot introduce a credential into an app.
func (self *SidecarPlans) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		return self.list(self.ctx)
	})
}

// List for a caller whose read ends with ctx.
func (self *SidecarPlans) list(ctx context.Context) (string, error) {
	if err := errors.Join(self.ctx.Err(), ctx.Err()); err != nil {
		return "", err
	}
	if local := self.args.local; local != nil {
		return self.listWithRead(func(ownerCtx context.Context) ([]*sidecar.PlanView, error) {
			ownerCtx, cancel := sidecarWithEither(ownerCtx, ctx)
			defer cancel()
			return local.PlanViews(ownerCtx)
		})
	}
	if remote := self.args.remote; remote != nil {
		return self.listWithRead(func(ownerCtx context.Context) ([]*sidecar.PlanView, error) {
			ownerCtx, cancel := sidecarWithEither(ownerCtx, ctx)
			defer cancel()
			views := []*sidecar.PlanView{}
			err := remote.call(ownerCtx, sidecar.DaemonMethodPlanList, &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote)}, false, &views)
			return views, err
		})
	}
	return "", errSidecarModelsNoCore
}

// A ctx of ctx's that ends when other does as well.
func sidecarWithEither(ctx context.Context, other context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(other, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

// Guard a listing with the same owner lifetime as other connected accounts.
func (self *SidecarPlans) listWithRead(read func(context.Context) ([]*sidecar.PlanView, error)) (string, error) {
	var views []*sidecar.PlanView
	raw, err := readSidecarMetadata(self.owner, self.args.ctx, func(ctx context.Context) ([]*sidecar.PlanView, error) {
		var err error
		views, err = read(ctx)
		if views == nil {
			views = []*sidecar.PlanView{}
		}
		return views, sidecarPlanControlError(err)
	})
	if err != nil {
		return "", err
	}
	self.observeLimits(views)
	return raw, nil
}

// A limit told of once, beside the view it is of.
type sidecarPlanFreshLimit struct {
	viewId string
	limit  *sidecar.PlanLimit
}

// A new reset, once. Reentrant listeners may read the newly listed state.
func (self *SidecarPlans) observeLimits(views []*sidecar.PlanView) {
	fresh := []sidecarPlanFreshLimit{}
	next := map[string]int64{}
	self.stateLock.Lock()
	for _, view := range views {
		if view == nil || view.Limit == nil {
			continue
		}
		next[view.Id] = view.Limit.ResetAtMs
		if self.limits[view.Id] != view.Limit.ResetAtMs {
			fresh = append(fresh, sidecarPlanFreshLimit{viewId: view.Id, limit: view.Limit})
		}
	}
	self.limits = next
	self.stateLock.Unlock()
	if len(fresh) == 0 || len(self.listeners.Get()) == 0 {
		return
	}
	// a choice this device can't carry out isn't offered (DESIGN-COMPUTE 30.9)
	choices := self.limitChoices()
	if self.ctx.Err() != nil {
		// closed while its models were read, which reads as none to go on with
		return
	}
	for _, told := range fresh {
		if !self.limitStands(told) {
			continue
		}
		event := struct {
			*sidecar.PlanLimit
			Choices []string `json:"choices"`
		}{PlanLimit: told.limit, Choices: choices}
		raw, _ := json.Marshal(event)
		for _, listener := range self.listeners.Get() {
			connect.HandleError(func() { listener.PlanLimit(string(raw)) })
		}
	}
}

// Whether the newest list still shows the limit: another list may have been read while this one read the device's
// models, and what it showed was told already.
func (self *SidecarPlans) limitStands(told sidecarPlanFreshLimit) bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	resetAtMs, listed := self.limits[told.viewId]
	return listed && resetAtMs == told.limit.ResetAtMs
}

// The screen must display these words in full before asking the person.
func (self *SidecarPlans) GrokNotice() string {
	text, _ := traceWithReturn(func() string { return sidecar.PlanGrokNotice })
	return text
}

// Record the person's decision for the next Grok attempt, never a retry.
func (self *SidecarPlans) AcceptGrokNotice() {
	traceWithError(func() error {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.noticeAccepted = true
		return nil
	})
}

// Connect on this device using the host Sidecar.SetConnectHost installed.
// A machine selector is reserved for the person's managed Google runtime.
func (self *SidecarPlans) Connect(id, host string) error {
	return traceWithError(func() error {
		if id == sidecar.PlanIdGoogle {
			return self.googlePlan(sidecar.DaemonMethodPlanConnect, host, "", nil)
		}
		if host != "" {
			return sidecar.ErrPlanSigninPlatform
		}
		return self.signin(id, false)
	})
}

// End the old login and repeat the sign-in for that same account.
func (self *SidecarPlans) Replace(id string) error {
	return traceWithError(func() error { return self.signin(id, true) })
}

// Cancel only the current attempt for this provider. A dismissal can
// race with a completed flow. A different provider's flow stays intact.
// Hosts must also dismiss their own browser or confirmation window.
func (self *SidecarPlans) CancelSignIn(id string) error {
	return traceWithError(func() error {
		if id != sidecar.PlanIdChatGpt && id != sidecar.PlanIdGrok {
			return sidecar.ErrPlanSigninRefused
		}
		self.stateLock.Lock()
		if id == sidecar.PlanIdGrok {
			self.noticeAccepted = false
		}
		var stop context.CancelFunc
		if self.signingIn == id {
			stop = self.stopSignin
		}
		self.stateLock.Unlock()
		if stop != nil {
			stop()
		}
		return nil
	})
}

// Keep one browser, device code or account decision on screen per
// controller. Cancellation releases that slot only after the flow exits.
func (self *SidecarPlans) signin(id string, replace bool) error {
	if err := self.ctx.Err(); err != nil {
		return err
	}
	if id != sidecar.PlanIdChatGpt && id != sidecar.PlanIdGrok {
		return sidecar.ErrPlanSigninRefused
	}
	return self.signinPresented(self.ctx, &sidecarPlanSignIn{plan: id, replace: replace}, self.hostPresenter())
}

// Shows the pages of a sign-in with the host Sidecar.SetConnectHost installed,
// nil without one.
func (self *SidecarPlans) hostPresenter() sidecar.PlanPresenter {
	host := self.owner.planConnectHost()
	if host == nil {
		return nil
	}
	return func(page *sidecar.PlanPresentation) (string, error) {
		return sidecarPresentPlan(host, page)
	}
}

// Whether a page of the company's own can come back to this app: a phone needs
// its registered address for that. A desktop's core has its own, in the daemon
// or in the app itself, as the Mac's.
func (self *SidecarPlans) canReturn() bool {
	if self.args.remote != nil && self.owner.pageOpenerNow() != nil {
		return true
	}
	host := self.owner.planConnectHost()
	return host != nil && (self.args.remote != nil || self.scheme != "" || self.args.local != nil && self.loopsBack)
}

// One sign-in a person asked for.
type sidecarPlanSignIn struct {
	plan string
	// ends the login that stands, for the same account
	replace bool
	// the person went on past Grok's notice for it, else AcceptGrokNotice says so
	accepted bool
	// who is signed in to this app, for the daemon to hold to its own; zero names nobody
	memberId sidecar.Id
}

// A sign-in whose pages present shows, nil for a device that can show none. It
// ends with ctx.
func (self *SidecarPlans) signinPresented(ctx context.Context, ask *sidecarPlanSignIn, present sidecar.PlanPresenter) error {
	id, accepted := ask.plan, ask.accepted
	self.stateLock.Lock()
	if self.stopSignin != nil {
		self.stateLock.Unlock()
		return sidecar.ErrPlanSigninRefused
	}
	accepted = accepted || self.noticeAccepted
	if id == sidecar.PlanIdGrok {
		if !accepted {
			self.stateLock.Unlock()
			return &sidecar.PlanNoticeRequiredError{PlanId: id, Text: sidecar.PlanGrokNotice}
		}
		self.noticeAccepted = false
	}
	ctx, cancel := sidecarWithEither(self.ctx, ctx)
	self.signingIn, self.stopSignin = id, cancel
	self.stateLock.Unlock()

	err := func() error {
		defer func() {
			cancel()
			self.stateLock.Lock()
			self.signingIn, self.stopSignin = "", nil
			self.stateLock.Unlock()
		}()
		return self.presentSignin(ctx, ask, accepted, present)
	}()
	return self.completed(err)
}

// The callback and the polling or confirmation request all share this
// attempt's context. Discard an answer returned by a dismissed host.
func (self *SidecarPlans) presentSignin(ctx context.Context, ask *sidecarPlanSignIn, accepted bool, show sidecar.PlanPresenter) error {
	id, replace := ask.plan, ask.replace
	if show == nil {
		return sidecar.ErrPlanSigninPlatform
	}
	present := func(page *sidecar.PlanPresentation) (string, error) {
		if page == nil || page.Id != id {
			return "", sidecar.ErrPlanSigninRefused
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		answer, err := show(page)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return answer, err
	}
	var err error
	if local := self.args.local; local != nil {
		err = local.PresentPlanSignin(ctx, &sidecar.PlanSigninArgs{Origin: sidecar.SidecarActConfirmed, PlanId: id, NoticeAccepted: accepted, AppScheme: self.scheme}, replace, present)
	} else if remote := self.args.remote; remote != nil {
		method := sidecar.DaemonMethodPlanConnect
		if replace {
			method = sidecar.DaemonMethodPlanReplace
		}
		params := &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote), Id: id, NoticeAccepted: accepted}
		if ask.memberId != (sidecar.Id{}) {
			params.ExpectedMemberId = &ask.memberId
		}
		err = sidecarRemotePlanSignin(ctx, remote, method, params, present)
	} else {
		return errSidecarModelsNoCore
	}
	return err
}

// A private session leaves ordinary control calls free while the person
// answers the browser. A dropped host cancels the daemon's waiting flow.
func sidecarRemotePlanSignin(ctx context.Context, remote sidecarBackend, method string, args *sidecar.DaemonPlanParams, present sidecar.PlanPresenter) error {
	dialer, ok := remote.(interface {
		dialOwn(context.Context) (sidecarControlChannel, error)
	})
	if !ok {
		return sidecar.ErrPlanSigninPlatform
	}
	channel, err := dialer.dialOwn(ctx)
	if err != nil {
		return err
	}
	defer channel.close()
	stream, ok := channel.(interface {
		planSignin(context.Context, string, *sidecar.DaemonPlanParams, sidecar.PlanPresenter) error
	})
	if !ok {
		return sidecar.ErrPlanSigninPlatform
	}
	return stream.planSignin(ctx, method, args, func(page *sidecar.PlanPresentation) (string, error) {
		answer, err := present(page)
		if err == nil && page.Confirmation != "" {
			params := &sidecar.DaemonPlanParams{Id: args.Id, Network: args.Network, Confirmation: page.Confirmation, Replace: answer == "replace"}
			err = remote.call(ctx, sidecar.DaemonMethodPlanConfirm, params, true, &struct{}{})
		}
		return answer, err
	})
}

// The person's confirmed disconnect applies to this account on all devices.
func (self *SidecarPlans) Disconnect(id string) error {
	return traceWithError(func() error { return self.change(self.ctx, id, false, false) })
}

// A standing answer to a limit only permits waiting until its reset.
func (self *SidecarPlans) SetLimitWait(id string, wait bool) error {
	return traceWithError(func() error { return self.change(self.ctx, id, true, wait) })
}

// On either backend the core requires the same approval-capable member.
// The act ends with ctx.
func (self *SidecarPlans) change(ctx context.Context, id string, limit, wait bool) error {
	if err := errors.Join(self.ctx.Err(), ctx.Err()); err != nil {
		return err
	}
	ctx, cancel := sidecarWithEither(self.ctx, ctx)
	defer cancel()
	if id != sidecar.PlanIdChatGpt && id != sidecar.PlanIdGrok {
		return sidecar.ErrPlanSigninRefused
	}
	var err error
	if local := self.args.local; local != nil {
		end, getErr := local.PlanEnd()
		if getErr != nil {
			return sidecarPlanControlError(getErr)
		}
		if limit {
			err = end.SetLimitWait(ctx, sidecar.SidecarActConfirmed, id, wait)
		} else {
			_, err = end.Disconnect(ctx, &sidecar.PlanEndArgs{Origin: sidecar.SidecarActConfirmed, PlanId: id})
		}
	} else if remote := self.args.remote; remote != nil {
		method := sidecar.DaemonMethodPlanDisconnect
		if limit {
			method = sidecar.DaemonMethodPlanWait
		}
		err = remote.call(ctx, method, &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote), Id: id, Wait: wait}, true, &struct{}{})
	} else {
		return errSidecarModelsNoCore
	}
	return self.completed(err)
}

// The warning names the plan, the specific harness and the encrypted copy.
func (self *SidecarPlans) GatewayWarning(id, harness string) string {
	text, _ := traceWithReturn(func() string {
		warning, _ := sidecar.PlanGatewayWarning(id, harness)
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.warning = warning
		return warning
	})
	return text
}

// The desktop's own switches, nil on a device that has none.
type sidecarPlanGateway interface {
	SetPlanGateway(context.Context, sidecar.SidecarActOrigin, *sidecar.DaemonPlanGatewayParams) error
}

// Whether apps of this computer can use a plan: a phone has no such switch.
func (self *SidecarPlans) hasGateway() bool {
	if local := self.args.local; local != nil {
		_, ok := any(local).(sidecarPlanGateway)
		return ok
	}
	return self.args.remote != nil
}

// This desktop alone. A phone can read reports but lacks the setter.
func (self *SidecarPlans) SetGateway(id, harness string, on bool) error {
	return traceWithError(func() error {
		self.stateLock.Lock()
		shown := self.warning
		self.warning = ""
		self.stateLock.Unlock()
		return self.setGateway(self.ctx, id, harness, on, shown)
	})
}

// Turns a switch, on only for a person who was shown its warning. It ends with
// ctx.
func (self *SidecarPlans) setGateway(ctx context.Context, id, harness string, on bool, shown string) error {
	if err := errors.Join(self.ctx.Err(), ctx.Err()); err != nil {
		return err
	}
	ctx, cancel := sidecarWithEither(self.ctx, ctx)
	defer cancel()
	warning, err := sidecar.PlanGatewayWarning(id, harness)
	if err != nil {
		return err
	}
	if on && shown != warning {
		return sidecar.ErrPlanSigninRefused
	}
	args := &sidecar.DaemonPlanGatewayParams{Plan: id, Harness: harness, On: on, Warning: shown}
	if self.args.local != nil {
		desktop, ok := any(self.args.local).(sidecarPlanGateway)
		if !ok {
			return sidecar.ErrPlanSigninPlatform
		}
		err = desktop.SetPlanGateway(ctx, sidecar.SidecarActConfirmed, args)
	} else if remote := self.args.remote; remote != nil {
		args.Network = sidecarSupportNetwork(remote)
		err = remote.call(ctx, sidecar.DaemonMethodPlanGateway, args, true, &struct{}{})
	} else {
		return errSidecarModelsNoCore
	}
	return self.completed(err)
}

// What an app may be told of an error. A daemon tells one of them by its words
// alone, and that no daemon answers is no refusal.
func sidecarPlanControlError(err error) error {
	if errors.Is(err, errSidecarRemoteOffline) {
		return errSidecarRemoteOffline
	}
	var control *sidecarControlError
	if errors.As(err, &control) {
		if sidecarVaultWaiting(err) != "" {
			// a fixed reason: the vault that keeps the plans, or its store, can't be
			// used now, which refuses nothing
			return err
		}
		// the end of the daemon's own work isn't the end of this call
		if told := sidecar.PlanControlErrorOf(control.Message); told != nil && !errors.Is(told, context.Canceled) && !errors.Is(told, context.DeadlineExceeded) {
			return told
		}
	}
	return sidecar.PlanControlError(err)
}

// Notify outside the state lock after a committed change.
func (self *SidecarPlans) completed(err error) error {
	if err != nil {
		return sidecarPlanControlError(err)
	}
	for _, listener := range self.listeners.Get() {
		connect.HandleError(listener.PlansChanged)
	}
	return nil
}

// Close the subscription to stop receiving changes.
func (self *SidecarPlans) AddListener(listener SidecarPlansListener) Sub {
	sub, _ := traceWithReturn(func() Sub {
		id := self.listeners.Add(listener)
		return newSub(func() { self.listeners.Remove(id) })
	})
	return sub
}

//go:build !ios_extension && !js

// Personal plans on A6 and T23. The SDK presents only the account view,
// holds a one-use acknowledgment for the Grok warning and drives a system
// browser or the daemon's own loopback. It never stores a callback or token.
package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sync"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A subscription to the person's account changes and newly seen limits.
type SidecarPlansListener interface {
	PlansChanged()
	PlanLimit(eventJson string)
}

// One controller per Sidecar. Each host and backend call runs outside its
// state lock. Its context closes with the owning Sidecar.
type SidecarPlans struct {
	machines       *connect.CallbackList[SidecarPlanMachineListener]
	owner          *Sidecar
	args           *sidecarComputeArgs
	ctx            context.Context
	cancel         context.CancelFunc
	listeners      *connect.CallbackList[SidecarPlansListener]
	stateLock      sync.Mutex
	scheme         string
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
	return &SidecarPlans{machines: connect.NewCallbackList[SidecarPlanMachineListener](), args: args, owner: owner, ctx: ctx, cancel: cancel, listeners: connect.NewCallbackList[SidecarPlansListener](), limits: map[string]int64{}}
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
	target, err := url.Parse(page.Url)
	if err != nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil {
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

// Re-encode both backends through the same public type. Unknown output
// fields from a newer daemon cannot introduce a credential into an app.
func (self *SidecarPlans) List() (string, error) {
	return traceWithReturnError(func() (string, error) {
		if err := self.ctx.Err(); err != nil {
			return "", err
		}
		if local := self.args.local; local != nil {
			return self.listWithRead(local.PlanViews)
		}
		if remote := self.args.remote; remote != nil {
			return self.listWithRead(func(ctx context.Context) ([]*sidecar.PlanView, error) {
				views := []*sidecar.PlanView{}
				err := remote.call(ctx, sidecar.DaemonMethodPlanList, &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote)}, false, &views)
				return views, err
			})
		}
		return "", errSidecarModelsNoCore
	})
}

// Guard a listing with the same owner lifetime as other connected accounts.
func (self *SidecarPlans) listWithRead(read func(context.Context) ([]*sidecar.PlanView, error)) (string, error) {
	var views []*sidecar.PlanView
	raw, err := readSidecarConnectionMetadata(newSidecarConnections(self.args, self.owner), func(ctx context.Context) ([]*sidecar.PlanView, error) {
		var err error
		views, err = read(ctx)
		if views == nil {
			views = []*sidecar.PlanView{}
		}
		return views, sidecarPlanRefusal(err)
	})
	if err != nil {
		return "", err
	}
	self.observeLimits(views)
	return raw, nil
}

// What this device can go on with at a limit, by its own list of models: to wait alone where that can't be read.
func (self *SidecarPlans) limitChoices() []string {
	models := newSidecarModels(self.args)
	defer models.close()
	defer context.AfterFunc(self.ctx, models.close)()
	listing, _, err := models.listing()
	if err != nil {
		return []string{sidecar.PlanLimitWait}
	}
	return listing.PlanLimitChoices()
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

// A phone's registered, reversed-domain private-use URI scheme. The core
// checks it and requires the exact scheme:/cb/chatgpt callback on return.
func (self *SidecarPlans) SetAppScheme(scheme string) {
	traceWithError(func() error {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.scheme = scheme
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
	self.stateLock.Lock()
	if self.stopSignin != nil {
		self.stateLock.Unlock()
		return sidecar.ErrPlanSigninRefused
	}
	scheme, accepted := self.scheme, self.noticeAccepted
	if id == sidecar.PlanIdGrok {
		if !accepted {
			self.stateLock.Unlock()
			return &sidecar.PlanNoticeRequiredError{PlanId: id, Text: sidecar.PlanGrokNotice}
		}
		self.noticeAccepted = false
	}
	ctx, cancel := context.WithCancel(self.ctx)
	self.signingIn, self.stopSignin = id, cancel
	self.stateLock.Unlock()

	err := func() error {
		defer func() {
			cancel()
			self.stateLock.Lock()
			self.signingIn, self.stopSignin = "", nil
			self.stateLock.Unlock()
		}()
		return self.presentSignin(ctx, id, scheme, accepted, replace)
	}()
	return self.completed(err)
}

// The callback and the polling or confirmation request all share this
// attempt's context. Discard an answer returned by a dismissed host.
func (self *SidecarPlans) presentSignin(ctx context.Context, id, scheme string, accepted, replace bool) error {
	host, _, _ := self.owner.computeHosts()
	if host == nil {
		return sidecar.ErrPlanSigninPlatform
	}
	present := func(page *sidecar.PlanPresentation) (string, error) {
		if page == nil || page.Id != id {
			return "", sidecar.ErrPlanSigninRefused
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		answer, err := sidecarPresentPlan(host, page)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return answer, err
	}
	var err error
	if local := self.args.local; local != nil {
		err = local.PresentPlanSignin(ctx, &sidecar.PlanSigninArgs{Origin: sidecar.SidecarActConfirmed, PlanId: id, NoticeAccepted: accepted, AppScheme: scheme}, replace, present)
	} else if remote := self.args.remote; remote != nil {
		method := sidecar.DaemonMethodPlanConnect
		if replace {
			method = sidecar.DaemonMethodPlanReplace
		}
		err = sidecarRemotePlanSignin(ctx, remote, method, &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote), Id: id, NoticeAccepted: accepted}, present)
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
	return traceWithError(func() error { return self.change(id, false, false) })
}

// A standing answer to a limit only permits waiting until its reset.
func (self *SidecarPlans) SetLimitWait(id string, wait bool) error {
	return traceWithError(func() error { return self.change(id, true, wait) })
}

// On either backend the core requires the same approval-capable member.
func (self *SidecarPlans) change(id string, limit, wait bool) error {
	if err := self.ctx.Err(); err != nil {
		return err
	}
	if id != sidecar.PlanIdChatGpt && id != sidecar.PlanIdGrok {
		return sidecar.ErrPlanSigninRefused
	}
	var err error
	if local := self.args.local; local != nil {
		end, getErr := local.PlanEnd()
		if getErr != nil {
			return sidecar.PlanControlError(getErr)
		}
		if limit {
			err = end.SetLimitWait(self.ctx, sidecar.SidecarActConfirmed, id, wait)
		} else {
			_, err = end.Disconnect(self.ctx, &sidecar.PlanEndArgs{Origin: sidecar.SidecarActConfirmed, PlanId: id})
		}
	} else if remote := self.args.remote; remote != nil {
		method := sidecar.DaemonMethodPlanDisconnect
		if limit {
			method = sidecar.DaemonMethodPlanWait
		}
		err = remote.call(self.ctx, method, &sidecar.DaemonPlanParams{Network: sidecarSupportNetwork(remote), Id: id, Wait: wait}, true, &struct{}{})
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

// This desktop alone. A phone can read reports but lacks the setter.
func (self *SidecarPlans) SetGateway(id, harness string, on bool) error {
	return traceWithError(func() error {
		if err := self.ctx.Err(); err != nil {
			return err
		}
		warning, err := sidecar.PlanGatewayWarning(id, harness)
		if err != nil {
			return err
		}
		self.stateLock.Lock()
		shown := self.warning
		self.warning = ""
		self.stateLock.Unlock()
		if on && shown != warning {
			return sidecar.ErrPlanSigninRefused
		}
		args := &sidecar.DaemonPlanGatewayParams{Plan: id, Harness: harness, On: on, Warning: shown}
		if self.args.local != nil {
			desktop, ok := any(self.args.local).(interface {
				SetPlanGateway(context.Context, sidecar.SidecarActOrigin, *sidecar.DaemonPlanGatewayParams) error
			})
			if !ok {
				return sidecar.ErrPlanSigninPlatform
			}
			err = desktop.SetPlanGateway(self.ctx, sidecar.SidecarActConfirmed, args)
		} else if remote := self.args.remote; remote != nil {
			args.Network = sidecarSupportNetwork(remote)
			err = remote.call(self.ctx, sidecar.DaemonMethodPlanGateway, args, true, &struct{}{})
		} else {
			return errSidecarModelsNoCore
		}
		return self.completed(err)
	})
}

// Why a plan's call was refused, as the person may read it. A daemon's refusal arrives as its words alone.
func sidecarPlanRefusal(err error) error {
	var control *sidecarControlError
	if errors.As(err, &control) {
		if safe := sidecar.PlanControlErrorOf(control.Message); safe != nil {
			return safe
		}
	}
	return sidecar.PlanControlError(err)
}

// Notify outside the state lock after a committed change.
func (self *SidecarPlans) completed(err error) error {
	if err != nil {
		return sidecarPlanRefusal(err)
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

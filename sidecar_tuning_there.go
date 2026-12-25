//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

// sidecar_tuning_there.go -- the tunings of another computer of the person (the
// core's DESIGN-COMPUTE.md, 55.16), over the link to its harness that every
// other screen opens (sidecar_harness_views.go). That computer runs them, keeps
// its keys and holds to its own limit. The person's settings are theirs on every
// device, so what a tuning found there is put into use from here.
//
// A link carries one call at a time, so nothing waits on it for a change: the
// tunings are read again every few seconds, by the page that shows them alone.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

type sidecarTuningThereSettings struct {
	// between two reads of the tunings while one runs there, and else
	RunInterval  time.Duration
	IdleInterval time.Duration
	// after a read that failed: twice as long after each one more, up to the most
	RetryMinInterval time.Duration
	RetryMaxInterval time.Duration
}

func defaultSidecarTuningThereSettings() *sidecarTuningThereSettings {
	return &sidecarTuningThereSettings{RunInterval: 2 * time.Second, IdleInterval: 10 * time.Second, RetryMinInterval: 2 * time.Second, RetryMaxInterval: 30 * time.Second}
}

// Why another computer's tuning did not do an act.
type sidecarTuningRefusal struct {
	// a SidecarTuning* value of FailedReason, and the core's own line
	reason string
	detail string
}

func (self *sidecarTuningRefusal) Error() string {
	return self.detail
}

func sidecarTuningRefusalOf(id string) *sidecarTuningRefusal {
	err := tuning.RefusalError(id)
	refusal := &sidecarTuningRefusal{reason: SidecarTuningChanged, detail: err.Error()}
	switch {
	case errors.Is(err, tuning.ErrBusy):
		refusal.reason = SidecarTuningBusy
	case errors.Is(err, tuning.ErrLimitNeeded):
		refusal.reason = SidecarTuningLimitInvalid
	case errors.Is(err, sidecar.ErrInferModelUnavailable):
		refusal.reason = SidecarTuningFailed
	}
	return refusal
}

// See the file header. Safe for concurrent use.
type sidecarTuningThere struct {
	// this device's own, which has the person's settings
	own      sidecarTuningSource
	device   string
	callerOf func() (*sidecarHarnessCaller, error)
	settings *sidecarTuningThereSettings
	// taken by whoever opens the link
	turn chan struct{}
	// the person did something there, so the tunings are read again at once
	acted chan struct{}

	stateLock sync.Mutex
	// nil while no link is open
	view   *sidecarManagedHarness
	caller *sidecarHarnessCaller
	// why the person's computer refused a link, as where they declined its unlock:
	// nothing asks them a second time by itself
	declined error
	// the pages that follow the tunings: the link ends with the last
	followCount int
}

func newSidecarTuningThere(own sidecarTuningSource, device string, callerOf func() (*sidecarHarnessCaller, error), settings *sidecarTuningThereSettings) *sidecarTuningThere {
	return &sidecarTuningThere{own: own, device: device, callerOf: callerOf, settings: settings, turn: make(chan struct{}, 1), acted: make(chan struct{}, 1)}
}

func (self *sidecarTuningThere) runs() bool {
	return true
}

func (self *sidecarTuningThere) pausesAway() bool {
	return false
}

// The person asks once more, so they may be asked too.
func (self *sidecarTuningThere) again() {
	self.stateLock.Lock()
	self.declined = nil
	self.stateLock.Unlock()
	self.readNow()
}

func (self *sidecarTuningThere) readNow() {
	select {
	case self.acted <- struct{}{}:
	default:
	}
}

// The link, opened where none is. Opening one can ask the person for their
// computer's unlock.
func (self *sidecarTuningThere) link(ctx context.Context) (*sidecarHarnessCaller, *sidecarManagedHarness, error) {
	select {
	case self.turn <- struct{}{}:
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	defer func() { <-self.turn }()
	caller, view, declined := func() (*sidecarHarnessCaller, *sidecarManagedHarness, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		return self.caller, self.view, self.declined
	}()
	if view != nil && view.life.Err() == nil {
		return caller, view, nil
	}
	if declined != nil {
		return caller, nil, declined
	}
	caller, err := self.callerOf()
	if err != nil {
		return nil, nil, err
	}
	life, stop := context.WithCancel(caller.ctx)
	view = &sidecarManagedHarness{name: self.device, life: life, stop: stop, member: caller.member}
	reply, err := caller.open(ctx, view, "manage", nil)
	if err != nil {
		stop()
		var refused *sidecarReadError
		if errors.As(err, &refused) && refused.id != "" {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.declined = err
		}
		return caller, nil, err
	}
	view.handle = reply.View
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.caller, self.view = caller, view
	return caller, view, nil
}

// Lets go of view, unless another took its place. The next call opens one.
func (self *sidecarTuningThere) drop(view *sidecarManagedHarness) {
	caller := func() *sidecarHarnessCaller {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if view == nil || self.view != view {
			return nil
		}
		self.view = nil
		return self.caller
	}()
	if caller != nil {
		view.stop()
		caller.call(caller.ctx, view, "unmanage", nil)
	}
}

func (self *sidecarTuningThere) follow(count int) {
	last := func() *sidecarManagedHarness {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.followCount += count
		if self.followCount != 0 {
			return nil
		}
		return self.view
	}()
	self.drop(last)
}

// Asks the computer's tuning once. What spends is never asked twice: where its
// answer is lost, the next read of the tunings shows what came of it.
func (self *sidecarTuningThere) ask(ctx context.Context, method string, params *tuning.Params, answer any) error {
	content, err := json.Marshal(params)
	if err != nil {
		return err
	}
	// a page that is hidden or closed follows no more, and its last act still goes
	self.follow(1)
	defer self.follow(-1)
	caller, view, err := self.link(ctx)
	if err != nil {
		return self.failed(ctx, caller, err)
	}
	reply, err := caller.call(ctx, view, sidecar.HarnessRemoteTune, &sidecar.HarnessTuneCall{Method: method, Params: content})
	if err != nil {
		self.drop(view)
		return self.failed(ctx, caller, err)
	}
	switch {
	case reply == nil || reply.Tune == nil:
		return errSidecarTuningAnswer
	case reply.Tune.Refusal == sidecar.HarnessTuneRefusalNone:
		return &sidecarReadError{state: SidecarReadUnavailable}
	case reply.Tune.Refusal != "":
		return sidecarTuningRefusalOf(reply.Tune.Refusal)
	case answer == nil:
		return nil
	}
	return json.Unmarshal(reply.Tune.Answer, answer)
}

// Why the computer wasn't reached, as the page tells it. caller is nil where this
// device can reach none.
func (self *sidecarTuningThere) failed(ctx context.Context, caller *sidecarHarnessCaller, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return sidecarTuningThereError(err, func() string {
		if caller == nil {
			return SidecarThreadLinkNotAnswering
		}
		return caller.threadLinkErrorId(ctx, self.device, "", "", err)
	})
}

func sidecarTuningThereError(err error, reach func() string) error {
	var readError *sidecarReadError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &readError), sidecarIsOffline(err):
		return err
	case sidecarHarnessErrorIs(err, sidecar.ErrHarnessTuneOutdated):
		return &sidecarReadError{state: SidecarReadUnavailable, id: SidecarTuningOldDevice, cause: err}
	}
	if id := reach(); id == SidecarThreadLinkDenied || id == SidecarThreadLinkStopped {
		return &sidecarReadError{id: id, cause: err}
	}
	return &sidecarReadError{id: SidecarThreadLinkNotAnswering, cause: err}
}

// The computer's models. Whether the person's settings are in use is this
// device's to say, for it writes them, and that computer hears of it later.
func (self *sidecarTuningThere) models(ctx context.Context) ([]*tuning.ModelView, error) {
	views := []*tuning.ModelView{}
	if err := self.ask(ctx, tuning.MethodModels, &tuning.Params{}, &views); err != nil {
		return nil, err
	}
	views = slices.DeleteFunc(views, func(view *tuning.ModelView) bool { return view == nil })
	mine, err := self.own.models(ctx)
	if err != nil {
		// theirs stand
		return views, nil
	}
	known := map[string]*tuning.ModelView{}
	for _, view := range mine {
		known[view.Model] = view
	}
	for i, view := range views {
		here := known[view.Model]
		if here == nil || sidecarTuningIdInUse(here) == sidecarTuningIdInUse(view) {
			// a model of a key there is in no list here, and settings that both know fit or don't as that computer has it
			continue
		}
		shown := *view
		shown.Tuned = here.Tuned
		views[i] = &shown
	}
	return views, nil
}

// The tuning whose settings the person uses for a model, "" for none.
func sidecarTuningIdInUse(view *tuning.ModelView) string {
	if view.Tuned == nil || view.Tuned.HarnessTunedRow == nil {
		return ""
	}
	return view.Tuned.TuningId
}

func (self *sidecarTuningThere) model(ctx context.Context, name string) (*tuning.ModelView, error) {
	views, err := self.models(ctx)
	if err != nil {
		return nil, err
	}
	return sidecarTunedModelIn(views, name), nil
}

func (self *sidecarTuningThere) estimate(ctx context.Context, model string) (*tuning.EstimateView, error) {
	view := &tuning.EstimateView{}
	if err := self.ask(ctx, tuning.MethodEstimate, &tuning.Params{Model: model}, view); err != nil {
		return nil, err
	}
	if view.Subject == nil || view.Estimate == nil {
		return nil, errSidecarTuningAnswer
	}
	return view, nil
}

// A result is sent, and a tuning removed, on the computer that ran it.
func (self *sidecarTuningThere) file(ctx context.Context, id string, withName bool) (*tuning.FileView, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarTuningThere) send(ctx context.Context, params *tuning.Params) (*sidecar.SupportSendAnswer, error) {
	return nil, &sidecarReadError{state: SidecarReadUnavailable}
}

func (self *sidecarTuningThere) act(ctx context.Context, method string, params *tuning.Params) error {
	self.again()
	switch method {
	case tuning.MethodBack:
		return self.own.act(ctx, method, params)
	case tuning.MethodUse:
		// written here, where the person pressed and, in a browser, their key is asked for. params has the model and the
		// settings that they were shown, and that computer's answer has to be the same.
		found := &tuning.RowView{}
		if err := self.ask(ctx, tuning.MethodRow, &tuning.Params{Id: params.Id}, found); err != nil {
			return err
		}
		if shown := params.Row; shown == nil || found.Row == nil || found.Model != params.Model || found.Row.TuningId != params.Id || found.Row.Settings != shown.Settings {
			return &sidecarTuningRefusal{reason: SidecarTuningChanged, detail: "that computer named other settings than those shown"}
		}
		return self.own.act(ctx, tuning.MethodUse, &tuning.Params{Model: found.Model, Row: found.Row})
	case tuning.MethodStart:
		named := *params
		named.Id = sidecar.NewId().String()
		params = &named
	case tuning.MethodStop, tuning.MethodGo:
	default:
		return &sidecarReadError{state: SidecarReadUnavailable}
	}
	err := self.ask(ctx, method, params, nil)
	self.readNow()
	return err
}

func (self *sidecarTuningThere) watch(ctx context.Context, tell func(status *tuning.StatusView)) {
	self.follow(1)
	defer self.follow(-1)
	params := &tuning.Params{}
	wait := self.settings.RetryMinInterval
	running, reached := false, true
	for ctx.Err() == nil {
		status := &tuning.StatusView{}
		interval := self.settings.IdleInterval
		if err := self.ask(ctx, tuning.MethodStatus, params, status); err != nil {
			if ctx.Err() != nil {
				return
			}
			if reached {
				tell(nil)
			}
			// a computer that began again counts its changes anew
			reached, params.After = false, nil
			interval = wait
			wait = min(2*wait, self.settings.RetryMaxInterval)
		} else {
			wait = self.settings.RetryMinInterval
			if params.After == nil || *params.After != status.Revision {
				tell(status)
				running = slices.ContainsFunc(status.Tunings, func(view *tuning.View) bool { return view != nil && view.State == tuning.StateRunning })
			}
			reached, params.After = true, &status.Revision
			if running {
				interval = self.settings.RunInterval
			}
		}
		pace := connect.NewPacedReconnect(interval)
		select {
		case <-ctx.Done():
			return
		case <-self.acted:
		case <-pace.After():
		}
	}
}

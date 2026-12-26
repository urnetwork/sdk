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
	settings *sidecarTuningThereSettings
	*sidecarHarnessHeldLink
	// the person did something there, so the tunings are read again at once
	acted chan struct{}
}

func newSidecarTuningThere(own sidecarTuningSource, device string, callerOf func() (*sidecarHarnessCaller, error), settings *sidecarTuningThereSettings) *sidecarTuningThere {
	return &sidecarTuningThere{own: own, settings: settings, sidecarHarnessHeldLink: newSidecarHarnessHeldLink(device, callerOf), acted: make(chan struct{}, 1)}
}

func (self *sidecarTuningThere) runs() bool {
	return true
}

func (self *sidecarTuningThere) pausesAway() bool {
	return false
}

// The person asks once more, so they may be asked too.
func (self *sidecarTuningThere) again() {
	self.askAgain()
	self.readNow()
}

func (self *sidecarTuningThere) readNow() {
	select {
	case self.acted <- struct{}{}:
	default:
	}
}

// Asks the computer's tuning once. What spends is never asked twice: where its
// answer is lost, the next read of the tunings shows what came of it.
func (self *sidecarTuningThere) ask(ctx context.Context, method string, params *tuning.Params, answer any) error {
	content, err := json.Marshal(params)
	if err != nil {
		return err
	}
	reply, caller, err := self.call(ctx, sidecar.HarnessRemoteTune, &sidecar.HarnessTuneCall{Method: method, Params: content})
	if err != nil {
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
	return sidecarTuningThereError(err, func() string { return self.reachErrorId(ctx, caller, err) })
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

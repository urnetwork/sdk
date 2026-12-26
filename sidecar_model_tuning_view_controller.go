//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tuning_view_controller.go -- the tuning of one model on its page
// (the core's DESIGN-THIRD-PASS.md, 55.9): what it costs, how far it is, what it
// found, whether the person uses it, and the page that sends a result.
//
// A computer with ur runs the tuning, and its daemon tells every change. An app
// that hosts its own Sidecar, as a phone's does, runs it itself. A page in a
// browser shows the person's settings in use and can go back. Every one of them
// can show the tuning of another computer of the person instead, and act on it.
// Every act names what the person saw: a tuning by its id, the file by its
// digest, the limit as it was typed.

import (
	"context"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/urnetwork/connect"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/tuning"
)

// Read.ErrorId for a computer whose ur is from before the tuning, and for another
// computer of the person that is from before tuning from here. The last is also a
// FailedReason: ur.io's page is from before the site's last release and has to be
// loaded again.
const (
	SidecarTuningOldUr     = "old_ur"
	SidecarTuningOldDevice = "old_device"
	SidecarTuningOldPage   = "old_page"
)

// What the person can do (SidecarModelTuningSnapshot.Act and FailedAct).
const (
	SidecarTuningActBegin  = "begin"
	SidecarTuningActStop   = "stop"
	SidecarTuningActGoOn   = "go_on"
	SidecarTuningActUse    = "use"
	SidecarTuningActGoBack = "go_back"
	SidecarTuningActSend   = "send"
	SidecarTuningActForget = "forget"
)

// Why an act was not done (SidecarModelTuningSnapshot.FailedReason).
const (
	// FailedDetail is the core's own line, "" for none
	SidecarTuningFailed  = "failed"
	SidecarTuningOffline = "offline"
	// what was shown is another one now: look again
	SidecarTuningChanged = "changed"
	// the limit is no amount, or not above what was used
	SidecarTuningLimitInvalid = "limit_invalid"
	SidecarTuningNotAllowed   = "not_allowed"
	// another tuning runs on that computer
	SidecarTuningBusy = "busy"
	// the other computer doesn't answer: what was asked may have reached it
	SidecarTuningUnreachable = "unreachable"
)

type SidecarModelTuningListener interface {
	ModelTuningChanged()
}

type sidecarModelTuningState struct {
	read sidecarRead
	// where a tuning can run, and whether it pauses while the person is away
	here       bool
	pausesAway bool
	// the other computer whose tuning this is, "" for this device, its name once it
	// is read, and whether it doesn't answer now
	deviceKey   string
	deviceRead  sidecarRead
	deviceName  string
	unreachable bool
	// the model as the list of models had it last, nil once it isn't there, and as
	// the page has it: one that is gone stands by its tuning here
	listed *tuning.ModelView
	model  *tuning.ModelView
	// the computer told its tunings: the model's newest, nil for none, and the
	// model of another one that runs, "" for none
	told         bool
	shown        *tuning.View
	busyModel    string
	busyProvider string

	startOpen bool
	startRead sidecarRead
	estimate  *tuning.EstimateView
	// the suggested limit, in the estimate's counting
	limit int64

	// the id of the tuning on the page that sends, "" while it is closed
	sendOpen string
	sendRead sidecarRead
	file     *tuning.FileView
	withName bool
	text     string
	// what the last Send asks or says
	asksSecret    bool
	secretClass   string
	asksNotice    bool
	refusalId     string
	refusalDetail string
	retryAtMillis int64

	act          string
	failedAct    string
	failedReason string
	failedDetail string
}

// The tuning of one model. Safe for concurrent use.
type SidecarModelTuningViewController struct {
	*sidecarView[sidecarModelTuningState]
	source         sidecarTuningSource
	name           string
	modelReader    *sidecarReader[sidecarModelTuningState, *tuning.ModelView]
	estimateReader *sidecarReader[sidecarModelTuningState, *tuning.EstimateView]
	fileReader     *sidecarReader[sidecarModelTuningState, *tuning.FileView]
	// nil on this device's page
	deviceReader *sidecarReader[sidecarModelTuningState, *SidecarTuningDevice]
	acts         sidecarViewSends
	// the newest that the computer told, for the view's goroutine alone. The
	// state has only what the page shows of it, so that what another model's
	// tuning does wakes no app
	status *tuning.StatusView
}

// The tuning of the model with this name, as the member signed in to api sees
// it. A name with an effort stands for the model. It ends with Close, or with
// the Sidecar.
func (self *Sidecar) OpenModelTuningViewController(api *Api, model string) *SidecarModelTuningViewController {
	source := newSidecarTuningSource(self, api)
	return newSidecarModelTuningViewController(self.ctx, source, source, model, defaultSidecarViewSettings())
}

// The same for the tuning on another computer of the person: deviceKey is the Key
// of one of SidecarTuningSnapshot.Devices, "" for this device.
func (self *Sidecar) OpenModelTuningViewControllerOn(api *Api, deviceKey string, model string) *SidecarModelTuningViewController {
	if deviceKey == "" {
		return self.OpenModelTuningViewController(api, model)
	}
	own := newSidecarTuningSource(self, api)
	devices := newSidecarTuningDevices(self, own)
	controller := newSidecarModelTuningViewController(self.ctx, own, devices.source(deviceKey), model, defaultSidecarViewSettings())
	controller.showDevice(deviceKey, devices)
	return controller
}

// Shows another computer's tuning. Before Start.
func (self *SidecarModelTuningViewController) showDevice(deviceKey string, devices sidecarTuningDevices) {
	self.change(func(state *sidecarModelTuningState) { state.deviceKey = deviceKey })
	self.deviceReader = &sidecarReader[sidecarModelTuningState, *SidecarTuningDevice]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelTuningState) *sidecarRead { return &state.deviceRead },
		read: func(ctx context.Context) (*SidecarTuningDevice, error) {
			listed, err := devices.list(ctx)
			if err != nil {
				return nil, err
			}
			for _, device := range listed.devices {
				if device.Key == deviceKey {
					return device, nil
				}
			}
			return nil, nil
		},
		set: func(state *sidecarModelTuningState, device *SidecarTuningDevice) bool {
			if device != nil {
				state.deviceName = device.Name
			}
			return device == nil
		},
	}
}

func newSidecarModelTuningViewController(ownerCtx context.Context, member sidecarViewMember, source sidecarTuningSource, name string, settings *sidecarViewSettings) *SidecarModelTuningViewController {
	self := &SidecarModelTuningViewController{source: source, name: name}
	self.sidecarView = newSidecarView(ownerCtx, settings, sidecarModelTuningState{here: source.runs(), pausesAway: source.pausesAway()}, sidecarViewHooks[sidecarModelTuningState]{
		member: member,
		left: func(state *sidecarModelTuningState) {
			state.read.hidden = SidecarReadNotAllowed
		},
		start: self.follow,
	})
	self.modelReader = &sidecarReader[sidecarModelTuningState, *tuning.ModelView]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelTuningState) *sidecarRead { return &state.read },
		read: func(ctx context.Context) (*tuning.ModelView, error) {
			return self.source.model(ctx, self.name)
		},
		set: func(state *sidecarModelTuningState, model *tuning.ModelView) bool {
			state.listed = model
			state.place(self.name, self.status)
			return state.model == nil
		},
	}
	self.estimateReader = &sidecarReader[sidecarModelTuningState, *tuning.EstimateView]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelTuningState) *sidecarRead { return &state.startRead },
		read: func(ctx context.Context) (*tuning.EstimateView, error) {
			model := self.current().model
			if model == nil {
				return nil, errSidecarTuningAnswer
			}
			return self.source.estimate(ctx, model.Model)
		},
		set: func(state *sidecarModelTuningState, estimate *tuning.EstimateView) bool {
			state.estimate = estimate
			state.limit = int64(estimate.Estimate.Limit.Runs)
			if estimate.Subject.Charged() {
				state.limit = sidecarTuningAmount(estimate.Estimate.Limit.NanoUsd)
			}
			return false
		},
	}
	self.fileReader = &sidecarReader[sidecarModelTuningState, *tuning.FileView]{
		view:   self.sidecarView,
		readOf: func(state *sidecarModelTuningState) *sidecarRead { return &state.sendRead },
		read: func(ctx context.Context) (*tuning.FileView, error) {
			state := self.current()
			return self.source.file(ctx, state.sendOpen, state.withName)
		},
		set: func(state *sidecarModelTuningState, file *tuning.FileView) bool {
			state.file = file
			return false
		},
	}
	return self
}

func (self *SidecarModelTuningViewController) AddListener(listener SidecarModelTuningListener) Sub {
	return self.listen(listener.ModelTuningChanged)
}

// Reads the model, and hears of its tunings until the view stops.
func (self *SidecarModelTuningViewController) follow() {
	self.source.again()
	if self.deviceReader != nil {
		self.deviceReader.ask(true)
	}
	self.modelReader.ask(true)
	// a read that was out as the view stopped
	if state := self.current(); state.startOpen && state.estimate == nil {
		self.estimateReader.ask(true)
	}
	if self.current().sendOpen != "" {
		self.fileReader.ask(true)
	}
	ctx, cancel := context.WithCancel(self.ctx)
	self.keep(newSub(cancel))
	go connect.HandleError(func() {
		self.source.watch(ctx, func(status *tuning.StatusView) {
			self.do(func() {
				if ctx.Err() == nil {
					self.told(status)
				}
			})
		})
	})
}

func (self *SidecarModelTuningViewController) told(status *tuning.StatusView) {
	if status == nil {
		self.change(func(state *sidecarModelTuningState) { state.unreachable = true })
		return
	}
	self.status = status
	wasUnreachable := self.current().unreachable
	self.change(func(state *sidecarModelTuningState) {
		state.unreachable = false
		if !state.read.answered {
			// the answer shows them
			return
		}
		state.place(self.name, status)
		state.read.empty = state.model == nil
	})
	if wasUnreachable {
		self.modelReader.ask(false)
	}
}

// Takes what the page of the model with this name shows out of the tunings where
// they run, which come newest first.
func (self *sidecarModelTuningState) place(name string, status *tuning.StatusView) {
	self.model = self.listed
	if self.listed == nil && status != nil {
		if i := slices.IndexFunc(status.Tunings, func(view *tuning.View) bool {
			return view != nil && view.Subject != nil && sidecarTunedModelIs(view.Subject.Model, name)
		}); 0 <= i {
			self.model = sidecarTuningGoneModel(status.Tunings[i])
		}
	}
	self.told, self.shown, self.busyModel, self.busyProvider = status != nil, nil, "", ""
	if status == nil || self.model == nil {
		return
	}
	for _, view := range status.Tunings {
		switch {
		case view == nil || view.Subject == nil:
		case view.Subject.Model != self.model.Model:
			if view.State == tuning.StateRunning {
				self.busyModel, self.busyProvider = view.Subject.Model, view.Subject.Provider
			}
		case self.shown == nil:
			self.shown = view
		}
	}
	if self.sendOpen != "" && (self.shown == nil || self.shown.Id.String() != self.sendOpen) {
		// it was forgotten, or tuned again
		self.closeSend()
	}
}

// Reads the model again, for the person's Retry or pull.
func (self *SidecarModelTuningViewController) Refresh() {
	self.do(func() {
		self.source.again()
		if self.deviceReader != nil {
			self.deviceReader.ask(true)
		}
		self.modelReader.ask(true)
	})
}

// Opens the form that starts a tuning, and reads what one costs now.
func (self *SidecarModelTuningViewController) OpenStart() {
	self.do(func() {
		if !self.current().canStart() {
			return
		}
		self.change(func(state *sidecarModelTuningState) {
			state.startOpen, state.startRead, state.estimate, state.limit = true, sidecarRead{}, nil, 0
			state.failedAct, state.failedReason, state.failedDetail = "", "", ""
		})
		self.estimateReader.ask(true)
	})
}

func (self *SidecarModelTuningViewController) CloseStart() {
	self.do(self.closeStart)
}

func (self *SidecarModelTuningViewController) closeStart() {
	self.estimateReader.drop()
	self.change(func(state *sidecarModelTuningState) {
		state.startOpen, state.startRead, state.estimate, state.limit = false, sidecarRead{}, nil, 0
	})
}

// Starts a tuning with the limit as the person typed it: dollars where Charged,
// else a number of runs.
func (self *SidecarModelTuningViewController) Begin(limitText string) {
	self.do(func() {
		state := self.current()
		if !state.startOpen || state.estimate == nil || !state.start().CanStart {
			return
		}
		limit, ok := sidecarTuningLimitOf(state.estimate.Subject.Charged(), limitText, 0)
		if !ok {
			self.fail(SidecarTuningActBegin, SidecarTuningLimitInvalid, "")
			return
		}
		self.make(SidecarTuningActBegin, tuning.MethodStart, &tuning.Params{Model: state.model.Model, Limit: limit, Shown: state.agreed(state.estimate.Estimate)}, self.closeStart)
	})
}

// What the person was shown that a tuning on another computer takes at most,
// which starts nothing that could take more. Nil on this device, whose estimate
// is its own, and for no estimate.
func (self *sidecarModelTuningState) agreed(estimate *tuning.Estimate) *tuning.Limit {
	if self.deviceKey == "" || estimate == nil {
		return nil
	}
	return &tuning.Limit{NanoUsd: estimate.MostNanoUsd, Runs: estimate.MostRuns}
}

// The limit a person typed, above what was used already.
func sidecarTuningLimitOf(charged bool, text string, used int64) (*tuning.Limit, bool) {
	if charged {
		amount, ok := parseSidecarUsd(text)
		if !ok || amount <= used {
			return nil, false
		}
		return &tuning.Limit{NanoUsd: uint64(amount)}, true
	}
	count, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil || count <= max(used, 0) || math.MaxInt32 < count {
		return nil, false
	}
	return &tuning.Limit{Runs: int(count)}, true
}

// Stops the tuning with this id. What it paid for is kept, and GoOn plays the
// rest.
func (self *SidecarModelTuningViewController) StopTuning(tuningId string) {
	self.do(func() {
		if self.beginOn(SidecarTuningActStop, tuningId, tuning.StateRunning) {
			self.make(SidecarTuningActStop, tuning.MethodStop, &tuning.Params{Id: tuningId}, nil)
		}
	})
}

// Goes on with a paused tuning. limitText is the new limit as the person typed
// it, "" to keep the one it has.
func (self *SidecarModelTuningViewController) GoOn(tuningId string, limitText string) {
	self.do(func() {
		if !self.current().isReached() || !self.beginOn(SidecarTuningActGoOn, tuningId, tuning.StatePaused) {
			return
		}
		state := self.current()
		shown := state.shown
		params := &tuning.Params{Id: tuningId, Shown: state.agreed(shown.Left)}
		if strings.TrimSpace(limitText) != "" || shown.Pause == tuning.PauseLimit {
			charged, used := shown.Subject.Charged(), int64(shown.Tries)
			if charged {
				used = sidecarTuningAmount(shown.SpentNanoUsd)
			}
			limit, ok := sidecarTuningLimitOf(charged, limitText, used)
			if !ok {
				self.fail(SidecarTuningActGoOn, SidecarTuningLimitInvalid, "")
				return
			}
			params.Limit = limit
		}
		self.make(SidecarTuningActGoOn, tuning.MethodGo, params, nil)
	})
}

// Uses the settings that this tuning found, on all the person's devices.
func (self *SidecarModelTuningViewController) Use(tuningId string) {
	self.do(func() {
		if !self.beginOn(SidecarTuningActUse, tuningId, tuning.StateDone) {
			return
		}
		params := &tuning.Params{Id: tuningId}
		if state := self.current(); state.deviceKey != "" && state.model != nil {
			// what the person was shown, for this device writes what another one says
			params.Model = state.model.Model
			params.Row = &sidecar.HarnessTunedRow{TuningId: tuningId, Settings: sidecarTuningFound(state.shown.Result)}
		}
		self.make(SidecarTuningActUse, tuning.MethodUse, params, nil)
	})
}

// Goes back to the release's settings from those of InUse.TuningId.
func (self *SidecarModelTuningViewController) GoBack(tuningId string) {
	self.do(func() {
		model := self.current().model
		if model == nil || model.Tuned == nil || model.Tuned.HarnessTunedRow == nil || model.Tuned.TuningId != tuningId {
			self.fail(SidecarTuningActGoBack, SidecarTuningChanged, "")
			return
		}
		self.make(SidecarTuningActGoBack, tuning.MethodBack, &tuning.Params{Model: model.Model}, nil)
	})
}

// Removes a tuning that does not run, with its runs, from this computer.
// Settings in use stay in use.
func (self *SidecarModelTuningViewController) Forget(tuningId string) {
	self.do(func() {
		if self.current().deviceKey != "" {
			return
		}
		if self.beginOn(SidecarTuningActForget, tuningId, tuning.StatePaused, tuning.StateDone, tuning.StateEnded) {
			self.make(SidecarTuningActForget, tuning.MethodForget, &tuning.Params{Id: tuningId}, nil)
		}
	})
}

// Whether the tuning shown is the one the person acted on, in a state for it.
func (self *SidecarModelTuningViewController) beginOn(act string, tuningId string, states ...tuning.State) bool {
	shown := self.current().shown
	if shown == nil || shown.Id.String() != tuningId || !slices.Contains(states, shown.State) {
		self.fail(act, SidecarTuningChanged, "")
		return false
	}
	return true
}

// Makes one act, alone: a second one while it is under way does nothing, as its
// button says. done runs once it is made, nil for nothing.
func (self *SidecarModelTuningViewController) make(act string, method string, params *tuning.Params, done func()) {
	if !self.begin(act) {
		return
	}
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (struct{}, error) {
		return struct{}{}, self.source.act(ctx, method, params)
	}, func(_ struct{}, err error) {
		if err != nil {
			self.failed(act, err)
			return
		}
		self.change(func(state *sidecarModelTuningState) { state.act = "" })
		if done != nil {
			done()
		}
		self.modelReader.ask(false)
	})
}

func (self *SidecarModelTuningViewController) begin(act string) bool {
	if self.current().act != "" {
		return false
	}
	self.change(func(state *sidecarModelTuningState) {
		state.act = act
		state.failedAct, state.failedReason, state.failedDetail = "", "", ""
	})
	return true
}

// Ends the act that is under way and says why it was not done, in one step: a page that
// sees it end without a failure takes it for done.
func (self *SidecarModelTuningViewController) failed(act string, err error) {
	reason, detail := sidecarTuningFailure(err)
	self.change(func(state *sidecarModelTuningState) {
		state.act = ""
		state.failedAct, state.failedReason, state.failedDetail = act, reason, detail
	})
	// what is so now, whoever made it so
	self.modelReader.ask(false)
}

func sidecarTuningFailure(err error) (reason string, detail string) {
	var readError *sidecarReadError
	var refusal *sidecarControlError
	var there *sidecarTuningRefusal
	switch {
	case errors.As(err, &there):
		return there.reason, sidecarShownText(there.detail)
	case errors.Is(err, errSidecarViewLeft), errors.As(err, &readError) && (readError.state == SidecarReadNotAllowed || readError.id == SidecarThreadLinkDenied):
		return SidecarTuningNotAllowed, ""
	case readError != nil && (readError.id == SidecarThreadLinkNotAnswering || readError.id == SidecarThreadLinkStopped):
		return SidecarTuningUnreachable, ""
	case readError != nil && readError.id == SidecarTuningOldPage:
		return SidecarTuningOldPage, ""
	case sidecarIsOffline(err):
		return SidecarTuningOffline, ""
	case errors.As(err, &refusal):
		return SidecarTuningFailed, sidecarShownText(refusal.Message)
	}
	return SidecarTuningFailed, ""
}

func (self *SidecarModelTuningViewController) fail(act string, reason string, detail string) {
	self.change(func(state *sidecarModelTuningState) {
		if state.act != "" {
			// another act is under way, and its outcome is the one to tell
			return
		}
		state.failedAct, state.failedReason, state.failedDetail = act, reason, detail
	})
}

// Takes away the line about the last act that was not done.
func (self *SidecarModelTuningViewController) ClearFailed() {
	self.do(func() {
		self.change(func(state *sidecarModelTuningState) {
			state.failedAct, state.failedReason, state.failedDetail = "", "", ""
		})
	})
}

// Whether a tuning has no result and what it measured can still be sent: a change
// ended it, or it waits for the person after an update (the core's
// DESIGN-COMPUTE.md, 55.9).
func sidecarTuningIsUnfinished(shown *tuning.View) bool {
	return 0 < shown.Runs && (shown.State == tuning.StateEnded || shown.State == tuning.StatePaused && shown.Updated)
}

// Opens the page that sends the result of a tuning, or what one without a result
// measured (Unfinished), with all that goes.
func (self *SidecarModelTuningViewController) OpenSend(tuningId string) {
	self.do(func() {
		states := []tuning.State{tuning.StateDone}
		if shown := self.current().shown; shown != nil && sidecarTuningIsUnfinished(shown) {
			states = append(states, shown.State)
		}
		if self.current().deviceKey != "" || !self.beginOn(SidecarTuningActSend, tuningId, states...) {
			return
		}
		self.change(func(state *sidecarModelTuningState) {
			state.closeSend()
			state.sendOpen = tuningId
			state.failedAct, state.failedReason, state.failedDetail = "", "", ""
		})
		self.fileReader.ask(true)
	})
}

func (self *SidecarModelTuningViewController) CloseSend() {
	self.do(func() {
		self.fileReader.drop()
		self.change((*sidecarModelTuningState).closeSend)
	})
}

func (self *sidecarModelTuningState) closeSend() {
	self.sendOpen, self.sendRead, self.file, self.withName, self.text = "", sidecarRead{}, nil, false, ""
	self.clearSent()
}

// What the last Send asked or said is over.
func (self *sidecarModelTuningState) clearSent() {
	self.asksSecret, self.secretClass, self.asksNotice = false, "", false
	self.refusalId, self.refusalDetail, self.retryAtMillis = SidecarSupportRefusedNone, "", 0
}

// Whether the model's own name goes along (Send.OwnName). The file is read
// again, for the person to see it as it goes.
func (self *SidecarModelTuningViewController) SetWithName(withName bool) {
	self.do(func() {
		state := self.current()
		if state.sendOpen == "" || state.withName == withName || state.act == SidecarTuningActSend {
			return
		}
		self.change(func(state *sidecarModelTuningState) {
			state.withName = withName
			state.clearSent()
		})
		self.fileReader.ask(true)
	})
}

// The person's own message beside the file, "" for the one shown.
func (self *SidecarModelTuningViewController) SetSendText(text string) {
	self.do(func() {
		if self.current().sendOpen == "" || self.current().act == SidecarTuningActSend {
			return
		}
		self.change(func(state *sidecarModelTuningState) {
			state.text = text
			state.clearSent()
		})
	})
}

// Sends the file with this digest and the message to Support.
func (self *SidecarModelTuningViewController) Send(digest string) {
	self.do(func() { self.send(digest, false) })
}

// The same, once the person said that what looks like a secret is none.
func (self *SidecarModelTuningViewController) SendAnyway(digest string) {
	self.do(func() {
		if self.current().asksSecret {
			self.send(digest, true)
		}
	})
}

func (self *SidecarModelTuningViewController) send(digest string, secretConfirmed bool) {
	state := self.current()
	if state.sendOpen == "" || state.file == nil || state.sendRead.refreshing || state.asksSecret != secretConfirmed {
		return
	}
	if state.file.Sha256 != digest {
		self.fail(SidecarTuningActSend, SidecarTuningChanged, "")
		return
	}
	if !self.begin(SidecarTuningActSend) {
		return
	}
	tuningId := state.sendOpen
	params := &tuning.Params{Id: tuningId, WithName: state.withName, Text: strings.TrimSpace(state.text), Sha256: digest, SecretConfirmed: secretConfirmed}
	self.change((*sidecarModelTuningState).clearSent)
	sidecarViewSend(self.sidecarView, &self.acts, func(ctx context.Context) (*sidecar.SupportSendAnswer, error) {
		return self.source.send(ctx, params)
	}, func(answer *sidecar.SupportSendAnswer, err error) {
		self.sent(tuningId, answer, err)
	})
}

func (self *SidecarModelTuningViewController) sent(tuningId string, answer *sidecar.SupportSendAnswer, err error) {
	var refusal *sidecarControlError
	var readError *sidecarReadError
	switch {
	case errors.Is(err, errSidecarViewLeft):
		self.change(func(state *sidecarModelTuningState) { state.act = "" })
		return
	case errors.As(err, &refusal), errors.As(err, &readError), errors.Is(err, errSidecarRemoteNotSent):
		// nothing went
		self.failed(SidecarTuningActSend, err)
		if !self.stopped && self.current().sendOpen == tuningId {
			self.fileReader.ask(false)
		}
		return
	}
	self.change(func(state *sidecarModelTuningState) { state.act = "" })
	if self.current().sendOpen != tuningId {
		// the person closed the page meanwhile: Support's own screen says what came of it
		return
	}
	self.change(func(state *sidecarModelTuningState) {
		switch {
		case err != nil || answer == nil || answer.Result == nil && answer.Refusal == "":
			state.refusalId = SidecarSupportRefusedUnknown
		case answer.Refusal == "":
			state.closeSend()
		case answer.Refusal == sidecarSupportRefusedSecret:
			state.asksSecret = true
			if answer.Refused != nil {
				state.secretClass = answer.Refused.SecretClass
			}
		case answer.Refusal == sidecarSupportRefusedNotice:
			state.asksNotice = true
		default:
			state.refusalId, state.refusalDetail = sidecarSupportRefusal(answer.Refusal, answer.Detail)
			state.retryAtMillis = sidecarTuningRetryAt(answer.Refused, time.Now())
		}
	})
}

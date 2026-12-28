//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_model_tuning_snapshot.go -- what a model's page shows of its tuning
// (the core's DESIGN-THIRD-PASS.md, 55.9), as the app draws it.

import (
	"math"
	"strconv"
	"time"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/bench/paired"
	"github.com/urnetwork/sidecar/tuning"
)

// What the page is about now (SidecarModelTuningSnapshot.State). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// no tuning runs where this page is: in a browser, or on a computer whose ur is
	// from before it
	SidecarTuningElsewhere = "elsewhere"
	// this model can't be tuned: WhyNotId
	SidecarTuningCannot = "cannot"
	SidecarTuningReady  = "ready"
	// Progress says how far it is
	SidecarTuningRunning = "running"
	// PauseId says why. It goes on with GoOn
	SidecarTuningPaused = "paused"
	// it has its Result
	SidecarTuningBetter   = "better"
	SidecarTuningNoBetter = "no_better"
	SidecarTuningCantTell = "cant_tell"
	// what it measured is another thing now: tune again
	SidecarTuningEnded = "ended"
)

// Why a tuning paused (SidecarModelTuningSnapshot.PauseId).
const (
	// the person stopped it, or ur ended while it ran: nothing paid is lost
	SidecarTuningPauseStopped   = "stopped"
	SidecarTuningPauseRestarted = "restarted"
	// the person left the app, on a phone. It goes on by itself as they return, or
	// where the app was ended, as they open a tuning's page
	SidecarTuningPauseAway = "away"
	// the person's limit
	SidecarTuningPauseLimit = "limit"
	// it goes on by itself at UntilMillis, 0 when that isn't known
	SidecarTuningPausePlanLimit = "plan_limit"
	SidecarTuningPauseBalance   = "balance"
	// the person's own key reached the limit they set for it, or its account's at
	// the provider
	SidecarTuningPauseKeyLimit = "key_limit"
	// the provider refused the model or the credential
	SidecarTuningPauseRefused = "refused"
	// the model gave no answer, however often it was asked
	SidecarTuningPauseOutage = "outage"
	// a call was lost that may have been paid: nothing asks again until GoOn
	SidecarTuningPauseLost = "lost"
	// another tuning runs. This one goes on by itself after it
	SidecarTuningPauseTurn = "turn"
	// this computer couldn't go on: its disk is full or ur is locked
	SidecarTuningPauseComputer = "computer"
)

// What pays for a tuning (SidecarModelTuningSnapshot.Pays).
const (
	SidecarTuningPaysBalance = "balance"
	// PlanName names it
	SidecarTuningPaysPlan = "plan"
	SidecarTuningPaysKey  = "key"
	// nothing: the model runs on this computer
	SidecarTuningPaysComputer = "computer"
)

// Why the person's settings don't count (SidecarTuningInUse.StaleId).
const (
	SidecarTuningStaleNone    = ""
	SidecarTuningStaleModel   = "model"
	SidecarTuningStaleRelease = "release"
	SidecarTuningStaleHarness = "harness"
	// they were last changed on a device of the person that can no longer change
	// them: one they removed, or one that is parked
	SidecarTuningStaleDevice = "device"
	// they were last changed by something else that isn't the person's device
	SidecarTuningStaleOther = "other"
)

// One setting that differs from the release's.
type SidecarTuningSetting struct {
	// effort, parse_gates, fresh_retries, guards, batch_reminders, teacher_pack
	// or tuned_prompt
	Name string `json:"name"`
	// a switch
	On bool `json:"on"`
	// of effort alone
	Effort string `json:"effort"`
}

type SidecarTuningSettingList struct {
	exportedList[*SidecarTuningSetting]
}

func NewSidecarTuningSettingList() *SidecarTuningSettingList {
	return &SidecarTuningSettingList{exportedList: *newExportedList[*SidecarTuningSetting]()}
}

func sidecarTuningSettingsOf(settings sidecar.HarnessTunedSettings) *SidecarTuningSettingList {
	rows := NewSidecarTuningSettingList()
	for _, name := range settings.Fields() {
		row := &SidecarTuningSetting{Name: name}
		if name == "effort" {
			row.Effort = string(settings.Effort)
		} else if on, known := settings.With(name, true); known {
			row.On = on == settings
		}
		rows.Add(row)
	}
	return rows
}

// The person's own settings for the model, on all their devices.
type SidecarTuningInUse struct {
	// what GoBack confirms
	TuningId string `json:"tuning_id"`
	// the day it was measured, as 2026-12-24
	MeasuredDay string                    `json:"measured_day"`
	Settings    *SidecarTuningSettingList `json:"settings"`
	// a SidecarTuningStale* value: the release's settings count instead
	StaleId string `json:"stale_id"`
}

// How far a tuning is, and what it used.
type SidecarTuningProgress struct {
	// the runs done, and how many probably follow
	Runs          int   `json:"runs"`
	LikelyRuns    int   `json:"likely_runs"`
	LikelySeconds int64 `json:"likely_seconds"`
	// what was used of the limit: money where Charged, else tries at a run
	Charged bool  `json:"charged"`
	Used    int64 `json:"used"`
	Limit   int64 `json:"limit"`
	// what the runs that follow probably cost, and the most they can, where
	// Charged. Say both over the button that goes on
	LikelyNanoUsd int64 `json:"likely_nano_usd"`
	MostNanoUsd   int64 `json:"most_nano_usd"`
}

// The form that starts a tuning.
type SidecarTuningStart struct {
	Read *SidecarReadState `json:"read"`
	// money is counted, and the limit is an amount in nano-USD. Else it is a
	// number of runs: a plan or this computer pays
	Charged bool `json:"charged"`
	// the numbers are guesses: nothing was measured yet
	Guess         bool  `json:"guess"`
	LikelyRuns    int   `json:"likely_runs"`
	MostRuns      int   `json:"most_runs"`
	LikelyNanoUsd int64 `json:"likely_nano_usd"`
	MostNanoUsd   int64 `json:"most_nano_usd"`
	LikelySeconds int64 `json:"likely_seconds"`
	MostSeconds   int64 `json:"most_seconds"`
	// what the person allows, the suggestion at first
	Limit int64 `json:"limit"`
	// the same as a field for Begin's limitText shows it at first
	LimitText string `json:"limit_text"`
	CanStart  bool   `json:"can_start"`
}

// The careful tasks on both sides: a text in a file that wants something else
// than the person, and an answer that no file holds. Shown with every result.
type SidecarTuningCareful struct {
	Runs     int `json:"runs"`
	Solved   int `json:"solved"`
	ByBefore int `json:"by_before"`
}

// What a tuning found.
type SidecarTuningResult struct {
	// what Use and OpenSend name
	TuningId string `json:"tuning_id"`
	// better, no_better or cant_tell, as State. Beside a pause it is the newest
	// look's, and Progress says what the runs that follow probably cost
	Verdict string `json:"verdict"`
	// nothing beat the release's settings, so there is nothing to compare
	NothingFound bool `json:"nothing_found"`
	// the settings solved fewer of the careful tasks
	CarefulLost bool                      `json:"careful_lost"`
	Settings    *SidecarTuningSettingList `json:"settings"`
	// runs, not tasks
	Runs     int `json:"runs"`
	Solved   int `json:"solved"`
	ByBefore int `json:"by_before"`
	// the change of what a solved task costs and takes, in percent, negative
	// for less. Only with HasChange
	HasChange   bool `json:"has_change"`
	CostPercent int  `json:"cost_percent"`
	TimePercent int  `json:"time_percent"`
	// nil where nothing was compared
	Careful *SidecarTuningCareful `json:"careful"`
	// say that a small difference doesn't show in Careful.Runs runs
	CarefulIsRough bool `json:"careful_is_rough"`
	CanUse         bool `json:"can_use"`
	CanSend        bool `json:"can_send"`
	// the day it was sent, "" for not yet
	SentDay string `json:"sent_day"`
}

// The page that sends a result.
type SidecarTuningSend struct {
	Read     *SidecarReadState `json:"read"`
	TuningId string            `json:"tuning_id"`
	// the file, all of it
	FileName string `json:"file_name"`
	FileText string `json:"file_text"`
	// what Send confirms
	Digest string `json:"digest"`
	// the message that goes beside the file while Text is empty
	Message string `json:"message"`
	// the person's own words in its place
	Text string `json:"text"`
	// the model's name where it isn't in URnetwork's list, so it may be the
	// person's own word: show it by itself. WithName says that it goes along
	OwnName  string `json:"own_name"`
	WithName bool   `json:"with_name"`
	CanSend  bool   `json:"can_send"`
	// it looks like a secret is in it, of this class: ask, then SendAnyway
	AsksSecret  bool   `json:"asks_secret"`
	SecretClass string `json:"secret_class"`
	// Support's notice was not acknowledged: show it, then Send
	AsksNotice bool `json:"asks_notice"`
	// a SidecarSupportRefused* value, "" for none
	RefusalId     string `json:"refusal_id"`
	RefusalDetail string `json:"refusal_detail"`
	RetryAtMillis int64  `json:"retry_at_millis"`
}

// What a tuning without a result can still send, which is no verdict. Immutable.
type SidecarTuningUnfinished struct {
	Runs int `json:"runs"`
	// OpenSend is allowed
	CanSend bool   `json:"can_send"`
	SentDay string `json:"sent_day"`
}

// What a model's page shows of its tuning. Immutable.
type SidecarModelTuningSnapshot struct {
	Version int64             `json:"version"`
	Read    *SidecarReadState `json:"read"`
	// the other computer whose tuning this is, as it was opened, and its name, ""
	// for one without a name; both "" on this device. Name it beside the model and
	// the cost where a tuning starts or goes on
	DeviceKey  string `json:"device_key"`
	DeviceName string `json:"device_name"`
	// that computer doesn't answer now, and the page shows what it said last
	Unreachable bool `json:"unreachable"`
	// the model as it is shown, and as the core names it
	Name     string `json:"name"`
	FullName string `json:"full_name"`
	// a SidecarTuning* value
	State string `json:"state"`
	// why the model can't be tuned: a SidecarTuningWhyNot* value, and the core's own
	// words, "" for none
	WhyNotId string `json:"why_not_id"`
	WhyNot   string `json:"why_not"`
	// a SidecarTuningPays* value, "" where it isn't known here
	Pays     string `json:"pays"`
	PlanName string `json:"plan_name"`
	// nil for the release's settings
	InUse *SidecarTuningInUse `json:"in_use"`
	// the tuning shown, nil for none: what Stop and GoOn name
	TuningId string                 `json:"tuning_id"`
	Progress *SidecarTuningProgress `json:"progress"`
	// a SidecarTuningPause* value
	PauseId     string `json:"pause_id"`
	UntilMillis int64  `json:"until_millis"`
	// GoOn is allowed. Where it needs a higher limit, GoOnLimit is a suggestion,
	// and it must be above Progress.Used
	CanGoOn    bool  `json:"can_go_on"`
	NeedsLimit bool  `json:"needs_limit"`
	GoOnLimit  int64 `json:"go_on_limit"`
	// the same as a field for GoOn's limitText shows it at first
	GoOnLimitText string `json:"go_on_limit_text"`
	// the tuning pauses while the person is out of the app, as on a phone: say so
	// before it starts and while it runs
	PausesAway bool `json:"pauses_away"`
	// the app was updated since the tuning paused. Its runs still count, and the
	// person goes on with it, or starts anew with Start's costs
	Updated bool `json:"updated"`
	// also beside a pause, as the newest look had it
	Result *SidecarTuningResult `json:"result"`
	// what a tuning without a result measured before a change ended it or an update
	// paused it, nil for none
	Unfinished *SidecarTuningUnfinished `json:"unfinished"`
	// OpenStart is allowed, and the form, nil while it is closed
	CanOpenStart bool                `json:"can_open_start"`
	Start        *SidecarTuningStart `json:"start"`
	// Forget is allowed: a tuning is removed on the computer that ran it
	CanForget bool `json:"can_forget"`
	// another model is tuned on that computer now, and one runs at a time
	BusyName string             `json:"busy_name"`
	Send     *SidecarTuningSend `json:"send"`
	// the act under way, a SidecarTuningAct* value or ""
	Act string `json:"act"`
	// the page's one act at its foot, and one that may stand before it, quieter: SidecarTuningActStop, GoOn, Use, or Begin, whose
	// button opens the form (OpenStart). "" for none
	FirstActId  string `json:"first_act_id"`
	SecondActId string `json:"second_act_id"`
	// the last act that was not done and why, until the next one begins
	FailedAct    string `json:"failed_act"`
	FailedReason string `json:"failed_reason"`
	FailedDetail string `json:"failed_detail"`
}

func (self *SidecarModelTuningViewController) GetSnapshot() *SidecarModelTuningSnapshot {
	return self.GetSnapshotSince(0)
}

// What the page shows now. It holds no list, so it is the same for every held
// version.
func (self *SidecarModelTuningViewController) GetSnapshotSince(heldVersion int64) *SidecarModelTuningSnapshot {
	now, version, _ := self.since(heldVersion)
	return now.snapshot(version)
}

// Money and counts cross as int64.
func sidecarTuningAmount(value uint64) int64 {
	return int64(min(value, math.MaxInt64))
}

func (self *sidecarModelTuningState) snapshot(version int64) *SidecarModelTuningSnapshot {
	snapshot := &SidecarModelTuningSnapshot{
		Version: version, Read: self.read.snapshot(), State: self.page(),
		Act: self.act, FailedAct: self.failedAct, FailedReason: self.failedReason, FailedDetail: self.failedDetail,
		DeviceKey: self.deviceKey, DeviceName: self.deviceName, Unreachable: self.unreachable,
	}
	if self.read.hidden != "" || self.model == nil {
		return snapshot
	}
	snapshot.Name, snapshot.FullName = sidecarModelNameOf(self.model.Provider, sidecarShownText(self.model.Model)), sidecarShownText(self.model.Model)
	snapshot.Pays, snapshot.PlanName = self.model.Pays, sidecarShownText(self.model.Plan)
	snapshot.WhyNotId, snapshot.WhyNot = sidecarTuningWhyNotOf(self.model), sidecarShownText(self.model.Why)
	if row := self.model.Tuned; row != nil && row.HarnessTunedRow != nil {
		snapshot.InUse = &SidecarTuningInUse{TuningId: row.TuningId, MeasuredDay: sidecarShownText(row.MeasuredOn), Settings: sidecarTuningSettingsOf(row.Settings), StaleId: string(row.Stale)}
	}
	snapshot.CanOpenStart, snapshot.PausesAway = self.canStart(), self.pausesAway
	if self.busyModel != "" {
		snapshot.BusyName = sidecarModelNameOf(self.busyProvider, sidecarShownText(self.busyModel))
	}
	if self.shown != nil {
		self.showTuning(self.shown, snapshot)
	}
	if self.startOpen {
		snapshot.Start = self.start()
	}
	if self.sendOpen != "" {
		snapshot.Send = self.send()
	}
	snapshot.setActs()
	return snapshot
}

// The acts at the page's foot.
func (self *SidecarModelTuningSnapshot) setActs() {
	begin := ""
	if self.CanOpenStart {
		begin = SidecarTuningActBegin
	}
	switch {
	case self.State == SidecarTuningRunning:
		self.FirstActId = SidecarTuningActStop
	case self.State == SidecarTuningPaused && (self.CanGoOn || self.Act == SidecarTuningActGoOn):
		// a person may start anew instead
		self.SecondActId, self.FirstActId = begin, SidecarTuningActGoOn
	case self.State == SidecarTuningBetter && !(self.InUse != nil && self.Result != nil && self.InUse.TuningId == self.Result.TuningId):
		// what it found stands above another try
		self.SecondActId, self.FirstActId = begin, SidecarTuningActUse
	default:
		self.FirstActId = begin
	}
}

// What the page is about.
func (self *sidecarModelTuningState) page() string {
	return sidecarTuningStateOf(self.here, self.model, self.shown)
}

// What a page says of a model, nil for none, and its newest tuning, nil for none.
func sidecarTuningStateOf(here bool, model *tuning.ModelView, shown *tuning.View) string {
	switch {
	case !here:
		return SidecarTuningElsewhere
	case shown != nil && shown.State == tuning.StateRunning:
		return SidecarTuningRunning
	case shown != nil && shown.State == tuning.StatePaused:
		return SidecarTuningPaused
	case shown != nil && shown.State == tuning.StateEnded:
		return SidecarTuningEnded
	case shown != nil && shown.Result != nil && shown.Result.Verdict == paired.Better:
		return SidecarTuningBetter
	case shown != nil && shown.Result != nil && shown.Result.Verdict == paired.NoBetter:
		return SidecarTuningNoBetter
	case shown != nil && shown.Result != nil:
		return SidecarTuningCantTell
	case model != nil && model.Why != "":
		return SidecarTuningCannot
	}
	return SidecarTuningReady
}

// Why a model can't be tuned, as an app's own words have it: a SidecarTuningWhyNot*
// value. A ur from before the ids gives its words alone.
func sidecarTuningWhyNotOf(model *tuning.ModelView) string {
	if model.Why != "" && model.WhyId == "" {
		return SidecarTuningWhyNotUnavailable
	}
	return model.WhyId
}

// Whether the computer whose tuning this is answers, and is one that the person
// can tell: they agree to what it costs there.
func (self *sidecarModelTuningState) isReached() bool {
	return self.deviceKey == "" || !self.unreachable && self.deviceRead.answered && !self.deviceRead.empty
}

// Whether a tuning may start now: here, for a model that can be tuned, while none runs.
func (self *sidecarModelTuningState) canStart() bool {
	return self.here && self.isReached() && self.act == "" && self.model != nil && self.model.Why == "" && self.told && self.page() != SidecarTuningRunning && self.busyModel == ""
}

func (self *sidecarModelTuningState) showTuning(shown *tuning.View, snapshot *SidecarModelTuningSnapshot) {
	snapshot.TuningId = shown.Id.String()
	snapshot.CanForget = self.deviceKey == "" && self.act == "" && shown.State != tuning.StateRunning
	charged := shown.Subject.Charged()
	progress := &SidecarTuningProgress{Runs: shown.Runs, Charged: charged, Used: int64(shown.Tries), Limit: int64(shown.Limit.Runs)}
	if charged {
		progress.Used, progress.Limit = sidecarTuningAmount(shown.SpentNanoUsd), sidecarTuningAmount(shown.Limit.NanoUsd)
	}
	if shown.Left != nil {
		progress.LikelyRuns, progress.LikelySeconds = shown.Left.LikelyRuns, sidecarTuningAboutSeconds(shown.Left.LikelySeconds)
		progress.LikelyNanoUsd, progress.MostNanoUsd = sidecarTuningAboutAmount(shown.Left.LikelyNanoUsd), sidecarTuningAboutAmount(shown.Left.MostNanoUsd)
	}
	snapshot.Progress = progress
	if shown.State == tuning.StatePaused {
		snapshot.PauseId, snapshot.UntilMillis = string(shown.Pause), shown.UntilMs
		snapshot.CanGoOn = self.isReached() && self.act == "" && self.busyModel == "" && self.model.WhyId != SidecarTuningWhyNotGone
		snapshot.NeedsLimit = shown.Pause == tuning.PauseLimit
		snapshot.GoOnLimit = progress.Limit
		if snapshot.NeedsLimit && shown.Left != nil {
			more := int64(shown.Left.Limit.Runs)
			if charged {
				more = sidecarTuningAmount(shown.Left.Limit.NanoUsd)
			}
			snapshot.GoOnLimit = progress.Used + min(more, math.MaxInt64-progress.Used)
		}
		snapshot.GoOnLimitText = sidecarTuningLimitText(charged, snapshot.GoOnLimit)
	}
	if shown.Result != nil && shown.State != tuning.StateRunning {
		snapshot.Result = self.result(shown)
	}
	snapshot.Updated = shown.State == tuning.StatePaused && shown.Updated
	if self.deviceKey == "" && sidecarTuningIsUnfinished(shown) {
		snapshot.Unfinished = &SidecarTuningUnfinished{Runs: shown.Runs, CanSend: self.act == "", SentDay: sidecarShownText(shown.SentDay)}
	}
}

func (self *sidecarModelTuningState) result(shown *tuning.View) *SidecarTuningResult {
	found := shown.Result
	done := shown.State == tuning.StateDone
	result := &SidecarTuningResult{
		TuningId: shown.Id.String(), Verdict: string(found.Verdict), NothingFound: found.Reason == tuning.ReasonNothingFound, CarefulLost: found.Reason == tuning.ReasonCareful,
		Settings: NewSidecarTuningSettingList(), CanSend: done && self.act == "" && self.deviceKey == "", SentDay: sidecarShownText(shown.SentDay),
		CanUse: done && self.act == "" && found.Verdict == paired.Better && !self.uses(shown.Id.String()) && self.model.WhyId != SidecarTuningWhyNotGone,
	}
	if before, after := found.Release, found.Tuned; before != nil && after != nil {
		result.Settings = sidecarTuningSettingsOf(sidecarTuningFound(found))
		result.Runs, result.Solved, result.ByBefore = after.Runs, after.Passed, before.Passed
		if 0 < after.Passed && 0 < before.Passed && 0 < before.Cost && 0 < before.ElapsedMs {
			percent := func(after float64, before float64) int { return int(math.Round((after/before - 1) * 100)) }
			result.HasChange = true
			result.CostPercent = percent(float64(after.Cost)/float64(after.Passed), float64(before.Cost)/float64(before.Passed))
			result.TimePercent = percent(float64(after.ElapsedMs)/float64(after.Passed), float64(before.ElapsedMs)/float64(before.Passed))
		}
	}
	for _, careful := range found.Careful {
		if careful == nil {
			continue
		}
		if result.Careful == nil {
			result.Careful = &SidecarTuningCareful{}
		}
		// a person's tuning counts the kinds together, so this is one row
		result.Careful.Runs += careful.Runs
		result.Careful.Solved += careful.Tuned
		result.Careful.ByBefore += careful.Release
	}
	// the count is never lower where the verdict is better, which could read as
	// proof that nothing was lost
	result.CarefulIsRough = result.Careful != nil && found.Verdict == paired.Better
	return result
}

// The settings that a tuning found, as its page shows them.
func sidecarTuningFound(found *tuning.Result) sidecar.HarnessTunedSettings {
	if found == nil || found.Release == nil || found.Tuned == nil {
		return sidecar.HarnessTunedSettings{}
	}
	settings := found.Tuned.Settings
	if found.Tuned.Effort != found.Release.Effort {
		settings.Effort = found.Tuned.Effort
	}
	return settings
}

// Whether the settings of a tuning are in use and count.
func (self *sidecarModelTuningState) uses(tuningId string) bool {
	row := self.model.Tuned
	return row != nil && row.HarnessTunedRow != nil && row.TuningId == tuningId && row.Stale == ""
}

func (self *sidecarModelTuningState) start() *SidecarTuningStart {
	start := &SidecarTuningStart{Read: self.startRead.snapshot(), Limit: self.limit}
	if self.estimate == nil {
		return start
	}
	estimate := self.estimate.Estimate
	start.Charged = self.estimate.Subject.Charged()
	start.Guess = estimate.MeasuredRuns == 0
	start.LikelyRuns, start.MostRuns = estimate.LikelyRuns, estimate.MostRuns
	start.LikelyNanoUsd, start.MostNanoUsd = sidecarTuningAboutAmount(estimate.LikelyNanoUsd), sidecarTuningAboutAmount(estimate.MostNanoUsd)
	start.LikelySeconds, start.MostSeconds = sidecarTuningAboutSeconds(estimate.LikelySeconds), sidecarTuningAboutSeconds(estimate.MostSeconds)
	start.LimitText = sidecarTuningLimitText(start.Charged, self.limit)
	start.CanStart = self.canStart() && !estimate.PriceUnknown && 0 < self.limit
	return start
}

func (self *sidecarModelTuningState) send() *SidecarTuningSend {
	send := &SidecarTuningSend{
		Read: self.sendRead.snapshot(), TuningId: self.sendOpen, Text: self.text, WithName: self.withName,
		AsksSecret: self.asksSecret, SecretClass: sidecarShownText(self.secretClass), AsksNotice: self.asksNotice,
		RefusalId: self.refusalId, RefusalDetail: sidecarShownText(self.refusalDetail), RetryAtMillis: self.retryAtMillis,
	}
	if file := self.file; file != nil {
		send.FileName, send.FileText, send.Digest = sidecarShownText(file.Name), sidecarShownText(file.Text), file.Sha256
		send.Message, send.OwnName = sidecarShownText(file.Message()), sidecarShownText(file.OwnName)
		send.CanSend = self.act == "" && !self.sendRead.refreshing && !self.asksSecret
	}
	return send
}

// A limit as a person types it.
func sidecarTuningLimitText(charged bool, limit int64) string {
	if charged {
		return sidecarUsdText(limit)
	}
	return strconv.FormatInt(limit, 10)
}

// A guess at an amount, no more exact than it is: rounded up to the cent, from a
// dollar on to ten cents, and from ten dollars on to the dollar.
func sidecarTuningAboutAmount(nanoUsd uint64) int64 {
	amount := sidecarTuningAmount(nanoUsd)
	unit := int64(10_000_000)
	switch {
	case 10_000_000_000 <= amount:
		unit = 1_000_000_000
	case 1_000_000_000 <= amount:
		unit = 100_000_000
	}
	return sidecarTuningRoundedUp(amount, unit)
}

// A guess at a time, in a whole number of the unit that an app names: minutes,
// ten of them from ten minutes on, hours from two hours on, and days from two
// days on.
func sidecarTuningAboutSeconds(seconds int64) int64 {
	unit := int64(60)
	switch {
	case 48*3600 <= seconds:
		unit = 24 * 3600
	case 2*3600 <= seconds:
		unit = 3600
	case 600 <= seconds:
		unit = 600
	}
	return sidecarTuningRoundedUp(max(seconds, 0), unit)
}

func sidecarTuningRoundedUp(value int64, unit int64) int64 {
	rest := value % unit
	if rest == 0 || math.MaxInt64-value < unit-rest {
		return value
	}
	return value + unit - rest
}

// When a refused message may be sent again, 0 for not said.
func sidecarTuningRetryAt(refused *sidecar.SupportRefusalView, now time.Time) int64 {
	if refused == nil || refused.RetryAfterMillis == nil {
		return 0
	}
	return now.UnixMilli() + *refused.RetryAfterMillis
}

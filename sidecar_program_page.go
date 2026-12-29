//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_page.go -- one program as its screen shows it (DESIGN-UI T14),
// read from the core's page (sidecar.ProgramPage). What a person may do here is
// what the core offers on this device, and no more.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// An agent of the program, or one its runs launched. Immutable.
type SidecarProgramNode struct {
	// untrusted, all three. The name is the node's own in Edges
	Name  string `json:"name"`
	Role  string `json:"role"`
	Model string `json:"model"`
	// it runs now, and what it does: a SidecarWorkActivity* value
	Running  bool   `json:"running"`
	Activity string `json:"activity"`
	// where it runs, nil when not known
	Place *SidecarProgramPlace `json:"place"`
}

type SidecarProgramNodeList struct {
	exportedList[*SidecarProgramNode]
}

func NewSidecarProgramNodeList() *SidecarProgramNodeList {
	return &SidecarProgramNodeList{
		exportedList: *newExportedList[*SidecarProgramNode](),
	}
}

// One agent launches another, or sends it messages. Immutable.
type SidecarProgramEdge struct {
	// the agents' names, untrusted
	From string `json:"from"`
	To   string `json:"to"`
	// launches, else messages
	Launches bool `json:"launches"`
}

type SidecarProgramEdgeList struct {
	exportedList[*SidecarProgramEdge]
}

func NewSidecarProgramEdgeList() *SidecarProgramEdgeList {
	return &SidecarProgramEdgeList{
		exportedList: *newExportedList[*SidecarProgramEdge](),
	}
}

// An open report of a problem with the program, from its runs. Immutable.
type SidecarProgramProblem struct {
	Key string `json:"key"`
	// untrusted, both
	Title  string `json:"title"`
	Reason string `json:"reason"`
	// how many runs met it
	RunCount int `json:"run_count"`
}

type SidecarProgramProblemList struct {
	exportedList[*SidecarProgramProblem]
}

func NewSidecarProgramProblemList() *SidecarProgramProblemList {
	return &SidecarProgramProblemList{
		exportedList: *newExportedList[*SidecarProgramProblem](),
	}
}

// A link the program is shared at. Immutable.
type SidecarProgramLink struct {
	// for Revoke
	Key  string `json:"key"`
	Host string `json:"host"`
	// its history went with it
	History         bool  `json:"history"`
	CreatedAtMillis int64 `json:"created_at_millis"`
	// whom it was shared with, a SidecarShare* audience, and who gets in now, "" for
	// no one: the network's setting shuts it, or it is off since a device changed it
	// that was removed (OffDeviceId), and then only a new share opens it again.
	// Audience is "" where one of the two is not known to this version, or was not
	// said: the page then says nothing of who can open the link, and offers no change
	// of it
	Audience    string `json:"audience"`
	AudienceNow string `json:"audience_now"`
	// a SidecarShare* warning
	Warning string `json:"warning"`
	// the device that changed it and was removed since, which shut it, "" for none; its name "" where none is known
	OffDeviceId   string `json:"off_device_id"`
	OffDeviceName string `json:"off_device_name"`
}

type SidecarProgramLinkList struct {
	exportedList[*SidecarProgramLink]
}

func NewSidecarProgramLinkList() *SidecarProgramLinkList {
	return &SidecarProgramLinkList{
		exportedList: *newExportedList[*SidecarProgramLink](),
	}
}

// When the program runs by itself. Immutable.
type SidecarProgramTimes struct {
	// for Unschedule
	Key string `json:"key"`
	// as the schedule's form has it
	When *SidecarProgramScheduleForm `json:"when"`
	// 0 for no next run
	NextRunAtMillis int64 `json:"next_run_at_millis"`
	Paused          bool  `json:"paused"`
	// it runs on the device in hand, as the form's OnThisDevice
	OnThisDevice bool `json:"on_this_device"`
	// it names the device in hand, which starts no schedules now: it doesn't run,
	// and there is no next run
	NotStarting bool `json:"not_starting"`
	// why the time that was due last had no run, a SidecarScheduleSkipped* value,
	// "" where it had one; and that time
	Skipped         string `json:"skipped"`
	SkippedAtMillis int64  `json:"skipped_at_millis"`
	// why the last run failed, a SidecarScheduleFailed* value, "" where it didn't,
	// and the time it was due. That time isn't tried again; the next one is
	Failed         string `json:"failed"`
	FailedAtMillis int64  `json:"failed_at_millis"`
	// the last run ended with its app, before it was done
	Interrupted bool `json:"interrupted"`
	// what a person has to do something about before the schedule runs again, a
	// SidecarSchedulePaused* value, "" where it isn't Paused, and where this version
	// has no word for it. Then they save the schedule again, as it is (T18)
	PausedFor string `json:"paused_for"`
	// what waiting for a cheaper price saved this month, 0 for nothing known
	MonthSavingNanoUsd int64 `json:"month_saving_nano_usd"`
	// the device that set it up, or wrote the program's newest text, and was removed since: it is off until the person
	// approves it again. "" for none; the name "" where none is known
	OffDeviceId   string `json:"off_device_id"`
	OffDeviceName string `json:"off_device_name"`

	// the sidecar's id of the device it runs on
	runner string
	// it is turned on, and the sidecar that answered starts schedules
	on     bool
	hosted bool
}

// What follows from deviceId, the sidecar's id of the device in hand, "" while it
// isn't known.
func (self *SidecarProgramTimes) setDevice(deviceId string) {
	self.OnThisDevice = self.runner != "" && self.runner == deviceId
	self.NotStarting = self.OnThisDevice && self.on && !self.hosted
	if self.NotStarting {
		self.NextRunAtMillis = 0
	}
}

// What the program's first agent runs on, where this device may change it.
// Immutable.
type SidecarProgramModels struct {
	// of the program, for SetParallelAttempts and the model picker
	Version string `json:"version"`
	Task    string `json:"task"`
	// of the whole choice, for the model picker alone
	Pick string `json:"pick"`
	// the models, untrusted; "" for no mentor and no fallback
	Worker   string `json:"worker"`
	Mentor   string `json:"mentor"`
	Fallback string `json:"fallback"`
	// whether several attempts at once are a choice here, and what was chosen
	HasAttempts      bool `json:"has_attempts"`
	ParallelAttempts bool `json:"parallel_attempts"`
}

// The words of a refined run's cost and approvals that an app may have in the
// person's language (SidecarProgramRefine.Terms). Another name is shown in the
// core's own words.
const (
	SidecarRefineTermsEstimate = "harness2_estimate_v1"
)

// Whether each run is refined, and by what. Immutable.
type SidecarProgramRefine struct {
	On bool `json:"on"`
	// untrusted, and its label: none, AP, A1, A2 or local
	Model string `json:"model"`
	Label string `json:"label"`
	// What a provider of it could see, whole; "" for a model on this device
	Disclosure string `json:"disclosure"`
	// Names the words below, for an app that has them in the person's language; an
	// app that does not know them shows these: what it costs more, and which of a
	// run's acts wait for an approval
	Terms    string `json:"terms"`
	Cost     string `json:"cost"`
	Approval string `json:"approval"`
}

// A value a run asks for (SidecarProgramInput.Kind).
const (
	SidecarProgramInputText = "text"
	SidecarProgramInputFile = "file"
	// YYYY-MM-DD
	SidecarProgramInputDate = "date"
)

// Immutable.
type SidecarProgramInput struct {
	// untrusted, both
	Name   string `json:"name"`
	Prompt string `json:"prompt"`
	// a SidecarProgramInput* value
	Kind string `json:"kind"`
	// what the person gave, and whether it is one the run can take
	Value string `json:"value"`
	Fits  bool   `json:"fits"`
}

type SidecarProgramInputList struct {
	exportedList[*SidecarProgramInput]
}

func NewSidecarProgramInputList() *SidecarProgramInputList {
	return &SidecarProgramInputList{
		exportedList: *newExportedList[*SidecarProgramInput](),
	}
}

// One run of the program. Immutable.
type SidecarProgramRun struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// its first agent, untrusted
	Entry           string `json:"entry"`
	StartedAtMillis int64  `json:"started_at_millis"`
	Running         bool   `json:"running"`
	AgentCount      int    `json:"agent_count"`
	// its progress and activity, where they could be read
	Status *SidecarWorkStatus `json:"status"`
	// what its agents spent, where it could be read
	HasSpend     bool  `json:"has_spend"`
	SpendNanoUsd int64 `json:"spend_nano_usd"`
	// a refined run that ended: what it cost, and the last plain run, 0 when that
	// is not known
	HasRefined     bool  `json:"has_refined"`
	RefinedNanoUsd int64 `json:"refined_nano_usd"`
	PlainNanoUsd   int64 `json:"plain_nano_usd"`
}

func (self *SidecarProgramRun) rowKey() string {
	return self.Key
}

func (self *SidecarProgramRun) rowVersion() *int64 {
	return &self.Version
}

// The older first.
func compareSidecarProgramRuns(a *SidecarProgramRun, b *SidecarProgramRun) int {
	return cmp.Or(cmp.Compare(a.StartedAtMillis, b.StartedAtMillis), cmp.Compare(a.Key, b.Key))
}

type SidecarProgramRunList struct {
	exportedList[*SidecarProgramRun]
}

func NewSidecarProgramRunList() *SidecarProgramRunList {
	return &SidecarProgramRunList{
		exportedList: *newExportedList[*SidecarProgramRun](),
	}
}

// A program, whole but for its runs. Immutable.
type SidecarProgramPage struct {
	// as the list has it, with the status of the run it shows
	Row *SidecarProgramRow `json:"row"`
	// untrusted
	Description string `json:"description"`
	// the person may change it here. On a device tagged for others only Run and Stop
	// are left
	IsOwner bool `json:"is_owner"`
	Trusted bool `json:"trusted"`
	// a device that was removed since wrote its newest text: it doesn't run until the person keeps one
	// (sidecar_program_not_checked.go). nil for any other program
	NotChecked *SidecarProgramNotChecked `json:"not_checked"`

	Nodes *SidecarProgramNodeList `json:"nodes"`
	Edges *SidecarProgramEdgeList `json:"edges"`
	// a SidecarSize* value, for the nodes
	Size string `json:"size"`
	// the first agent's run on this device, which its deadline and its session can be
	// opened for; "" for none
	HereRunId string `json:"here_run_id"`

	// nil for none
	Times    *SidecarProgramTimes       `json:"times"`
	Links    *SidecarProgramLinkList    `json:"links"`
	Problems *SidecarProgramProblemList `json:"problems"`
	// nil where it can't be changed here
	Models *SidecarProgramModels `json:"models"`
	// nil for a program whose runs are not refined
	Refine *SidecarProgramRefine `json:"refine"`
	// who reviews what it sends, nil for a program with no such choice
	Reviewer *SidecarProgramReviewAgent `json:"reviewer"`

	// how long a run may take, and one item of a run that goes on; 0 for no
	// deadline
	DeadlineSeconds     int64 `json:"deadline_seconds"`
	ItemDeadlineSeconds int64 `json:"item_deadline_seconds"`

	// what applies here
	CanRun        bool `json:"can_run"`
	CanStop       bool `json:"can_stop"`
	CanExport     bool `json:"can_export"`
	CanShare      bool `json:"can_share"`
	CanSchedule   bool `json:"can_schedule"`
	CanUnschedule bool `json:"can_unschedule"`
	CanTrust      bool `json:"can_trust"`
	CanRefine     bool `json:"can_refine"`
	// a run can be given the time it must end by
	CanRunBy bool `json:"can_run_by"`

	// its template's newer version, "" for none, whether that is only proposed as a
	// change to its files, and whether what drafts for it can be changed
	UpdateVersion    string `json:"update_version"`
	UpdateIsProposal bool   `json:"update_is_proposal"`
	CanSetDrafts     bool   `json:"can_set_drafts"`

	// the name that a skill's import is opened by (OpenSkillImportViewController), ""
	// for any other program. It has no run of this page's: it is talked to there
	ImportName string `json:"import_name"`

	// a part of the page could not be read
	Partial bool `json:"partial"`

	// the first agent's name, "" where it is not known
	entry  string
	inputs []*SidecarProgramInput
	status *sidecarProgramStatus
	// the older first
	runs []*SidecarProgramRun
}

// The page of programId at now, nil for one that is not one, or is another's.
func newSidecarProgramPage(encoded []byte, programId string, now time.Time) *SidecarProgramPage {
	object := newSidecarJsonObject(encoded)
	program := object.object("program")
	row := newSidecarProgramRow(program, "")
	actions, _ := object.names("actions")
	if row == nil || row.Key != programId {
		return nil
	}
	if actions == nil {
		actions = NewStringList()
	}
	page := &SidecarProgramPage{
		Description: object.shownText("description"), IsOwner: actions.Contains("favorite"), Trusted: program.flag("trusted"),
		Nodes: NewSidecarProgramNodeList(), Edges: NewSidecarProgramEdgeList(), Links: NewSidecarProgramLinkList(), Problems: NewSidecarProgramProblemList(),
	}
	page.status = newSidecarProgramStatus(object.object("status"), now)
	if page.status == nil || page.status.programId != programId {
		page.status = newSidecarProgramStatusUnavailable(programId)
	}
	page.Row = row.shown(page.status, SidecarProgramGroupingSection)
	page.NotChecked = newSidecarProgramNotChecked(object, actions)
	page.setNodes(object)
	page.setRuns(object, now)
	page.setTimes(object)
	page.setModels(object)
	page.setReviewer(object, actions)
	page.DeadlineSeconds, _ = object.count("deadline_seconds")
	page.ItemDeadlineSeconds, _ = object.count("item_deadline_seconds")
	for _, one := range object.objects("shares") {
		link := &SidecarProgramLink{Key: one.plainText("share_id"), Host: one.plainText("host"), History: one.flag("history")}
		link.CreatedAtMillis, _ = one.millis("created")
		link.Audience, link.AudienceNow, link.Warning = one.plainText("audience"), one.plainText("audience_now"), one.plainText("warning")
		if !isSidecarShareAudience(link.Audience) || link.AudienceNow != "" && !isSidecarShareAudience(link.AudienceNow) {
			link.Audience, link.AudienceNow = "", ""
		}
		if one.plainText("state") != "" {
			// off, whatever the audience says, and one this version doesn't know too
			link.AudienceNow = ""
			link.OffDeviceId = sidecarProgramOffDevice(one)
		}
		if linkProgramId, _ := one.id("program_id"); linkProgramId == programId && link.Key != "" && link.Host != "" {
			page.Links.Add(link)
		}
	}
	for _, one := range object.objects("problems") {
		page.addProblem(one)
	}
	refineRead := true
	for _, one := range object.objects("unavailable") {
		if reason, _ := one.text("reason"); reason == "unavailable" {
			page.Partial = true
		}
		if source, _ := one.text("source"); source == "refinement" {
			refineRead = false
		}
	}
	inputsFit := page.setInputs(object)
	if refine := object.object("refinement"); refine != nil && page.IsOwner {
		if refineProgramId, _ := refine.id("program"); refineProgramId == programId && refine.flag("enabled") {
			page.Refine = newSidecarProgramRefine(refine)
		}
	}

	page.CanRun = actions.Contains("run") && inputsFit
	page.CanStop = actions.Contains("stop") && row.CanStop
	page.CanExport = actions.Contains("export")
	page.CanShare = actions.Contains("share")
	page.CanSchedule = actions.Contains("schedule") && page.Trusted
	page.CanUnschedule = actions.Contains("schedule") && page.Times != nil && page.Times.Key != ""
	page.CanTrust = actions.Contains("trust") && !page.Trusted
	page.CanRefine = page.IsOwner && refineRead && sidecarProgramRefines
	// an older daemon does not say whether a run ends. One with a deadline does
	page.CanRunBy = page.CanRun && !object.has("item_deadline_seconds") && !object.flag("open_ended") && (object.has("open_ended") || 0 < page.DeadlineSeconds)

	if kind, _ := program.text("kind"); kind == "import" {
		page.ImportName = program.plainText("name")
		page.CanRun, page.CanStop, page.CanSchedule, page.CanTrust, page.CanRefine, page.CanRunBy = false, false, false, false, false, false
	}

	if offer := newSidecarTemplateOffer(object, programId, false); offer != nil {
		page.UpdateVersion = offer.version
		page.UpdateIsProposal = offer.proposal
	}
	page.CanSetDrafts = newSidecarTemplateOffer(object, programId, true) != nil
	return page
}

func (self *SidecarProgramPage) setNodes(object sidecarJsonObject) {
	names := map[string]bool{}
	self.entry = object.plainText("entry")
	for _, one := range object.objects("nodes") {
		node := &SidecarProgramNode{
			Name: one.plainText("name"), Role: one.shownText("role"), Model: one.shownText("model"), Running: one.flag("running"),
			Place: newSidecarProgramPlace(one.object("place")),
		}
		if node.Name == "" || names[node.Name] {
			continue
		}
		names[node.Name] = true
		state, _ := one.text("state")
		switch state {
		case SidecarWorkActivityWorking, SidecarWorkActivityWaiting, SidecarWorkActivityIdle, SidecarWorkActivityOffline:
			node.Activity = state
		}
		if node.Name == self.entry && node.Running && node.Place != nil && node.Place.Kind == SidecarProgramPlaceThisDevice {
			self.HereRunId = self.status.runId
		}
		self.Nodes.Add(node)
	}
	self.Size = sidecarSizeOf(self.Nodes.Len())
	for _, one := range object.objects("edges") {
		edge := &SidecarProgramEdge{From: one.plainText("from"), To: one.plainText("to")}
		kind, _ := one.text("kind")
		edge.Launches = kind == "launches"
		if names[edge.From] && names[edge.To] && (edge.Launches || kind == "messages") {
			self.Edges.Add(edge)
		}
	}
}

func (self *SidecarProgramPage) setRuns(object sidecarJsonObject, now time.Time) {
	keys := map[string]bool{}
	for _, one := range object.objects("runs") {
		run := &SidecarProgramRun{Entry: one.shownText("entry"), Running: one.flag("running")}
		run.Key, _ = one.id("run_id")
		if run.Key == "" || run.Entry == "" || keys[run.Key] {
			continue
		}
		keys[run.Key] = true
		run.StartedAtMillis, _ = one.millis("started")
		run.AgentCount = len(one.shownLines("agents"))
		run.SpendNanoUsd, run.HasSpend = one.count("spend_window_nano_usd")
		run.Status = newSidecarProgramRunStatus(one, self.Row.Key, run.Key, now)
		if refined := one.object("refinement_spend"); refined != nil {
			run.RefinedNanoUsd, run.HasRefined = refined.count("run_nano_usd")
			if _, ok := refined.id("previous_plain_run_id"); ok && run.HasRefined {
				run.PlainNanoUsd, _ = refined.count("previous_plain_nano_usd")
			}
		}
		self.runs = append(self.runs, run)
	}
	slices.SortFunc(self.runs, compareSidecarProgramRuns)
}

// The status of one run, whose fields a page has under their status's names.
func newSidecarProgramRunStatus(run sidecarJsonObject, programId string, runId string, now time.Time) *SidecarWorkStatus {
	status := sidecarJsonObject{"v": json.RawMessage("1")}
	status.setText("program", programId)
	status.setText("run", runId)
	for _, name := range []string{"busy", "needs_you", "progress"} {
		if run.has(name) {
			status[name] = run[name]
		}
	}
	if run.has("running") {
		status["runs_running"] = json.RawMessage("0")
		if run.flag("running") {
			status["runs_running"] = json.RawMessage("1")
		}
	}
	if !run.has("progress") && !run.has("busy") {
		return newSidecarWorkStatus(SidecarWorkUnavailable)
	}
	return newSidecarProgramStatus(status, now).status
}

func (self *SidecarProgramPage) setTimes(object sidecarJsonObject) {
	schedule := object.object("schedule")
	programId, _ := schedule.id("program_id")
	trigger, triggerRead := parseSidecarProgramTrigger(schedule.plainText("trigger"))
	if programId != self.Row.Key || !triggerRead {
		return
	}
	self.Times = &SidecarProgramTimes{When: trigger.shown(schedule.plainText("zone")), Paused: schedule.flag("paused")}
	self.Times.Key, _ = schedule.id("schedule_id")
	self.Times.runner, _ = schedule.id("runner")
	self.Times.NextRunAtMillis, _ = schedule.millis("next_run")
	state, _ := schedule.text("state")
	// one that this version doesn't know is off, as one is that a removed device set
	self.Times.on = slices.Contains([]string{"", sidecar.ProgramStateActive, sidecar.ProgramStatePaused}, state)
	self.Times.OffDeviceId = sidecarProgramOffDevice(schedule)
	self.Times.hosted = object.flag("runs_schedules")
	self.Times.setLast(schedule, state)

	// Only the core that verified the schedule says what its waiting saved. One
	// that differs from the program's own has another's amount
	program := object.object("program")
	listed := program.object("schedule")
	saving, _ := schedule.count("saved_by_waiting_nano_usd")
	_, spendRead := program.count("spend_today_nano_usd")
	if !self.IsOwner || !self.Trusted || !spendRead || self.Times.Key == "" || self.Times.Paused || state != "active" || self.Times.When.TimeZone == "" ||
		len(listed) != len(schedule)-1 {
		return
	}
	for name, value := range listed {
		if !bytes.Equal(value, schedule[name]) {
			return
		}
	}
	self.Times.MonthSavingNanoUsd = saving
}

// What came of the last time that was due.
func (self *SidecarProgramTimes) setLast(schedule sidecarJsonObject, state string) {
	reason, _ := schedule.text("last_reason")
	if self.Paused {
		self.PausedFor = sidecarSchedulePausedFor(reason)
		return
	}
	dueAtMillis, ok := schedule.millis("last_time")
	if !ok || state != "active" {
		return
	}
	outcome, _ := schedule.text("last_outcome")
	self.Interrupted = outcome == sidecar.ProgramScheduleInterrupted
	if self.Skipped = sidecarScheduleSkipped(schedule); self.Skipped != "" {
		self.SkippedAtMillis = dueAtMillis
	}
	if self.Failed = sidecarScheduleFailed(reason); self.Failed != "" {
		self.FailedAtMillis = dueAtMillis
	}
}

// "" for a run that didn't fail.
func sidecarScheduleFailed(reason string) string {
	switch reason {
	case "", sidecar.ProgramScheduleReasonAborted:
		return ""
	case sidecar.ProgramScheduleReasonProvider:
		return SidecarScheduleFailedProvider
	case sidecar.ProgramScheduleReasonPlanLimit:
		return SidecarScheduleFailedPlanLimit
	case sidecar.ProgramScheduleReasonSpendLimit:
		return SidecarScheduleFailedSpendLimit
	case sidecar.ProgramScheduleReasonUnanswered:
		return SidecarScheduleFailedUnanswered
	}
	// one that this version has no word for failed too
	return SidecarScheduleFailedUnfinished
}

// "" for a reason this version doesn't know.
func sidecarSchedulePausedFor(reason string) string {
	switch reason {
	case sidecar.ProgramScheduleReasonApproval:
		return SidecarSchedulePausedApproval
	case sidecar.ProgramScheduleReasonModel:
		return SidecarSchedulePausedModel
	case sidecar.ProgramScheduleReasonBudget:
		return SidecarSchedulePausedBudget
	case sidecar.ProgramScheduleReasonBalance:
		return SidecarSchedulePausedBalance
	case sidecar.ProgramScheduleReasonProgram:
		return SidecarSchedulePausedProgram
	}
	return ""
}

// "" for a time that had its run, and for an outcome this version doesn't know.
func sidecarScheduleSkipped(schedule sidecarJsonObject) string {
	outcome, _ := schedule.text("last_outcome")
	switch outcome {
	case sidecar.ProgramScheduleSkippedLate:
		return SidecarScheduleSkippedLate
	case sidecar.ProgramScheduleSkippedBusy:
		return SidecarScheduleSkippedBusy
	case sidecar.ProgramScheduleSkippedLimit:
		return SidecarScheduleSkippedLimit
	}
	return ""
}

func (self *SidecarProgramPage) setModels(object sidecarJsonObject) {
	pick := object.object("pick")
	id, _ := pick.text("id")
	models := &SidecarProgramModels{Task: pick.plainText("task"), Pick: id}
	models.Version, _ = pick.id("version")
	combination, ok := sidecar.ParsePickerCombination(id)
	if !self.IsOwner || models.Version == "" || !ok || !sidecarModelNameFits(combination.Worker) {
		return
	}
	models.Worker = combination.Worker
	switch combination.Role {
	case "mentor":
		models.Mentor = combination.Mentor
	case "fallback":
		models.Fallback = combination.Mentor
	}
	models.HasAttempts = pick.has("single_attempt")
	models.ParallelAttempts = models.HasAttempts && !pick.flag("single_attempt")
	self.Models = models
}

func (self *SidecarProgramPage) setReviewer(object sidecarJsonObject, actions *StringList) {
	program := object.object("program")
	switch self.Row.Kind {
	case SidecarProgramKindPrompt, SidecarProgramKindDerived, SidecarProgramKindImport:
	default:
		return
	}
	entry := object.plainText("entry")
	if !self.IsOwner || !self.Trusted || !actions.Contains("schedule") || entry == "" || program.has("template_origin") ||
		object.has("template_update") || object.has("template_drafts") {
		return
	}
	reviewer := &SidecarProgramReviewAgent{Name: entry}
	// its disclosure was accepted when it was chosen, and is asked again when it is
	// changed
	if reviewer.setReviewer(object.object("delivery_reviewer"), func(kind string, agent string, disclosureId string, version int64) {}) {
		self.Reviewer = reviewer
	}
}

func (self *SidecarProgramPage) addProblem(object sidecarJsonObject) {
	kind, _ := object.text("kind")
	about, _ := object.text("message")
	state, _ := object.text("state")
	problem := &SidecarProgramProblem{Title: object.shownText("title"), Reason: object.shownText("why")}
	problem.Key, _ = object.text("id")
	runIds := map[string]bool{}
	for _, runId := range object.shownLines("problemRunIds") {
		runIds[runId] = true
	}
	problem.RunCount = len(runIds)
	if kind != "problem" || about != self.Row.Key || !slices.Contains([]string{"open", "finishing", "gone unmerged"}, state) ||
		len(problem.Key) != 32 || strings.Trim(problem.Key, "0123456789abcdef") != "" ||
		slices.ContainsFunc(self.Problems.getAll(), func(other *SidecarProgramProblem) bool { return other.Key == problem.Key }) {
		return
	}
	self.Problems.Add(problem)
}

// What a run asks for, false for one that asks for something this version can't
// ask.
func (self *SidecarProgramPage) setInputs(object sidecarJsonObject) bool {
	inputs, ok := object.wholeObjects("inputs")
	if !ok && object.has("inputs") {
		return false
	}
	for _, one := range inputs {
		input := &SidecarProgramInput{Name: one.plainText("name"), Prompt: one.shownText("prompt")}
		input.Kind, _ = one.text("kind")
		if input.Name == "" || slices.ContainsFunc(self.inputs, func(other *SidecarProgramInput) bool { return other.Name == input.Name }) ||
			!slices.Contains([]string{SidecarProgramInputText, SidecarProgramInputFile, SidecarProgramInputDate}, input.Kind) {
			return false
		}
		self.inputs = append(self.inputs, input)
	}
	return true
}

// The same input with a value.
func (self *SidecarProgramInput) with(value string) *SidecarProgramInput {
	input := *self
	input.Value = value
	input.Fits = strings.TrimSpace(value) != ""
	if input.Kind == SidecarProgramInputDate {
		_, err := time.Parse(time.DateOnly, value)
		input.Fits = err == nil
	}
	return &input
}

func newSidecarProgramRefine(object sidecarJsonObject) *SidecarProgramRefine {
	refine := &SidecarProgramRefine{
		On: object.flag("enabled"), Model: object.plainText("model"), Disclosure: object.shownText("disclosure"),
		Terms: object.plainText("terms"), Cost: object.shownText("cost"), Approval: object.shownText("approval"),
	}
	refine.Label, _ = object.text("label")
	return refine
}

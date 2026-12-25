//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_program_schedule_form.go -- the schedule a person fills in
// (DESIGN-UI T18), as controls: when it runs, where, on what, up to how much.
// The core takes the time as one line of text, such as "weekly mon,wed 23:55 due
// 00:20" (program_trigger_form.go in the core), which no person types: it is
// made from the controls, and read into them again when a schedule is edited.
//
// The daemon judges the whole draft again. What is refused here is only what it
// would refuse, said beside the field while the person fills it in.

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// How often a schedule runs (SidecarProgramScheduleForm.Every). Keep these
// untyped so gomobile exports them on every app platform.
const (
	SidecarScheduleDaily  = "daily"
	SidecarScheduleWeekly = "weekly"
	SidecarScheduleHourly = "hourly"
	SidecarScheduleOnce   = "once"
)

// What stops a schedule from being reviewed (SidecarProgramScheduleForm
// .Problems).
const (
	// its time is one these controls can't show: pick another
	SidecarScheduleNeedsTime        = "time"
	SidecarScheduleNeedsRunner      = "runner"
	SidecarScheduleNeedsDays        = "days"
	SidecarScheduleNeedsDate        = "date"
	SidecarScheduleNeedsZone        = "zone"
	SidecarScheduleNeedsDue         = "due"
	SidecarScheduleNeedsRunBudget   = "run_budget"
	SidecarScheduleNeedsMonthBudget = "month_budget"
	// the month allows less than one run
	SidecarScheduleMonthUnderRun = "month_under_run"
	SidecarScheduleNeedsFinish   = "finish"
)

// What a scheduled run may reach (AddReach, RemoveReach).
const (
	SidecarScheduleReachTool      = "tool"
	SidecarScheduleReachRecipient = "recipient"
	SidecarScheduleReachDomain    = "domain"
	SidecarScheduleReachSite      = "site"
)

// Why a device cannot run a schedule (SidecarProgramRunner.Unfit), "" when it
// can.
const (
	SidecarRunnerFits = ""
	// the device in hand, where nothing starts schedules: a phone, a tablet or a
	// browser, whose app does not run while it is away. A computer fits where its
	// `ur daemon`, or the app itself, hosts them
	SidecarRunnerThisDevice = "this_device"
	// the device in hand is a computer, whose app or `ur daemon` starts no schedules
	// now
	SidecarRunnerNotStarting = "not_starting"
	SidecarRunnerNotLive     = "not_live"
	SidecarRunnerReadOnly    = "read_only"
	// it is gone after its work
	SidecarRunnerTemporary = "temporary"
)

// Why a time that was due had no run (SidecarProgramTimes.Skipped).
const (
	// it couldn't start within the catch-up time: the device was off or asleep, or
	// URnetwork wasn't open on it
	SidecarScheduleSkippedLate = "late"
	// an earlier run of the program was still going
	SidecarScheduleSkippedBusy = "busy"
	// the program had its most scheduled runs of a day
	SidecarScheduleSkippedLimit = "limit"
)

// Why the last run failed, where the next one may not (SidecarProgramTimes.Failed).
const (
	// the model's provider, or what the device needed of the network, didn't answer
	SidecarScheduleFailedProvider = "provider"
	// the person's plan was at its limit
	SidecarScheduleFailedPlanLimit = "plan_limit"
	// their own spending limit left no room
	SidecarScheduleFailedSpendLimit = "spend_limit"
	// it asked, and nobody answered within the time it waits
	SidecarScheduleFailedUnanswered = "unanswered"
	// anything else: it ended before it was done
	SidecarScheduleFailedUnfinished = "unfinished"
)

// What paused a schedule, which a person has to do something about
// (SidecarProgramTimes.PausedFor).
const (
	// the program changed since they allowed it, isn't trusted any more or is gone
	SidecarSchedulePausedApproval = "approval"
	// its model can't be used: no access, or a key or a plan that is gone
	SidecarSchedulePausedModel = "model"
	// the schedule's own budget for a run or a month is used up
	SidecarSchedulePausedBudget = "budget"
	// there is no compute balance left
	SidecarSchedulePausedBalance = "balance"
	// it can't start as it is: an input, a tool or a profile
	SidecarSchedulePausedProgram = "program"
)

const (
	sidecarScheduleMaxHours = 24
	// The daemon's own: a missed run is caught up for 6 hours, and one that waits
	// for the person is given up after a day.
	sidecarScheduleCatchUpMinutes = 360
	sidecarSchedulePauseMinutes   = 1440
)

// The lengths of time a person picks from, each one the core takes. One set
// elsewhere is offered beside them, so a schedule that is changed keeps it.
var (
	sidecarScheduleHourChoices    = []int64{1, 2, 3, 4, 6, 8, 12, 24}
	sidecarScheduleDueChoices     = []int64{15, 30, 60, 120, 240, 480}
	sidecarScheduleCatchUpChoices = []int64{0, 60, 360, 720, 1440}
	sidecarSchedulePauseChoices   = []int64{60, 360, 1440, 4320}
)

// The choices up to a most, and the value that is set.
func sidecarScheduleChoices(choices []int64, value int64, most int64) *Int64List {
	offered := []int64{value}
	for _, choice := range choices {
		if choice != value && choice <= most {
			offered = append(offered, choice)
		}
	}
	slices.Sort(offered)
	list := NewInt64List()
	list.addAll(offered...)
	return list
}

// The days of a week as the core names them, in the order shown.
var sidecarScheduleDays = []string{"mon", "tue", "wed", "thu", "fri", "sat", "sun"}

// When a schedule runs.
type sidecarProgramTrigger struct {
	every  string
	hour   int
	minute int
	// of a week, by sidecarScheduleDays
	days [7]bool
	// of one run, YYYY-MM-DD
	date  string
	hours int
	// the run is due by a time of day, or so long after an hourly run begins
	due        bool
	dueHour    int
	dueMinute  int
	dueMinutes int
}

// Each control, one that does not fit changing nothing.

func (self *sidecarProgramTrigger) setEvery(every string) {
	if slices.Contains([]string{SidecarScheduleDaily, SidecarScheduleWeekly, SidecarScheduleHourly, SidecarScheduleOnce}, every) {
		self.every = every
	}
}

func (self *sidecarProgramTrigger) setTime(hour int, minute int) {
	if sidecarClockFits(hour, minute) {
		self.hour, self.minute = hour, minute
	}
}

func (self *sidecarProgramTrigger) setDay(day string, on bool) {
	if i := slices.Index(sidecarScheduleDays, day); 0 <= i {
		self.days[i] = on
	}
}

func (self *sidecarProgramTrigger) setHours(hours int) {
	if 1 <= hours && hours <= sidecarScheduleMaxHours {
		self.hours = hours
	}
}

func (self *sidecarProgramTrigger) setDueTime(hour int, minute int) {
	if sidecarClockFits(hour, minute) {
		self.dueHour, self.dueMinute = hour, minute
	}
}

func sidecarClock(hour int, minute int) string {
	text := strconv.Itoa(hour*100 + minute)
	text = strings.Repeat("0", 4-len(text)) + text
	return text[:2] + ":" + text[2:]
}

func sidecarClockFits(hour int, minute int) bool {
	return 0 <= hour && hour < 24 && 0 <= minute && minute < 60
}

// A time of day exactly as the core writes it.
func parseSidecarClock(text string) (hour int, minute int, ok bool) {
	at, err := time.Parse("15:04", text)
	return at.Hour(), at.Minute(), err == nil && at.Format("15:04") == text
}

// The core's line, and what stops it, a SidecarSchedule* value.
func (self *sidecarProgramTrigger) text() (string, string) {
	if self.every == "" {
		return "", SidecarScheduleNeedsTime
	}
	if self.every == SidecarScheduleHourly {
		text := "every " + strconv.Itoa(self.hours) + "h"
		if self.due {
			if self.dueMinutes < 1 || self.hours*60 < self.dueMinutes {
				return "", SidecarScheduleNeedsDue
			}
			text += " due in " + strconv.Itoa(self.dueMinutes) + "m"
		}
		return text, ""
	}
	text := SidecarScheduleDaily
	switch self.every {
	case SidecarScheduleWeekly:
		days := []string{}
		for i, day := range sidecarScheduleDays {
			if self.days[i] {
				days = append(days, day)
			}
		}
		if len(days) == 0 {
			return "", SidecarScheduleNeedsDays
		}
		text = "weekly " + strings.Join(days, ",")
	case SidecarScheduleOnce:
		if at, err := time.Parse(time.DateOnly, self.date); err != nil || at.Year() < 1 {
			return "", SidecarScheduleNeedsDate
		}
		text = "once " + self.date
	}
	text += " " + sidecarClock(self.hour, self.minute)
	if self.due {
		if self.dueHour == self.hour && self.dueMinute == self.minute {
			return "", SidecarScheduleNeedsDue
		}
		text += " due " + sidecarClock(self.dueHour, self.dueMinute)
	}
	return text, ""
}

// The controls a line of the core's fills in; false for one that is not exactly
// what they would make.
func parseSidecarProgramTrigger(text string) (sidecarProgramTrigger, bool) {
	trigger := newSidecarProgramTrigger()
	base, due, hasDue := strings.Cut(text, " due ")
	form, value, _ := strings.Cut(base, " ")
	trigger.due = hasDue
	ok := true
	if form == "every" {
		trigger.every = SidecarScheduleHourly
		trigger.hours, _ = strconv.Atoi(strings.TrimSuffix(value, "h"))
		if hasDue {
			trigger.dueMinutes, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(due, "in "), "m"))
		}
		ok = 1 <= trigger.hours && trigger.hours <= sidecarScheduleMaxHours
	} else {
		switch form {
		case "daily":
		case "weekly":
			trigger.every = SidecarScheduleWeekly
			var days string
			days, value, _ = strings.Cut(value, " ")
			trigger.days = [7]bool{}
			for _, day := range strings.Split(days, ",") {
				i := slices.Index(sidecarScheduleDays, day)
				if i < 0 || trigger.days[i] {
					return newSidecarProgramTrigger(), false
				}
				trigger.days[i] = true
			}
		case "once":
			trigger.every = SidecarScheduleOnce
			trigger.date, value, _ = strings.Cut(value, " ")
		default:
			ok = false
		}
		var clockRead bool
		trigger.hour, trigger.minute, clockRead = parseSidecarClock(value)
		ok = ok && clockRead
		if hasDue {
			trigger.dueHour, trigger.dueMinute, clockRead = parseSidecarClock(due)
			ok = ok && clockRead
		}
	}
	if !ok {
		return newSidecarProgramTrigger(), false
	}
	made, problem := trigger.text()
	if problem != "" || made != text && trigger.every != SidecarScheduleWeekly {
		return newSidecarProgramTrigger(), false
	}
	// a week's days may be in another order, which means the same
	return trigger, true
}

// Every day at 9; and as the person turns to them, the weekdays, each hour, and
// due an hour or half an hour later.
func newSidecarProgramTrigger() sidecarProgramTrigger {
	return sidecarProgramTrigger{
		every:      SidecarScheduleDaily,
		hour:       9,
		days:       [7]bool{true, true, true, true, true, false, false},
		hours:      1,
		dueHour:    10,
		dueMinutes: 30,
	}
}

// Where a scheduled run may end its work: one branch, taken into one other
// (QD-2072). Literal names, never a pattern.
type SidecarProgramFinish struct {
	Key         string `json:"key"`
	Repository  string `json:"repository"`
	Branch      string `json:"branch"`
	Target      string `json:"target"`
	Remote      string `json:"remote"`
	Destination string `json:"destination"`
	// a SidecarFinish* value
	Practice string `json:"practice"`
}

// How a finished branch goes out (SidecarProgramFinish.Practice).
const (
	SidecarFinishMerge       = "merge"
	SidecarFinishPullRequest = "pull_request"
)

type SidecarProgramFinishList struct {
	exportedList[*SidecarProgramFinish]
}

func NewSidecarProgramFinishList() *SidecarProgramFinishList {
	return &SidecarProgramFinishList{
		exportedList: *newExportedList[*SidecarProgramFinish](),
	}
}

func sidecarFinishBranchFits(branch string) bool {
	if branch == "HEAD" || branch == "@" || strings.HasPrefix(branch, "-") || strings.HasSuffix(branch, ".") ||
		strings.Contains(branch, "..") || strings.ContainsAny(branch, " :\\^~") {
		return false
	}
	return !slices.ContainsFunc(strings.Split(branch, "/"), func(part string) bool {
		return part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock")
	})
}

func sidecarFinishDestinationFits(destination string) bool {
	scheme, path, hasScheme := strings.Cut(destination, "://")
	if !hasScheme {
		path = destination
	} else if scheme != "ur" && scheme != "ssh" && scheme != "https" {
		return false
	}
	return !strings.HasPrefix(destination, "-") && !strings.ContainsAny(destination, "@#%\\") &&
		!strings.ContainsFunc(destination, unicode.IsSpace) &&
		!slices.ContainsFunc(strings.Split(path, "/"), func(part string) bool { return part == "" || part == "." || part == ".." })
}

// Whether every name is one literal thing the core would take.
func (self *SidecarProgramFinish) fits() bool {
	for _, value := range []string{self.Repository, self.Branch, self.Target, self.Remote, self.Destination} {
		if value == "" || strings.TrimSpace(value) != value || strings.ContainsAny(value, "*?[]{}") || sidecarShownText(value) != value ||
			strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) }) {
			return false
		}
	}
	return !strings.HasSuffix(self.Repository, "/") &&
		!slices.ContainsFunc(strings.Split(self.Repository, "/"), func(part string) bool { return part == "." || part == ".." }) &&
		sidecarFinishBranchFits(self.Branch) && sidecarFinishBranchFits(self.Target) && self.Branch != self.Target &&
		sidecarFinishBranchFits(self.Remote) && !strings.Contains(self.Remote, "/") &&
		sidecarFinishDestinationFits(self.Destination) &&
		(self.Practice == SidecarFinishMerge || self.Practice == SidecarFinishPullRequest)
}

func (self *SidecarProgramFinish) options() map[string]any {
	return map[string]any{
		"repository": self.Repository, "branch": self.Branch, "target": self.Target,
		"remote": self.Remote, "destination": self.Destination, "practice": self.Practice,
	}
}

func sidecarFinishKey(repository string, branch string) string {
	return repository + "\n" + branch
}

// A finish of the core's, nil for one that does not fit.
func newSidecarProgramFinish(object sidecarJsonObject) *SidecarProgramFinish {
	if !object.only("repository", "branch", "target", "remote", "destination", "practice") {
		return nil
	}
	finish := &SidecarProgramFinish{}
	finish.Repository, _ = object.text("repository")
	finish.Branch, _ = object.text("branch")
	finish.Target, _ = object.text("target")
	finish.Remote, _ = object.text("remote")
	finish.Destination, _ = object.text("destination")
	finish.Practice, _ = object.text("practice")
	finish.Key = sidecarFinishKey(finish.Repository, finish.Branch)
	if !finish.fits() {
		return nil
	}
	return finish
}

// A device or enclave a schedule could run on.
type SidecarProgramRunner struct {
	// its sidecar's id, for SetRunner
	Key string `json:"key"`
	// its own name, untrusted
	Name string `json:"name"`
	// a SidecarRunner* value: why it can't, "" when it can
	Unfit string `json:"unfit"`
	// the device in hand
	This bool `json:"this"`
}

// Why the device in hand, which starts no schedules, doesn't: a phone, a tablet and
// a browser never do, and a computer does where its app or its `ur daemon` could set
// that up.
func sidecarRunnerUnhosted(goos string) string {
	switch goos {
	case "android", "ios", "js":
		return SidecarRunnerThisDevice
	default:
		return SidecarRunnerNotStarting
	}
}

// unhosted is why the device in hand starts no schedules, "" where it does.
func newSidecarProgramRunner(device *SidecarDevice, unhosted string) *SidecarProgramRunner {
	runner := &SidecarProgramRunner{Key: device.SidecarId.IdStr, Name: sidecarShownText(device.Name), This: device.This}
	switch {
	case device.This && unhosted != SidecarRunnerFits:
		runner.Unfit = unhosted
	case device.ReadOnly:
		runner.Unfit = SidecarRunnerReadOnly
	case device.Ephemeral:
		runner.Unfit = SidecarRunnerTemporary
	case device.State != SidecarDeviceLive:
		runner.Unfit = SidecarRunnerNotLive
	}
	return runner
}

type SidecarProgramRunnerList struct {
	exportedList[*SidecarProgramRunner]
}

func NewSidecarProgramRunnerList() *SidecarProgramRunnerList {
	return &SidecarProgramRunnerList{
		exportedList: *newExportedList[*SidecarProgramRunner](),
	}
}

// The form as the app draws it. Immutable.
type SidecarProgramScheduleForm struct {
	// a SidecarSchedule* value: daily, weekly, hourly or once; "" for a time
	// these controls can't show
	Every  string `json:"every"`
	Hour   int    `json:"hour"`
	Minute int    `json:"minute"`
	// the days picked, of mon to sun
	Days *StringList `json:"days"`
	// the day of one run, YYYY-MM-DD, "" for none yet
	Date string `json:"date"`
	// an hourly run's hours, and those offered
	Hours       int        `json:"hours"`
	HourChoices *Int64List `json:"hour_choices"`
	// it is due by DueHour and DueMinute, or DueMinutes after an hourly run
	HasDue     bool `json:"has_due"`
	DueHour    int  `json:"due_hour"`
	DueMinute  int  `json:"due_minute"`
	DueMinutes int  `json:"due_minutes"`
	// the minutes offered for DueMinutes, none past the next run
	DueChoices *Int64List `json:"due_choices"`
	// an IANA zone
	TimeZone string `json:"zone"`

	// the runner picked, "" for none, among the member's devices
	Runner  string                    `json:"runner"`
	Runners *SidecarProgramRunnerList `json:"runners"`
	// the runner picked is the device in hand: a computer, which runs the schedule
	// only while its daemon, or the app that hosts it, is up (SidecarDaemon's
	// Background)
	OnThisDevice bool `json:"on_this_device"`
	// how long a missed run is caught up for, and how long one waits for the
	// person before it is given up
	CatchUpMinutes int64 `json:"catch_up_minutes"`
	PauseMinutes   int64 `json:"pause_minutes"`
	// the minutes offered for each
	CatchUpChoices *Int64List `json:"catch_up_choices"`
	PauseChoices   *Int64List `json:"pause_choices"`

	// what a run may use and reach
	Tools      *StringList `json:"tools"`
	Recipients *StringList `json:"recipients"`
	Domains    *StringList `json:"domains"`
	Sites      *StringList `json:"sites"`
	// the branches a run may finish, allowed only while AllowsFinish
	AllowsFinish bool                      `json:"allows_finish"`
	Finishes     *SidecarProgramFinishList `json:"finishes"`

	// the budgets as the person typed them, in USD
	RunBudget   string `json:"run_budget"`
	MonthBudget string `json:"month_budget"`

	// The schedule is being changed, and its tools, reach and budgets could not
	// be read: say so, since what is not entered again is no longer allowed.
	ReachUnread bool `json:"reach_unread"`
	// what the fields still need, SidecarSchedule* values in the order of the
	// form; empty when it can be reviewed
	Problems *StringList `json:"problems"`
}

// The form's state. A value: what it leads to is replaced, never written into.
type sidecarProgramScheduleDraft struct {
	// the schedule that is changed, "" for a new one
	scheduleId string
	trigger    sidecarProgramTrigger
	zone       string
	runner     string
	runners    []*SidecarProgramRunner
	catchUp    int64
	pause      int64
	// by SidecarScheduleReach* value
	tools, recipients, domains, sites []string
	allowsFinish                      bool
	finishes                          []*SidecarProgramFinish
	runBudget                         string
	monthBudget                       string
	// wait for a cheaper price inside the time it is due in
	cheapest bool
}

// The form of a page's schedule, or of a new one.
func newSidecarProgramScheduleDraft(schedule sidecarJsonObject, runners []*SidecarProgramRunner) sidecarProgramScheduleDraft {
	draft := sidecarProgramScheduleDraft{
		trigger: newSidecarProgramTrigger(),
		runners: runners,
		catchUp: sidecarScheduleCatchUpMinutes,
		pause:   sidecarSchedulePauseMinutes,
	}
	fits := []string{}
	for _, runner := range runners {
		if runner.Unfit == SidecarRunnerFits {
			fits = append(fits, runner.Key)
		}
	}
	if len(fits) == 1 {
		// the only one it can be
		draft.runner = fits[0]
	}
	if schedule == nil {
		return draft
	}
	draft.scheduleId, _ = schedule.id("schedule_id")
	text, _ := schedule.text("trigger")
	trigger, ok := parseSidecarProgramTrigger(text)
	draft.trigger = trigger
	if !ok {
		draft.trigger.every = ""
	}
	draft.zone, _ = schedule.text("zone")
	if minutes, ok := schedule.count("catch_up_minutes"); ok {
		draft.catchUp = minutes
	}
	if minutes, ok := schedule.count("pause_limit_minutes"); ok {
		draft.pause = minutes
	}
	if runner, ok := schedule.id("runner"); ok {
		draft.runner = ""
		if slices.Contains(fits, runner) {
			draft.runner = runner
		}
	}
	return draft
}

// The list a kind of reach is kept in, nil for a kind this version does not
// know.
func (self *sidecarProgramScheduleDraft) reach(kind string) *[]string {
	switch kind {
	case SidecarScheduleReachTool:
		return &self.tools
	case SidecarScheduleReachRecipient:
		return &self.recipients
	case SidecarScheduleReachDomain:
		return &self.domains
	case SidecarScheduleReachSite:
		return &self.sites
	}
	return nil
}

// One name to add, "" when it can't be one of the kind. The daemon decides
// whether it is a real one.
func sidecarScheduleReachName(kind string, text string) string {
	name := strings.TrimSpace(text)
	if name == "" || sidecarShownText(name) != name || strings.ContainsFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) ||
		strings.Contains(name, ",") {
		return ""
	}
	switch kind {
	case SidecarScheduleReachRecipient:
		local, domain, ok := strings.Cut(name, "@")
		if !ok || local == "" || !sidecarScheduleHostFits(domain) {
			return ""
		}
		return name
	case SidecarScheduleReachDomain, SidecarScheduleReachSite:
		name = strings.ToLower(name)
		if !sidecarScheduleHostFits(name) {
			return ""
		}
		return name
	case SidecarScheduleReachTool:
		return name
	}
	return ""
}

func sidecarScheduleHostFits(host string) bool {
	return strings.Contains(host, ".") && !strings.ContainsAny(host, "@/:*?#") &&
		!slices.Contains(strings.Split(host, "."), "")
}

func (self *sidecarProgramScheduleDraft) addReach(kind string, text string) bool {
	names := self.reach(kind)
	name := sidecarScheduleReachName(kind, text)
	if names == nil || name == "" {
		return false
	}
	if !slices.Contains(*names, name) {
		*names = append(slices.Clone(*names), name)
	}
	return true
}

func (self *sidecarProgramScheduleDraft) removeReach(kind string, name string) {
	if names := self.reach(kind); names != nil {
		*names = slices.DeleteFunc(slices.Clone(*names), func(held string) bool { return held == name })
	}
}

// Adds a branch a run may finish, false when it doesn't fit or the branch has
// one.
func (self *sidecarProgramScheduleDraft) addFinish(finish *SidecarProgramFinish) bool {
	finish.Key = sidecarFinishKey(finish.Repository, finish.Branch)
	if !self.allowsFinish || !finish.fits() || slices.ContainsFunc(self.finishes, func(held *SidecarProgramFinish) bool { return held.Key == finish.Key }) {
		return false
	}
	self.finishes = append(slices.Clone(self.finishes), finish)
	// the core's order, so the same choices are the same bytes
	slices.SortFunc(self.finishes, func(a *SidecarProgramFinish, b *SidecarProgramFinish) int {
		return cmp.Or(strings.Compare(a.Repository, b.Repository), strings.Compare(a.Branch, b.Branch))
	})
	return true
}

// What the draft still needs, in the order of the form.
func (self *sidecarProgramScheduleDraft) problems() []string {
	problems := []string{}
	if _, problem := self.trigger.text(); problem != "" {
		problems = append(problems, problem)
	}
	if self.zone == "" || self.zone == "Local" {
		problems = append(problems, SidecarScheduleNeedsZone)
	}
	if self.runner == "" {
		problems = append(problems, SidecarScheduleNeedsRunner)
	}
	run, runRead := parseSidecarUsd(self.runBudget)
	month, monthRead := parseSidecarUsd(self.monthBudget)
	if !runRead {
		problems = append(problems, SidecarScheduleNeedsRunBudget)
	}
	switch {
	case !monthRead:
		problems = append(problems, SidecarScheduleNeedsMonthBudget)
	case runRead && month < run:
		problems = append(problems, SidecarScheduleMonthUnderRun)
	}
	if self.allowsFinish && len(self.finishes) == 0 {
		problems = append(problems, SidecarScheduleNeedsFinish)
	}
	return problems
}

// The draft as ReviewSchedule takes it (sidecar.ProgramPageScheduleRequest),
// false while it has problems.
func (self *sidecarProgramScheduleDraft) options() (sidecarJsonObject, bool) {
	if 0 < len(self.problems()) {
		return nil, false
	}
	trigger, _ := self.trigger.text()
	run, _ := parseSidecarUsd(self.runBudget)
	month, _ := parseSidecarUsd(self.monthBudget)
	names := func(names []string) []string {
		return append([]string{}, names...)
	}
	scope := map[string]any{
		"mail_recipients": names(self.recipients),
		"mail_domains":    names(self.domains),
		"fetch_hosts":     names(self.sites),
	}
	if self.allowsFinish {
		finishes := []map[string]any{}
		for _, finish := range self.finishes {
			finishes = append(finishes, finish.options())
		}
		scope["finish_threads"] = finishes
	}
	name := ""
	for _, runner := range self.runners {
		if runner.Key == self.runner {
			name = runner.Name
		}
	}
	options := map[string]any{
		"trigger": trigger, "zone": self.zone, "runner": self.runner, "runner_name": name,
		"catch_up_minutes": self.catchUp, "pause_limit_minutes": self.pause,
		"tools": names(self.tools), "scope": scope,
		"run_budget_nano_usd": run, "month_budget_nano_usd": month,
	}
	if self.scheduleId != "" {
		options["schedule_id"] = self.scheduleId
	}
	if self.cheapest {
		options["cheapest_by"] = true
	}
	encoded, err := json.Marshal(options)
	if err != nil {
		return nil, false
	}
	return newSidecarJsonObject(encoded), true
}

func (self *sidecarProgramScheduleDraft) form() *SidecarProgramScheduleForm {
	list := func(values []string) *StringList {
		names := NewStringList()
		names.addAll(values...)
		return names
	}
	form := &SidecarProgramScheduleForm{
		Every: self.trigger.every, Hour: self.trigger.hour, Minute: self.trigger.minute, Days: NewStringList(), Date: self.trigger.date,
		Hours: self.trigger.hours, HasDue: self.trigger.due, DueHour: self.trigger.dueHour, DueMinute: self.trigger.dueMinute, DueMinutes: self.trigger.dueMinutes,
		TimeZone: self.zone, Runner: self.runner, Runners: NewSidecarProgramRunnerList(), CatchUpMinutes: self.catchUp, PauseMinutes: self.pause,
		Tools: list(self.tools), Recipients: list(self.recipients), Domains: list(self.domains), Sites: list(self.sites),
		AllowsFinish: self.allowsFinish, Finishes: NewSidecarProgramFinishList(),
		RunBudget: self.runBudget, MonthBudget: self.monthBudget,
		ReachUnread: self.scheduleId != "", Problems: list(self.problems()),

		HourChoices:    sidecarScheduleChoices(sidecarScheduleHourChoices, int64(self.trigger.hours), sidecarScheduleMaxHours),
		DueChoices:     sidecarScheduleChoices(sidecarScheduleDueChoices, int64(self.trigger.dueMinutes), int64(self.trigger.hours)*60),
		CatchUpChoices: sidecarScheduleChoices(sidecarScheduleCatchUpChoices, self.catchUp, math.MaxInt64),
		PauseChoices:   sidecarScheduleChoices(sidecarSchedulePauseChoices, self.pause, math.MaxInt64),
	}
	for i, day := range sidecarScheduleDays {
		if self.trigger.days[i] {
			form.Days.Add(day)
		}
	}
	form.Runners.addAll(self.runners...)
	form.OnThisDevice = slices.ContainsFunc(self.runners, func(runner *SidecarProgramRunner) bool { return runner.This && runner.Key == self.runner })
	form.Finishes.addAll(self.finishes...)
	return form
}

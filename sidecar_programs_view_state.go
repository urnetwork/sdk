//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_programs_view_state.go -- the rows of the program list (DESIGN-UI
// T13), made from the core's answers: which programs there are, in what order
// and under which heading, what each row shows and which of its actions apply.
// The controller that reads and follows them is
// sidecar_programs_view_controller.go.

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/urnetwork/sidecar"
)

// Where a program stands in a short list (SidecarProgramRow.Group), in this
// order. A program is in the first that holds it. Keep these untyped so
// gomobile exports them on every app platform.
const (
	SidecarProgramSectionRunning   = "running"
	SidecarProgramSectionScheduled = "scheduled"
	SidecarProgramSectionFavorites = "favorites"
	SidecarProgramSectionRecent    = "recent"
	SidecarProgramSectionOther     = "other"
)

type sidecarProgramSection struct {
	id string
	// the core's name for it
	field string
}

// The sections in their order.
var sidecarProgramSections = []sidecarProgramSection{
	{id: SidecarProgramSectionRunning, field: "running"},
	{id: SidecarProgramSectionScheduled, field: "scheduled"},
	{id: SidecarProgramSectionFavorites, field: "favorites"},
	{id: SidecarProgramSectionRecent, field: "recent"},
	{id: SidecarProgramSectionOther, field: "all"},
}

// What a program is doing, as a list of more than a dozen groups them
// (SidecarProgramRow.Group), what needs attention first.
const (
	SidecarProgramNeedsYou   = "needs_you"
	SidecarProgramActive     = "active"
	SidecarProgramIdle       = "idle"
	SidecarProgramOffline    = "offline"
	SidecarProgramNotRunning = "not_running"
	// its status is not read, or could not be
	SidecarProgramUnknown = "unknown"
)

var sidecarProgramActivityGroups = []string{
	SidecarProgramNeedsYou,
	SidecarProgramActive,
	SidecarProgramIdle,
	SidecarProgramOffline,
	SidecarProgramNotRunning,
	SidecarProgramUnknown,
}

// What the groups of a list are (SidecarProgramsSnapshot.Grouping).
const (
	SidecarProgramGroupingSection  = "section"
	SidecarProgramGroupingActivity = "activity"
)

// The person's actions on a program (SidecarProgramRow.Making and Failed).
const (
	SidecarProgramActNone     = ""
	SidecarProgramActFavorite = "favorite"
	SidecarProgramActStop     = "stop"
)

// Where a program came from (SidecarProgramRow.Kind).
const (
	SidecarProgramKindUnknown  = ""
	SidecarProgramKindPrompt   = "prompt"
	SidecarProgramKindTemplate = "template"
	SidecarProgramKindImport   = "import"
	// a piece of another program
	SidecarProgramKindDerived = "derived"
)

// Where a program's agents run (SidecarProgramPlace.Kind).
const (
	SidecarProgramPlaceThisDevice = "this_device"
	SidecarProgramPlaceDevice     = "device"
	SidecarProgramPlaceEnclave    = "enclave"
)

// A place a program's agents run at.
type SidecarProgramPlace struct {
	// a SidecarProgramPlace* value
	Kind string `json:"kind"`
	// the device's or enclave's own name; "" for this device, and where it has
	// none
	Name string `json:"name"`
	// how many of its agents run there
	RunningCount int64 `json:"running_count"`
}

type SidecarProgramPlaceList struct {
	exportedList[*SidecarProgramPlace]
}

func NewSidecarProgramPlaceList() *SidecarProgramPlaceList {
	return &SidecarProgramPlaceList{
		exportedList: *newExportedList[*SidecarProgramPlace](),
	}
}

// One program of the list. Immutable.
type SidecarProgramRow struct {
	// the program's id, which the controller's actions take
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the group it is in, as the snapshot's Grouping says
	Group string `json:"group"`
	// its own name, untrusted
	Name string `json:"name"`
	// a SidecarProgramKind* value, and what it came from in the source's own
	// words, untrusted: a file, a link, a template's name or a program's id
	Kind   string `json:"kind"`
	Source string `json:"source"`

	Favorite bool `json:"favorite"`
	// with none running, the list's row says neither the agents nor a spend of 0;
	// and of Source it says an import's alone (DESIGN-UI T13)
	AgentsRunning int64                    `json:"agents_running"`
	AgentsTotal   int64                    `json:"agents_total"`
	Places        *SidecarProgramPlaceList `json:"places"`
	// today's spend, where it could be read
	HasSpendToday     bool  `json:"has_spend_today"`
	SpendTodayNanoUsd int64 `json:"spend_today_nano_usd"`
	// when its schedule runs it next, in unix milliseconds, 0 for never; or a
	// run of the schedule waits on the person
	NextRunAtMillis int64 `json:"next_run_at_millis"`
	SchedulePaused  bool  `json:"schedule_paused"`
	// open reports of problems with it
	ProblemCount int64 `json:"problem_count"`
	// its newest text is one of a device that was removed since: it doesn't run until the person keeps a text, on its
	// page (SidecarProgramPage.NotChecked)
	NotChecked bool `json:"not_checked"`

	// its run's progress and activity
	Status *SidecarWorkStatus `json:"status"`
	// the run Status shows, "" for none
	RunId string `json:"run_id"`

	// which actions apply. Favorite, Export and Share always do
	CanSchedule bool `json:"can_schedule"`
	CanStop     bool `json:"can_stop"`
	// the action of the person's that is being made, and the one that failed
	// and was not made again: a SidecarProgramAct* value, "" for none
	Making string `json:"making"`
	Failed string `json:"failed"`

	// where it stands: its section and activity group, and its place in them
	section       string
	activityGroup string
	order         sidecarProgramOrder
}

func (self *SidecarProgramRow) rowKey() string {
	return self.Key
}

func (self *SidecarProgramRow) rowVersion() *int64 {
	return &self.Version
}

// An agent of no program, seen on one of the member's devices.
type SidecarProgramExternal struct {
	// its name, harness and model in their own words, untrusted
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Running bool   `json:"running"`
	// nil when not known
	Place *SidecarProgramPlace `json:"place"`
}

type SidecarProgramExternalList struct {
	exportedList[*SidecarProgramExternal]
}

func NewSidecarProgramExternalList() *SidecarProgramExternalList {
	return &SidecarProgramExternalList{
		exportedList: *newExportedList[*SidecarProgramExternal](),
	}
}

// The programs of one group.
type SidecarProgramGroup struct {
	// a SidecarProgramSection* value or a SidecarProgram* activity group, as
	// the snapshot's Grouping says
	Id string `json:"id"`
	// how many of the programs found are in it
	Count int `json:"count"`
	// something in it waits for the person, so it is never folded away
	Urgent bool `json:"urgent"`
}

type SidecarProgramGroupList struct {
	exportedList[*SidecarProgramGroup]
}

func NewSidecarProgramGroupList() *SidecarProgramGroupList {
	return &SidecarProgramGroupList{
		exportedList: *newExportedList[*SidecarProgramGroup](),
	}
}

// One answer of the core's list (sidecar.ProgramListView).
type sidecarProgramList struct {
	// each program once, in the order of the list, with no status
	rows     []*SidecarProgramRow
	external []*SidecarProgramExternal
	// a source of the list failed, so a program may be missing. One this core
	// does not have yet is no failure
	partial bool
	// each row's status where the list was asked for them, by program
	statuses map[string]*sidecarProgramStatus
}

// Reads a list. withStatus is whether it was asked with each row's status: a
// row without one then had none to read. False when it is no list.
func newSidecarProgramList(encoded []byte, withStatus bool, now time.Time) (*sidecarProgramList, bool) {
	object := newSidecarJsonObject(encoded)
	if object == nil {
		return nil, false
	}
	list := &sidecarProgramList{
		statuses: map[string]*sidecarProgramStatus{},
	}
	held := map[string]bool{}
	for _, section := range sidecarProgramSections {
		for _, one := range object.objects(section.field) {
			row := newSidecarProgramRow(one, section.id)
			if row == nil || held[row.Key] {
				continue
			}
			held[row.Key] = true
			list.rows = append(list.rows, row)
			if withStatus {
				status := newSidecarProgramStatus(one.object("status"), now)
				if status == nil || status.programId != row.Key {
					status = newSidecarProgramStatusUnavailable(row.Key)
				}
				list.statuses[row.Key] = status
			}
		}
	}
	names := map[string]bool{}
	for _, one := range object.objects("external") {
		external := &SidecarProgramExternal{
			Name:    one.shownText("name"),
			Harness: one.shownText("harness"),
			Model:   one.shownText("model"),
			Running: one.flag("running"),
			Place:   newSidecarProgramPlace(one.object("place")),
		}
		if external.Name == "" || !one.has("running") || names[external.Name] {
			continue
		}
		names[external.Name] = true
		list.external = append(list.external, external)
	}
	for _, one := range object.objects("unavailable") {
		if reason, _ := one.text("reason"); reason == "unavailable" {
			list.partial = true
		}
	}
	return list, true
}

func newSidecarProgramStatusUnavailable(programId string) *sidecarProgramStatus {
	return &sidecarProgramStatus{
		programId: programId,
		status:    newSidecarWorkStatus(SidecarWorkUnavailable),
	}
}

// One row (sidecar.ProgramListRow) without its status, nil for one that names
// no program or contradicts itself.
func newSidecarProgramRow(object sidecarJsonObject, section string) *SidecarProgramRow {
	programId, ok := object.id("id")
	name := object.shownText("name")
	agentsRunning, runningRead := object.count("agents_running")
	agentsTotal, totalRead := object.count("agents_total")
	if !ok || name == "" || !runningRead || !totalRead || agentsTotal < agentsRunning {
		return nil
	}
	row := &SidecarProgramRow{
		Key:           programId,
		Name:          name,
		section:       section,
		Favorite:      object.flag("favorite"),
		AgentsRunning: agentsRunning,
		AgentsTotal:   agentsTotal,
		Places:        NewSidecarProgramPlaceList(),
	}
	row.setSource(object)
	for _, one := range object.objects("places") {
		if place := newSidecarProgramPlace(one); place != nil && 0 < place.RunningCount {
			row.Places.Add(place)
		}
	}
	row.SpendTodayNanoUsd, row.HasSpendToday = object.count("spend_today_nano_usd")
	schedule := object.object("schedule")
	row.NextRunAtMillis, _ = schedule.millis("next_run")
	row.SchedulePaused = schedule.flag("paused")
	row.ProblemCount, _ = object.count("problem_count")
	state, _ := object.text("state")
	row.NotChecked = state == sidecar.ProgramStateOffUnchecked
	// a program of a skill repo runs where it was installed, so nothing of it is stopped
	// here, and has no schedule
	importKind, _ := object.text("kind")
	row.CanStop = 0 < agentsRunning && importKind != "import"
	row.CanSchedule = object.flag("trusted") && importKind != "import" && !row.NotChecked

	// as the core orders each section
	row.order = sidecarProgramOrder{
		section: slices.IndexFunc(sidecarProgramSections, func(one sidecarProgramSection) bool { return one.id == section }),
		name:    strings.ToLower(name),
		id:      programId,
	}
	switch section {
	case SidecarProgramSectionScheduled:
		row.order.at = math.MaxInt64
		if 0 < row.NextRunAtMillis {
			row.order.at = row.NextRunAtMillis
		}
	case SidecarProgramSectionRecent:
		lastRunAt, _ := object.millis("last_run")
		row.order.at = -lastRunAt
	}
	return row
}

// Where the program came from. The core has two words for an import: a file or
// link someone shared, and a skill repo.
func (self *SidecarProgramRow) setSource(object sidecarJsonObject) {
	kind, _ := object.text("kind")
	switch kind {
	case "prompt":
		self.Kind = SidecarProgramKindPrompt
	case "template":
		self.Kind = SidecarProgramKindTemplate
		self.Source = object.shownText("template_origin")
		return
	case "import", "imported":
		self.Kind = SidecarProgramKindImport
	case "derived":
		self.Kind = SidecarProgramKindDerived
	default:
		return
	}
	self.Source = object.shownText("source")
	if self.Source == "" {
		self.Source, _ = object.id("parent")
	}
}

// nil for a kind of place this version does not know.
func newSidecarProgramPlace(object sidecarJsonObject) *SidecarProgramPlace {
	kind, _ := object.text("kind")
	switch kind {
	case SidecarProgramPlaceThisDevice, SidecarProgramPlaceDevice, SidecarProgramPlaceEnclave:
	default:
		return nil
	}
	runningCount, _ := object.count("running")
	return &SidecarProgramPlace{
		Kind:         kind,
		Name:         object.shownText("name"),
		RunningCount: runningCount,
	}
}

// The row as it is shown: with its status, nil while none was read, and in its
// group.
func (self *SidecarProgramRow) shown(status *sidecarProgramStatus, grouping string) *SidecarProgramRow {
	row := *self
	row.Status = newSidecarWorkStatus(SidecarWorkLoading)
	if status != nil {
		row.Status = status.status
		row.RunId = status.runId
	}
	row.activityGroup = sidecarProgramActivityGroup(row.Status)
	row.Group = row.section
	if grouping == SidecarProgramGroupingActivity {
		row.Group = row.activityGroup
		row.order.group = slices.Index(sidecarProgramActivityGroups, row.activityGroup)
	}
	return &row
}

func sidecarProgramActivityGroup(status *SidecarWorkStatus) string {
	switch {
	case status.State == SidecarWorkNoRuns || status.Outcome != SidecarWorkOutcomeNone:
		return SidecarProgramNotRunning
	case status.State != SidecarWorkRun:
		return SidecarProgramUnknown
	case 0 < status.NeedsYou:
		return SidecarProgramNeedsYou
	}
	switch status.Activity {
	case SidecarWorkActivityWorking, SidecarWorkActivityWaiting:
		// a run goes between the two many times a minute, and a row that moved
		// with it could not be read
		return SidecarProgramActive
	case SidecarWorkActivityIdle:
		return SidecarProgramIdle
	case SidecarWorkActivityOffline:
		return SidecarProgramOffline
	}
	return SidecarProgramUnknown
}

// What the person looks for in the list. The zero value is everything.
type sidecarProgramQuery struct {
	// in a program's name or goal, in any case
	search string
	// a SidecarProgram* activity group, a SidecarProgramKind* and a
	// SidecarProgramPlace* value, "" for any
	activityGroup string
	kind          string
	place         string
}

func (self *sidecarProgramQuery) matches(row *SidecarProgramRow) bool {
	if self.activityGroup != "" && row.activityGroup != self.activityGroup || self.kind != "" && row.Kind != self.kind {
		return false
	}
	if self.place != "" {
		atPlace := false
		for _, place := range row.Places.getAll() {
			atPlace = atPlace || place.Kind == self.place
		}
		if !atPlace {
			return false
		}
	}
	search := strings.ToLower(strings.TrimSpace(self.search))
	return search == "" || strings.Contains(strings.ToLower(row.Name), search) ||
		strings.Contains(strings.ToLower(row.Status.Goal), search)
}

// A row's place in the list, made from the row alone, so that a program that
// comes or goes moves no other.
type sidecarProgramOrder struct {
	// its activity group's, 0 where the list has its sections
	group   int
	section int
	// what its section goes by before the name, 0 for nothing
	at   int64
	name string
	id   string
}

func (self *sidecarProgramOrder) compare(other *sidecarProgramOrder) int {
	return cmp.Or(
		cmp.Compare(self.group, other.group),
		cmp.Compare(self.section, other.section),
		cmp.Compare(self.at, other.at),
		cmp.Compare(self.name, other.name),
		cmp.Compare(self.id, other.id),
	)
}

func compareSidecarProgramRows(a *SidecarProgramRow, b *SidecarProgramRow) int {
	return a.order.compare(&b.order)
}

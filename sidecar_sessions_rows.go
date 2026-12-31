//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_sessions_rows.go -- the rows of the bot's sessions (DESIGN-UI.md's T9), from the runs the record lists, the
// agents of this device's harness and the session the bot shows now.
//
// A run and the runs that continue it are one session, so a run that another listed one continues has no row, unless an
// agent here or another harness holds it. The rows are the runs' own order, newest first; an agent whose run the record
// does not list yet, its first entries not written, stands before them, and so does a session that only the harness of
// another device, or of an enclave, lists.
//
// A row is made when a page of the list is read. Everything over the whole history is found once, when the runs are
// read, so a session that starts or stops costs the same with ten runs and with a hundred thousand.

import (
	"cmp"
	"maps"
	"math/bits"
	"slices"
	"sort"
	"strings"
)

// What a session's row offers (SidecarSessionRow.Action). Keep these untyped so gomobile exports them on every app
// platform.
const (
	// the session the bot shows, idle: compacting its context (T11)
	SidecarSessionActionCompact = "compact"
	// the session the bot shows, while its agent works: nothing to do from here
	SidecarSessionActionWorking = "working"
	// an agent here holds it: the bot shows it, and nothing moves
	SidecarSessionActionOpen = "open"
	// another device holds it: watch it there and add prompts
	SidecarSessionActionJoin = "join"
	// nothing holds it, as the record's claims prove: it can go on here (T10)
	SidecarSessionActionSwitch = "switch"
	// who holds it could not be proven
	SidecarSessionActionUnavailable = "unavailable"
)

// When a session last ran (SidecarSessionRow.Period), by the days of SetDays.
const (
	// a list short enough to have no headings
	SidecarSessionPeriodNone      = ""
	SidecarSessionPeriodToday     = "today"
	SidecarSessionPeriodYesterday = "yesterday"
	SidecarSessionPeriodPastWeek  = "past_week"
	SidecarSessionPeriodEarlier   = "earlier"
)

// One run as the record lists it. The texts are cleaned by the source.
type sidecarSessionRun struct {
	runId string
	// the agent's registered name, "" for none
	label string
	// the device that wrote it last
	deviceId string
	// the run it continues, "" for none
	continuesRunId string
	// when it last ran, never 0: 0 is a run the record does not list yet
	lastMillis int64
	// the record proves who holds it, or that nothing does
	claimKnown bool
	// the harness that holds it, "device:" and its id, "" for none
	holder string
	// a helper's: it stands in the session of the agent that started it, and has no row of its own in the list
	helper bool
	// some of it is from a device that was removed before any device of the person had checked it
	notChecked bool
}

// An agent of this device's harness.
type sidecarSessionAgent struct {
	agentId       string
	name          string
	runId         string
	running       bool
	cutOff        bool
	contextTokens int64
	contextWindow int64
	// see sidecarSessionRun
	helper bool
	// it was open as the harness last ended, and goes on by itself once it can be read back: there is no agent to open yet
	waits bool
}

func sidecarSessionAgentWaits(agent sidecarSessionAgent) bool {
	return agent.waits
}

// An agent that is open on another harness of the member, as that harness lists it. The texts are cleaned by the source.
type sidecarSessionElsewhere struct {
	// "device:" and its id, or "enclave:" and its name, as a call to the harness takes it
	harnessId string
	// a person's text, "" for none
	harnessName string
	// the device it is, "" for one not known
	deviceId string
	agentId  string
	name     string
	runId    string
}

// A run a search found, and the files it names that may be opened.
type sidecarSessionMatch struct {
	run   sidecarSessionRun
	files []SidecarSessionFile
}

// The days a list is grouped by, as unix milliseconds. The app's calendar gives them: a day is not always 24 hours.
type sidecarSessionDays struct {
	todayStartMillis     int64
	yesterdayStartMillis int64
	weekStartMillis      int64
}

// The runs of one read, and which of them have a row whatever the agents here hold. It is never written once made.
type sidecarSessionRuns struct {
	// newest first, each once
	runs []sidecarSessionRun
	// the place in runs of each id
	places map[string]int
	// the places with a row of their own, in order
	listed []int32
	// the newest listed run of each session, by the id of an earlier run of it
	sessions map[string]int32
	// how many of listed last ran on each device
	deviceCounts map[string]int
	// the helpers' runs have rows too
	helpers bool
}

// Every session once: a run the answer names twice counts once, and who holds it is not known.
func newSidecarSessionRuns(answered []sidecarSessionRun) *sidecarSessionRuns {
	return newSidecarSessionRunsOf(answered, false)
}

// See newSidecarSessionRuns. helpers is whether the helpers' runs have rows of their own.
func newSidecarSessionRunsOf(answered []sidecarSessionRun, helpers bool) *sidecarSessionRuns {
	self := &sidecarSessionRuns{
		helpers:  helpers,
		runs:     make([]sidecarSessionRun, 0, len(answered)),
		places:   make(map[string]int, len(answered)),
		sessions: map[string]int32{},

		deviceCounts: map[string]int{},
	}
	for _, run := range answered {
		if place, ok := self.places[run.runId]; ok {
			self.runs[place].claimKnown = false
			self.runs[place].holder = ""
			continue
		}
		self.places[run.runId] = len(self.runs)
		self.runs = append(self.runs, run)
	}
	if !slices.IsSortedFunc(self.runs, compareSidecarSessionRuns) {
		slices.SortFunc(self.runs, compareSidecarSessionRuns)
		for i := range self.runs {
			self.places[self.runs[i].runId] = i
		}
	}
	continued := map[string]bool{}
	for i := range self.runs {
		if before := self.runs[i].continuesRunId; before != "" {
			continued[before] = true
		}
	}
	for i := range self.runs {
		run := &self.runs[i]
		if (helpers || !run.helper) && (!continued[run.runId] || run.claimKnown && run.holder != "") {
			self.listed = append(self.listed, int32(i))
			self.deviceCounts[run.deviceId] += 1
		}
	}
	for _, place := range self.listed {
		// each run is walked once: a walk that meets a run already in a session ends, and so does a loop in the record
		for before := self.runs[place].continuesRunId; before != ""; {
			if _, ok := self.sessions[before]; ok {
				break
			}
			self.sessions[before] = place
			i, ok := self.places[before]
			if !ok {
				break
			}
			before = self.runs[i].continuesRunId
		}
	}
	return self
}

// The runs with those of one device alone listed.
func (self *sidecarSessionRuns) on(deviceId string) *sidecarSessionRuns {
	narrowed := *self
	narrowed.listed = make([]int32, 0, self.deviceCounts[deviceId])
	for _, place := range self.listed {
		if self.runs[place].deviceId == deviceId {
			narrowed.listed = append(narrowed.listed, place)
		}
	}
	return &narrowed
}

// The newer run first, and two of one time by their ids, as the list of the rows orders them.
func compareSidecarSessionRuns(a sidecarSessionRun, b sidecarSessionRun) int {
	if order := cmp.Compare(b.lastMillis, a.lastMillis); order != 0 {
		return order
	}
	return strings.Compare(b.runId, a.runId)
}

// What the rows are made with, beside the runs. It is never written once made.
type sidecarSessionsScope struct {
	settings *sidecarSessionsSettings
	// the agents of this device's harness
	agents []sidecarSessionAgent
	// those of the member's other harnesses, as far as they answered
	elsewhere []sidecarSessionElsewhere
	// the agent whose session the bot shows, "" for none
	currentAgentId string
	// this device, "" when it is not known
	deviceId string
	// the names of the person's devices, by id
	deviceNames map[string]string
	// why no session that another device runs can be joined from here, "" for no such reason
	joinDeniedBy string
	days         sidecarSessionDays
}

// The sessions as they are listed. It is never written once made.
type sidecarSessions struct {
	*sidecarSessionsScope
	runs *sidecarSessionRuns
	// the files a search found in each session, by its run; nil for a list that is not a search's
	files map[string][]SidecarSessionFile

	// the place in agents of each run held here
	agentPlaces map[string]int
	// the place in elsewhere of each run that another harness has open
	elsewherePlaces map[string]int
	// the runs that agents have open and the record does not list, in the order of their rows
	fresh []sidecarSessionRun
	// the places of the runs with a row, in order, and of those that have one only because an agent holds them
	listed []int32
	held   []int32
}

// The list of the sessions of runs, with those of the agents here. shownDeviceId is the one device whose sessions runs
// lists, "" for all.
func newSidecarSessions(scope *sidecarSessionsScope, runs *sidecarSessionRuns, shownDeviceId string) *sidecarSessions {
	self := newSidecarSessionsOf(scope, runs, nil)
	add := func(runId string, deviceId string) {
		place, ok := runs.places[runId]
		if ok {
			deviceId = runs.runs[place].deviceId
		}
		if shownDeviceId != "" && shownDeviceId != deviceId {
			return
		}
		if !ok {
			self.fresh = append(self.fresh, sidecarSessionRun{runId: runId, deviceId: deviceId})
			return
		}
		if _, listed := slices.BinarySearch(runs.listed, int32(place)); !listed {
			self.held = append(self.held, int32(place))
		}
	}
	for i := range scope.agents {
		if runId := scope.agents[i].runId; runId != "" && self.agentPlaces[runId] == i && (runs.helpers || !scope.agents[i].helper) {
			add(runId, scope.deviceId)
		}
	}
	for i := range scope.elsewhere {
		open := &scope.elsewhere[i]
		if place, ok := self.elsewherePlaces[open.runId]; ok && place == i {
			add(open.runId, open.deviceId)
		}
	}
	slices.SortFunc(self.fresh, func(a sidecarSessionRun, b sidecarSessionRun) int {
		return strings.Compare(b.runId, a.runId)
	})
	slices.Sort(self.held)
	return self
}

func newSidecarSessionsOf(scope *sidecarSessionsScope, runs *sidecarSessionRuns, files map[string][]SidecarSessionFile) *sidecarSessions {
	self := &sidecarSessions{
		sidecarSessionsScope: scope,
		runs:                 runs,
		files:                files,
		agentPlaces:          map[string]int{},
		elsewherePlaces:      map[string]int{},
		listed:               runs.listed,
	}
	for i := range scope.agents {
		// the last agent named holds the run
		self.agentPlaces[scope.agents[i].runId] = i
	}
	for i := range scope.elsewhere {
		runId := scope.elsewhere[i].runId
		if _, here := self.agentPlaces[runId]; runId != "" && !here {
			self.elsewherePlaces[runId] = i
		}
	}
	return self
}

// The sessions a search found, of these, which are all of them: the one each run is in, once, with the files of every
// match in it. A run in no session here has a row of its own that offers nothing. shownDeviceId is as for the list.
func (self *sidecarSessions) matching(matches []sidecarSessionMatch, shownDeviceId string) *sidecarSessions {
	runs := []sidecarSessionRun{}
	files := map[string][]SidecarSessionFile{}
	for i := range matches {
		match := &matches[i]
		run := match.run
		if index := self.sessionIndexOf(run.runId); 0 <= index {
			run = self.run(index)
		} else if place, ok := self.runs.places[run.runId]; ok && self.runs.runs[place].helper {
			// what a helper said is found too, and opens as its own
			run = self.runs.runs[place]
		} else {
			run.claimKnown = false
			run.holder = ""
		}
		// the session stands for its earlier runs already
		run.continuesRunId = ""
		found, ok := files[run.runId]
		if !ok {
			runs = append(runs, run)
		}
		for _, file := range match.files {
			if !slices.Contains(found, file) {
				found = append(found, file)
			}
		}
		files[run.runId] = found
	}
	found := newSidecarSessionRunsOf(runs, true)
	if shownDeviceId != "" {
		found = found.on(shownDeviceId)
	}
	return newSidecarSessionsOf(self.sidecarSessionsScope, found, files)
}

// How many rows there are.
func (self *sidecarSessions) count() int {
	return len(self.fresh) + len(self.listed) + len(self.held)
}

// The place in the runs of the row at index, 0 the newest; -1 for an agent's run that is not listed, which are the
// first rows.
func (self *sidecarSessions) placeAt(index int) int {
	index -= len(self.fresh)
	if index < 0 {
		return -1
	}
	// held is a handful, so the two are merged by counting
	for i, place := range self.held {
		at, _ := slices.BinarySearch(self.listed, place)
		if index < at+i {
			return int(self.listed[index-i])
		}
		if index == at+i {
			return int(place)
		}
	}
	return int(self.listed[index-len(self.held)])
}

// The index of the row of runId, -1 for none.
func (self *sidecarSessions) indexOf(runId string) int {
	place, ok := self.runs.places[runId]
	if !ok {
		return slices.IndexFunc(self.fresh, func(run sidecarSessionRun) bool {
			return run.runId == runId
		})
	}
	at, listed := slices.BinarySearch(self.listed, int32(place))
	before, held := slices.BinarySearch(self.held, int32(place))
	if !listed && !held {
		return -1
	}
	return len(self.fresh) + at + before
}

// The index of the session that holds runId: its own row, else the newest run that continues it through any number of
// others. -1 for none.
func (self *sidecarSessions) sessionIndexOf(runId string) int {
	if index := self.indexOf(runId); 0 <= index {
		return index
	}
	place, ok := self.runs.sessions[runId]
	if !ok {
		return -1
	}
	return self.indexOf(self.runs.runs[place].runId)
}

// The index of the first row older than a run that ran at lastMillis: past those of that time and a greater id too.
func (self *sidecarSessions) indexAfter(lastMillis int64, runId string) int {
	run := sidecarSessionRun{runId: runId, lastMillis: lastMillis}
	after := func(places []int32) int {
		return sort.Search(len(places), func(i int) bool {
			return compareSidecarSessionRuns(run, self.runs.runs[places[i]]) < 0
		})
	}
	return len(self.fresh) + after(self.listed) + after(self.held)
}

// The run of the row at index.
func (self *sidecarSessions) run(index int) sidecarSessionRun {
	if place := self.placeAt(index); 0 <= place {
		return self.runs.runs[place]
	}
	return self.fresh[index]
}

// The name of a device: the member's own, else the one its harness gives.
func (self *sidecarSessions) nameOf(deviceId string) string {
	if name := self.deviceNames[deviceId]; name != "" || deviceId == "" {
		return name
	}
	for i := range self.elsewhere {
		if self.elsewhere[i].deviceId == deviceId {
			return self.elsewhere[i].harnessName
		}
	}
	return ""
}

// The row at index.
func (self *sidecarSessions) row(index int) *SidecarSessionRow {
	run := self.run(index)
	var agent *sidecarSessionAgent
	if i, ok := self.agentPlaces[run.runId]; ok {
		agent = &self.agents[i]
	}
	row := &SidecarSessionRow{
		Key:            run.runId,
		Label:          run.label,
		LastMillis:     run.lastMillis,
		Period:         self.period(run.lastMillis),
		DeviceId:       run.deviceId,
		DeviceName:     self.nameOf(run.deviceId),
		Here:           self.deviceId != "" && run.deviceId == self.deviceId,
		ContextPercent: -1,
		NotChecked:     run.notChecked,
		Files:          NewSidecarSessionFileList(),
	}
	for _, file := range self.files[run.runId] {
		row.Files.Add(&file)
	}
	isOpen := agent != nil && !agent.waits
	if agent != nil {
		if row.Label == "" {
			row.Label = agent.name
		}
		row.InUseHere = true
	}
	if isOpen {
		row.AgentId = agent.agentId
		row.CutOff = agent.cutOff
		row.Current = agent.agentId == self.currentAgentId
		if row.Current && 0 <= agent.contextTokens && 0 < agent.contextWindow {
			row.ContextTokens = agent.contextTokens
			row.ContextWindow = agent.contextWindow
			row.ContextPercent = sidecarPercentOf(agent.contextTokens, agent.contextWindow)
			row.ContextNearFull = int64(self.settings.ContextWarnPercent) <= row.ContextPercent
		}
	}
	heldElsewhere := run.claimKnown && run.holder != "" && run.holder != sidecarSessionHolderDevice+self.deviceId
	if heldElsewhere {
		row.HarnessId = run.holder
		row.HolderDeviceId = strings.TrimPrefix(run.holder, sidecarSessionHolderDevice)
		row.HolderName = self.nameOf(row.HolderDeviceId)
	}
	if i, ok := self.elsewherePlaces[run.runId]; ok {
		// the harness that has it open says so itself, which is newer than what the record holds here
		open := &self.elsewhere[i]
		heldElsewhere = true
		row.HarnessId = open.harnessId
		row.HarnessAgentId = open.agentId
		row.HolderDeviceId = open.deviceId
		row.HolderName = open.harnessName
		if row.HolderName == "" {
			row.HolderName = self.nameOf(open.deviceId)
		}
		if row.Label == "" {
			row.Label = open.name
		}
	}
	// the devices' reason says nothing of an enclave
	joinable := self.joinDeniedBy == "" || !strings.HasPrefix(row.HarnessId, sidecarSessionHolderDevice)
	switch {
	case heldElsewhere && !isOpen && self.deviceId != "" && joinable:
		row.Action = SidecarSessionActionJoin
	case heldElsewhere:
		row.Action = SidecarSessionActionUnavailable
	case row.Current && agent.running:
		row.Action = SidecarSessionActionWorking
	case row.Current:
		row.Action = SidecarSessionActionCompact
	case isOpen:
		row.Action = SidecarSessionActionOpen
	case agent != nil:
		row.Action = SidecarSessionActionUnavailable
	case run.claimKnown && run.holder == "":
		row.Action = SidecarSessionActionSwitch
	default:
		row.Action = SidecarSessionActionUnavailable
	}
	return row
}

// How much of whole part is, in percent, rounded down and at most 100. part is not negative and whole is positive.
func sidecarPercentOf(part int64, whole int64) int64 {
	high, low := bits.Mul64(uint64(min(part, whole)), 100)
	percent, _ := bits.Div64(high, low, uint64(whole))
	return int64(percent)
}

// A run whose first entry is not written yet, or of a day still to come, is today's.
func (self *sidecarSessions) period(lastMillis int64) string {
	switch {
	case self.days.todayStartMillis <= 0:
		return SidecarSessionPeriodNone
	case lastMillis == 0 || self.days.todayStartMillis <= lastMillis:
		return SidecarSessionPeriodToday
	case self.days.yesterdayStartMillis <= lastMillis:
		return SidecarSessionPeriodYesterday
	case self.days.weekStartMillis <= lastMillis:
		return SidecarSessionPeriodPastWeek
	}
	return SidecarSessionPeriodEarlier
}

// How many rows each heading stands over, those with none left out; no headings before the app named its days.
func (self *sidecarSessions) groups() *SidecarSessionGroupList {
	groups := NewSidecarSessionGroupList()
	if self.period(0) == SidecarSessionPeriodNone {
		return groups
	}
	start := 0
	add := func(period string, end int) {
		if start < end {
			groups.Add(&SidecarSessionGroup{Period: period, Count: end - start})
		}
		start = max(start, end)
	}
	// no id is less than "", so a run of the very start of a day is that day's
	add(SidecarSessionPeriodToday, self.indexAfter(self.days.todayStartMillis, ""))
	add(SidecarSessionPeriodYesterday, self.indexAfter(self.days.yesterdayStartMillis, ""))
	add(SidecarSessionPeriodPastWeek, self.indexAfter(self.days.weekStartMillis, ""))
	add(SidecarSessionPeriodEarlier, self.count())
	return groups
}

// The devices the sessions last ran on, with how many each has: this one first, then the most first.
func (self *sidecarSessions) devices() *SidecarSessionDeviceList {
	counts := maps.Clone(self.runs.deviceCounts)
	for _, place := range self.held {
		counts[self.runs.runs[place].deviceId] += 1
	}
	for i := range self.fresh {
		counts[self.fresh[i].deviceId] += 1
	}
	devices := NewSidecarSessionDeviceList()
	for deviceId, count := range counts {
		devices.Add(&SidecarSessionDevice{
			DeviceId: deviceId,
			Name:     self.nameOf(deviceId),
			Here:     deviceId != "" && deviceId == self.deviceId,
			Count:    count,
		})
	}
	slices.SortFunc(devices.values, func(a *SidecarSessionDevice, b *SidecarSessionDevice) int {
		if a.Here != b.Here {
			if a.Here {
				return -1
			}
			return 1
		}
		if order := cmp.Compare(b.Count, a.Count); order != 0 {
			return order
		}
		return strings.Compare(a.DeviceId, b.DeviceId)
	})
	return devices
}

// The older row first; one that is only starting is the newest.
func compareSidecarSessionRows(a *SidecarSessionRow, b *SidecarSessionRow) int {
	if (a.LastMillis == 0) != (b.LastMillis == 0) {
		if a.LastMillis == 0 {
			return 1
		}
		return -1
	}
	return cmp.Compare(a.LastMillis, b.LastMillis)
}

// The rows beside one the list holds, as its window asks. The row may have gone since: its place counts then.
func (self *sidecarSessions) page(request *sidecarPageRequest[SidecarSessionRow]) *sidecarPage[SidecarSessionRow] {
	count := self.count()
	// the rows newer than from are those before newer, and the older ones begin at older
	newer, older := count, 0
	if from := request.from; from != nil {
		index := self.indexOf(from.Key)
		switch {
		case 0 <= index && request.inclusive:
			newer, older = index+1, index
		case 0 <= index:
			newer, older = index, index+1
		case from.LastMillis == 0:
			newer, older = 0, 0
		default:
			index = self.indexAfter(from.LastMillis, from.Key)
			newer, older = index, index
		}
	}
	first, end := older, min(older+request.rowCount, count)
	more := end < count
	if !request.older {
		first, end = max(newer-request.rowCount, 0), newer
		more = 0 < first
	}
	page := &sidecarPage[SidecarSessionRow]{
		rows:       make([]*SidecarSessionRow, 0, end-first),
		more:       more,
		totalCount: count,
	}
	for i := first; i < end; i += 1 {
		page.rows = append(page.rows, self.row(i))
	}
	return page
}

// What a harness is called where it holds a run on a device.
const sidecarSessionHolderDevice = "device:"

// A harness's name with a device's id in its one text, the key under which a view of it is held. Any other name stays.
func sidecarHarnessNameOf(harness string) string {
	device, ok := strings.CutPrefix(harness, sidecarSessionHolderDevice)
	if !ok {
		return harness
	}
	return sidecarSessionHolderDevice + idTextOf(device)
}

// Whether a path a search returned may be offered to open: a name relative to the run's own workspace, which only a run
// with an agent has, or an address of a file in a repository. It is a model's text: one that climbs, starts at a root,
// names a drive or hides characters is dropped, and nothing here opens it.
func sidecarSessionFilePath(path string, hasAgent bool) bool {
	if strings.TrimSpace(path) == "" || path != strings.TrimSpace(path) || strings.ContainsRune(path, '\\') || sidecarHasHiddenRune(path) {
		return false
	}
	name, remote := strings.CutPrefix(path, "ur://")
	if !remote && (!hasAgent || strings.ContainsRune(path, ':')) {
		return false
	}
	parts := strings.Split(name, "/")
	if remote && len(parts) < 3 {
		return false
	}
	return !slices.ContainsFunc(parts, func(part string) bool {
		return part == "" || part == "." || part == ".."
	})
}

// Whether text has a character that draws nothing or turns the text around it: a control, or a direction mark.
func sidecarHasHiddenRune(text string) bool {
	return strings.ContainsFunc(text, func(r rune) bool {
		return r < 0x20 || 0x7f <= r && r <= 0x9f || r == 0x061c || r == 0x200e || r == 0x200f ||
			0x202a <= r && r <= 0x202e || 0x2066 <= r && r <= 0x2069
	})
}

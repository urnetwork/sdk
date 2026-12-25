//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_attached_rows.go -- a run in a session of a harness that is open on one of the person's devices, and the
// sessions a run can go to, as the screens show them (DESIGN-UI.md's T19 to T21). Nothing here reads a source.
//
// What a session answers, its tool and its prompt are another program's text, which the app shows as such. A control is
// offered only for a state this build knows, on the device that sent the run.

import (
	"cmp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Where a run is (SidecarAttachedRun.State). Keep these untyped so gomobile exports them on every app platform.
const (
	SidecarAttachedQueued  = "queued"
	SidecarAttachedWorking = "working"
	// at a prompt of its harness
	SidecarAttachedWaiting  = "waiting"
	SidecarAttachedFinished = "finished"
	SidecarAttachedFailed   = "failed"
	SidecarAttachedStopped  = "stopped"
	// a state this build does not know: it has no controls
	SidecarAttachedUnknown = "unknown"
)

// What the runs are limited to (Search), "" for all.
const (
	SidecarAttachedFilterNeedsYou = "needs_you"
	SidecarAttachedFilterWorking  = "working"
	SidecarAttachedFilterQueued   = "queued"
	SidecarAttachedFilterEnded    = "ended"
)

// Who can answer a prompt (SidecarAttachedPrompt.State).
const (
	// the person, here
	SidecarAttachedPromptAnswer = "answer"
	// it was answered here, and the session has not said so yet
	SidecarAttachedPromptAnswered = "answered"
	// the person, on the device that sent the run
	SidecarAttachedPromptElsewhere = "elsewhere"
	// whoever is at the session's own device
	SidecarAttachedPromptThere = "there"
)

// How a run takes words (SidecarAttachedRun.Steer), "" when it does not.
const (
	SidecarAttachedSteerNow       = "now"
	SidecarAttachedSteerAfterTurn = "after_turn"
)

// What a run does when its session is busy (Send, SwitchTo).
const (
	SidecarAttachedAuto       = "auto"
	SidecarAttachedQueue      = "queue"
	SidecarAttachedNewSession = "new_session"
)

// What the person asked of a run (SidecarAttachedRun.Sending and FailedAct).
const (
	SidecarAttachedActAllow  = "allow"
	SidecarAttachedActDeny   = "deny"
	SidecarAttachedActSteer  = "steer"
	SidecarAttachedActSwitch = "switch"
	SidecarAttachedActStop   = "stop"
)

// Why it was not taken (SidecarAttachedRun.FailedReason, SidecarAttachedSend.FailedReason).
const (
	SidecarAttachedFailedOffline = "offline"
	// what was shown is not so any more: nothing was done
	SidecarAttachedFailedChanged = "changed"
	// no answer came. It may have been done, so the runs are read again before it can be asked again
	SidecarAttachedFailedUnsure = "unsure"
	SidecarAttachedFailedOther  = "failed"
)

// A permission that a session asks for. Immutable.
type SidecarAttachedPrompt struct {
	Id string `json:"id"`
	// as the harness shows it: whole, never cut
	Text string `json:"text"`
	// where the session is
	Device string `json:"device"`
	// a SidecarAttachedPrompt* value, and whether Answer takes it now: not while something else is on its way
	State     string `json:"state"`
	CanAnswer bool   `json:"can_answer"`
	// until when it can be answered here
	DeadlineMillis int64 `json:"deadline_millis"`
}

// One run. Immutable.
type SidecarAttachedRun struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// the session: a device's and a project's names, and the harness's
	Device  string `json:"device"`
	Session string `json:"session"`
	Project string `json:"project"`
	Harness string `json:"harness"`
	// the model's id, and what a person reads for it
	Model     string `json:"model"`
	ModelName string `json:"model_name"`
	Effort    string `json:"effort"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// what was asked, in the sender's words
	Task       string `json:"task"`
	SentMillis int64  `json:"sent_millis"`

	// a SidecarAttached* state
	State string `json:"state"`
	// of a queued one: its place, 0 for none yet, and whether its device has not answered for a minute
	Position int  `json:"position"`
	Away     bool `json:"away"`
	// it starts after the turn that runs in the session
	AfterTurn bool `json:"after_turn"`
	// why it waits or was refused, the core's names for it, and what the harness says of a limit
	ReasonId   string `json:"reason_id"`
	Code       string `json:"code"`
	ReasonText string `json:"reason_text"`
	// what it does now
	Tool      string `json:"tool"`
	LastWords string `json:"last_words"`
	// how it ended: what the session answered, and its name for why it stopped
	Result     string `json:"result"`
	StopReason string `json:"stop_reason"`
	// Task, LastWords or Result is cut here: OpenRun gives them whole
	IsCut bool `json:"is_cut"`

	// nil for none
	Prompt *SidecarAttachedPrompt `json:"prompt"`

	CanStop bool `json:"can_stop"`
	// a SidecarAttachedSteer* value
	Steer string `json:"steer"`
	// SidecarAttachedNewSession or SidecarAttachedQueue where the person can change that, "" where not
	SwitchTo string `json:"switch_to"`

	// a SidecarAttachedAct* value on its way, and the last one that was not taken, with why
	Sending      string `json:"sending"`
	FailedAct    string `json:"failed_act"`
	FailedReason string `json:"failed_reason"`
	// the words that were not taken, to put back where they were typed
	UnsentText string `json:"unsent_text"`
}

func (self *SidecarAttachedRun) rowKey() string {
	return self.Key
}

func (self *SidecarAttachedRun) rowVersion() *int64 {
	return &self.Version
}

func (self *SidecarAttachedRun) hasEnded() bool {
	switch self.State {
	case SidecarAttachedFinished, SidecarAttachedFailed, SidecarAttachedStopped:
		return true
	}
	return false
}

func (self *SidecarAttachedRun) needsYou() bool {
	return self.Prompt != nil && self.Prompt.State == SidecarAttachedPromptAnswer
}

// The one filter a run is of.
func (self *SidecarAttachedRun) filter() string {
	switch {
	case self.hasEnded():
		return SidecarAttachedFilterEnded
	case self.needsYou():
		return SidecarAttachedFilterNeedsYou
	case self.State == SidecarAttachedQueued:
		return SidecarAttachedFilterQueued
	}
	return SidecarAttachedFilterWorking
}

// Whether words, in lower case, are in what a run is searched by: where it is, what was asked, and its tool.
func (self *SidecarAttachedRun) has(words string) bool {
	for _, text := range []string{self.Device, self.Session, self.Project, self.Harness, self.Model, self.ModelName, self.Tool, self.Task} {
		if strings.Contains(strings.ToLower(text), words) {
			return true
		}
	}
	return false
}

type SidecarAttachedRunList struct {
	exportedList[*SidecarAttachedRun]
}

func NewSidecarAttachedRunList() *SidecarAttachedRunList {
	return &SidecarAttachedRunList{
		exportedList: *newExportedList[*SidecarAttachedRun](),
	}
}

var sidecarAttachedFilterOrder = []string{
	SidecarAttachedFilterNeedsYou,
	SidecarAttachedFilterWorking,
	SidecarAttachedFilterQueued,
	SidecarAttachedFilterEnded,
}

// The run that is shown later first, as a list's compare has it. What waits for the person is shown first, the oldest
// of it first; then by where they are, each the newest first.
func compareSidecarAttachedRuns(a *SidecarAttachedRun, b *SidecarAttachedRun) int {
	filterA, filterB := a.filter(), b.filter()
	if filterA != filterB {
		return cmp.Compare(slices.Index(sidecarAttachedFilterOrder, filterB), slices.Index(sidecarAttachedFilterOrder, filterA))
	}
	if filterA == SidecarAttachedFilterNeedsYou {
		return cmp.Compare(b.SentMillis, a.SentMillis)
	}
	return cmp.Compare(a.SentMillis, b.SentMillis)
}

// A run as a source reads it. Immutable.
type sidecarAttachedRunRead struct {
	id      string
	device  string
	session string
	project string
	harness string
	model   string
	tierId  string
	effort  string
	task    string
	// a SidecarAttached* state
	state        string
	sentMillis   int64
	acknowledged bool
	position     int
	afterTurn    bool
	reasonId     string
	code         string
	reasonText   string
	tool         string
	lastWords    string
	result       string
	stopReason   string
	prompt       *sidecarAttachedPromptRead
	stoppable    bool
	steer        string
	switchTo     string
}

type sidecarAttachedPromptRead struct {
	id             string
	text           string
	device         string
	deadlineMillis int64
	// this device is the member's own, it sent the run, and the session relays the prompt
	personal bool
	local    bool
	relayed  bool
}

// What the person did to a run on this screen, beside what the source reads of it. Immutable: a change is another value.
type sidecarAttachedMark struct {
	sending          string
	failedAct        string
	failedReason     string
	unsentText       string
	answeredPromptId string
	// the read after which it can be asked again, 0 for at once
	afterRead uint64
}

// A session's prompt can be answered by its id alone.
func isSidecarAttachedPromptId(id string) bool {
	if len(id) != 32 {
		return false
	}
	for _, digit := range []byte(id) {
		if !('0' <= digit && digit <= '9' || 'a' <= digit && digit <= 'f') {
			return false
		}
	}
	return true
}

func (self *sidecarAttachedRunRead) promptShown(mark *sidecarAttachedMark, nowMillis int64) *SidecarAttachedPrompt {
	prompt := self.prompt
	if prompt == nil {
		if self.state != SidecarAttachedWaiting {
			return nil
		}
		// it waits, and the harness has not said at what
		return &SidecarAttachedPrompt{Device: self.device, State: SidecarAttachedPromptThere}
	}
	shown := &SidecarAttachedPrompt{
		Id:             prompt.id,
		Text:           prompt.text,
		Device:         cmp.Or(prompt.device, self.device),
		State:          SidecarAttachedPromptThere,
		DeadlineMillis: prompt.deadlineMillis,
	}
	switch {
	case self.state != SidecarAttachedWaiting || !prompt.relayed || prompt.deadlineMillis <= nowMillis:
	case !prompt.local:
		shown.State = SidecarAttachedPromptElsewhere
	case !prompt.personal || !isSidecarAttachedPromptId(prompt.id) || strings.TrimSpace(prompt.text) == "":
	case mark.answeredPromptId == prompt.id:
		shown.State = SidecarAttachedPromptAnswered
	default:
		shown.State = SidecarAttachedPromptAnswer
	}
	return shown
}

// The device of a run sent this long ago is away while it has not said that it has it.
const sidecarAttachedAwayMillis = int64(time.Minute / time.Millisecond)

// The run as it is shown now, its texts whole.
func (self *sidecarAttachedRunRead) shown(mark *sidecarAttachedMark, nowMillis int64, readNumber uint64) *SidecarAttachedRun {
	if mark == nil {
		mark = &sidecarAttachedMark{}
	}
	row := &SidecarAttachedRun{
		Key:          self.id,
		Device:       self.device,
		Session:      self.session,
		Project:      self.project,
		Harness:      self.harness,
		Model:        self.model,
		ModelName:    sidecarModelShownName(nil, self.model),
		TierId:       self.tierId,
		Effort:       self.effort,
		Task:         self.task,
		SentMillis:   self.sentMillis,
		State:        self.state,
		ReasonId:     self.reasonId,
		Code:         self.code,
		ReasonText:   self.reasonText,
		Tool:         self.tool,
		LastWords:    self.lastWords,
		Result:       self.result,
		StopReason:   self.stopReason,
		Sending:      mark.sending,
		FailedAct:    mark.failedAct,
		FailedReason: mark.failedReason,
		UnsentText:   mark.unsentText,
	}
	if row.State == SidecarAttachedUnknown || row.hasEnded() {
		// what was asked of it last is over
		row.Sending = ""
		return row
	}
	row.Prompt = self.promptShown(mark, nowMillis)
	row.AfterTurn = self.afterTurn
	if self.state == SidecarAttachedQueued {
		row.Position = self.position
		row.Away = !self.acknowledged && 0 < self.sentMillis && sidecarAttachedAwayMillis <= nowMillis-self.sentMillis
	}
	if mark.sending != "" || readNumber < mark.afterRead {
		return row
	}
	if row.needsYou() {
		row.Prompt.CanAnswer = true
	}
	row.CanStop = self.stoppable
	if self.state != SidecarAttachedQueued {
		switch self.steer {
		case SidecarAttachedSteerNow, SidecarAttachedSteerAfterTurn:
			row.Steer = self.steer
		}
	} else if self.acknowledged && 0 < self.position && self.stoppable {
		switch self.switchTo {
		case SidecarAttachedNewSession, SidecarAttachedQueue:
			row.SwitchTo = self.switchTo
		}
	}
	return row
}

// When the run is to be shown another way with nothing read, 0 for never.
func (self *sidecarAttachedRunRead) changesAtMillis(nowMillis int64) int64 {
	at := int64(0)
	if self.state == SidecarAttachedQueued && !self.acknowledged && 0 < self.sentMillis {
		at = self.sentMillis + sidecarAttachedAwayMillis
	}
	if self.state == SidecarAttachedWaiting && self.prompt != nil && self.prompt.relayed {
		at = self.prompt.deadlineMillis
	}
	if at <= nowMillis {
		return 0
	}
	return at
}

// The start of a text that a row shows, and whether there is more of it.
func sidecarAttachedCut(text string, byteCount int) (string, bool) {
	if len(text) <= byteCount {
		return text, false
	}
	for 0 < byteCount && !utf8.RuneStart(text[byteCount]) {
		byteCount -= 1
	}
	return text[:byteCount], true
}

// Cuts the long texts of a row. Its prompt stays whole.
func (self *SidecarAttachedRun) cut(byteCount int) *SidecarAttachedRun {
	for _, text := range []*string{&self.Task, &self.LastWords, &self.Result} {
		cut, isCut := sidecarAttachedCut(*text, byteCount)
		*text = cut
		self.IsCut = self.IsCut || isCut
	}
	return self
}

// The notice of a harness that a session's offer is bound to. A value.
type sidecarAttachedNotice struct {
	id       string
	version  int64
	revision int64
	locale   string
	text     string
	// not a part of what was shown
	acknowledged bool
	// it asks nothing itself: the send waits for the page of the privacy tiers
	onPage bool
}

// Whether a send to it needs no yes to this text.
func (self *sidecarAttachedNotice) isSettled() bool {
	return self.acknowledged || self.onPage
}

func (self sidecarAttachedNotice) sameText(other sidecarAttachedNotice) bool {
	self.acknowledged, self.onPage = other.acknowledged, other.onPage
	return self == other
}

// One offer as a source reads it: a session with one of its models at one effort. Immutable.
type sidecarAttachedOffer struct {
	// names exactly this offer as it is now. It is another one whenever its device tells of itself again
	id       string
	deviceId string
	device   string
	session  string
	project  string
	binary   string
	harness  string
	// its privacy tier, "" where nothing says one
	tierId string
	// the model's id, "harness/<binary>/<model>", and the company's name for it
	model      string
	modelName  string
	effort     string
	permission string
	path       string
	whenBusy   string
	busy       bool
	closed     bool
	// when its device last told of it
	updatedMillis int64
	// nil where there is no current one, and then nothing is sent
	notice *sidecarAttachedNotice
}

func (self *sidecarAttachedOffer) isWhole() bool {
	for _, text := range []string{self.id, self.device, self.session, self.binary, self.harness, self.model, self.effort, self.permission, self.path} {
		if strings.TrimSpace(text) == "" {
			return false
		}
	}
	switch self.whenBusy {
	case SidecarAttachedAuto, SidecarAttachedQueue, SidecarAttachedNewSession:
	default:
		return false
	}
	return self.notice != nil && self.notice.id == "harness:"+self.binary && 0 < self.notice.version && strings.TrimSpace(self.notice.text) != ""
}

// One session that a run can go to. Immutable.
type SidecarAttachedSession struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	Device  string `json:"device"`
	Project string `json:"project"`
	Session string `json:"session"`
	Harness string `json:"harness"`
	// a SidecarModelTier* value, "" where nothing says one
	TierId string `json:"tier_id"`
	// the company's name for it, what a person reads for it, and the effort the run will have
	Model     string `json:"model"`
	ModelName string `json:"model_name"`
	Effort    string `json:"effort"`
	// what the session may do without asking, the harness's name for it: always shown
	Permission string `json:"permission"`
	Busy       bool   `json:"busy"`
}

type SidecarAttachedSessionList struct {
	exportedList[*SidecarAttachedSession]
}

func NewSidecarAttachedSessionList() *SidecarAttachedSessionList {
	return &SidecarAttachedSessionList{
		exportedList: *newExportedList[*SidecarAttachedSession](),
	}
}

// A session with a model, and its offers from the least effort to the greatest.
type sidecarAttachedSession struct {
	key    string
	offers []*sidecarAttachedOffer
}

// The offers by their sessions and models, in the order they came. Two of one effort are one: the first.
func sidecarAttachedSessionsOf(offers []*sidecarAttachedOffer) []*sidecarAttachedSession {
	sessions := []*sidecarAttachedSession{}
	held := map[string]*sidecarAttachedSession{}
	for _, offer := range offers {
		key := strings.Join([]string{cmp.Or(offer.deviceId, offer.device), offer.session, offer.model, offer.project, offer.path, offer.permission}, "\n")
		session := held[key]
		if session == nil {
			session = &sidecarAttachedSession{key: key}
			held[key] = session
			sessions = append(sessions, session)
		}
		if !slices.ContainsFunc(session.offers, func(other *sidecarAttachedOffer) bool { return other.effort == offer.effort }) {
			session.offers = append(session.offers, offer)
		}
	}
	return sessions
}

// The session's offer at an effort, nil for none. "" and "max" are the most it has, "min" the least.
func (self *sidecarAttachedSession) at(effort string) *sidecarAttachedOffer {
	for _, offer := range self.offers {
		if strings.EqualFold(offer.effort, effort) {
			return offer
		}
	}
	switch strings.ToLower(effort) {
	case "", "max":
		return self.offers[len(self.offers)-1]
	case "min":
		return self.offers[0]
	}
	return nil
}

// Whether what the person was shown of this offer is what other is, whatever its session does now.
func (self *sidecarAttachedOffer) showsAs(other *sidecarAttachedOffer) bool {
	return self.tierId == other.tierId && self.deviceId == other.deviceId && self.device == other.device && self.session == other.session && self.project == other.project &&
		self.binary == other.binary && self.harness == other.harness && self.model == other.model && self.modelName == other.modelName &&
		self.effort == other.effort && self.permission == other.permission && self.path == other.path &&
		self.notice != nil && other.notice != nil && self.notice.sameText(*other.notice)
}

// The key of the row that shows the offer, out of its session's: another one when it is shown at another effort.
func (self *sidecarAttachedOffer) rowKey(sessionKey string) string {
	return sessionKey + "\n" + self.effort
}

func (self *sidecarAttachedOffer) shown(sessionKey string) *SidecarAttachedSession {
	return &SidecarAttachedSession{
		Key:        self.rowKey(sessionKey),
		Device:     self.device,
		Project:    self.project,
		Session:    self.session,
		Harness:    self.harness,
		TierId:     self.tierId,
		Model:      self.modelName,
		ModelName:  sidecarModelShownName(nil, self.modelName),
		Effort:     self.effort,
		Permission: self.permission,
		Busy:       self.busy,
	}
}

func (self *SidecarAttachedSession) has(words string) bool {
	for _, text := range []string{self.Device, self.Project, self.Session, self.Harness} {
		if strings.Contains(strings.ToLower(text), words) {
			return true
		}
	}
	return false
}

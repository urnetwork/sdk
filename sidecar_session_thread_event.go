//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_session_thread_event.go -- a run's events and its record's entries as
// the thread reads them (DESIGN-COMPUTE.md, 7.6 and 24.5): the members it draws,
// and what makes a card. A member of another type than it should be is as one that
// is not there, and a kind this build does not know is skipped, never an error.

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/urnetwork/sidecar"
)

// The kinds of events the thread draws.
const (
	sidecarThreadEventAgentStart       = "agent_start"
	sidecarThreadEventAgentEnd         = "agent_end"
	sidecarThreadEventAgentSettled     = "agent_settled"
	sidecarThreadEventTurnStart        = "turn_start"
	sidecarThreadEventMessageStart     = "message_start"
	sidecarThreadEventMessageUpdate    = "message_update"
	sidecarThreadEventMessageEnd       = "message_end"
	sidecarThreadEventToolStart        = "tool_execution_start"
	sidecarThreadEventToolUpdate       = "tool_execution_update"
	sidecarThreadEventToolEnd          = "tool_execution_end"
	sidecarThreadEventQueue            = "queue_update"
	sidecarThreadEventCompactionStart  = "compaction_start"
	sidecarThreadEventCompactionEnd    = "compaction_end"
	sidecarThreadEventRetryStart       = "auto_retry_start"
	sidecarThreadEventRetryEnd         = "auto_retry_end"
	sidecarThreadEventApprovalPending  = "approval_pending"
	sidecarThreadEventApprovalResolved = "approval_resolved"
	sidecarThreadEventCallParked       = "call_parked"
	sidecarThreadEventCallResumed      = "call_resumed"
	sidecarThreadEventJobStart         = "job_start"
	sidecarThreadEventJobUpdate        = "job_update"
	sidecarThreadEventJobEnd           = "job_end"
	sidecarThreadEventWait             = "wait"
	sidecarThreadEventAttestation      = "attestation"
	sidecarThreadEventUsage            = "usage"
	sidecarThreadEventReview           = "review"
	sidecarThreadEventSpawned          = "agent_spawned"
	sidecarThreadEventExited           = "agent_exited"
	sidecarThreadEventUiRequest        = "ui_request"
	sidecarThreadEventUiResponse       = "ui_response"
	sidecarThreadEventWork             = "work_update"
	sidecarThreadEventPlanCut          = "plan_cut"
	sidecarThreadEventPlanLimit        = "plan_limit"
	sidecarThreadEventProviderOnce     = "provider_once"
	sidecarThreadEventRedaction        = "redaction"
)

const (
	sidecarThreadRoleUser       = "user"
	sidecarThreadRoleAssistant  = "assistant"
	sidecarThreadRoleToolResult = "toolResult"

	sidecarThreadStopPending = "pending"
	sidecarThreadStopError   = "error"
	sidecarThreadStopAborted = "aborted"

	// the tool that runs a command of the core's own, whose line can hold a file
	sidecarThreadCommandTool = "ur"
	// a dialog that is a delivery's review, by its id (T70)
	sidecarThreadDeliveryReviewPrefix = "delivery_review/"
	// waits shorter than this say nothing to the person
	sidecarThreadLongWaitMillis = 2 * 60 * 1000
	// the most steps a plan card holds, and the longest plan it shows whole
	sidecarThreadPlanStepLimit      = 100
	sidecarThreadPlanWholeStepCount = 12
)

// One event, the members of every kind together.
type sidecarThreadEvent struct {
	Type  string `json:"type"`
	Agent string `json:"agent"`
	Seq   uint64 `json:"seq"`
	// a card with parts missing is none
	Withheld bool `json:"withheld"`
	// the size of an event that was too large to keep: its large members are gone
	Omitted int64 `json:"omitted"`

	// messages; Entry is the id of the message's entry in the record. A dialog's
	// Message is its text
	Entry                 string              `json:"entry"`
	Untrusted             bool                `json:"untrusted"`
	Message               json.RawMessage     `json:"message"`
	AssistantMessageEvent *sidecarThreadDelta `json:"assistantMessageEvent"`

	ToolCallId    string                `json:"toolCallId"`
	ToolName      string                `json:"toolName"`
	CommandTool   string                `json:"commandTool"`
	Args          json.RawMessage       `json:"args"`
	PartialResult *sidecarThreadContent `json:"partialResult"`
	// a tool's content, a compaction's counts, what the check of a machine found
	Result     json.RawMessage `json:"result"`
	IsError    bool            `json:"isError"`
	DurationMs *int64          `json:"durationMs"`

	PickWarning  string                 `json:"pick_warning"`
	Aborted      bool                   `json:"aborted"`
	ErrorMessage string                 `json:"errorMessage"`
	Steering     []string               `json:"steering"`
	FollowUp     []string               `json:"followUp"`
	Queued       []*sidecarThreadQueued `json:"queued"`
	Success      bool                   `json:"success"`
	Attempt      int64                  `json:"attempt"`
	MaxAttempts  int64                  `json:"maxAttempts"`
	LongWaits    []sidecarThreadWaited  `json:"longWaits"`
	Check        string                 `json:"check"`
	CheckDetail  string                 `json:"checkDetail"`
	Attempts     []sidecarThreadTry     `json:"attempts"`
	LeftOpen     []sidecarThreadLeft    `json:"leftOpen"`
	Remembered   []sidecarThreadLearned `json:"remembered"`
	NotStored    sidecarThreadNotStored `json:"notesNotStored"`

	ApprovalId string `json:"approvalId"`
	Kind       string `json:"kind"`
	Text       string `json:"text"`
	// the core's page of the request
	Page json.RawMessage `json:"page"`
	// the names of the devices that the page tells of, or that a started agent
	// runs on (sidecar_session_thread_away.go), nil for none
	deviceNames map[sidecar.Id]string
	Tainted     bool     `json:"tainted"`
	Evidence    []string `json:"evidence"`
	State       string   `json:"state"`
	// the device's own check decided
	Auto json.RawMessage `json:"auto"`
	Note string          `json:"note"`

	Parked *sidecarThreadParked `json:"parked"`
	// a wait, or whether the run waits for its plan's limit to end
	Wait json.RawMessage `json:"wait"`

	Run        string `json:"run"`
	Job        string `json:"job"`
	Revision   uint64 `json:"revision"`
	Call       string `json:"call"`
	Status     string `json:"status"`
	Error      string `json:"error"`
	QueuedMs   int64  `json:"queuedMs"`
	ElapsedMs  int64  `json:"elapsedMs"`
	Why        string `json:"why"`
	Output     string `json:"output"`
	StopReason string `json:"stopReason"`

	Model string `json:"model"`
	Label string `json:"label"`
	// of an attestation: the privacy tier that the call had, and who holds the
	// machine. Provider ran the model
	Tier          string              `json:"tier"`
	Holder        string              `json:"holder"`
	ChargeNanoUsd int64               `json:"chargeNanoUsd"`
	RunNanoUsd    int64               `json:"runNanoUsd"`
	TurnMeter     *sidecarThreadMeter `json:"turnMeter"`
	Name          string              `json:"name"`
	// where a started agent runs: local, "device:" and an id, or "enclave:" and a name
	Where string `json:"where"`
	Cut   struct {
		Step string `json:"step"`
		Why  string `json:"why"`
	} `json:"cut"`
	Plan string `json:"plan"`
	// of provider_once and an attestation
	Provider  string `json:"provider"`
	ResetAtMs int64  `json:"resetAtMs"`

	Id                string          `json:"id"`
	Method            string          `json:"method"`
	Title             string          `json:"title"`
	Options           []string        `json:"options"`
	Placeholder       string          `json:"placeholder"`
	DisclosureId      string          `json:"disclosureId"`
	DisclosureVersion int64           `json:"disclosureVersion"`
	Timeout           int64           `json:"timeout"`
	Work              json.RawMessage `json:"work"`
	Purpose           string          `json:"purpose"`
	Facts             json.RawMessage `json:"facts"`

	// a review event's card, nil for one that does not hold together
	review *SidecarThreadReviewView
}

type sidecarThreadDelta struct {
	Type         string `json:"type"`
	ContentIndex int    `json:"contentIndex"`
	Delta        string `json:"delta"`
}

type sidecarThreadContent struct {
	Content json.RawMessage `json:"content"`
	Details json.RawMessage `json:"details"`
}

type sidecarThreadWaited struct {
	Cause      string `json:"cause"`
	On         string `json:"on"`
	Call       string `json:"call"`
	DurationMs int64  `json:"duration_ms"`
}

type sidecarThreadTry struct {
	Index   int    `json:"index"`
	Status  string `json:"status"`
	NanoUsd int64  `json:"nano_usd"`
}

type sidecarThreadLeft struct {
	Id         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Why        string `json:"why"`
	Next       string `json:"next"`
	Untrusted  bool   `json:"untrusted"`
	Unverified bool   `json:"unverified"`
}

type sidecarThreadLearned struct {
	Id   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// The notes of a run that couldn't be stored by its end.
type sidecarThreadNotStored struct {
	Id    string `json:"id"`
	Count int64  `json:"count"`
}

// Why, as a SidecarThreadNotes* value.
func (self sidecarThreadNotStored) why() string {
	if self.Id == SidecarThreadNotesNotRead {
		return self.Id
	}
	return SidecarThreadNotesUnavailable
}

// The kind of what a run learned of the person's own ways, which it says. The rest,
// what worked and what did not, is in Settings > Memory.
const sidecarThreadLearnedPreference = "preference"

type sidecarThreadMeter struct {
	Attempt        int   `json:"attempt"`
	MentorConsults int   `json:"mentorConsults"`
	MentorNanoUsd  int64 `json:"mentorNanoUsd"`
}

// A call that waits for an approval while the agent goes on, or that went on
// after it.
type sidecarThreadParked struct {
	Call string `json:"call"`
	// the zero id for one that waits for something else
	Approval    string `json:"approval"`
	WaitingOn   string `json:"waiting_on"`
	Need        string `json:"need"`
	NeedOf      string `json:"need_of"`
	ChangedFrom string `json:"changed_from"`
	Outcome     string `json:"outcome"`
}

// What a run waits for, at its start and at its end.
type sidecarThreadWaiting struct {
	Id       uint64 `json:"id"`
	Phase    string `json:"phase"`
	Cause    string `json:"cause"`
	On       string `json:"on"`
	Holds    string `json:"holds"`
	Deadline string `json:"deadline"`
	Default  string `json:"default"`
	Call     string `json:"call"`
	Started  string `json:"started"`
}

// A message, in an event or in an entry of the record.
type sidecarThreadMessage struct {
	Role         string          `json:"role"`
	Content      json.RawMessage `json:"content"`
	Model        string          `json:"model"`
	StopReason   string          `json:"stopReason"`
	ErrorMessage string          `json:"errorMessage"`
	Timestamp    int64           `json:"timestamp"`
	// a person wrote it, as the core stamped it
	PersonMessage bool `json:"personMessage"`
	// a teammate wrote it, whom this device's person gave the session to for a while, as the core stamped it
	GuestMessage *sidecarThreadGuest `json:"guestMessage"`

	ToolCallId  string          `json:"toolCallId"`
	ToolName    string          `json:"toolName"`
	CommandTool string          `json:"commandTool"`
	IsError     bool            `json:"isError"`
	Details     json.RawMessage `json:"details"`
}

// The teammate who wrote a message, by the name that the core knew then.
type sidecarThreadGuest struct {
	Device string `json:"device"`
	Name   string `json:"name"`
}

// Says on a user's row who wrote it.
func (self *sidecarThreadMessage) setWriter(row *SidecarThreadRow) {
	row.Person = self.PersonMessage && self.GuestMessage == nil
	row.Untrusted = !row.Person
	if self.GuestMessage != nil {
		row.IsGuest = true
		row.GuestName = sidecarViewLine(self.GuestMessage.Name)
	}
}

// What a user's message says, as its writer wrote it: a teammate's text without the lines that the core sets around it for
// the model. A text whose end is gone has the first of them alone.
func (self *sidecarThreadMessage) writtenText(text string) string {
	if self.GuestMessage == nil || !strings.HasPrefix(text, sidecar.HarnessUntrustedBegin+" (from ") {
		return text
	}
	_, written, ok := strings.Cut(text, "\n")
	if !ok {
		return text
	}
	return strings.TrimSuffix(written, "\n"+sidecar.HarnessUntrustedEnd)
}

// One block of a message's content.
type sidecarThreadBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	Id        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

const (
	sidecarThreadBlockText     = "text"
	sidecarThreadBlockThinking = "thinking"
	sidecarThreadBlockToolCall = "toolCall"
)

// Reads encoded into value, taking a member of the wrong type as none; false for
// what is no JSON.
func sidecarThreadDecode(encoded []byte, value any) bool {
	err := json.Unmarshal(encoded, value)
	var typeError *json.UnmarshalTypeError
	return err == nil || errors.As(err, &typeError)
}

// An event, nil for one that cannot be read or was withheld.
func sidecarThreadEventOf(encoded []byte) *sidecarThreadEvent {
	event := &sidecarThreadEvent{}
	if !sidecarThreadDecode(encoded, event) || event.Withheld {
		return nil
	}
	if event.Type == sidecarThreadEventReview {
		event.review = sidecarThreadReviewOf(encoded)
	}
	return event
}

// The message of a message's event, nil for one whose message was left out.
func (self *sidecarThreadEvent) message() *sidecarThreadMessage {
	message := &sidecarThreadMessage{}
	if len(self.Message) == 0 || self.Message[0] != '{' || !sidecarThreadDecode(self.Message, message) {
		return nil
	}
	return message
}

// The blocks of a content, which can be a string.
func sidecarThreadBlocksOf(content json.RawMessage) []sidecarThreadBlock {
	if len(content) == 0 {
		return nil
	}
	if content[0] == '"' {
		text := ""
		if json.Unmarshal(content, &text) != nil {
			return nil
		}
		return []sidecarThreadBlock{{Type: sidecarThreadBlockText, Text: text}}
	}
	var blocks []sidecarThreadBlock
	sidecarThreadDecode(content, &blocks)
	return blocks
}

// The text of a content's text blocks, one after the other.
func sidecarThreadTextOf(content json.RawMessage) string {
	texts := []string{}
	for _, block := range sidecarThreadBlocksOf(content) {
		if block.Type == sidecarThreadBlockText {
			texts = append(texts, block.Text)
		}
	}
	return sidecarShownText(strings.Join(texts, ""))
}

// A tool call as it begins. The core's own command tool names the handler the
// harness chose, and never the command, which can hold a whole file.
func sidecarThreadToolOf(callId string, name string, commandTool string, arguments json.RawMessage) *SidecarThreadToolView {
	tool := &SidecarThreadToolView{
		CallId:          callId,
		Name:            sidecarThreadWords(name),
		State:           SidecarThreadToolRunning,
		DurationMillis:  -1,
		OutputByteCount: -1,
	}
	if name == sidecarThreadCommandTool {
		if commandTool = sidecarThreadWords(commandTool); strings.TrimSpace(commandTool) != "" {
			tool.Name = commandTool
		}
		return tool
	}
	var values map[string]any
	if 0 < len(arguments) && sidecarThreadDecode(arguments, &values) {
		tool.Summary = sidecarThreadSummaryOf(values)
	}
	return tool
}

// What a finished call's result shows beside its text: an edit's diff, what a web
// search found, or the events that no calendar took.
func sidecarThreadSetDetails(tool *SidecarThreadToolView, runId string, details json.RawMessage) {
	sidecarThreadSetCalendar(tool, runId, details)
	value := struct {
		Kind       string                       `json:"kind"`
		Need       string                       `json:"need"`
		Diff       string                       `json:"diff"`
		Objective  string                       `json:"objective"`
		Queries    []string                     `json:"queries"`
		Results    []*SidecarThreadSearchResult `json:"results"`
		NanoUsd    int64                        `json:"price_nano_usd"`
		Tier       sidecar.ModelTier            `json:"tier"`
		Engine     string                       `json:"engine"`
		PassedOver []struct {
			Engine string `json:"engine"`
			Reason string `json:"reason"`
		} `json:"passed_over"`
		Disclosure struct {
			Id      string `json:"id"`
			Version int64  `json:"version"`
		} `json:"disclosure"`
	}{}
	if len(details) == 0 || !sidecarThreadDecode(details, &value) {
		return
	}
	tool.Diff = sidecarThreadDiffOf(sidecarShownText(value.Diff))
	// The core says it of a call that it refused, which then failed. The details of a parked call have its need too,
	// which may be over since, and a tool's own details may say anything
	if value.Need == SidecarThreadNeedsPrivateInputNotHere && tool.State == SidecarThreadToolFailed {
		tool.Needs = value.Need
	}
	if value.Kind != "web_search" {
		return
	}
	search := &SidecarThreadSearch{
		Objective:         sidecarThreadWords(value.Objective),
		Queries:           sidecarThreadWordList(value.Queries),
		Results:           NewSidecarThreadSearchResultList(),
		NanoUsd:           value.NanoUsd,
		DisclosureId:      sidecarThreadWords(value.Disclosure.Id),
		DisclosureVersion: value.Disclosure.Version,
		TierId:            sidecarModelTierIdOf(value.Tier),
		EngineId:          sidecarThreadWords(value.Engine),
		PassedOver:        NewSidecarThreadSearchPassedList(),
	}
	if provider, ok := strings.CutPrefix(value.Disclosure.Id, sidecarModelTierFamilySearch+":"); ok && search.EngineId == "" {
		search.EngineId = sidecarThreadWords(provider)
	}
	search.ProviderName = sidecarThreadWords(sidecarModelProviderName(search.EngineId))
	for _, passed := range value.PassedOver {
		if engine := sidecarThreadWords(passed.Engine); engine != "" {
			search.PassedOver.Add(&SidecarThreadSearchPassed{
				EngineId: engine, ProviderName: sidecarThreadWords(sidecarModelProviderName(engine)), ReasonId: sidecarThreadWords(passed.Reason),
			})
		}
	}
	for _, result := range value.Results {
		if result == nil {
			continue
		}
		search.Results.Add(&SidecarThreadSearchResult{
			Title:   sidecarThreadWords(result.Title),
			Url:     sidecarThreadLinkOf(result.Url),
			Site:    sidecarThreadWords(result.Site),
			Date:    sidecarThreadWords(result.Date),
			Excerpt: sidecarThreadWords(result.Excerpt),
		})
	}
	tool.Search = search
}

// What the core says as the result of a call whose approval was not given, and that alone (HarnessRun.Outward): with the
// approval it asked for, or without where the answer came at once.
const sidecarThreadRefusalText = "the outward action was refused: "

var sidecarThreadRefusalPattern = &lazyRegexp{
	expression: `^` + sidecarThreadRefusalText + `(?:approval ([0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}) is (denied|cancelled|expired)|approval (denied|cancelled))$`,
}

// Shows a call as refused, from its own result, which the caller has found to be the harness's: what came from outside can
// say the same words. Only the result's message tells the two apart, as the record does, and not the call's own end. The
// record holds an approval apart from the call it was for, so on a thread that opens later this is what tells that the
// person was asked.
func sidecarThreadSetRefusal(tool *SidecarThreadToolView, text string) {
	found := sidecarThreadRefusalPattern.FindStringSubmatch(strings.TrimSpace(text))
	if tool.State != SidecarThreadToolFailed || found == nil {
		return
	}
	tool.ApprovalId = found[1]
	switch found[2] + found[3] {
	case "cancelled":
		tool.ParkedOutcome = "withdrawn"
	case "expired":
		tool.ParkedOutcome = "expired"
	default:
		tool.ParkedOutcome = "denied"
	}
}

// Sets a call's output, and its row's text to the end of it.
func sidecarThreadSetOutput(row *SidecarThreadRow, tool *SidecarThreadToolView, output string) {
	tail, omittedLineCount := sidecarThreadOutputTail(output)
	tool.OmittedLineCount = omittedLineCount
	tool.OutputByteCount = int64(len(output))
	row.text = sidecarTextOf(tail).following(&row.text)
}

// The check a run ended with, nil for an event that holds none, or one whose parts
// do not fit. attempt is the last try the run's costs named.
func sidecarThreadResultOf(event *sidecarThreadEvent, attempt int) *SidecarThreadResultView {
	if !slices.Contains([]string{"passed", "failed", "none"}, event.Check) {
		return nil
	}
	result := &SidecarThreadResultView{
		Check:       event.Check,
		CheckDetail: sidecarThreadWords(event.CheckDetail),
		Attempts:    NewSidecarThreadAttemptList(),
		LeftOpen:    NewSidecarThreadOpenList(),
		Remembered:  NewSidecarThreadMemoryList(),
	}
	indexes := map[int]bool{}
	failedCount := 0
	for _, try := range event.Attempts {
		if try.Index <= 0 || try.NanoUsd < 0 || indexes[try.Index] {
			return nil
		}
		indexes[try.Index] = true
		if try.Status == "failed" {
			failedCount += 1
		}
		result.Attempts.Add(&SidecarThreadAttempt{Index: try.Index, Status: sidecarThreadWords(try.Status), NanoUsd: try.NanoUsd})
	}
	ids := map[string]bool{}
	for _, left := range event.LeftOpen {
		if left.Id == "" || left.Kind == "" || ids[left.Id] {
			return nil
		}
		ids[left.Id] = true
		result.LeftOpen.Add(&SidecarThreadOpen{
			Id:         sidecarThreadWords(left.Id),
			OpenKind:   sidecarThreadWords(left.Kind),
			Title:      sidecarThreadWords(left.Title),
			Why:        sidecarThreadWords(left.Why),
			Next:       sidecarThreadWords(left.Next),
			Untrusted:  left.Untrusted,
			Unverified: left.Unverified,
			CanPreview: left.Kind == "work" && !left.Unverified && len(left.Id) == 32 &&
				strings.Trim(left.Id, "0123456789abcdef") == "",
		})
	}
	for _, learned := range event.Remembered {
		if learned.Kind == sidecarThreadLearnedPreference {
			result.Remembered.Add(&SidecarThreadMemory{Id: learned.Id, Text: sidecarThreadWords(learned.Text)})
		}
	}
	result.CanRetry = event.Check == "failed" && (3 <= attempt || 3 <= failedCount)
	if event.Check == "none" && event.CheckDetail == "" &&
		result.Attempts.Len()+result.LeftOpen.Len()+result.Remembered.Len() == 0 {
		// nothing was checked, tried, left or learned: there is nothing to say
		return nil
	}
	return result
}

// An independent review, nil for one that does not hold together: a card is never
// shown with a part of it missing or guessed.
func sidecarThreadReviewOf(encoded []byte) *SidecarThreadReviewView {
	review := struct {
		Model   *string                    `json:"model"`
		Cost    *int64                     `json:"cost"`
		Verdict map[string]json.RawMessage `json:"verdict"`
	}{}
	if json.Unmarshal(encoded, &review) != nil || review.Model == nil || review.Cost == nil || *review.Cost < 0 ||
		len(review.Verdict) != 4 {
		return nil
	}
	view := &SidecarThreadReviewView{
		Model:    sidecarThreadWords(*review.Model),
		NanoUsd:  *review.Cost,
		Criteria: NewStringList(),
		Reasons:  NewSidecarThreadReviewReasonList(),
	}
	view.ModelName = sidecarModelShownName(nil, view.Model)
	var passed *bool
	var criteria []*string
	var reasons []map[string]*string
	isRead := func(name string, value any) bool {
		return 0 < len(review.Verdict[name]) && json.Unmarshal(review.Verdict[name], value) == nil
	}
	if strings.TrimSpace(view.Model) == "" || !isRead("pass", &passed) || !isRead("severity", &view.Severity) ||
		!isRead("criteria", &criteria) || !isRead("reasons", &reasons) || passed == nil {
		return nil
	}
	view.Passed = *passed
	switch view.Severity {
	case "none", "minor":
		if !view.Passed {
			return nil
		}
	case "major", "blocker":
		if view.Passed {
			return nil
		}
	default:
		return nil
	}
	if len(criteria) == 0 || 12 < len(criteria) || 10 < len(reasons) || !view.Passed && len(reasons) == 0 {
		return nil
	}
	shown := func(text *string, charLimit int) (string, bool) {
		if text == nil {
			return "", false
		}
		words := sidecarShownText(*text)
		return words, strings.TrimSpace(words) != "" && (charLimit == 0 || utf8.RuneCountInString(words) <= charLimit)
	}
	for _, criterion := range criteria {
		text, ok := shown(criterion, 200)
		if !ok {
			return nil
		}
		view.Criteria.Add(text)
	}
	for _, reason := range reasons {
		criterion, criterionOk := shown(reason["criterion"], 200)
		finding, findingOk := shown(reason["finding"], 500)
		evidence, evidenceOk := shown(reason["evidence"], 0)
		if len(reason) != 3 || !criterionOk || !findingOk || !evidenceOk {
			return nil
		}
		view.Reasons.Add(&SidecarThreadReviewReason{Criterion: criterion, Finding: finding, Evidence: sidecarThreadWords(evidence)})
	}
	return view
}

// The plan of a run at one report.
type sidecarThreadWork struct {
	Goal             string                  `json:"goal"`
	GoalRevision     uint64                  `json:"goal_revision"`
	Revision         uint64                  `json:"revision"`
	Steps            []sidecarThreadWorkStep `json:"steps"`
	Truncated        bool                    `json:"truncated"`
	OmittedStepCount int                     `json:"omitted_steps"`
}

type sidecarThreadWorkStep struct {
	Id    string `json:"id"`
	Title string `json:"title"`
	Note  string `json:"note"`
	State string `json:"state"`
}

// The last report of the run's plan, which the next one is compared with.
type sidecarThreadWorkCursor struct {
	run      string
	revision uint64
	// nil where the plan was cleared
	work *sidecarThreadWork
}

// The report of an event, nil where the plan was cleared; false for one that does
// not hold together.
func sidecarThreadWorkOf(event *sidecarThreadEvent) (*sidecarThreadWork, bool) {
	if event.Revision == 0 || !sidecarThreadIsId(event.Run) || !sidecarThreadIsId(event.Agent) || len(event.Work) == 0 {
		return nil, false
	}
	if string(event.Work) == "null" {
		return nil, true
	}
	work := &sidecarThreadWork{}
	if json.Unmarshal(event.Work, work) != nil || work.Revision != event.Revision || work.GoalRevision == 0 ||
		work.Revision < work.GoalRevision {
		return nil, false
	}
	ids := map[string]bool{}
	for i := range work.Steps {
		step := &work.Steps[i]
		if ids[step.Id] || !slices.Contains([]string{"todo", "doing", "done", "failed", "skipped", "blocked"}, step.State) {
			return nil, false
		}
		ids[step.Id] = true
		step.Title = sidecarThreadWords(step.Title)
		step.Note = sidecarThreadWords(step.Note)
	}
	work.Goal = sidecarThreadWords(work.Goal)
	return work, true
}

// Whether text is an agent's or a run's id as the core writes one.
func sidecarThreadIsId(text string) bool {
	id, err := ParseId(text)
	return err == nil && id.String() == text && strings.Trim(text, "0-") != ""
}

// The card for now, the report after before in the same run, nil for before where
// the run had no plan: the whole plan for a new goal, else what changed. nil where
// nothing a card shows changed, and where the plan is not whole.
func sidecarThreadPlanOf(before *sidecarThreadWork, now *sidecarThreadWork) *SidecarThreadPlanView {
	if now == nil || now.Truncated || now.OmittedStepCount != 0 || len(now.Steps) == 0 || sidecarThreadPlanStepLimit < len(now.Steps) ||
		slices.ContainsFunc(now.Steps, func(step sidecarThreadWorkStep) bool { return strings.TrimSpace(step.Title) == "" }) {
		return nil
	}
	plan := &SidecarThreadPlanView{
		Goal:           now.Goal,
		NewGoal:        before == nil || before.GoalRevision != now.GoalRevision,
		Steps:          NewSidecarThreadPlanStepList(),
		TotalStepCount: len(now.Steps),
		Revision:       int64(now.Revision),
		GoalRevision:   int64(now.GoalRevision),
	}
	beforeSteps := map[string]*sidecarThreadWorkStep{}
	movedIds := map[string]bool{}
	if !plan.NewGoal {
		for i := range before.Steps {
			beforeSteps[before.Steps[i].Id] = &before.Steps[i]
		}
		movedIds = sidecarThreadMovedSteps(before, now)
		plan.RemovedCount = len(before.Steps)
	}
	changedIds := map[string]bool{}
	doingCount := 0
	for _, step := range now.Steps {
		if step.State == "doing" {
			doingCount += 1
		}
		was := beforeSteps[step.Id]
		if was == nil || *was != step || movedIds[step.Id] {
			changedIds[step.Id] = true
		}
		switch {
		case plan.NewGoal:
			// all of it is new, so nothing is counted
			continue
		case was == nil:
			plan.AddedCount += 1
			continue
		}
		plan.RemovedCount -= 1
		if was.State == step.State {
			continue
		}
		switch step.State {
		case "done":
			plan.DoneCount += 1
		case "failed":
			plan.FailedCount += 1
		case "skipped":
			plan.SkippedCount += 1
		case "blocked":
			plan.BlockedCount += 1
		}
	}
	if 1 < doingCount {
		plan.TogetherCount = doingCount
	}
	if len(changedIds) == 0 && plan.RemovedCount == 0 {
		return nil
	}
	for _, step := range now.Steps {
		if changedIds[step.Id] || len(now.Steps) <= sidecarThreadPlanWholeStepCount {
			plan.Steps.Add(&SidecarThreadPlanStep{
				Id:      step.Id,
				Title:   step.Title,
				Note:    step.Note,
				State:   step.State,
				Changed: changedIds[step.Id],
			})
		}
	}
	return plan
}

// The steps in both reports whose place among those changed.
func sidecarThreadMovedSteps(before *sidecarThreadWork, now *sidecarThreadWork) map[string]bool {
	keptIds := func(work *sidecarThreadWork, other *sidecarThreadWork) []string {
		otherIds := map[string]bool{}
		for _, step := range other.Steps {
			otherIds[step.Id] = true
		}
		ids := []string{}
		for _, step := range work.Steps {
			if otherIds[step.Id] {
				ids = append(ids, step.Id)
			}
		}
		return ids
	}
	movedIds := map[string]bool{}
	beforeIds := keptIds(before, now)
	for i, id := range keptIds(now, before) {
		if beforeIds[i] != id {
			movedIds[id] = true
		}
	}
	return movedIds
}

// A dialog's card.
func sidecarThreadRequestOf(event *sidecarThreadEvent) *SidecarThreadRequestView {
	message := ""
	sidecarThreadDecode(event.Message, &message)
	request := &SidecarThreadRequestView{
		RequestId:         event.Id,
		Method:            event.Method,
		Title:             sidecarThreadWords(event.Title),
		Message:           sidecarShownText(message),
		Options:           sidecarThreadWordList(event.Options),
		Placeholder:       sidecarThreadWords(event.Placeholder),
		DisclosureId:      event.DisclosureId,
		DisclosureVersion: event.DisclosureVersion,
		TimeoutMillis:     max(event.Timeout, 0),
		Choices:           NewStringList(),
	}
	if choices, isKnown := sidecarRunRequestChoices[sidecar.HarnessUiPurpose(event.Purpose)]; isKnown {
		request.Purpose = event.Purpose
		for _, option := range event.Options {
			request.Choices.Add(choices[option])
		}
		facts := sidecar.HarnessUiFacts{}
		sidecarThreadDecode(event.Facts, &facts)
		request.MaybeCharged = facts.MaybeCharged
		request.Message = sidecarShownText(sidecarMessageBesideCharge(message, facts.MaybeCharged))
	}
	if strings.HasPrefix(event.Id, sidecarThreadDeliveryReviewPrefix) {
		// its title is the review as JSON, and then what the person reads
		request.IsDeliveryReview = true
		_, words, _ := strings.Cut(event.Title, "\n")
		request.Title = sidecarThreadWords(words)
	}
	return request
}

// An entry's own time, 0 for none.
func sidecarThreadTimeMillisOf(timestamp string) int64 {
	if at, err := time.Parse(time.RFC3339Nano, timestamp); err == nil {
		return at.UnixMilli()
	}
	return 0
}

package sdk

// What a request holds, a line each (SidecarApprovalDetail.Fields): the lines'
// ids beside sidecar_approvals_view_controller.go's, each with its label in
// localizations' approval_field_<id>, and the named choices a value may be,
// each with its words in approval_word_<id>. The core's approval_lines.go
// declares the same. An app shows a line whose id it does not know under
// Name, and a value whose word it does not know as Text: it never drops one.

// The lines (SidecarApprovalField.LabelId).
const (
	// The agent's own reason for the act, and what its device showed of the act's text.
	SidecarApprovalFieldAgentReason = "agent_reason"
	SidecarApprovalFieldPreview     = "preview"
	// When the request ends unanswered.
	SidecarApprovalFieldAnswerBy = "answer_by"
	// The run and the agent that ask.
	SidecarApprovalFieldRunId   = "run_id"
	SidecarApprovalFieldAgentId = "agent_id"
	// A mail's recipients, the address it is from, and the addresses' group.
	SidecarApprovalFieldTo    = "to"
	SidecarApprovalFieldFrom  = "from"
	SidecarApprovalFieldGroup = "group"
	// The conversation a mail goes into, by the subject of the message it answers, or
	// that message's id where the subject is not known, and its files: how many and
	// how large together, their names, and how many more there are than are named. Its
	// subject is SidecarApprovalFieldSubject and its text is content. Where answers to it
	// go stands only where that isn't the address it is from, and what no line shows of it
	// is unshown.
	SidecarApprovalFieldConversation = "conversation"
	SidecarApprovalFieldAnswersTo    = "answers_to"
	SidecarApprovalFieldFiles        = "files"
	SidecarApprovalFieldFileNames    = "file_names"
	SidecarApprovalFieldFilesUnnamed = "files_unnamed"
	SidecarApprovalFieldUnshown      = "unshown"
	// The domain mail goes to.
	SidecarApprovalFieldMailDomain = "mail_domain"
	// The SHA-256 of what is sent, or of the message acted on.
	SidecarApprovalFieldContentHash = "content_hash"
	// The record an act changes: its repository, its path and the version it was read at.
	SidecarApprovalFieldRepositoryId = "repository_id"
	SidecarApprovalFieldPath         = "path"
	SidecarApprovalFieldVersion      = "version"
	// Why a request that would otherwise need no answer asks: what its run read or did.
	SidecarApprovalFieldWhy = "why"
	// The whole of what is sent, a command's input beside it, and the tool that sends it.
	SidecarApprovalFieldContent = "content"
	SidecarApprovalFieldInput   = "input"
	SidecarApprovalFieldTool    = "tool"
	// Whose agent it goes to, and the device it goes to or a file came from.
	SidecarApprovalFieldMember = "member"
	SidecarApprovalFieldDevice = "device"
	// How it meets the work there, and what happens where the agent there is busy.
	SidecarApprovalFieldMode     = "mode"
	SidecarApprovalFieldWhenBusy = "when_busy"
	// Where and with what it runs.
	SidecarApprovalFieldFolder      = "folder"
	SidecarApprovalFieldFile        = "file"
	SidecarApprovalFieldFileText    = "file_text"
	SidecarApprovalFieldModel       = "model"
	SidecarApprovalFieldEffort      = "effort"
	SidecarApprovalFieldTools       = "tools"
	SidecarApprovalFieldHarness     = "harness"
	SidecarApprovalFieldAgent       = "agent"
	SidecarApprovalFieldSession     = "session"
	SidecarApprovalFieldProject     = "project"
	SidecarApprovalFieldPermissions = "permissions"
	SidecarApprovalFieldReadOnly    = "read_only"
	// A budget, what it is now and what it counts by.
	SidecarApprovalFieldBudget       = "budget"
	SidecarApprovalFieldBudgetNow    = "budget_now"
	SidecarApprovalFieldBudgetPeriod = "budget_period"
	// An enclave: its name, its machine, who runs it, how it is protected, where it is and what it costs.
	SidecarApprovalFieldEnclave      = "enclave"
	SidecarApprovalFieldSize         = "size"
	SidecarApprovalFieldProvider     = "provider"
	SidecarApprovalFieldProtection   = "protection"
	SidecarApprovalFieldRegion       = "region"
	SidecarApprovalFieldPricePerHour = "price_per_hour"
	SidecarApprovalFieldMonthKept    = "month_kept"
	SidecarApprovalFieldAmountKept   = "amount_kept"
	// How its programs reach the internet.
	SidecarApprovalFieldInternet = "internet"
	// What a run's going on, or a command's crossing, takes along.
	SidecarApprovalFieldTakes        = "takes"
	SidecarApprovalFieldTakesSteps   = "takes_steps"
	SidecarApprovalFieldTakesFlagged = "takes_flagged"
	SidecarApprovalFieldTakesOutside = "takes_outside"
	SidecarApprovalFieldTakesMails   = "takes_mails"
	SidecarApprovalFieldTakesEvents  = "takes_events"
	SidecarApprovalFieldTakesPages   = "takes_pages"
	SidecarApprovalFieldTakesResults = "takes_results"
	// A call to a connected service.
	SidecarApprovalFieldConnection = "connection"
	SidecarApprovalFieldService    = "service"
	SidecarApprovalFieldMethod     = "method"
	SidecarApprovalFieldQuery      = "query"
	SidecarApprovalFieldEffect     = "effect"
	// A failed review: the result it read, who read it and what that found.
	SidecarApprovalFieldResult    = "result"
	SidecarApprovalFieldReviewer  = "reviewer"
	SidecarApprovalFieldSeverity  = "severity"
	SidecarApprovalFieldCriterion = "criterion"
	// What it checked and found nothing against.
	SidecarApprovalFieldCriterionMet = "criterion_met"
	SidecarApprovalFieldFinding      = "finding"
	SidecarApprovalFieldEvidence     = "evidence"
	SidecarApprovalFieldReviewCost   = "review_cost"
	// What a device's own action holds, where its body does not read here.
	SidecarApprovalFieldDetails = "details"
	// Whose access to the gateway a budget is.
	SidecarApprovalFieldGatewayAccess = "gateway_access"
	// Whether a file keeps its earlier versions.
	SidecarApprovalFieldKeepsVersions = "keeps_versions"
	// The run whose changes are undone, and the files put back.
	SidecarApprovalFieldRestoredRun = "restored_run"
	SidecarApprovalFieldRestored    = "restored"
	// A DNS record: its name in the network's domain, its type, what it says, and for how many seconds others keep it.
	SidecarApprovalFieldRecordName  = "record_name"
	SidecarApprovalFieldRecordType  = "record_type"
	SidecarApprovalFieldRecordValue = "record_value"
	SidecarApprovalFieldRecordKept  = "record_kept"
)

// What a named choice is (SidecarApprovalNoteValue.Id where KindId is
// SidecarApprovalValueWord).
const (
	SidecarApprovalWordYes = "yes"
	SidecarApprovalWordNo  = "no"
	// What the approval allows never ends.
	SidecarApprovalWordNoEnd = "no_end"
	// Why a request asks (RunTaintReason).
	SidecarApprovalWordReadOutside     = "read_outside"
	SidecarApprovalWordWebTool         = "web_tool"
	SidecarApprovalWordUnwatched       = "unwatched"
	SidecarApprovalWordSettingsChanged = "settings_changed"
	SidecarApprovalWordSameProgram     = "same_program"
	SidecarApprovalWordRecordUnread    = "record_unread"
	SidecarApprovalWordProgramNew      = "program_not_trusted"
	SidecarApprovalWordFromContainer   = "from_container"
	SidecarApprovalWordFromEnclave     = "from_enclave"
	SidecarApprovalWordReadsUnseen     = "reads_unseen"
	// The same line of a program's request that needs no reason but its schedule.
	SidecarApprovalWordScheduled = "scheduled"
	// How a send meets the work at the other end.
	SidecarApprovalWordNewTask     = "new_task"
	SidecarApprovalWordIntoRunning = "into_running"
	SidecarApprovalWordAfterwards  = "afterwards"
	// What happens where the other end is busy.
	SidecarApprovalWordItDecides  = "it_decides"
	SidecarApprovalWordWaits      = "waits"
	SidecarApprovalWordNewSession = "new_session"
	// The folder the session is in.
	SidecarApprovalWordSessionFolder = "session_folder"
	// How an enclave's programs reach the internet.
	SidecarApprovalWordInternetExits    = "internet_exits"
	SidecarApprovalWordInternetChosen   = "internet_chosen"
	SidecarApprovalWordInternetNone     = "internet_none"
	SidecarApprovalWordInternetStraight = "internet_straight"
	// What a budget counts by.
	SidecarApprovalWordPerDay   = "per_day"
	SidecarApprovalWordPerMonth = "per_month"
	SidecarApprovalWordPerRun   = "per_run"
	// What a run's context goes to.
	SidecarApprovalWordGoesOn  = "goes_on"
	SidecarApprovalWordCrosses = "crosses"
	// What a call to a service does.
	SidecarApprovalWordOwnData = "own_data"
	SidecarApprovalWordReaches = "reaches_people"
	// How bad a review's finding is.
	SidecarApprovalWordMajor   = "major"
	SidecarApprovalWordBlocker = "blocker"
	// Who sees a calendar's events where the provider names nobody, and whom the calendar mails where it mails no one.
	SidecarApprovalWordCalendarViewers = "calendar_viewers"
	SidecarApprovalWordNobody          = "nobody"
	// What this device has no copy of.
	SidecarApprovalWordNotRead = "not_read"
	// Another version of a mail's text, as mail programs send one with its formatting.
	SidecarApprovalWordOtherText = "other_text"
)

// What approving does (SidecarApprovalNote.Id in SidecarApprovalDetail.Meanings),
// each with its words in localizations' approval_note_<id>.
const (
	// A device that waits to join the network, which is no request of the record (ApprovalAdmissionMeaning).
	SidecarApprovalNoteDoesAdmitDevice = "does_admit_device"
	// The program's schedule asks, whatever the act is.
	SidecarApprovalNoteDoesScheduled = "does_scheduled"
	// Mail: it is sent, an address is made, a list is left, and mail goes to a server that can't prove who it is.
	SidecarApprovalNoteDoesSendMail       = "does_send_mail"
	SidecarApprovalNoteDoesCreateAddress  = "does_create_address"
	SidecarApprovalNoteDoesUnsubscribe    = "does_unsubscribe"
	SidecarApprovalNoteDoesMailUnverified = "does_mail_unverified"
	// What leaves for a web page, an agent, a command or a service.
	SidecarApprovalNoteDoesOpenAddress  = "does_open_address"
	SidecarApprovalNoteDoesSendEnclave  = "does_send_enclave"
	SidecarApprovalNoteDoesSendMember   = "does_send_member"
	SidecarApprovalNoteDoesSendDevice   = "does_send_device"
	SidecarApprovalNoteDoesAttachedTask = "does_attached_task"
	SidecarApprovalNoteDoesCallService  = "does_call_service"
	SidecarApprovalNoteDoesSendReviewed = "does_send_reviewed"
	// A DNS record: a write takes the place of every value its name and type had, and a delete leaves none of them.
	SidecarApprovalNoteDoesSetRecord    = "does_set_record"
	SidecarApprovalNoteDoesDeleteRecord = "does_delete_record"
	// A budget, and a calendar's events.
	SidecarApprovalNoteDoesRaiseBudget = "does_raise_budget"
	SidecarApprovalNoteDoesWriteEvents = "does_write_events"
	// How a device reaches the internet from then on, and what else that asks of it.
	SidecarApprovalNoteDoesInternetOpen   = "does_internet_open"
	SidecarApprovalNoteDoesInternetExits  = "does_internet_exits"
	SidecarApprovalNoteDoesInternetKept   = "does_internet_kept"
	SidecarApprovalNoteDoesInternetNone   = "does_internet_none"
	SidecarApprovalNoteDoesInternetChange = "does_internet_change"
	SidecarApprovalNoteDoesInternetAfter  = "does_internet_after"
	// Access between two networks, by which of them reaches the other, and to a device's agents.
	SidecarApprovalNoteDoesShareOut     = "does_share_out"
	SidecarApprovalNoteDoesShareIn      = "does_share_in"
	SidecarApprovalNoteDoesManageAgents = "does_manage_agents"
	// An enclave: it is made, in the person's own cloud account where it names a region, and for an import; it reaches
	// the internet straight; it is deleted.
	SidecarApprovalNoteDoesCreateEnclave = "does_create_enclave"
	SidecarApprovalNoteDoesOwnCloud      = "does_own_cloud"
	SidecarApprovalNoteDoesPriceUnknown  = "does_price_unknown"
	SidecarApprovalNoteDoesImport        = "does_import"
	SidecarApprovalNoteDoesStraight      = "does_straight"
	SidecarApprovalNoteDoesDeleteEnclave = "does_delete_enclave"
	// A message to support, a program shared or run by the clock, and open work finished.
	SidecarApprovalNoteDoesSupport      = "does_support"
	SidecarApprovalNoteDoesShareProgram = "does_share_program"
	SidecarApprovalNoteDoesSchedule     = "does_schedule"
	SidecarApprovalNoteDoesFinishWork   = "does_finish_work"
)

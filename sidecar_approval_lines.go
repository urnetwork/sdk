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
	// A mail's subject, the conversation it goes into, by the subject of the message it answers, where answers to it go,
	// and its files: how many and how large together, their names, and how many more there are than are named. Its text is
	// content, and what of it no line shows is unshown.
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
	// A repository on an outside git host, by its host and path, and the others the session has read.
	SidecarApprovalFieldRepository = "repository"
	SidecarApprovalFieldAlsoRead   = "also_read"
	// A push: the branch or the tag, its name in plain letters where it has others, and what becomes of it.
	SidecarApprovalFieldBranch       = "branch"
	SidecarApprovalFieldTag          = "tag"
	SidecarApprovalFieldPlainLetters = "plain_letters"
	SidecarApprovalFieldRefChange    = "ref_change"
	// The commit it is at on the host now, and the one the push leaves it at.
	SidecarApprovalFieldCommitNow   = "commit_now"
	SidecarApprovalFieldCommitAfter = "commit_after"
	// The commits it no longer has afterwards, exactly or at least so many, and those it gets: how many, what the newest
	// say, and how many more there are.
	SidecarApprovalFieldReplacedCommits        = "replaced_commits"
	SidecarApprovalFieldReplacedCommitsAtLeast = "replaced_commits_at_least"
	SidecarApprovalFieldNewCommits             = "new_commits"
	SidecarApprovalFieldCommits                = "commits"
	SidecarApprovalFieldOlderCommits           = "older_commits"
	// The changed files that tell the host what to run, and how many more there are.
	SidecarApprovalFieldHostRuns     = "host_runs"
	SidecarApprovalFieldHostRunsMore = "host_runs_more"
	// A program, what a share of it holds, and who sees that.
	SidecarApprovalFieldProgram   = "program"
	SidecarApprovalFieldShares    = "shares"
	SidecarApprovalFieldGoal      = "goal"
	SidecarApprovalFieldHistory   = "history"
	SidecarApprovalFieldLinkShows = "link_shows"
	// How many of each a share holds, beside SidecarApprovalFieldTakesOutside to SidecarApprovalFieldTakesResults.
	SidecarApprovalFieldHoldsAgents    = "holds_agents"
	SidecarApprovalFieldHoldsLinks     = "holds_links"
	SidecarApprovalFieldHoldsInputs    = "holds_inputs"
	SidecarApprovalFieldHoldsSessions  = "holds_sessions"
	SidecarApprovalFieldHoldsMessages  = "holds_messages"
	SidecarApprovalFieldHoldsSearches  = "holds_searches"
	SidecarApprovalFieldHoldsFileReads = "holds_file_reads"
	SidecarApprovalFieldHoldsFiles     = "holds_files"
	// Files no scan can read, and what a build this one does not know counts.
	SidecarApprovalFieldHoldsUnread = "holds_unread"
	SidecarApprovalFieldHoldsOther  = "holds_other"
	// What the share leaves out or shows as removed.
	SidecarApprovalFieldLeftOutPrivate = "left_out_private"
	SidecarApprovalFieldLeftOut        = "left_out"
	SidecarApprovalFieldSecretsRemoved = "secrets_removed"
	// When and where a program runs; a number's unit is in its label.
	SidecarApprovalFieldRunsAt     = "runs_at"
	SidecarApprovalFieldRunsEvery  = "runs_every"
	SidecarApprovalFieldTimeZone   = "time_zone"
	SidecarApprovalFieldRunsOn     = "runs_on"
	SidecarApprovalFieldDueAfter   = "due_after"
	SidecarApprovalFieldTiming     = "timing"
	SidecarApprovalFieldCatchUp    = "catch_up"
	SidecarApprovalFieldPauseLimit = "pause_limit"
	// What an approval holds that the one it replaces did not, and lines of that which this build does not read.
	SidecarApprovalFieldNewAccess      = "new_access"
	SidecarApprovalFieldNewAgents      = "new_agents"
	SidecarApprovalFieldProgramChanged = "program_changed"
	SidecarApprovalFieldApprovedBefore = "approved_before"
	SidecarApprovalFieldWidens         = "widens"
	// What the setting of the line above was until now.
	SidecarApprovalFieldWas = "was"
	// What a provider's disclosure says, which the approval acknowledges.
	SidecarApprovalFieldDisclosure = "disclosure"
	// The most one check of an agent's work may cost, and what is kept for two.
	SidecarApprovalFieldReviewCostMost = "review_cost_most"
	SidecarApprovalFieldReviewHold     = "review_hold"
	// How far a program's agents may reach.
	SidecarApprovalFieldMayMail           = "may_mail"
	SidecarApprovalFieldMayMailDomains    = "may_mail_domains"
	SidecarApprovalFieldMayWriteCalendars = "may_write_calendars"
	SidecarApprovalFieldMayCall           = "may_call"
	SidecarApprovalFieldMayFetch          = "may_fetch"
	SidecarApprovalFieldMayUseGit         = "may_use_git"
	SidecarApprovalFieldMayFinish         = "may_finish"
	SidecarApprovalFieldRunBudget         = "run_budget"
	SidecarApprovalFieldMonthBudget       = "month_budget"
	// A template of the release, what it puts into a repository, and the model that drafts for it.
	SidecarApprovalFieldTemplate      = "template"
	SidecarApprovalFieldTemplateFiles = "template_files"
	SidecarApprovalFieldBranchPrefix  = "branch_prefix"
	SidecarApprovalFieldFirstRun      = "first_run"
	SidecarApprovalFieldDraftsModel   = "drafts_model"
	SidecarApprovalFieldDraftsCost    = "drafts_cost"
	// Work on a branch of SidecarApprovalFieldRepository: where it goes, how, after what, and what the agent runs.
	SidecarApprovalFieldTargetBranch = "target_branch"
	SidecarApprovalFieldDestination  = "destination"
	SidecarApprovalFieldRemote       = "remote"
	SidecarApprovalFieldPractice     = "practice"
	SidecarApprovalFieldAppliesTo    = "applies_to"
	SidecarApprovalFieldAfterMerge   = "after_merge"
	SidecarApprovalFieldCommitFiles  = "commit_files"
	SidecarApprovalFieldDoesFirst    = "does_first"
	SidecarApprovalFieldChecks       = "checks"
	SidecarApprovalFieldCommands     = "commands"
	// What is opened to others: its port, what it is, whether a part of it needs no sign-in and who pays for the data.
	SidecarApprovalFieldPort        = "port"
	SidecarApprovalFieldAppMode     = "app_mode"
	SidecarApprovalFieldOpenRoutes  = "open_routes"
	SidecarApprovalFieldVisitorPays = "visitor_pays"
	// A grant: who may connect, to what, what for, and the other network of a share.
	SidecarApprovalFieldConnectsFrom  = "connects_from"
	SidecarApprovalFieldReaches       = "reaches"
	SidecarApprovalFieldAllows        = "allows"
	SidecarApprovalFieldAddressRanges = "address_ranges"
	SidecarApprovalFieldOtherNetwork  = "other_network"
	// The most that a teammate's work with an agent may cost.
	SidecarApprovalFieldSpendLimit = "spend_limit"
	// The devices whose internet access another one uses.
	SidecarApprovalFieldExits = "exits"
	// A named socket: its name, the port on the device behind it, what it speaks, and its share of the connections.
	SidecarApprovalFieldSocketName = "socket_name"
	SidecarApprovalFieldLocalPort  = "local_port"
	SidecarApprovalFieldProtocols  = "protocols"
	SidecarApprovalFieldWeight     = "weight"
	// A message to URnetwork's support: the item it continues, what it is about, who reads it, and the app's log and the
	// files in it.
	SidecarApprovalFieldSupportItem = "support_item"
	SidecarApprovalFieldSupportKind = "support_kind"
	SidecarApprovalFieldReadBy      = "read_by"
	SidecarApprovalFieldLogEvents   = "log_events"
	SidecarApprovalFieldLogFrom     = "log_from"
	SidecarApprovalFieldLogTo       = "log_to"
	SidecarApprovalFieldLogSize     = "log_size"
	SidecarApprovalFieldFileType    = "file_type"
	SidecarApprovalFieldFileSize    = "file_size"
	// What a new enclave is for, and after how many minutes without work it stops.
	SidecarApprovalFieldEnclaveFor = "enclave_for"
	SidecarApprovalFieldIdleStop   = "idle_stop"
	// How many minutes the setup of an import may take.
	SidecarApprovalFieldSetupMinutes = "setup_minutes"
	// Skills taken from the internet into an enclave: where they are from, which version, what they hold and under which
	// licence, which parts are on, and the settings they get.
	SidecarApprovalFieldImportSource  = "import_source"
	SidecarApprovalFieldImportVersion = "import_version"
	SidecarApprovalFieldImportFormats = "import_formats"
	SidecarApprovalFieldFeatured      = "featured"
	SidecarApprovalFieldLicence       = "licence"
	SidecarApprovalFieldTurnedOn      = "turned_on"
	SidecarApprovalFieldTurnedOff     = "turned_off"
	SidecarApprovalFieldSetting       = "setting"
	// The sites it needs while it is set up and those it may reach afterwards, and the repository it works on.
	SidecarApprovalFieldSetupSites       = "setup_sites"
	SidecarApprovalFieldLaterSites       = "later_sites"
	SidecarApprovalFieldImportRepository = "import_repository"
	// A public name for a port of a computer: the whole name, the program that is on the port, and that people outside the
	// network can reach it.
	SidecarApprovalFieldPublicName = "public_name"
	// A second address of the same page: ours, beside one on a domain of the network's own.
	SidecarApprovalFieldPublicNameAlso = "public_name_also"
	SidecarApprovalFieldPortProgram    = "port_program"
	SidecarApprovalFieldStrangers      = "strangers"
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
	SidecarApprovalWordFromAssistant   = "from_assistant"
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
	// Another version of a mail's text, as mail programs send one with its formatting
	SidecarApprovalWordOtherText = "other_text"
	// What becomes of a branch or a tag on a git host.
	SidecarApprovalWordRefNew      = "ref_new"
	SidecarApprovalWordRefAdds     = "ref_adds"
	SidecarApprovalWordRefReplaces = "ref_replaces"
	SidecarApprovalWordRefMoves    = "ref_moves"
	SidecarApprovalWordRefDeletes  = "ref_deletes"
	// A list with nothing in it, and a setting that is off.
	SidecarApprovalWordNone = "none"
	SidecarApprovalWordOff  = "off"
	// How much of a program a share holds, who may open it, and what its link shows to anyone.
	SidecarApprovalWordProgramWhole   = "program_whole"
	SidecarApprovalWordProgramPart    = "program_part"
	SidecarApprovalWordNetworkMembers = "network_members"
	SidecarApprovalWordAnyAccount     = "any_account"
	SidecarApprovalWordSharePreview   = "share_preview"
	// When a program runs.
	SidecarApprovalWordEveryDay  = "every_day"
	SidecarApprovalWordOnce      = "once"
	SidecarApprovalWordMonday    = "monday"
	SidecarApprovalWordTuesday   = "tuesday"
	SidecarApprovalWordWednesday = "wednesday"
	SidecarApprovalWordThursday  = "thursday"
	SidecarApprovalWordFriday    = "friday"
	SidecarApprovalWordSaturday  = "saturday"
	SidecarApprovalWordSunday    = "sunday"
	// Whether it may wait for a lower price.
	SidecarApprovalWordOnTime     = "on_time"
	SidecarApprovalWordCheapestBy = "cheapest_by"
	// Who can read what a model is given (§6.3's labels).
	SidecarApprovalWordNotInTee    = "not_in_tee"
	SidecarApprovalWordTeePlatform = "tee_platform"
	SidecarApprovalWordInTee       = "in_tee"
	SidecarApprovalWordInTeeHolder = "in_tee_holder"
	SidecarApprovalWordOnDevice    = "on_device"
	// How the model that checks an agent's work was picked.
	SidecarApprovalWordChosenForYou = "chosen_for_you"
	SidecarApprovalWordSameFamily   = "same_family"
	// What a template's request does, where it may push, and where its first run is.
	SidecarApprovalWordTemplateInstall = "template_install"
	SidecarApprovalWordTemplateUpdate  = "template_update"
	SidecarApprovalWordDraftSettings   = "draft_settings"
	SidecarApprovalWordOwnPulls        = "own_pulls"
	SidecarApprovalWordInEnclave       = "in_enclave"
	// Beside the outside git repositories a program may use.
	SidecarApprovalWordPushAsks = "push_asks"
	// How a branch's work is finished, for how long, and what comes first.
	SidecarApprovalWordMergePush    = "merge_push"
	SidecarApprovalWordPullOpened   = "pull_opened"
	SidecarApprovalWordPullUpdated  = "pull_updated"
	SidecarApprovalWordAllWork      = "all_work"
	SidecarApprovalWordUpdateFirst  = "update_first"
	SidecarApprovalWordConflict     = "conflict"
	SidecarApprovalWordNothingFirst = "nothing_first"
	// Who may open what a device publishes, beside SidecarApprovalWordNetworkMembers and SidecarApprovalWordAnyAccount.
	SidecarApprovalWordVerifiedMembers = "verified_members"
	SidecarApprovalWordSignedLink      = "signed_link"
	SidecarApprovalWordEveryone        = "everyone"
	SidecarApprovalWordInvited         = "invited"
	// What it is, and whether visitors pay for its data.
	SidecarApprovalWordWebSite          = "web_site"
	SidecarApprovalWordAnyConnection    = "any_connection"
	SidecarApprovalWordVisitorsAsked    = "visitors_asked"
	SidecarApprovalWordVisitorsRequired = "visitors_required"
	// What a grant lets a device do.
	SidecarApprovalWordMayConnect = "may_connect"
	SidecarApprovalWordMayAnswer  = "may_answer"
	SidecarApprovalWordMayPublish = "may_publish"
	SidecarApprovalWordMayRoute   = "may_route"
	SidecarApprovalWordMayRunHere = "may_run_agents"
	// What a teammate may do with one agent.
	SidecarApprovalWordMaySeeAgent    = "may_see_agent"
	SidecarApprovalWordMayPromptAgent = "may_prompt_agent"
	// What a message to support is about, who reads it, and what a file in it is.
	SidecarApprovalWordBug          = "bug"
	SidecarApprovalWordFeature      = "feature"
	SidecarApprovalWordQuestion     = "question"
	SidecarApprovalWordPraise       = "praise"
	SidecarApprovalWordSecurity     = "security"
	SidecarApprovalWordOtherTopic   = "other_topic"
	SidecarApprovalWordReadByPerson = "read_by_person"
	SidecarApprovalWordReadByTriage = "read_by_triage"
	SidecarApprovalWordReadByOwn    = "read_by_own"
	SidecarApprovalWordTextFile     = "text_file"
	SidecarApprovalWordPicture      = "picture"
	// What an enclave is for, an import's internet access beside SidecarApprovalWordInternetExits and SidecarApprovalWordInternetNone,
	// and a repository it has not named yet.
	SidecarApprovalWordRunsAgents     = "runs_agents"
	SidecarApprovalWordRunsSearch     = "runs_search"
	SidecarApprovalWordInternetListed = "internet_listed"
	SidecarApprovalWordAsksLater      = "asks_later"
)

// The lines and the choices of an assistant's request, of an import's setup, of an
// agent's review and of its answer whether a fix works.
const (
	// An assistant outside URnetwork: its name, the site its sign-in returns to, the code the browser shows too, what it
	// may read, whether it may also change that, after how many days it ends, and the address it uses.
	SidecarApprovalFieldAssistant        = "assistant"
	SidecarApprovalFieldAssistantSite    = "assistant_site"
	SidecarApprovalFieldAssistantCode    = "assistant_code"
	SidecarApprovalFieldAssistantReads   = "assistant_reads"
	SidecarApprovalFieldAssistantChanges = "assistant_changes"
	SidecarApprovalFieldAssistantDays    = "assistant_days"
	SidecarApprovalFieldAssistantAddress = "assistant_address"
	// A review's 1 to 5, and whether the fix works.
	SidecarApprovalFieldRating = "rating"
	SidecarApprovalFieldWorked = "worked"

	// The parts of a person's data and devices an assistant may read, and whether it may also change them.
	SidecarApprovalWordAssistantFiles     = "assistant_files"
	SidecarApprovalWordAssistantMail      = "assistant_mail"
	SidecarApprovalWordAssistantSessions  = "assistant_sessions"
	SidecarApprovalWordAssistantNetwork   = "assistant_network"
	SidecarApprovalWordAssistantReadsOnly = "assistant_reads_only"
	SidecarApprovalWordAssistantChanges   = "assistant_also_changes"
	// What a message to support is about, beside SidecarApprovalWordBug and its like.
	SidecarApprovalWordReview   = "review"
	SidecarApprovalWordFixCheck = "fix_check"
)

// What a yes to an assistant does, and to an address for assistants, and what one
// to a map of a device's bridge does, as the ids below.
const (
	// It reads, it may change things, and the code to compare.
	SidecarApprovalNoteDoesAssistantRead   = "does_assistant_read"
	SidecarApprovalNoteDoesAssistantChange = "does_assistant_change"
	SidecarApprovalNoteDoesAssistantCode   = "does_assistant_code"
	// Assistants can ask through a cloud computer from then on, and who else could read there.
	SidecarApprovalNoteDoesAssistantsOpen = "does_assistants_open"
	SidecarApprovalNoteDoesAssistantsWho  = "does_assistants_provider"
	// What is named is reached through the device, or the whole internet is; and the request doesn't say which machine
	// its port is on.
	SidecarApprovalNoteDoesExpose         = "does_expose"
	SidecarApprovalNoteDoesExposeInternet = "does_expose_internet"
	SidecarApprovalNoteDoesExposeUnnamed  = "does_expose_unnamed"
)

// What approving does (SidecarApprovalNote.Id in SidecarApprovalDetail.Meanings),
// each with its words in localizations' approval_note_<id>.
const (
	// A device that waits to join the network, which is no request of the record (ApprovalAdmissionMeaning).
	SidecarApprovalNoteDoesAdmitDevice = "does_admit_device"
	// Beside it where the device is a browser (ApprovalBrowserMeaning).
	SidecarApprovalNoteDoesAdmitBrowser = "does_admit_browser"
	// A recovery that somebody started (sidecar.ApprovalRecovery): whose code it was, the person's own or
	// another's; what becomes of it and who can stop it, for an Owner's, whose code lets one device in by itself, for an
	// Owner's that takes the other signatures too, and for anybody else's; that this device can't stop it, since a
	// code of the same person's let it in; and when the new one gets in at the earliest, with the value time.
	SidecarApprovalNoteDoesRecoverMine     = "does_recover_mine"
	SidecarApprovalNoteDoesRecoverAsk      = "does_recover_ask"
	SidecarApprovalNoteDoesRecoverOwner    = "does_recover_owner"
	SidecarApprovalNoteDoesRecoverCosign   = "does_recover_cosign"
	SidecarApprovalNoteDoesRecoverSigned   = "does_recover_signed"
	SidecarApprovalNoteDoesRecoverSameCode = "does_recover_same_code"
	SidecarApprovalNoteDoesRecoverFrom     = "does_recover_from"
	// One that went ahead though it was stopped, on a device that refuses it: this device follows the network no further
	// until the recovered one is removed.
	SidecarApprovalNoteDoesRecoverRefused = "does_recover_refused"
	// The program's schedule asks, whatever the act is.
	SidecarApprovalNoteDoesScheduled = "does_scheduled"
	// Mail: it is sent, an address is made, a list is left, and mail goes to a server that can't prove who it is.
	SidecarApprovalNoteDoesSendMail = "does_send_mail"
	// Beside it: its recipients outside the network aren't asked about again (owner decision 280).
	SidecarApprovalNoteDoesMailAgain      = "does_mail_again"
	SidecarApprovalNoteDoesCreateAddress  = "does_create_address"
	SidecarApprovalNoteDoesUnsubscribe    = "does_unsubscribe"
	SidecarApprovalNoteDoesMailUnverified = "does_mail_unverified"
	// What leaves for a web page, an agent, a command or a service.
	SidecarApprovalNoteDoesOpenAddress  = "does_open_address"
	SidecarApprovalNoteDoesSendEnclave  = "does_send_enclave"
	SidecarApprovalNoteDoesSendMember   = "does_send_member"
	SidecarApprovalNoteDoesSendDevice   = "does_send_device"
	SidecarApprovalNoteDoesStartDevice  = "does_start_device"
	SidecarApprovalNoteDoesStartEnclave = "does_start_enclave"
	SidecarApprovalNoteDoesAttachedTask = "does_attached_task"
	SidecarApprovalNoteDoesCallService  = "does_call_service"
	SidecarApprovalNoteDoesSendReviewed = "does_send_reviewed"
	// A DNS record: a write takes the place of every value its name and type had, and a delete leaves none of them.
	SidecarApprovalNoteDoesSetRecord    = "does_set_record"
	SidecarApprovalNoteDoesDeleteRecord = "does_delete_record"
	// A budget, and a calendar's events: those whose switch is on, and that a yes to all of them holds for the rest of the
	// session on this account, which stands beside it on an agent's first change there where the service asks for one.
	SidecarApprovalNoteDoesRaiseBudget     = "does_raise_budget"
	SidecarApprovalNoteDoesWriteEvents     = "does_write_events"
	SidecarApprovalNoteDoesCalendarSession = "does_calendar_session"
	// How a device reaches the internet from then on, and what else that asks of it.
	SidecarApprovalNoteDoesInternetOpen   = "does_internet_open"
	SidecarApprovalNoteDoesInternetExits  = "does_internet_exits"
	SidecarApprovalNoteDoesInternetKept   = "does_internet_kept"
	SidecarApprovalNoteDoesInternetNone   = "does_internet_none"
	SidecarApprovalNoteDoesInternetChange = "does_internet_change"
	SidecarApprovalNoteDoesInternetAfter  = "does_internet_after"
	// The device receives the network's mail from then on.
	SidecarApprovalNoteDoesReceiveMail = "does_receive_mail"
	// Access between two networks, by which of them reaches the other, and to a device's agents.
	SidecarApprovalNoteDoesShareOut     = "does_share_out"
	SidecarApprovalNoteDoesShareIn      = "does_share_in"
	SidecarApprovalNoteDoesManageAgents = "does_manage_agents"
	SidecarApprovalNoteDoesSeeAgent     = "does_see_agent"
	SidecarApprovalNoteDoesPromptAgent  = "does_prompt_agent"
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
	// A repository on an outside git host: that an agent asks for it, and what a yes opens, by why it is asked for
	// (GitHostAskReason).
	SidecarApprovalNoteDoesGitUse     = "does_git_use"
	SidecarApprovalNoteDoesGitList    = "does_git_list"
	SidecarApprovalNoteDoesGitCloud   = "does_git_cloud"
	SidecarApprovalNoteDoesGitSession = "does_git_session"
	SidecarApprovalNoteDoesGitRun     = "does_git_run"
	SidecarApprovalNoteDoesGitAway    = "does_git_away"
	// A push to one: that it only adds, or what it takes away there; that it changes what the host runs; and that the
	// session asked for it before.
	SidecarApprovalNoteDoesPush           = "does_push"
	SidecarApprovalNoteDoesReplaceCommits = "does_replace_commits"
	SidecarApprovalNoteDoesDeleteRef      = "does_delete_ref"
	SidecarApprovalNoteDoesMoveTag        = "does_move_tag"
	SidecarApprovalNoteDoesHostRuns       = "does_host_runs"
	SidecarApprovalNoteDoesPushAgain      = "does_push_again"

	// A file in a folder that the person gave their agents: what was in it is gone, or the file is.
	SidecarApprovalNoteDoesGivenFolderReplace = "does_given_folder_replace"
	SidecarApprovalNoteDoesGivenFolderDelete  = "does_given_folder_delete"
)

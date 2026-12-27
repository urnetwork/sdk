//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_app_view.go -- what the pages of one Go app show (DESIGN-UI T73 to
// T77), as sidecar_go_app_view_controller.go gives it. Every value is immutable.
// A text that a person, a model or a Go app wrote is untrusted, and a comment
// says so.

// What the person asked for (SidecarGoAppSnapshot.MakingId and FailedId). Keep
// these untyped so gomobile exports them on every app platform.
const (
	SidecarGoAppDoBuild       = "build"
	SidecarGoAppDoCancelBuild = "cancel_build"
	SidecarGoAppDoRun         = "run"
	SidecarGoAppDoAnswer      = "answer"
	SidecarGoAppDoStop        = "stop"
	SidecarGoAppDoKeep        = "keep"
	SidecarGoAppDoWithdraw    = "withdraw"
	SidecarGoAppDoBudget      = "budget"
	SidecarGoAppDoRunOn       = "run_on"
)

// The day's budget is not an amount (SidecarGoAppSnapshot.ErrorId).
const SidecarGoAppErrorAmount = "amount"

// Why nothing can be built on this device (SidecarGoAppBuild.CannotBuildId).
const (
	// the browser, or the phone's web view, is too old to build a Go app or to run
	// one: a newer one can, and so can the app on another device
	SidecarGoAppCannotBuildEngine = "engine_old"
	// this app or site came without the compiler. What another device built runs
	SidecarGoAppCannotBuildTools = "no_tools"
)

// Why the compiler's download came to nothing (SidecarGoAppBuild.ToolsErrorId). Build
// again goes on where it stopped.
const (
	SidecarGoAppToolsErrorNoSpace = "tools_no_space"
	SidecarGoAppToolsErrorOffline = "tools_offline"
	// what came isn't the file that this app expects: nothing of it is kept
	SidecarGoAppToolsErrorWrong = "tools_wrong"
)

// Where it runs, or last ran.
type SidecarGoAppRun struct {
	DeviceId string `json:"device_id"`
	// untrusted
	DeviceName string `json:"device_name"`
	// a SidecarGoAppPlace* value
	PlaceId    string `json:"place_id"`
	ThisDevice bool   `json:"this_device"`
	// SidecarGoAppStateRunning, Waiting (it was told to run it, and does not yet),
	// Stopped, Finished or Failed
	StateId     string `json:"state_id"`
	SinceMillis int64  `json:"since_millis"`
	// the device is off, and said so then. 0 for one that is on
	SeenAtMillis int64 `json:"seen_at_millis"`
	// of one that failed, untrusted, "" for no word of it
	ErrorText string `json:"error_text"`
	// it asks whether it is still needed: Keep or Stop
	Idle    bool `json:"idle"`
	CanStop bool `json:"can_stop"`
	// it runs slowly there, since that device's ur interprets Go apps and doesn't
	// compile them: one line says so
	Slow bool `json:"slow"`
}

type SidecarGoAppRunList struct {
	exportedList[*SidecarGoAppRun]
}

func NewSidecarGoAppRunList() *SidecarGoAppRunList {
	return &SidecarGoAppRunList{
		exportedList: *newExportedList[*SidecarGoAppRun](),
	}
}

// A name it publishes.
type SidecarGoAppAddress struct {
	// the whole host, and what Copy and Open take
	Host string `json:"host"`
	Url  string `json:"url"`
	// a SidecarBridgeAudience* value
	AudienceId string `json:"audience_id"`
	// someone outside the network may open it, so what the Go app sends or spends
	// waits for the person
	Strangers       bool  `json:"strangers"`
	ExpiresAtMillis int64 `json:"expires_at_millis"`
}

type SidecarGoAppAddressList struct {
	exportedList[*SidecarGoAppAddress]
}

func NewSidecarGoAppAddressList() *SidecarGoAppAddressList {
	return &SidecarGoAppAddressList{
		exportedList: *newExportedList[*SidecarGoAppAddress](),
	}
}

// A part of the bridge.
type SidecarGoAppArea struct {
	// a SidecarGoAppArea* value
	Id string `json:"id"`
	// what a newer app calls it, untrusted, for SidecarGoAppAreaOther alone
	Name string `json:"name"`
}

type SidecarGoAppAreaList struct {
	exportedList[*SidecarGoAppArea]
}

func NewSidecarGoAppAreaList() *SidecarGoAppAreaList {
	return &SidecarGoAppAreaList{
		exportedList: *newExportedList[*SidecarGoAppArea](),
	}
}

// What the person allowed, or could keep.
type SidecarGoAppPermission struct {
	Key  string            `json:"key"`
	Area *SidecarGoAppArea `json:"area"`
	// the folder, host or address, untrusted, "" for all of the area
	Thing string `json:"thing"`
	// a SidecarGoAppAccess* value
	AccessId string `json:"access_id"`
	// the one device that may publish it, untrusted, "" for all of the person's
	DeviceName      string `json:"device_name"`
	ExpiresAtMillis int64  `json:"expires_at_millis"`
	// on the card before a run: the person ticked it, and it stays
	Kept bool `json:"kept"`
}

type SidecarGoAppPermissionList struct {
	exportedList[*SidecarGoAppPermission]
}

func NewSidecarGoAppPermissionList() *SidecarGoAppPermissionList {
	return &SidecarGoAppPermissionList{
		exportedList: *newExportedList[*SidecarGoAppPermission](),
	}
}

// What it did.
type SidecarGoAppAct struct {
	Key      string            `json:"key"`
	AtMillis int64             `json:"at_millis"`
	Area     *SidecarGoAppArea `json:"area"`
	// the call by its name in the ur package, and what it was about, untrusted
	Call  string `json:"call"`
	Thing string `json:"thing"`
	// a SidecarGoAppAct* value
	OutcomeId string `json:"outcome_id"`
}

type SidecarGoAppActList struct {
	exportedList[*SidecarGoAppAct]
}

func NewSidecarGoAppActList() *SidecarGoAppActList {
	return &SidecarGoAppActList{
		exportedList: *newExportedList[*SidecarGoAppAct](),
	}
}

// A file of the source.
type SidecarGoAppSource struct {
	// in the folder, untrusted
	Path string `json:"path"`
	// what the editor opens (T44)
	Address   string `json:"address"`
	ByteCount int64  `json:"byte_count"`
}

type SidecarGoAppSourceList struct {
	exportedList[*SidecarGoAppSource]
}

func NewSidecarGoAppSourceList() *SidecarGoAppSourceList {
	return &SidecarGoAppSourceList{
		exportedList: *newExportedList[*SidecarGoAppSource](),
	}
}

// The build that is out, or how the last one ended (T73).
type SidecarGoAppBuild struct {
	// a SidecarGoAppPhase* value: SidecarGoAppPhaseNone when none is out
	PhaseId string `json:"phase_id"`
	// of SidecarGoAppPhaseTools in bytes and of SidecarGoAppPhaseModules in
	// modules. A TotalCount of 0 is not known
	DoneCount  int64 `json:"done_count"`
	TotalCount int64 `json:"total_count"`
	// PhaseId is SidecarGoAppPhasePrepare and nobody is building: Build and Run
	// stay as they are, a build waits for the rest, and CancelBuild ends it
	Preparing bool `json:"preparing"`
	// the first build here downloads so much before it starts, 0 for nothing or
	// for a size that is not known yet, and until it is known CanBuild is false
	ToolsByteCount int64 `json:"tools_byte_count"`
	// it comes from URnetwork, past the store that this app came from, which hasn't
	// checked it: the question says so, and its No is as easy to reach as its Yes
	ToolsOutsideStore bool `json:"tools_outside_store"`
	// the person asked for a build, and it waits for their yes to that download:
	// AllowTools with the size that was shown, or DismissTools
	AsksTools bool `json:"asks_tools"`
	// a SidecarGoAppCannotBuild* value, and CanBuild is false: a sentence stands
	// where Build would. "" while this device can build, or it is not known whether
	// it can
	CannotBuildId string `json:"cannot_build_id"`

	// the last one ended at faults of the source: Faults has them
	Faulty bool `json:"faulty"`
	// packages that no module of the go.mod has, each once, untrusted: AddModules
	// adds a module for every one of them, so ask with all their names
	MissingImports *StringList `json:"missing_imports"`
	// for want of these, which could not be fetched, untrusted
	MissingModules *StringList `json:"missing_modules"`
	// for another reason, untrusted, "" for none
	ErrorText string `json:"error_text"`
	// that reason is the compiler's download: a SidecarGoAppToolsError* value, whose
	// own sentence stands in ErrorText's place. "" for another
	ToolsErrorId string `json:"tools_error_id"`
}

// The file that was built last. It stays when a later build fails.
type SidecarGoAppFile struct {
	ByteCount     int64  `json:"byte_count"`
	GoVersion     string `json:"go_version"`
	BuiltAtMillis int64  `json:"built_at_millis"`
	// the source changed since
	SourceMoved bool `json:"source_moved"`
	// its Go version has a security hole that is known: offer Rebuild
	HasHole bool `json:"has_hole"`
	// this app has a newer Go: offer Rebuild, with no alarm
	IsOlderGo bool `json:"is_older_go"`
}

// A fault in the source, read as one: the file, the line and the message.
type SidecarGoAppFault struct {
	Key     string `json:"key"`
	Version int64  `json:"version"`
	// untrusted: in the folder, or of a module; "" when no file is at fault
	Path string `json:"path"`
	// what the editor opens, "" when it is not the person's file
	Address string `json:"address"`
	// from 1, 0 when not known
	Line   int64 `json:"line"`
	Column int64 `json:"column"`
	// untrusted, more than one line at times
	Message string `json:"message"`
	// a package that no module of the go.mod has, untrusted: offer to add the one
	// that has it. "" for another fault
	MissingImport string `json:"missing_import"`
}

func (self *SidecarGoAppFault) rowKey() string {
	return self.Key
}

func (self *SidecarGoAppFault) rowVersion() *int64 {
	return &self.Version
}

type SidecarGoAppFaultList struct {
	exportedList[*SidecarGoAppFault]
}

func NewSidecarGoAppFaultList() *SidecarGoAppFaultList {
	return &SidecarGoAppFaultList{
		exportedList: *newExportedList[*SidecarGoAppFault](),
	}
}

// A file with faults, which is a group of a list of more than 12.
type SidecarGoAppFaultGroup struct {
	// untrusted, "" for the faults of no file
	Path  string `json:"path"`
	Count int    `json:"count"`
}

type SidecarGoAppFaultGroupList struct {
	exportedList[*SidecarGoAppFaultGroup]
}

func NewSidecarGoAppFaultGroupList() *SidecarGoAppFaultGroupList {
	return &SidecarGoAppFaultGroupList{
		exportedList: *newExportedList[*SidecarGoAppFaultGroup](),
	}
}

// The faults of the last build, the first of a list that can be long.
type SidecarGoAppFaults struct {
	// how many there are, and the form that gives the list, a SidecarSize* value
	Count int    `json:"count"`
	Size  string `json:"size"`
	// by file, in the order of the rows. None in a list of 12 or fewer
	Groups *SidecarGoAppFaultGroupList `json:"groups"`
	// offer a search and a filter by file
	CanSearch bool   `json:"can_search"`
	Search    string `json:"search"`
	// the file whose faults alone are shown. Filtered tells "" from none
	Path     string `json:"path"`
	Filtered bool   `json:"filtered"`
	Found    int    `json:"found"`

	List *SidecarListWindow     `json:"list"`
	Rows *SidecarGoAppFaultList `json:"rows"`
}

// What a Go app that runs waits for (T74 and T75). The answer names Digest.
type SidecarGoAppQuestion struct {
	Key    string `json:"key"`
	Digest string `json:"digest"`
	// a SidecarGoAppAsk* value
	KindId string `json:"kind_id"`
	// where it runs that asks, untrusted, "" for this device
	DeviceName string            `json:"device_name"`
	Area       *SidecarGoAppArea `json:"area"`
	// untrusted
	Thing string `json:"thing"`
	// what it can be answered with, SidecarGoAppAccess* values. The last one
	// refuses
	AccessIds *StringList `json:"access_ids"`
	// false while its device is off, and once ApprovalId stands
	CanAnswer bool `json:"can_answer"`
	// of a publish the person chose for: the approval that is left to decide. Show
	// it in this card, as the approvals' own controller has it
	ApprovalId string `json:"approval_id"`

	// of a publish: the whole host
	Host string `json:"host"`
	// who may open it, SidecarBridgeAudience* values, and the one chosen
	AudienceIds *StringList `json:"audience_ids"`
	AudienceId  string      `json:"audience_id"`
	// for how long it can be, and the one chosen, in milliseconds
	DurationsMillis *Int64List `json:"durations_millis"`
	DurationMillis  int64      `json:"duration_millis"`
	// that is someone outside the network: say what waits for the person then
	Strangers bool `json:"strangers"`
	// it stops when this app closes, and the person can keep it running elsewhere
	EndsWithApp bool `json:"ends_with_app"`
	CanRunOn    bool `json:"can_run_on"`
}

type SidecarGoAppQuestionList struct {
	exportedList[*SidecarGoAppQuestion]
}

func NewSidecarGoAppQuestionList() *SidecarGoAppQuestionList {
	return &SidecarGoAppQuestionList{
		exportedList: *newExportedList[*SidecarGoAppQuestion](),
	}
}

// A file of the source that changed since the file that ran before was built.
type SidecarGoAppChange struct {
	// untrusted
	Path string `json:"path"`
	// a SidecarGoAppChange* value
	KindId       string `json:"kind_id"`
	AddedCount   int    `json:"added_count"`
	RemovedCount int    `json:"removed_count"`
	// its lines, nil until OpenChange opens them
	Lines *SidecarDiffLineList `json:"lines"`
}

type SidecarGoAppChangeList struct {
	exportedList[*SidecarGoAppChange]
}

func NewSidecarGoAppChangeList() *SidecarGoAppChangeList {
	return &SidecarGoAppChangeList{
		exportedList: *newExportedList[*SidecarGoAppChange](),
	}
}

// The card before a file runs for the first time (T74). ConfirmRun names Digest.
type SidecarGoAppReview struct {
	Digest string `json:"digest"`
	// what the file can use at all. None: it asks for nothing
	Areas *SidecarGoAppAreaList `json:"areas"`
	// it can use what is paid from the balance, and has no budget for it
	NeedsBudget bool `json:"needs_budget"`
	// the agent that built it, untrusted: it may do no more than that agent's run
	// until the person allows it here
	AgentName string `json:"agent_name"`
	// a file ran before it: what changed, and what that one was allowed, to tick
	Rebuilt     bool                        `json:"rebuilt"`
	Changes     *SidecarGoAppChangeList     `json:"changes"`
	Permissions *SidecarGoAppPermissionList `json:"permissions"`
}

// Another device it could run on (T77).
type SidecarGoAppPlace struct {
	DeviceId string `json:"device_id"`
	// untrusted
	DeviceName string `json:"device_name"`
	// a SidecarGoAppPlace* value
	PlaceId string `json:"place_id"`
	Online  bool   `json:"online"`
	// the same file runs there already
	Running bool `json:"running"`
	CanPick bool `json:"can_pick"`
	Picked  bool `json:"picked"`
}

type SidecarGoAppPlaceList struct {
	exportedList[*SidecarGoAppPlace]
}

func NewSidecarGoAppPlaceList() *SidecarGoAppPlaceList {
	return &SidecarGoAppPlaceList{
		exportedList: *newExportedList[*SidecarGoAppPlace](),
	}
}

// The card Keep running on, or Run on where it doesn't run here. RunOn names Digest.
type SidecarGoAppPlaces struct {
	// Empty: none of the person's computers runs ur
	Read   *SidecarReadState      `json:"read"`
	Digest string                 `json:"digest"`
	Places *SidecarGoAppPlaceList `json:"places"`
	// what the device that is picked may publish then too, untrusted
	Hosts *StringList `json:"hosts"`
	// the file has never run: what the card before a run shows, on this card, with
	// KeepPermission and OpenChange for it. RunOn is the yes to it too. nil for a
	// file that has run before
	Review   *SidecarGoAppReview `json:"review"`
	CanRunOn bool                `json:"can_run_on"`
	// it runs on this device, and goes on here too: Keep running on is the card's
	// name then, and Run on otherwise
	RunsHere bool `json:"runs_here"`
	// the Go app's data stays on this device, which is off with this app
	DataHere bool `json:"data_here"`
	// and Move storage leads on from here (ST7)
	CanMoveData bool `json:"can_move_data"`
}

// The pages of one Go app as they are now.
type SidecarGoAppSnapshot struct {
	Version int64 `json:"version"`
	// Unavailable is a folder with no go.mod
	Read *SidecarReadState `json:"read"`

	Key string `json:"key"`
	// untrusted
	Name string `json:"name"`
	// the folder's address
	Folder string `json:"folder"`
	// untrusted, "" for the person's own
	AgentName string `json:"agent_name"`

	// a SidecarGoAppState* value, and since when, 0 when not known
	StateId     string `json:"state_id"`
	SinceMillis int64  `json:"since_millis"`
	// this device's first
	Runs      *SidecarGoAppRunList     `json:"runs"`
	Addresses *SidecarGoAppAddressList `json:"addresses"`
	// this app can close, and the Go app goes on, on the devices of these names,
	// untrusted. False with none
	GoesOnWithout bool        `json:"goes_on_without"`
	OtherNames    *StringList `json:"other_names"`
	// but its data stays on this device, which is off with this app
	DataHere bool `json:"data_here"`
	// the device whose log to show, for the log's SetDevice, and its name,
	// untrusted. Both "" for this one
	LogDeviceId   string `json:"log_device_id"`
	LogDeviceName string `json:"log_device_name"`
	// it asked to publish, which a page in a browser can't, and the names of the
	// person's devices that can, untrusted
	PublishRefused bool        `json:"publish_refused"`
	PublisherNames *StringList `json:"publisher_names"`

	// The one primary button of the Go app's page and of the build's, a
	// SidecarGoAppDo* value, "" for none
	PrimaryId      string `json:"primary_id"`
	BuildPrimaryId string `json:"build_primary_id"`
	CanBuild       bool   `json:"can_build"`
	CanCancelBuild bool   `json:"can_cancel_build"`
	CanRun         bool   `json:"can_run"`
	CanStop        bool   `json:"can_stop"`
	CanRunOn       bool   `json:"can_run_on"`
	// it runs on this device: that row is Keep running on, and Run on another device
	// otherwise
	RunsHere bool `json:"runs_here"`

	Build *SidecarGoAppBuild `json:"build"`
	// nil until one was built
	File *SidecarGoAppFile `json:"file"`
	// the source by path, the first of them, and how many there are
	Sources     *SidecarGoAppSourceList `json:"sources"`
	SourceCount int                     `json:"source_count"`
	// no go file is there to build
	NoSource bool                `json:"no_source"`
	Faults   *SidecarGoAppFaults `json:"faults"`

	// what waits for the person, the oldest first
	Questions *SidecarGoAppQuestionList `json:"questions"`
	// the card before a run, nil when it is not open
	Review *SidecarGoAppReview `json:"review"`
	// the card Keep running on, nil when it is not open
	Places *SidecarGoAppPlaces `json:"places"`

	Permissions *SidecarGoAppPermissionList `json:"permissions"`
	// taking one away ends the run
	WithdrawStops bool `json:"withdraw_stops"`
	// the file can use what is paid from the balance
	Spends bool `json:"spends"`
	// what it may spend in a day, 0 for nothing, and as the person would type it
	DayBudgetNanoUsd  int64  `json:"day_budget_nano_usd"`
	DayBudgetUsd      string `json:"day_budget_usd"`
	SpentTodayNanoUsd int64  `json:"spent_today_nano_usd"`

	Acts        *SidecarGoAppActList `json:"acts"`
	HasMoreActs bool                 `json:"has_more_acts"`

	// what is being done, a SidecarGoAppDo* value, "" for nothing, and the question,
	// the permission or the device that is about
	MakingId  string `json:"making_id"`
	MakingKey string `json:"making_key"`
	// two are apart. Nothing keeps Stop waiting, and to run on another device can
	// take that device's time: which one is told to, "" for none
	Stopping         bool   `json:"stopping"`
	StartingDeviceId string `json:"starting_device_id"`
	// what was not done, until the next action or DismissError: why, a
	// SidecarGoAppError* value or SidecarStaleOffline, on ur.io also
	// SidecarSaveNoKey or SidecarSaveNotConfirmed, and the core's words, untrusted
	FailedId  string `json:"failed_id"`
	ErrorId   string `json:"error_id"`
	ErrorText string `json:"error_text"`
}

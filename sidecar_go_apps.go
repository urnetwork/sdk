//go:build !ios_extension && (!js || sidecar_page)

package sdk

// sidecar_go_apps.go -- what the screens of Go apps ask of the core, and the
// ids they show (DESIGN-UI T13 and T73 to T77; DESIGN-COMPUTE.md §58).
//
// A Go app is a folder of source with a go.mod, and the file that was last built
// from it. The person knows it by the folder, which stays; a permission belongs
// to the file's hash, so a file that was built again has none until the person
// has seen what changed (§58.6). Every action names what was shown, by its
// digest, and the core refuses one whose digest moved on.
//
// The core holds the builds, the runs, the questions and the logs, so that they
// go on while no screen is open. The controllers ask it through
// sidecarGoAppsSource alone.

import (
	"context"
	"errors"
)

// What a Go app does now (SidecarGoAppRow.StateId and the like). Keep these
// untyped so gomobile exports them on every app platform.
const (
	// there is source, and no file was built from it yet
	SidecarGoAppStateNotBuilt = "not_built"
	// there is a file, which has not run yet
	SidecarGoAppStateNotRun  = "not_run"
	SidecarGoAppStateRunning = "running"
	// it runs, and waits for the person's answer; of one device, it was told to run
	// it and does not yet
	SidecarGoAppStateWaiting = "waiting"
	// the person ended it, its permission was withdrawn or its app closed
	SidecarGoAppStateStopped = "stopped"
	// its main returned
	SidecarGoAppStateFinished = "finished"
	// it ended with an error
	SidecarGoAppStateFailed = "failed"
)

// Where a build is (SidecarGoAppBuild.PhaseId).
const (
	SidecarGoAppPhaseNone = ""
	// the app makes its own compiler ready, once after an update of the app: of a
	// build, or before anybody asked for one (SidecarGoAppBuild.Preparing)
	SidecarGoAppPhasePrepare = "prepare"
	// ur.io's first build brings the compiler and the library, by bytes
	SidecarGoAppPhaseTools = "tools"
	// the modules, by count
	SidecarGoAppPhaseModules = "modules"
	// the packages, by count, and the link after them
	SidecarGoAppPhaseCompile = "compile"
)

// The parts of the bridge a file can use, from its own list of imports.
const (
	SidecarGoAppAreaTls       = "tls"
	SidecarGoAppAreaEvs       = "evs"
	SidecarGoAppAreaMail      = "mail"
	SidecarGoAppAreaCalendars = "calendars"
	SidecarGoAppAreaSearch    = "search"
	SidecarGoAppAreaFetch     = "fetch"
	SidecarGoAppAreaRecord    = "record"
	SidecarGoAppAreaDns       = "dns"
	SidecarGoAppAreaAgents    = "agents"
	SidecarGoAppAreaEnclaves  = "enclaves"
	SidecarGoAppAreaModels    = "models"
	// connections to the network's own devices
	SidecarGoAppAreaDial = "dial"
	// a permission for a host of the internet
	SidecarGoAppAreaInternet = "internet"
	// a permission for a name of the network that the app listens on
	SidecarGoAppAreaListen = "listen"
	// what a file that connects or listens has in its own list
	SidecarGoAppAreaNet = "net"
	// one this app does not know, by its name in Area
	SidecarGoAppAreaOther = "other"
)

// What a permission lets a Go app do with its thing, and what the person answers
// a question with.
const (
	SidecarGoAppAccessReadWrite = "read_write"
	SidecarGoAppAccessRead      = "read"
	SidecarGoAppAccessAllow     = "allow"
	SidecarGoAppAccessDeny      = "deny"
)

// What a Go app that runs asks for (SidecarGoAppQuestion.KindId).
const (
	// the first use of a thing: T74
	SidecarGoAppAskUse = "use"
	// a name at the TLS edge: T75
	SidecarGoAppAskPublish = "publish"
)

// What became of one file of the source since the file that ran before was built.
const (
	SidecarGoAppChangeAdded   = "added"
	SidecarGoAppChangeChanged = "changed"
	SidecarGoAppChangeRemoved = "removed"
)

// Where a Go app runs, or could.
const (
	SidecarGoAppPlaceDevice  = "device"
	SidecarGoAppPlaceEnclave = "enclave"
)

// How a Go app's act went, in the record.
const (
	SidecarGoAppActDone    = "done"
	SidecarGoAppActRefused = "refused"
	SidecarGoAppActWaiting = "waiting"
	SidecarGoAppActFailed  = "failed"
	// it was begun, and nobody knows whether it was done: the app closed, or the
	// answer was lost
	SidecarGoAppActUncertain = "uncertain"
)

// Why the core did not do what the person asked.
const (
	// what was shown is not so any more: look again
	SidecarGoAppErrorChanged = "changed"
	// the question was answered elsewhere, or its Go app ended
	SidecarGoAppErrorGone = "gone"
	// the device that is meant is off
	SidecarGoAppErrorDeviceOffline = "device_offline"
	// another device or service has the name
	SidecarGoAppErrorNameTaken = "name_taken"
	// the network's rules do not let this person publish it
	SidecarGoAppErrorNotAllowed = "not_allowed"
	// the file needs a newer app than this one
	SidecarGoAppErrorNewerApp = "newer_app"
	// it went wrong, with the reason in the text
	SidecarGoAppErrorFailed = "failed"
)

// The core refused, and nothing was done. id is a SidecarGoAppError* value, and
// text the core's own words.
type sidecarGoAppRefusal struct {
	id   string
	text string
}

func (self *sidecarGoAppRefusal) Error() string {
	return self.id + ": " + self.text
}

// The id and the words of what went wrong with an action.
func sidecarGoAppErrorOf(err error) (id string, text string) {
	var refusal *sidecarGoAppRefusal
	var readError *sidecarReadError
	switch {
	case errors.As(err, &refusal):
		return refusal.id, sidecarShownText(refusal.text)
	case sidecarIsOffline(err):
		return SidecarStaleOffline, ""
	case errors.As(err, &readError) && readError.id != "":
		// SidecarViewNotBuilt where this device cannot build or run one
		return readError.id, ""
	}
	return SidecarGoAppErrorFailed, ""
}

// One Go app, as a list shows it. Immutable, as everything a source answers.
type sidecarGoApp struct {
	// what every call names it by, its own for good
	key string
	// untrusted: the last part of the folder
	name string
	// the folder's address, for the editor
	folder string
	// the agent that built the file, while the person has not let the file do more
	// than that agent's run may; "" for the person's own
	agentName string
	// the file that was built last, nil for none
	file *sidecarGoAppFile
	// one for each device it ran on last, this device's first
	runs []*sidecarGoAppRun
	// what waits for the person, the oldest first
	questions []*sidecarGoAppQuestion
	// a build is out
	building bool
}

// A file that was built.
type sidecarGoAppFile struct {
	sha256        string
	byteCount     int64
	goVersion     string
	builtAtMillis int64
	// the bridge's import modules it names, without their "ur.": SidecarGoAppArea*
	// values, and any newer one
	areas []string
	// its Go version has a security hole that is known
	hasHole bool
	// this app builds with a newer Go
	isOlderGo bool
}

// How a Go app runs, or last ran, on one device.
type sidecarGoAppRun struct {
	deviceId   string
	deviceName string
	placeId    string
	thisDevice bool
	// the device answers now
	online bool
	// SidecarGoAppStateRunning, Waiting, Stopped, Finished or Failed
	stateId string
	// of a run that failed, untrusted: the last line it said, or "exit status 2"
	errorText       string
	fileSha256      string
	startedAtMillis int64
	endedAtMillis   int64
	// when another device last said so, 0 for this one
	seenAtMillis int64
	names        []*sidecarGoAppName
	// it said nothing and had no visitor for an hour, so the person is asked
	// whether it is still needed
	idle bool
	// it ends when this app closes, as on a phone and in a browser
	endsWithApp bool
	// that device interprets it and doesn't compile it, and that made it slow
	slow bool
}

// A name that a Go app publishes.
type sidecarGoAppName struct {
	host string
	url  string
	// a SidecarBridgeAudience* value
	audienceId      string
	expiresAtMillis int64
}

// What a Go app waits for.
type sidecarGoAppQuestion struct {
	key string
	// of all that is asked, for the answer
	digest string
	kindId string
	// where it runs that asks
	deviceId   string
	deviceName string
	thisDevice bool
	area       string
	// untrusted: the folder, the address or the host it wants to use
	thing string
	// what it can be answered with, SidecarGoAppAccess* values, of a use
	accessIds []string

	// of a publish: the whole host, who may open it (SidecarBridgeAudience*, the
	// one that is chosen first is first), and for how long
	host                  string
	audienceIds           []string
	durationMillis        int64
	longestDurationMillis int64
	endsWithApp           bool
	// the person chose, and this device's own approval request stands until it is
	// decided as any other is, with the presence check that may need. "" before
	approvalId string
}

// The person's answer to a question.
type sidecarGoAppAnswer struct {
	// a SidecarGoAppAccess* value: Allow or Deny of a publish
	accessId string
	// of a publish that is allowed
	audienceId     string
	durationMillis int64
}

// What one Go app's page shows beside its log.
type sidecarGoAppPage struct {
	app *sidecarGoApp
	// the source, by path in the folder
	files []*sidecarGoAppSource
	build *sidecarGoAppBuild
	// what the person allowed the file that is there now
	permissions []*sidecarGoAppPermission
	// what it may spend in a day, 0 for nothing, and what it spent today
	dayBudgetNanoUsd  int64
	spentTodayNanoUsd int64
	// the newest first, a few
	acts []*sidecarGoAppAct
	// there are more of them in the record
	hasMoreActs bool
	// the network's storage is on this device alone, which is off with this app
	dataHere bool
	// and it can be moved from here
	canMoveData bool
	// this device is a page in a browser, which can publish nothing (§58.8), and
	// the Go app asked it to; the person's devices that can, by name
	inPage         bool
	publishRefused bool
	publisherNames []string
}

type sidecarGoAppSource struct {
	// in the folder, as "notes/store.go", and its whole address for the editor
	path      string
	address   string
	byteCount int64
}

// The build that is out, or how the last one ended.
type sidecarGoAppBuild struct {
	// "" when none is out
	phaseId    string
	doneCount  int64
	totalCount int64
	// what the first build here brings before it starts, 0 for nothing, and below
	// 0 while that is not known
	toolsByteCount int64
	// past the store of this app
	toolsOutsideStore bool
	// why nothing can be built here, a SidecarGoAppCannotBuild* value, "" while it
	// can or that is not known
	cannotBuildId string
	// the last one ended at the source's faults, in the order they are read, and
	// these are all of them
	faults []*sidecarGoAppFault
	// it ended for want of these modules, which could not be fetched. What those
	// need in turn may not be known yet
	missingModules []string
	// it ended for another reason, untrusted
	errorText string
	// that was the compiler's download: a SidecarGoAppToolsError* value
	toolsErrorId string
	// the source is not what the file that is there was built from
	sourceMoved bool
}

// One fault in the source.
type sidecarGoAppFault struct {
	// "" when no file is at fault; a module's as module@version/path
	path string
	// its whole address for the editor, "" for a module's
	address string
	// from 1, 0 when not known
	line    int64
	column  int64
	message string
	// a package that no module of the go.mod has, for build's addModules; "" for
	// another fault
	missingImport string
}

type sidecarGoAppPermission struct {
	key  string
	area string
	// untrusted
	thing    string
	accessId string
	// the one device a publish is for, "" for all of the person's
	deviceName      string
	expiresAtMillis int64
}

type sidecarGoAppAct struct {
	key      string
	atMillis int64
	area     string
	// the bridge's name of the call, and what it was about, both untrusted
	call  string
	thing string
	// a SidecarGoAppAct* value
	outcomeId string
}

// What the person sees before a file runs that has not run before: the areas,
// and for one that was built again, what changed and what the file before it was
// allowed (T74).
type sidecarGoAppReview struct {
	// of all of it, for run
	digest string
	// nothing is to be seen: the file ran before
	seen  bool
	areas []string
	// a file ran before this one
	rebuilt bool
	changes []*sidecarGoAppChange
	// what the file before was allowed, for the person to keep
	permissions []*sidecarGoAppPermission
}

// A file of the source that is not as it was.
type sidecarGoAppChange struct {
	path string
	// a SidecarGoAppChange* value
	kindId string
	before string
	after  string
}

// Where else a Go app can run (T77).
type sidecarGoAppPlaces struct {
	// of all of it, for runOn
	digest string
	places []*sidecarGoAppPlace
	// what that device would publish, asked for on the same card
	hosts []string
	// what the person sees before a file runs that never has, nil for one that has
	review *sidecarGoAppReview
}

type sidecarGoAppPlace struct {
	deviceId   string
	deviceName string
	placeId    string
	online     bool
	// the same file runs there
	running bool
}

// Where the screens of Go apps read and act. Reads and actions run off the
// view's goroutine. An action but runOn answers once the core has it, not once it
// is done, and a page read after that shows it: a build that is out, a run that
// began, the approval of a publish. A refusal is a *sidecarGoAppRefusal. Safe for
// concurrent use.
type sidecarGoAppsSource interface {
	sidecarViewMember

	// every Go app of the member's
	apps(ctx context.Context) ([]*sidecarGoApp, error)
	// Makes a folder named name with a source that builds, and answers the new Go
	// app's key. One that was cut short is gone on with by the same name
	makeApp(ctx context.Context, name string) (string, error)
	// Calls changed with the key of a Go app that is not as it was, "" for any,
	// and with whether its log alone grew. On any goroutine, until the answer
	// closes. That it can hear nothing now is for the reads to say.
	follow(changed func(key string, logOnly bool)) Sub

	// the Go app of a key, of its folder or of a file in it. A folder with no
	// go.mod is SidecarReadUnavailable
	page(ctx context.Context, key string) (*sidecarGoAppPage, error)
	// the lines of its log on one device, "" for this one, that hold search
	logPage(ctx context.Context, key string, deviceId string, search string, request *sidecarPageRequest[SidecarGoAppLogRow]) (*sidecarPage[SidecarGoAppLogRow], error)

	// builds the source, and with addModules first adds the module of each package
	// that no module of its go.mod has
	build(ctx context.Context, key string, addModules bool) error
	// ends a build, and what prepare began
	cancelBuild(ctx context.Context, key string) error
	// Makes the app's own compiler ready before a build asks for it, since the
	// person opened this Go app's page. Its build then says how far that is. Where
	// nothing has to be made ready, nothing happens
	prepare(ctx context.Context, key string) error
	// how many bytes of this device's disk the ready compiler takes, the same for
	// every network of this app, and what frees them. That is refused with
	// SidecarGoAppErrorNotAllowed while something is built
	compilerKept(ctx context.Context) (int64, error)
	removeCompilerKept(ctx context.Context) error
	review(ctx context.Context, key string) (*sidecarGoAppReview, error)
	// runs the file of the review here, keeping the permissions of these keys
	run(ctx context.Context, key string, digest string, permissionKeys []string) error
	answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecarGoAppAnswer) error
	// ends it at once on one device, "" for all
	stop(ctx context.Context, key string, deviceId string) error
	// it is still needed
	keep(ctx context.Context, key string, deviceId string) error
	withdraw(ctx context.Context, key string, permissionKey string) error
	setDayBudget(ctx context.Context, key string, nanoUsd int64) error
	places(ctx context.Context, key string) (*sidecarGoAppPlaces, error)
	// Runs the file on another device too, which may publish the names it publishes
	// here, and keeps the permissions of these keys among those of the places'
	// review. It answers once that device runs it, or with why it does not. Until
	// then its run there is SidecarGoAppStateWaiting
	runOn(ctx context.Context, key string, deviceId string, digest string, permissionKeys []string) error
}

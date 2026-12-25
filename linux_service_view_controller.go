//go:build !ios_extension && !js && !sidecar_http && !ios && !android

package sdk

// linux_service_view_controller.go -- URnetwork's service on this Linux computer: whether the app can do without asking
// for anything, the banner that offers to install, start or update the service, and the one dialog that does it (owner
// decision 1233). The app draws the snapshot and calls the actions.
//
//   - The service connects the computer (urnetworkd), and its package brings the helper that shows the computer's password
//     window (ur-unlock). LinuxServiceNeed* names the two uses. A use that is missing something has a banner, and Require
//     opens the same dialog when the person presses an act that needs it. Nothing here asks for a password by itself.
//   - The app tells what its control session found (SetSession). What a session can't say, this looks for itself
//     (linuxServiceSystem.look), again and again while something is missing, so the banner and the dialog go by themselves.
//   - The dialog's steps: about (what is installed and why), downloading, password (the next window is the system's),
//     installing, done. Each password comes right after a press, so the download is a press of its own. Where the app
//     can't install (sidecar_linux_service_install.go), the package or a command takes the place of the last three.
//   - The act that opened the dialog isn't done afterwards: the person presses it again, as in the web app. They may have
//     waited for minutes, and may not want it any more.
//   - The app and the service must be of one release. An older service is updated to the app's release; for a newer one
//     the app is updated. A service is never replaced by an older one.

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"
)

// What an act or a page needs of the service.
const (
	// to connect this computer
	LinuxServiceNeedConnect = "connect"
	// the computer's password window
	LinuxServiceNeedUnlock = "unlock"
)

// What the app's control session found (SetSession). LinuxServiceSessionOther is a failure with words of its own, which
// the app shows; no banner is for it.
const (
	LinuxServiceSessionOk      = "ok"
	LinuxServiceSessionMissing = "missing"
	LinuxServiceSessionRefused = "refused"
	// a Flatpak whose view of the service's folder is of an earlier run
	LinuxServiceSessionStale        = "stale"
	LinuxServiceSessionServiceOlder = "service_older"
	LinuxServiceSessionAppOlder     = "app_older"
	// two builds, and the versions say which is older
	LinuxServiceSessionDiffers = "differs"
	LinuxServiceSessionOther   = "other"
)

// Where the service stands (LinuxServiceSnapshot.State).
const (
	// not looked yet, or a failure that is not for the banner
	LinuxServiceStateUnknown = "unknown"
	LinuxServiceStateReady   = "ready"
	// none is installed
	LinuxServiceStateMissing = "missing"
	// it is installed and doesn't run
	LinuxServiceStateStopped = "stopped"
	// it runs, and only for the members of a group
	LinuxServiceStateRefused = "refused"
	// it is of an older release than the app
	LinuxServiceStateOlder = "older"
	// it is of a newer one: the app is updated
	LinuxServiceStateNewer = "newer"
	// it runs, and has no password window
	LinuxServiceStateNoPrompt = "no_prompt"
	// it is there, and a Flatpak sees it only once it is opened again
	LinuxServiceStateReopen = "reopen"
)

// What the banner's button and the dialog's first step do (LinuxServiceSnapshot.Action).
const (
	// nothing the app could do: Reason says why
	LinuxServiceActionNone    = ""
	LinuxServiceActionInstall = "install"
	LinuxServiceActionUpdate  = "update"
	LinuxServiceActionStart   = "start"
	// the app's own to do: Act does nothing
	LinuxServiceActionUpdateApp = "update_app"
	LinuxServiceActionReopen    = "reopen"
)

// Why the app can't install the service here (LinuxServiceSnapshot.Reason).
const (
	LinuxServiceReasonNone = ""
	// the computer has no systemd, which runs the service
	LinuxServiceReasonNoSystemd = "no_systemd"
	// a system that takes no package or archive of ours, such as NixOS
	LinuxServiceReasonSystem = "system"
	// this app is of no release, so there is no service that fits it
	LinuxServiceReasonBuild = "build"
	// the service is of the app's release and answers only the members of its group, since the computer has no polkit
	LinuxServiceReasonGroup = "group"
)

// The dialog's step (LinuxServiceSnapshot.Step).
const (
	LinuxServiceStepAbout       = "about"
	LinuxServiceStepDownloading = "downloading"
	// the package is checked, and the next press brings the system's password window
	LinuxServiceStepPassword   = "password"
	LinuxServiceStepInstalling = "installing"
	// a Flatpak: the person opens the package (PackagePath) in their software app, or runs Command
	LinuxServiceStepPackage = "package"
	// the person runs Command in a terminal
	LinuxServiceStepCommand = "command"
	LinuxServiceStepDone    = "done"
)

// What went wrong at the step that shows (LinuxServiceSnapshot.ErrorId).
const (
	LinuxServiceErrorNone     = ""
	LinuxServiceErrorDownload = "download"
	// the release has no such package, or none yet
	LinuxServiceErrorNotReleased = "not_released"
	// the package isn't the one that was signed
	LinuxServiceErrorCheck = "check"
	// the system has no password window to show
	LinuxServiceErrorNoWindow = "no_window"
	LinuxServiceErrorInstall  = "install"
	// it was installed or started, and doesn't answer
	LinuxServiceErrorNoAnswer = "no_answer"
)

// The banner and the dialog. Immutable.
type LinuxServiceSnapshot struct {
	Version int64 `json:"version"`
	// a LinuxServiceState* value
	State string `json:"state"`
	// a LinuxServiceAction* value, and why there is none, a LinuxServiceReason* value
	Action string `json:"action"`
	Reason string `json:"reason"`
	// whether Connect, and a page whose acts ask for the computer's password, show the banner
	ConnectBanner bool `json:"connect_banner"`
	UnlockBanner  bool `json:"unlock_banner"`
	// the dialog: whether it shows, for which LinuxServiceNeed*, and its step, a LinuxServiceStep* value
	Open bool   `json:"open"`
	Need string `json:"need"`
	Step string `json:"step"`
	// how much is downloaded, 0 to 100, and -1 where nobody said how large it is
	Percent int `json:"percent"`
	// a LinuxServiceError* value
	ErrorId     string `json:"error_id"`
	Command     string `json:"command"`
	PackagePath string `json:"package_path"`
	// this app can't install it, and the person finishes in their software app or a terminal
	ByHand bool `json:"by_hand"`
}

type LinuxServiceListener interface {
	LinuxServiceChanged()
}

type linuxServiceSettings struct {
	// how often it looks while something is missing, and while nothing is
	LookInterval      time.Duration
	ReadyLookInterval time.Duration
	// how long one look and one download may take
	LookTimeout     time.Duration
	DownloadTimeout time.Duration
	// how long the service may take to answer once it is installed
	AnswerTimeout time.Duration
}

func defaultLinuxServiceSettings() *linuxServiceSettings {
	return &linuxServiceSettings{
		LookInterval:      2 * time.Second,
		ReadyLookInterval: time.Minute,
		LookTimeout:       10 * time.Second,
		DownloadTimeout:   30 * time.Minute,
		AnswerTimeout:     30 * time.Second,
	}
}

// What the snapshot is made of. Immutable once set.
type linuxServiceState struct {
	// the app's session, "" before it said, and the service's version there
	session        string
	serviceVersion string
	// nil before the first look
	look *linuxServiceLook

	open    bool
	need    string
	step    string
	percent int
	errorId string
	command string
	// the step that runs as root is out
	asRoot bool
	// the checked package
	download *linuxServiceDownload
}

type LinuxServiceViewController struct {
	*sidecarView[linuxServiceState]
	system   linuxServiceSystem
	settings *linuxServiceSettings
	// the app's release
	version string

	looks     sidecarViewAsks
	downloads sidecarViewAsks
	installs  sidecarViewSends
	// the next look, and the end of the wait for the service's answer
	lookTimer   *time.Timer
	answerTimer *time.Timer
}

// Opens it for the app of appVersion, its release as the file names have it (2026.12.4-1112000000). One for the app's
// life: Start it at once, and Close it at the end.
func OpenLinuxServiceViewController(appVersion string) *LinuxServiceViewController {
	return newLinuxServiceViewController(context.Background(), newLinuxServiceComputer(), appVersion, defaultLinuxServiceSettings(), defaultSidecarViewSettings())
}

func newLinuxServiceViewController(
	ownerCtx context.Context,
	system linuxServiceSystem,
	appVersion string,
	settings *linuxServiceSettings,
	viewSettings *sidecarViewSettings,
) *LinuxServiceViewController {
	self := &LinuxServiceViewController{system: system, settings: settings, version: strings.TrimPrefix(appVersion, "v")}
	self.sidecarView = newSidecarView(ownerCtx, viewSettings, linuxServiceState{step: LinuxServiceStepAbout}, sidecarViewHooks[linuxServiceState]{
		start: self.lookAgain,
		stop: func() {
			for _, timer := range []*time.Timer{self.lookTimer, self.answerTimer} {
				if timer != nil {
					timer.Stop()
				}
			}
			if self.current().step == LinuxServiceStepDownloading {
				self.toAbout(LinuxServiceErrorNone)
			}
		},
	})
	return self
}

func (self *LinuxServiceViewController) AddListener(listener LinuxServiceListener) Sub {
	return self.listen(listener.LinuxServiceChanged)
}

func (self *LinuxServiceViewController) GetSnapshot() *LinuxServiceSnapshot {
	state, version, _ := self.since(0)
	standing, plan := state.standing(self.version), state.plan(self.version)
	action, reason := state.action(self.version, standing, plan)
	snapshot := &LinuxServiceSnapshot{
		Version: version, State: standing, Action: action, Reason: reason,
		ConnectBanner: state.missing(standing, LinuxServiceNeedConnect, plan), UnlockBanner: state.missing(standing, LinuxServiceNeedUnlock, plan),
		Open: state.open, Need: state.need, Step: state.step, Percent: state.percent, ErrorId: state.errorId, Command: state.command,
		ByHand: plan.command,
	}
	if state.download != nil {
		snapshot.PackagePath = state.download.path
	}
	return snapshot
}

// What the app's control session found, a LinuxServiceSession* value, and the service's version, "" where it said none.
func (self *LinuxServiceViewController) SetSession(session string, serviceVersion string) {
	self.do(func() {
		before := self.current()
		if before.session == session && before.serviceVersion == serviceVersion {
			return
		}
		self.change(func(state *linuxServiceState) {
			state.session, state.serviceVersion = session, serviceVersion
		})
		self.settle(before)
		self.lookAgain()
	})
}

// Whether an act that needs need can go on. False opens the dialog in its place. It answers at once, from what is known:
// before the first look it is true, and the act finds out.
func (self *LinuxServiceViewController) Require(need string) bool {
	state := self.current()
	if !state.missing(state.standing(self.version), need, state.plan(self.version)) {
		return true
	}
	self.Open(need)
	return false
}

// The banner's button on a page that needs need.
func (self *LinuxServiceViewController) Open(need string) {
	self.do(func() {
		self.change(func(state *linuxServiceState) {
			state.open, state.need = true, need
		})
		self.settle(self.current())
	})
}

// Closes the dialog and does nothing else: the banner stays while something is missing. A download ends, since its
// password window would come to a person who has turned away; an install that has begun goes on.
func (self *LinuxServiceViewController) Dismiss() {
	self.do(func() {
		self.change(func(state *linuxServiceState) { state.open = false })
		switch self.current().step {
		case LinuxServiceStepDownloading:
			self.downloads.drop()
			self.toAbout(LinuxServiceErrorNone)
		case LinuxServiceStepDone:
			self.toAbout(LinuxServiceErrorNone)
		}
	})
}

// The button of the dialog's step.
func (self *LinuxServiceViewController) Act() {
	self.do(func() {
		state := self.current()
		if !state.open {
			return
		}
		switch state.step {
		case LinuxServiceStepAbout:
			plan := state.plan(self.version)
			switch action, _ := state.action(self.version, state.standing(self.version), plan); action {
			case LinuxServiceActionInstall, LinuxServiceActionUpdate:
				self.downloadPackage(plan)
			case LinuxServiceActionStart:
				self.startService(plan)
			}
		case LinuxServiceStepPassword:
			self.install(state.plan(self.version), state.download)
		case LinuxServiceStepDone:
			self.Dismiss()
		}
	})
}

// Back to the first step, with what went wrong.
func (self *LinuxServiceViewController) toAbout(errorId string) {
	if download := self.current().download; download != nil {
		self.system.discard(download)
	}
	self.change(func(state *linuxServiceState) {
		state.step, state.errorId, state.percent, state.command = LinuxServiceStepAbout, errorId, 0, ""
		state.download = nil
	})
}

func (self *LinuxServiceViewController) lookAgain() {
	if self.lookTimer != nil {
		self.lookTimer.Stop()
	}
	sidecarViewAsk(self.sidecarView, &self.looks, func(ctx context.Context) (*linuxServiceLook, error) {
		ctx, cancel := context.WithTimeout(ctx, self.settings.LookTimeout)
		defer cancel()
		return self.system.look(ctx)
	}, func(look *linuxServiceLook, err error) {
		before := self.current()
		if err == nil {
			self.change(func(state *linuxServiceState) { state.look = look })
			self.settle(before)
		}
		interval := self.settings.LookInterval
		if now := self.current(); !now.open && now.standing(self.version) == LinuxServiceStateReady {
			interval = self.settings.ReadyLookInterval
		}
		self.lookTimer = time.AfterFunc(interval, func() { self.do(self.lookAgain) })
	})
}

// Follows what changed since before in the dialog: done once nothing is missing any more, and the first step again where
// the service now stands elsewhere, unless something runs.
func (self *LinuxServiceViewController) settle(before *linuxServiceState) {
	state := self.current()
	standing := state.standing(self.version)
	need := state.need
	if need == "" {
		need = LinuxServiceNeedConnect
	}
	if standing == LinuxServiceStateUnknown || state.asRoot {
		// an install may start the service more than once: what it came to is known at its end
		return
	}
	if !state.missing(standing, need, state.plan(self.version)) {
		if state.step == LinuxServiceStepDownloading {
			self.downloads.drop()
		}
		self.toAbout(LinuxServiceErrorNone)
		if state.open {
			self.change(func(state *linuxServiceState) { state.step = LinuxServiceStepDone })
		}
		return
	}
	switch state.step {
	case LinuxServiceStepDownloading, LinuxServiceStepPassword:
		return
	case LinuxServiceStepInstalling:
		if standing != LinuxServiceStateReopen {
			return
		}
	}
	if state.step != LinuxServiceStepAbout && before.standing(self.version) != standing {
		self.toAbout(LinuxServiceErrorNone)
	}
}

func (self *LinuxServiceViewController) downloadPackage(plan *linuxServicePlan) {
	self.change(func(state *linuxServiceState) {
		state.step, state.errorId, state.percent = LinuxServiceStepDownloading, LinuxServiceErrorNone, 0
	})
	generation := self.downloads.generation + 1
	sidecarViewAsk(self.sidecarView, &self.downloads, func(ctx context.Context) (*linuxServiceDownload, error) {
		ctx, cancel := context.WithTimeout(ctx, self.settings.DownloadTimeout)
		defer cancel()
		return self.system.download(ctx, plan, func(percent int) {
			self.do(func() {
				if self.downloads.generation == generation && self.current().step == LinuxServiceStepDownloading {
					self.change(func(state *linuxServiceState) { state.percent = percent })
				}
			})
		})
	}, func(download *linuxServiceDownload, err error) {
		if err != nil {
			self.toAbout(linuxServiceErrorIdOf(err, LinuxServiceErrorDownload))
			return
		}
		self.change(func(state *linuxServiceState) {
			state.download, state.step = download, LinuxServiceStepPassword
			if plan.command {
				state.step, state.command = LinuxServiceStepCommand, plan.commandFor(download)
				if plan.opens {
					state.step = LinuxServiceStepPackage
				}
			}
		})
	})
}

func (self *LinuxServiceViewController) install(plan *linuxServicePlan, download *linuxServiceDownload) {
	self.runAsRoot(LinuxServiceStepPassword, plan.commandFor(download), func(ctx context.Context) error {
		return self.system.install(ctx, plan, download)
	})
}

func (self *LinuxServiceViewController) startService(plan *linuxServicePlan) {
	if plan.command {
		self.change(func(state *linuxServiceState) {
			state.step, state.command, state.errorId = LinuxServiceStepCommand, linuxServiceStartCommand, LinuxServiceErrorNone
		})
		return
	}
	self.runAsRoot(LinuxServiceStepAbout, linuxServiceStartCommand, self.system.start)
}

// Runs what brings the system's password window, right after the press. from is the step to go back to when the person
// closes that window, and command what they can run themselves when it fails.
func (self *LinuxServiceViewController) runAsRoot(from string, command string, run func(ctx context.Context) error) {
	self.change(func(state *linuxServiceState) {
		state.step, state.errorId, state.asRoot = LinuxServiceStepInstalling, LinuxServiceErrorNone, true
	})
	sidecarViewSend(self.sidecarView, &self.installs, func(ctx context.Context) (bool, error) {
		return true, run(ctx)
	}, func(_ bool, err error) {
		self.change(func(state *linuxServiceState) { state.asRoot = false })
		self.settle(self.current())
		if self.current().step != LinuxServiceStepInstalling {
			// the service answers already
			return
		}
		switch {
		case err == nil:
			self.lookAgain()
			self.awaitAnswer()
		case errors.Is(err, errLinuxServiceClosed):
			self.change(func(state *linuxServiceState) { state.step = from })
		case errors.Is(err, errLinuxServiceCheck):
			self.toAbout(LinuxServiceErrorCheck)
		case errors.Is(err, errLinuxServiceNewer):
			// another update came first
			self.toAbout(LinuxServiceErrorNone)
			self.lookAgain()
		default:
			self.change(func(state *linuxServiceState) {
				state.step, state.command = LinuxServiceStepCommand, command
				state.errorId = linuxServiceErrorIdOf(err, LinuxServiceErrorInstall)
			})
		}
	})
}

// Gives the service its time to answer; settle ends the wait.
func (self *LinuxServiceViewController) awaitAnswer() {
	if self.answerTimer != nil {
		self.answerTimer.Stop()
	}
	self.answerTimer = time.AfterFunc(self.settings.AnswerTimeout, func() {
		self.do(func() {
			if self.current().step == LinuxServiceStepInstalling {
				self.toAbout(LinuxServiceErrorNoAnswer)
			}
		})
	})
}

// Where the service stands: the session first, then what the look found.
func (self *linuxServiceState) standing(appVersion string) string {
	if self.session == "" || self.look == nil {
		return LinuxServiceStateUnknown
	}
	serviceVersion := self.serviceVersion
	if serviceVersion == "" {
		serviceVersion = self.look.serviceVersion
	}
	older := func(otherwise string) string {
		app, service := linuxServiceReleaseCode(appVersion), linuxServiceReleaseCode(serviceVersion)
		switch {
		case app == 0 || service == 0 || app == service:
			return otherwise
		case service < app:
			return LinuxServiceStateOlder
		}
		return LinuxServiceStateNewer
	}
	switch self.session {
	case LinuxServiceSessionOk:
		if self.look.prompt {
			return LinuxServiceStateReady
		}
		return older(LinuxServiceStateNoPrompt)
	case LinuxServiceSessionStale:
		return LinuxServiceStateReopen
	case LinuxServiceSessionServiceOlder:
		return LinuxServiceStateOlder
	case LinuxServiceSessionAppOlder:
		return LinuxServiceStateNewer
	case LinuxServiceSessionDiffers:
		return older(LinuxServiceStateOlder)
	case LinuxServiceSessionRefused:
		return older(LinuxServiceStateRefused)
	case LinuxServiceSessionMissing:
		switch {
		case !self.look.installed && !self.look.prompt:
			return LinuxServiceStateMissing
		case self.look.flatpak && !self.look.folder:
			return LinuxServiceStateReopen
		}
		return older(LinuxServiceStateStopped)
	}
	return LinuxServiceStateUnknown
}

// Whether something that need needs is missing.
func (self *linuxServiceState) missing(standing string, need string, plan *linuxServicePlan) bool {
	if standing == LinuxServiceStateUnknown {
		return false
	}
	if need == LinuxServiceNeedUnlock {
		// an older one may not know the act, and stands where it can't be updated from here
		return !self.look.prompt || standing == LinuxServiceStateOlder && plan.reason == LinuxServiceReasonNone
	}
	return standing != LinuxServiceStateReady && standing != LinuxServiceStateNoPrompt
}

func (self *linuxServiceState) plan(appVersion string) *linuxServicePlan {
	if self.look == nil {
		return &linuxServicePlan{}
	}
	return linuxServicePlanOf(self.look, appVersion)
}

// What the first step does where the service stands at standing, or why it does nothing.
func (self *linuxServiceState) action(appVersion string, standing string, plan *linuxServicePlan) (action string, reason string) {
	switch standing {
	case LinuxServiceStateMissing, LinuxServiceStateNoPrompt:
		// the same release again brings a password window that was lost
		action = LinuxServiceActionInstall
	case LinuxServiceStateRefused:
		if code := linuxServiceReleaseCode(self.look.serviceVersion); code != 0 && code == linuxServiceReleaseCode(appVersion) {
			return LinuxServiceActionNone, LinuxServiceReasonGroup
		}
		action = LinuxServiceActionUpdate
	case LinuxServiceStateOlder:
		action = LinuxServiceActionUpdate
	case LinuxServiceStateStopped:
		return LinuxServiceActionStart, LinuxServiceReasonNone
	case LinuxServiceStateNewer:
		return LinuxServiceActionUpdateApp, LinuxServiceReasonNone
	case LinuxServiceStateReopen:
		return LinuxServiceActionReopen, LinuxServiceReasonNone
	default:
		return LinuxServiceActionNone, LinuxServiceReasonNone
	}
	if plan.reason != LinuxServiceReasonNone {
		return LinuxServiceActionNone, plan.reason
	}
	return action, LinuxServiceReasonNone
}

// The number that a release's version ends in, by which releases are ordered; 0 for a build of no release.
func linuxServiceReleaseCode(version string) int64 {
	_, digits, ok := strings.Cut(version, "-")
	code, err := strconv.ParseInt(digits, 10, 64)
	if !ok || err != nil || code < 0 {
		return 0
	}
	return code
}

func linuxServiceErrorIdOf(err error, otherwise string) string {
	switch {
	case errors.Is(err, errLinuxServiceCheck):
		return LinuxServiceErrorCheck
	case errors.Is(err, errLinuxServiceNotReleased):
		return LinuxServiceErrorNotReleased
	case errors.Is(err, errLinuxServiceNoWindow):
		return LinuxServiceErrorNoWindow
	}
	return otherwise
}

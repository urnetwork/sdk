//go:build !ios_extension && !js && !sidecar_http && !ios && !android

package sdk

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const testLinuxServiceVersion = "2026.12.4-1112000000"

// A computer that a test sets, and that counts each time the system's password window would come.
type testLinuxServiceSystem struct {
	lock sync.Mutex
	at   linuxServiceLook
	// what a download, an install and a start come to, and how long they take
	downloadErr  error
	downloadTime time.Duration
	rootErr      error
	rootTime     time.Duration

	downloads int
	discarded int
	// "install <kind>" and "start"
	windows []string
}

func (self *testLinuxServiceSystem) set(change func(system *testLinuxServiceSystem)) {
	self.lock.Lock()
	defer self.lock.Unlock()
	change(self)
}

func (self *testLinuxServiceSystem) look(ctx context.Context) (*linuxServiceLook, error) {
	self.lock.Lock()
	defer self.lock.Unlock()
	look := self.at
	return &look, nil
}

func (self *testLinuxServiceSystem) download(ctx context.Context, plan *linuxServicePlan, progress func(percent int)) (*linuxServiceDownload, error) {
	err, wait := func() (error, time.Duration) {
		self.lock.Lock()
		defer self.lock.Unlock()
		self.downloads += 1
		return self.downloadErr, self.downloadTime
	}()
	progress(40)
	if waitErr := sidecarViewWait(ctx, wait); waitErr != nil {
		return nil, waitErr
	}
	if err != nil {
		return nil, err
	}
	return &linuxServiceDownload{path: "/home/person/.cache/urnetwork-service/" + plan.file, sha256: "00"}, nil
}

func (self *testLinuxServiceSystem) discard(download *linuxServiceDownload) {
	self.set(func(system *testLinuxServiceSystem) { system.discarded += 1 })
}

func (self *testLinuxServiceSystem) asRoot(what string) error {
	self.lock.Lock()
	self.windows = append(self.windows, what)
	rootTime := self.rootTime
	self.lock.Unlock()
	time.Sleep(rootTime)
	self.lock.Lock()
	defer self.lock.Unlock()
	return self.rootErr
}

func (self *testLinuxServiceSystem) install(ctx context.Context, plan *linuxServicePlan, download *linuxServiceDownload) error {
	return self.asRoot("install " + plan.kind)
}

func (self *testLinuxServiceSystem) start(ctx context.Context) error {
	return self.asRoot("start")
}

func (self *testLinuxServiceSystem) asked() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	return strings.Join(self.windows, ", ")
}

func testLinuxServiceUbuntu() linuxServiceLook {
	return linuxServiceLook{
		systemd: true, arch: "amd64", system: "ubuntu", systems: []string{"ubuntu", "debian"}, programs: []string{"apt-get"},
	}
}

func testLinuxServiceOpen(ownerCtx context.Context, look linuxServiceLook) (*LinuxServiceViewController, *testLinuxServiceSystem) {
	system := &testLinuxServiceSystem{at: look}
	view := newLinuxServiceViewController(ownerCtx, system, testLinuxServiceVersion, defaultLinuxServiceSettings(), defaultSidecarViewSettings())
	view.Start()
	return view, system
}

// Long enough for what was asked to be done, and shorter than any wait of the controller's.
func testLinuxServiceSettle() {
	time.Sleep(5 * time.Second)
}

func testLinuxServiceIs(t *testing.T, view *LinuxServiceViewController, state string, action string, step string) *LinuxServiceSnapshot {
	t.Helper()
	snapshot := view.GetSnapshot()
	if snapshot.State != state || snapshot.Action != action || snapshot.Step != step {
		t.Fatalf("%+v, not %s %s %s", snapshot, state, action, step)
	}
	return snapshot
}

// An install starts the service more than once. The dialog says that it is done when the install is, and not in between.
func TestLinuxServiceIsDoneWhenTheInstallIs(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, system := testLinuxServiceOpen(ownerCtx, testLinuxServiceUbuntu())
		system.set(func(system *testLinuxServiceSystem) { system.rootTime = 22 * time.Second })
		view.SetSession(LinuxServiceSessionMissing, "")
		testLinuxServiceSettle()
		view.Require(LinuxServiceNeedConnect)
		view.Act()
		testLinuxServiceSettle()
		view.Act()
		testLinuxServiceSettle()
		system.set(func(system *testLinuxServiceSystem) { system.at.installed, system.at.prompt = true, true })
		for _, session := range []string{LinuxServiceSessionOk, LinuxServiceSessionMissing, LinuxServiceSessionOk} {
			view.SetSession(session, "")
			testLinuxServiceSettle()
			if step := view.GetSnapshot().Step; step != LinuxServiceStepInstalling {
				t.Fatalf("%s: %s", session, step)
			}
		}
		testLinuxServiceSettle()
		testLinuxServiceIs(t, view, LinuxServiceStateReady, LinuxServiceActionNone, LinuxServiceStepDone)
	})
}

func TestLinuxServiceIsInstalledFromTheDialog(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, system := testLinuxServiceOpen(ownerCtx, testLinuxServiceUbuntu())
		if !view.Require(LinuxServiceNeedConnect) {
			t.Fatal("an act was held before anything was known")
		}
		view.SetSession(LinuxServiceSessionMissing, "")
		testLinuxServiceSettle()
		snapshot := testLinuxServiceIs(t, view, LinuxServiceStateMissing, LinuxServiceActionInstall, LinuxServiceStepAbout)
		if !snapshot.ConnectBanner || !snapshot.UnlockBanner || snapshot.Open {
			t.Fatalf("%+v", snapshot)
		}

		system.set(func(system *testLinuxServiceSystem) { system.downloadTime = 10 * time.Second })
		if view.Require(LinuxServiceNeedConnect) {
			t.Fatal("Connect went on without the service")
		}
		view.Act()
		testLinuxServiceSettle()
		snapshot = testLinuxServiceIs(t, view, LinuxServiceStateMissing, LinuxServiceActionInstall, LinuxServiceStepDownloading)
		if !snapshot.Open || snapshot.Need != LinuxServiceNeedConnect || snapshot.Percent != 40 {
			t.Fatalf("%+v", snapshot)
		}
		time.Sleep(time.Minute)
		testLinuxServiceIs(t, view, LinuxServiceStateMissing, LinuxServiceActionInstall, LinuxServiceStepPassword)
		if asked := system.asked(); asked != "" {
			t.Fatal("a password was asked for without a press: " + asked)
		}

		view.Act()
		view.Act()
		testLinuxServiceSettle()
		testLinuxServiceIs(t, view, LinuxServiceStateMissing, LinuxServiceActionInstall, LinuxServiceStepInstalling)
		system.set(func(system *testLinuxServiceSystem) { system.at.installed, system.at.prompt = true, true })
		testLinuxServiceSettle()
		// it is there and has not answered yet
		testLinuxServiceIs(t, view, LinuxServiceStateStopped, LinuxServiceActionStart, LinuxServiceStepInstalling)
		view.SetSession(LinuxServiceSessionOk, testLinuxServiceVersion)
		testLinuxServiceSettle()
		snapshot = testLinuxServiceIs(t, view, LinuxServiceStateReady, LinuxServiceActionNone, LinuxServiceStepDone)
		if !snapshot.Open || snapshot.ConnectBanner || snapshot.UnlockBanner || snapshot.PackagePath != "" {
			t.Fatalf("%+v", snapshot)
		}
		if asked := system.asked(); asked != "install deb" || system.downloads != 1 || system.discarded != 1 {
			t.Fatal(asked, system.downloads, system.discarded)
		}
		view.Act()
		testLinuxServiceSettle()
		if snapshot := testLinuxServiceIs(t, view, LinuxServiceStateReady, LinuxServiceActionNone, LinuxServiceStepAbout); snapshot.Open {
			t.Fatalf("%+v", snapshot)
		}
		if !view.Require(LinuxServiceNeedConnect) || !view.Require(LinuxServiceNeedUnlock) {
			t.Fatal("an act is held with the service there")
		}
	})
}

// Whatever the app opens, says or is asked, the system's password window comes from Act alone.
func TestLinuxServiceAsksForNoPasswordByItself(t *testing.T) {
	sessions := []string{
		LinuxServiceSessionOk, LinuxServiceSessionMissing, LinuxServiceSessionRefused, LinuxServiceSessionStale, LinuxServiceSessionServiceOlder,
		LinuxServiceSessionAppOlder, LinuxServiceSessionDiffers, LinuxServiceSessionOther,
	}
	for _, session := range sessions {
		for _, installed := range []bool{false, true} {
			for _, prompt := range []bool{false, true} {
				sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
					look := testLinuxServiceUbuntu()
					look.installed, look.prompt = installed, prompt
					view, system := testLinuxServiceOpen(ownerCtx, look)
					view.SetSession(session, "")
					testLinuxServiceSettle()
					// the dialog isn't open: a press on nothing
					view.Act()
					for _, need := range []string{LinuxServiceNeedConnect, LinuxServiceNeedUnlock} {
						view.Require(need)
						view.Open(need)
						testLinuxServiceSettle()
						view.Dismiss()
						testLinuxServiceSettle()
					}
					view.Stop()
					view.Start()
					testLinuxServiceSettle()
					if asked := system.asked(); asked != "" || system.downloads != 0 {
						t.Errorf("%s %v %v: %q, %d downloads", session, installed, prompt, asked, system.downloads)
					}
				})
			}
		}
	}
}

func TestLinuxServiceDismissedDownloadAsksForNoPassword(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, system := testLinuxServiceOpen(ownerCtx, testLinuxServiceUbuntu())
		system.set(func(system *testLinuxServiceSystem) { system.downloadTime = 10 * time.Second })
		view.SetSession(LinuxServiceSessionMissing, "")
		testLinuxServiceSettle()
		view.Open(LinuxServiceNeedConnect)
		view.Act()
		testLinuxServiceSettle()
		view.Dismiss()
		time.Sleep(time.Minute)
		snapshot := testLinuxServiceIs(t, view, LinuxServiceStateMissing, LinuxServiceActionInstall, LinuxServiceStepAbout)
		if snapshot.Open || !snapshot.ConnectBanner || system.asked() != "" {
			t.Fatalf("%+v %s", snapshot, system.asked())
		}
	})
}

func TestLinuxServiceFailures(t *testing.T) {
	for _, test := range []struct {
		name        string
		downloadErr error
		rootErr     error
		step        string
		errorId     string
		command     string
	}{
		{name: "no network", downloadErr: errors.New("no route"), step: LinuxServiceStepAbout, errorId: LinuxServiceErrorDownload},
		{name: "no such release", downloadErr: errLinuxServiceNotReleased, step: LinuxServiceStepAbout, errorId: LinuxServiceErrorNotReleased},
		{name: "not signed", downloadErr: errLinuxServiceCheck, step: LinuxServiceStepAbout, errorId: LinuxServiceErrorCheck},
		// closing the window is no failure: the button is there again
		{name: "closed", rootErr: errLinuxServiceClosed, step: LinuxServiceStepPassword},
		{name: "no window", rootErr: errLinuxServiceNoWindow, step: LinuxServiceStepCommand, errorId: LinuxServiceErrorNoWindow, command: "sudo apt install"},
		{name: "changed", rootErr: errLinuxServiceCheck, step: LinuxServiceStepAbout, errorId: LinuxServiceErrorCheck},
		{name: "a newer one came first", rootErr: errLinuxServiceNewer, step: LinuxServiceStepAbout},
		{name: "the package failed", rootErr: errors.New("exit status 100"), step: LinuxServiceStepCommand, errorId: LinuxServiceErrorInstall, command: "sudo apt install"},
		{name: "no answer", step: LinuxServiceStepAbout, errorId: LinuxServiceErrorNoAnswer},
	} {
		sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
			view, system := testLinuxServiceOpen(ownerCtx, testLinuxServiceUbuntu())
			system.set(func(system *testLinuxServiceSystem) {
				system.downloadErr, system.rootErr = test.downloadErr, test.rootErr
			})
			view.SetSession(LinuxServiceSessionMissing, "")
			testLinuxServiceSettle()
			view.Open(LinuxServiceNeedConnect)
			view.Act()
			testLinuxServiceSettle()
			if test.downloadErr == nil {
				view.Act()
				time.Sleep(time.Minute)
			}
			snapshot := view.GetSnapshot()
			if !snapshot.Open || snapshot.Step != test.step || snapshot.ErrorId != test.errorId || !strings.HasPrefix(snapshot.Command, test.command) {
				t.Errorf("%s: %+v", test.name, snapshot)
			}
			if test.command == "" && snapshot.Command != "" {
				t.Errorf("%s: %+v", test.name, snapshot)
			}
			// one press is one window at most
			if windows := len(system.windows); (test.downloadErr == nil) != (windows == 1) {
				t.Errorf("%s: %s", test.name, system.asked())
			}
		})
	}
}

func TestLinuxServiceIsStarted(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		look := testLinuxServiceUbuntu()
		look.installed, look.prompt, look.serviceVersion = true, true, testLinuxServiceVersion
		view, system := testLinuxServiceOpen(ownerCtx, look)
		view.SetSession(LinuxServiceSessionMissing, "")
		testLinuxServiceSettle()
		snapshot := testLinuxServiceIs(t, view, LinuxServiceStateStopped, LinuxServiceActionStart, LinuxServiceStepAbout)
		// the password window doesn't need the service to run
		if !snapshot.ConnectBanner || snapshot.UnlockBanner || !view.Require(LinuxServiceNeedUnlock) {
			t.Fatalf("%+v", snapshot)
		}
		view.Open(LinuxServiceNeedConnect)
		view.Act()
		testLinuxServiceSettle()
		view.SetSession(LinuxServiceSessionOk, testLinuxServiceVersion)
		testLinuxServiceSettle()
		testLinuxServiceIs(t, view, LinuxServiceStateReady, LinuxServiceActionNone, LinuxServiceStepDone)
		if asked := system.asked(); asked != "start" {
			t.Fatal(asked)
		}
	})
}

func TestLinuxServiceInAFlatpak(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		view, system := testLinuxServiceOpen(ownerCtx, linuxServiceLook{flatpak: true, arch: "amd64", system: "fedora", systems: []string{"fedora"}})
		view.SetSession(LinuxServiceSessionMissing, "")
		testLinuxServiceSettle()
		view.Require(LinuxServiceNeedUnlock)
		view.Act()
		testLinuxServiceSettle()
		snapshot := testLinuxServiceIs(t, view, LinuxServiceStateMissing, LinuxServiceActionInstall, LinuxServiceStepPackage)
		file := "/home/person/.cache/urnetwork-service/urnetwork-daemon-" + testLinuxServiceVersion + ".x86_64.rpm"
		if snapshot.PackagePath != file || snapshot.Command != "sudo dnf install "+file {
			t.Fatalf("%+v", snapshot)
		}
		// the person installed it: a password window can come, and Connect wants the app opened again
		system.set(func(system *testLinuxServiceSystem) { system.at.prompt = true })
		testLinuxServiceSettle()
		snapshot = testLinuxServiceIs(t, view, LinuxServiceStateReopen, LinuxServiceActionReopen, LinuxServiceStepDone)
		if snapshot.UnlockBanner || !snapshot.ConnectBanner {
			t.Fatalf("%+v", snapshot)
		}
		view.Dismiss()
		testLinuxServiceSettle()
		if view.Require(LinuxServiceNeedConnect) {
			t.Fatal("Connect went on")
		}
		testLinuxServiceSettle()
		testLinuxServiceIs(t, view, LinuxServiceStateReopen, LinuxServiceActionReopen, LinuxServiceStepAbout)

		// opened again, with the service off: this app can only show the command
		system.set(func(system *testLinuxServiceSystem) { system.at.folder = true })
		testLinuxServiceSettle()
		testLinuxServiceIs(t, view, LinuxServiceStateStopped, LinuxServiceActionStart, LinuxServiceStepAbout)
		view.Act()
		testLinuxServiceSettle()
		snapshot = testLinuxServiceIs(t, view, LinuxServiceStateStopped, LinuxServiceActionStart, LinuxServiceStepCommand)
		if snapshot.Command != linuxServiceStartCommand || system.asked() != "" {
			t.Fatalf("%+v %s", snapshot, system.asked())
		}
	})
}

func TestLinuxServiceStanding(t *testing.T) {
	const older, newer = "2026.12.3-1111900000", "2026.12.5-1112100000"
	for _, test := range []struct {
		session string
		version string
		change  func(look *linuxServiceLook)
		state   string
		action  string
		reason  string
		connect bool
		unlock  bool
	}{
		{session: "", state: LinuxServiceStateUnknown},
		{session: LinuxServiceSessionOther, state: LinuxServiceStateUnknown},
		{session: LinuxServiceSessionOk, version: testLinuxServiceVersion, change: func(look *linuxServiceLook) { look.prompt = true }, state: LinuxServiceStateReady},
		// its password window is gone: the same release again brings it
		{session: LinuxServiceSessionOk, version: testLinuxServiceVersion, state: LinuxServiceStateNoPrompt, action: LinuxServiceActionInstall, unlock: true},
		// a service from before the password window, still of the same build
		{session: LinuxServiceSessionOk, version: older, state: LinuxServiceStateOlder, action: LinuxServiceActionUpdate, connect: true, unlock: true},
		{session: LinuxServiceSessionServiceOlder, state: LinuxServiceStateOlder, action: LinuxServiceActionUpdate, connect: true, unlock: true},
		{session: LinuxServiceSessionDiffers, version: older, state: LinuxServiceStateOlder, action: LinuxServiceActionUpdate, connect: true, unlock: true},
		// a build of nobody's release says no version that could be newer
		{session: LinuxServiceSessionDiffers, version: "0.0.0", state: LinuxServiceStateOlder, action: LinuxServiceActionUpdate, connect: true, unlock: true},
		// never an older service over a newer one
		{session: LinuxServiceSessionDiffers, version: newer, state: LinuxServiceStateNewer, action: LinuxServiceActionUpdateApp, connect: true, unlock: true},
		{session: LinuxServiceSessionAppOlder, state: LinuxServiceStateNewer, action: LinuxServiceActionUpdateApp, connect: true, unlock: true},
		{
			session: LinuxServiceSessionMissing, state: LinuxServiceStateNewer, action: LinuxServiceActionUpdateApp, connect: true,
			change: func(look *linuxServiceLook) { look.installed, look.prompt, look.serviceVersion = true, true, newer },
		},
		{
			session: LinuxServiceSessionMissing, state: LinuxServiceStateOlder, action: LinuxServiceActionUpdate, connect: true, unlock: true,
			change: func(look *linuxServiceLook) { look.installed, look.serviceVersion = true, older },
		},
		// its password window is there, and may not know an act of this release
		{
			session: LinuxServiceSessionServiceOlder, state: LinuxServiceStateOlder, action: LinuxServiceActionUpdate, connect: true, unlock: true,
			change: func(look *linuxServiceLook) { look.prompt = true },
		},
		// where no update can come from here, what it knows still works
		{
			session: LinuxServiceSessionServiceOlder, state: LinuxServiceStateOlder, reason: LinuxServiceReasonNoSystemd, connect: true,
			change: func(look *linuxServiceLook) { look.prompt, look.systemd = true, false },
		},
		{session: LinuxServiceSessionRefused, state: LinuxServiceStateRefused, action: LinuxServiceActionUpdate, connect: true, unlock: true},
		// of this release, it answers only its group: an update would change nothing
		{
			session: LinuxServiceSessionRefused, state: LinuxServiceStateRefused, reason: LinuxServiceReasonGroup, connect: true, unlock: true,
			change: func(look *linuxServiceLook) { look.installed, look.serviceVersion = true, testLinuxServiceVersion },
		},
		{
			session: LinuxServiceSessionStale, state: LinuxServiceStateReopen, action: LinuxServiceActionReopen, connect: true,
			change: func(look *linuxServiceLook) { look.prompt = true },
		},
	} {
		look := testLinuxServiceUbuntu()
		if test.change != nil {
			test.change(&look)
		}
		state := &linuxServiceState{session: test.session, serviceVersion: test.version, look: &look}
		standing := state.standing(testLinuxServiceVersion)
		action, reason := state.action(testLinuxServiceVersion, standing, state.plan(testLinuxServiceVersion))
		plan := state.plan(testLinuxServiceVersion)
		connect, unlock := state.missing(standing, LinuxServiceNeedConnect, plan), state.missing(standing, LinuxServiceNeedUnlock, plan)
		if standing != test.state || action != test.action || reason != test.reason || connect != test.connect || unlock != test.unlock {
			t.Errorf("%+v: %s %s %s %v %v", test, standing, action, reason, connect, unlock)
		}
	}
}

func TestLinuxServicePlan(t *testing.T) {
	programs := []string{"apt-get", "dnf", "zypper", "pacman"}
	for _, test := range []struct {
		name    string
		look    linuxServiceLook
		version string
		reason  string
		file    string
		command string
	}{
		{name: "Ubuntu", look: testLinuxServiceUbuntu(), file: "urnetwork-daemon_2026.12.4-1112000000_amd64.deb", command: "sudo apt install /d/p"},
		{name: "Fedora", look: linuxServiceLook{systemd: true, arch: "arm64", system: "fedora", systems: []string{"fedora"}, programs: []string{"dnf"}},
			file: "urnetwork-daemon-2026.12.4-1112000000.aarch64.rpm", command: "sudo dnf install /d/p"},
		{name: "openSUSE", look: linuxServiceLook{systemd: true, arch: "amd64", system: "opensuse-tumbleweed", systems: []string{"opensuse-tumbleweed", "opensuse", "suse"}, programs: []string{"zypper"}},
			file: "urnetwork-daemon-2026.12.4-1112000000.x86_64.rpm", command: "sudo zypper install --allow-unsigned-rpm /d/p; sudo systemctl enable --now urnetworkd"},
		{name: "Manjaro", look: linuxServiceLook{systemd: true, arch: "amd64", system: "manjaro", systems: []string{"manjaro", "arch"}, programs: []string{"pacman"}},
			file: "urnetwork-daemon-2026.12.4-1112000000-x86_64.pkg.tar.zst", command: "sudo pacman -U /d/p"},
		{name: "Gentoo", look: linuxServiceLook{systemd: true, arch: "amd64", system: "gentoo", systems: []string{"gentoo"}},
			file: "urnetwork-daemon-2026.12.4-1112000000-amd64.install.tar.gz", command: "tar -xzf /d/p -C /d && sudo /d/urnetwork-daemon/install.sh"},
		{name: "Silverblue", look: linuxServiceLook{systemd: true, fixedUsr: true, arch: "amd64", system: "fedora", systems: []string{"fedora"}, programs: programs},
			file: "urnetwork-daemon-2026.12.4-1112000000-amd64.install.tar.gz"},
		{name: "Ubuntu, installed from the archive", look: linuxServiceLook{systemd: true, fromArchive: true, arch: "amd64", system: "ubuntu", systems: []string{"ubuntu", "debian"}, programs: programs},
			file: "urnetwork-daemon-2026.12.4-1112000000-amd64.install.tar.gz"},
		{name: "Debian without systemd", look: linuxServiceLook{arch: "amd64", system: "debian", systems: []string{"debian"}, programs: programs}, reason: LinuxServiceReasonNoSystemd},
		{name: "Alpine, from a Flatpak", look: linuxServiceLook{flatpak: true, arch: "amd64", system: "alpine", systems: []string{"alpine"}}, reason: LinuxServiceReasonNoSystemd},
		{name: "NixOS", look: linuxServiceLook{systemd: true, arch: "amd64", system: "nixos", systems: []string{"nixos"}}, reason: LinuxServiceReasonSystem},
		{name: "another processor", look: linuxServiceLook{systemd: true, arch: "riscv64", system: "debian", systems: []string{"debian"}, programs: programs}, reason: LinuxServiceReasonSystem},
		{name: "a build of no release", look: testLinuxServiceUbuntu(), version: "0.0.0", reason: LinuxServiceReasonBuild},
	} {
		version := test.version
		if version == "" {
			version = testLinuxServiceVersion
		}
		plan := linuxServicePlanOf(&test.look, version)
		if plan.reason != test.reason || plan.file != test.file {
			t.Errorf("%s: %+v", test.name, plan)
		}
		if command := plan.commandFor(&linuxServiceDownload{path: "/d/p"}); test.command != "" && command != test.command {
			t.Errorf("%s: %s", test.name, command)
		}
		if test.reason == "" {
			continue
		}
		// no button that must fail
		if action, reason := (&linuxServiceState{look: &test.look}).action(version, LinuxServiceStateMissing, plan); action != LinuxServiceActionNone || reason != test.reason {
			t.Errorf("%s: %s %s", test.name, action, reason)
		}
	}
	if quoted := linuxServiceQuoted("/home/a person's/x.deb"); quoted != `'/home/a person'\''s/x.deb'` {
		t.Error(quoted)
	}
	if !slices.Equal([]int64{linuxServiceReleaseCode("2026.12.4-1112000000"), linuxServiceReleaseCode("0.0.0"), linuxServiceReleaseCode("1-x"), linuxServiceReleaseCode("")}, []int64{1112000000, 0, 0, 0}) {
		t.Error("release codes")
	}
}

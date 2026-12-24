//go:build linux && !android && !js && !ios_extension && !sdk_mobile_bind && !sidecar_http

// The opener against real daemons, end to end: this package's own SidecarDaemon, with a desktop's host and dial, starts,
// pairs, loses and restarts `ur daemon` processes. The ur is sidecar/cli's test image, which its environment makes ur of
// a release, or the api both use (sidecar's cli/ur_process_test.go); it and every socket, key and store are on a home of
// this test's. It needs that image, and is skipped without it:
//
//	go test -c -o <image> ../sidecar/cli
//	URNETWORK_TEST_UR_IMAGE=<image> go test -run TestSidecarDaemonEndToEnd .
//
// TestSidecarDaemonOfAnInstalledPackage is for a container with a daemon package of the app's in it: the real ur, found
// where the opener looks by itself.

package sdk

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

const testingUrImageVariable = "URNETWORK_TEST_UR_IMAGE"

const testingUrErrorsName = "ur-errors"

// The desktop's own host, but for its release, which a test's process has none of.
type testingSidecarDaemonRealHost struct {
	sidecarDaemonDesktop
	appVersion string
	// notes what ur is run for, nil for no notes
	note func(format string, args ...any)
}

func (self *testingSidecarDaemonRealHost) version() string { return self.appVersion }

func (self *testingSidecarDaemonRealHost) runUr(ctx context.Context, path string, args []string) (*sidecarDaemonUrAnswer, error) {
	if self.note == nil {
		return self.sidecarDaemonDesktop.runUr(ctx, path, args)
	}
	command := strings.Join(args, " ")
	self.note("run %s", command)
	answer, err := self.sidecarDaemonDesktop.runUr(ctx, path, args)
	self.note("ran %s: %+v, %v", command, answer, err)
	return answer, err
}

// The two tokens are two members' of one team.
type testingUrApi struct {
	Url              string     `json:"url"`
	NetworkId        connect.Id `json:"network_id"`
	ClientId         connect.Id `json:"client_id"`
	ByClientJwt      string     `json:"by_client_jwt"`
	OtherByClientJwt string     `json:"other_by_client_jwt"`
}

// One person's computer: a home, a runtime folder, and this app's ur.
type testingUrComputer struct {
	t     *testing.T
	root  string
	image string
	api   *testingUrApi

	began time.Time
	// what happened here and when, printed where the test fails: one failure is to explain itself
	stateLock sync.Mutex
	notes     []string
}

func newTestingUrComputer(t *testing.T) *testingUrComputer {
	t.Helper()
	source := os.Getenv(testingUrImageVariable)
	if source == "" {
		t.Skip("needs sidecar/cli's test image in " + testingUrImageVariable)
	}
	// short, for the socket's path
	root, err := os.MkdirTemp("", "ur")
	if err != nil {
		t.Fatal(err)
	}
	self := &testingUrComputer{t: t, root: root, began: time.Now()}
	t.Cleanup(func() {
		if t.Failed() {
			self.logUr()
		}
		self.kill(syscall.SIGKILL)
		os.RemoveAll(root)
	})
	for _, name := range []string{"home", "run", "urnetwork"} {
		if err := os.Mkdir(filepath.Join(root, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, value := range map[string]string{
		"HOME": filepath.Join(root, "home"), "XDG_RUNTIME_DIR": filepath.Join(root, "run"),
		// a ur here must find no key ring of the person's who runs the test, and no state
		"DBUS_SESSION_BUS_ADDRESS": "", "XDG_STATE_HOME": "", "XDG_CONFIG_HOME": "", "XDG_DATA_HOME": "", "XDG_CACHE_HOME": "",
	} {
		t.Setenv(name, value)
		if value == "" {
			os.Unsetenv(name)
		}
	}
	// its own copy, so a process of this computer's is known by its path
	self.image = filepath.Join(root, "urnetwork", "image")
	if output, err := exec.Command("cp", source, self.image).CombinedOutput(); err != nil {
		t.Fatalf("copy the image: %v %s", err, output)
	}
	self.serveApi()
	return self
}

// What each ur here said on stderr, and the end of its daemons' logs, which an app never sees.
func (self *testingUrComputer) logUr() {
	paths := []string{filepath.Join(self.root, testingUrErrorsName)}
	filepath.WalkDir(filepath.Join(self.root, "home"), func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.Type().IsRegular() && strings.Contains(path, "/support-log/") {
			paths = append(paths, path)
		}
		return nil
	})
	for _, path := range paths {
		if said, err := os.ReadFile(path); err == nil && len(said) != 0 {
			self.t.Logf("%s:\n%s", filepath.Base(path), said[max(0, len(said)-8192):])
		}
	}
	self.note("the test failed")
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.t.Logf("what happened:\n%s", strings.Join(self.notes, "\n"))
}

// Adds a line with the time and who has the instance's lock.
func (self *testingUrComputer) note(format string, args ...any) {
	line := fmt.Sprintf("%8.3fs %s; %s", time.Since(self.began).Seconds(), fmt.Sprintf(format, args...), self.lockHolders())
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.notes = append(self.notes, line)
}

// The process that took the instance's lock, by the system's own table, and each that has its file open: a child that
// inherited it would keep the lock of a killed daemon.
func (self *testingUrComputer) lockHolders() string {
	path := filepath.Join(self.root, "home", ".local", "state", "ur", "default", "lock")
	info, err := os.Stat(path)
	if err != nil {
		return "no lock file"
	}
	table, _ := os.ReadFile("/proc/locks")
	inode := fmt.Sprintf(":%d", info.Sys().(*syscall.Stat_t).Ino)
	held := []string{}
	for _, line := range strings.Split(string(table), "\n") {
		if fields := strings.Fields(line); 6 <= len(fields) && fields[1] == "FLOCK" && strings.HasSuffix(fields[5], inode) {
			held = append(held, fields[3]+" "+fields[4]+" "+testingProcess(fields[4]))
		}
	}
	open := []string{}
	files, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, file := range files {
		if target, err := os.Readlink(file); err == nil && target == path {
			pid := strings.Split(file, "/")[2]
			open = append(open, pid+" "+testingProcess(pid))
		}
	}
	return fmt.Sprintf("lock held by %q, open in %q", held, open)
}

// What a process is: its state, its parent and its args, or that it is gone.
func testingProcess(pid string) string {
	stat, err := os.ReadFile(filepath.Join("/proc", pid, "stat"))
	if err != nil {
		return "gone"
	}
	arguments, _ := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
	// past the name, which is in brackets and can hold spaces
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	return fmt.Sprintf("state %s parent %s: %s", fields[0], fields[1], strings.ReplaceAll(string(arguments), "\x00", " "))
}

// Notes each state an app is shown.
type testingUrNotes struct {
	computer *testingUrComputer
	hold     *SidecarDaemon
}

func (self *testingUrNotes) OnSidecarDaemonChanged() {
	self.computer.note("shown %+v", *self.hold.GetSnapshot())
}

func (self *testingUrComputer) serveApi() {
	self.t.Helper()
	command := exec.Command(self.image)
	command.Env = []string{"UR_TEST_PROCESS_API=serve", "HOME=" + filepath.Join(self.root, "home"), "PATH=/usr/bin:/bin"}
	command.Stderr = os.Stderr
	input, err := command.StdinPipe()
	if err != nil {
		self.t.Fatal(err)
	}
	output, err := command.StdoutPipe()
	if err != nil {
		self.t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		self.t.Fatal(err)
	}
	self.t.Cleanup(func() {
		input.Close()
		command.Wait()
	})
	line, err := bufio.NewReader(output).ReadBytes('\n')
	if err != nil {
		self.t.Fatalf("the api did not start: %v", err)
	}
	self.api = &testingUrApi{}
	if err := json.Unmarshal(line, self.api); err != nil {
		self.t.Fatal(err)
	}
}

// Puts ur of version at name, as this app's package does, and answers its path. The program is a file of name's own, since
// a ur goes by its path, and a line of shell tells it its release.
func (self *testingUrComputer) installUr(name string, version string) string {
	self.t.Helper()
	path, program := filepath.Join(self.root, name), filepath.Join(filepath.Dir(self.image), "program-"+name)
	if err := os.Link(self.image, program); err != nil && !os.IsExist(err) {
		self.t.Fatal(err)
	}
	text := fmt.Sprintf("#!/bin/sh\nUR_TEST_PROCESS_VERSION='%s' UR_TEST_PROCESS_API='%s' UR_TEST_PROCESS_ERRORS='%s' exec '%s' \"$@\"\n",
		version, self.api.Url, filepath.Join(self.root, testingUrErrorsName), program)
	// put there whole, as a package's is: an app that looks meanwhile would start one still being written, fail, and be one
	// start short of what a test counts on
	written := path + ".new"
	if err := os.WriteFile(written, []byte(text), 0o700); err != nil {
		self.t.Fatal(err)
	}
	if err := os.Rename(written, path); err != nil {
		self.t.Fatal(err)
	}
	return path
}

// The daemons of this computer's that run, the api's process left out.
func (self *testingUrComputer) daemonPids() []int {
	entries, _ := os.ReadDir("/proc")
	pids := []int{}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		executable, err := os.Readlink(filepath.Join("/proc", entry.Name(), "exe"))
		if err != nil || filepath.Dir(executable) != filepath.Dir(self.image) {
			continue
		}
		if arguments, err := os.ReadFile(filepath.Join("/proc", entry.Name(), "cmdline")); err == nil && strings.Contains(string(arguments), "\x00daemon\x00") {
			pids = append(pids, pid)
		}
	}
	return pids
}

func (self *testingUrComputer) kill(signal syscall.Signal) {
	for _, pid := range self.daemonPids() {
		children, _ := os.ReadFile(fmt.Sprintf("/proc/%d/task/%d/children", pid, pid))
		self.note("%v for %d, whose children are %q", signal, pid, children)
		syscall.Kill(pid, signal)
	}
}

// One request to the api on this host.
func testingUrHttp(ctx context.Context, method string, requestUrl string, body []byte, byJwt string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, requestUrl, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+byJwt)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	reply, err := io.ReadAll(response.Body)
	if err == nil && response.StatusCode != http.StatusOK {
		err = fmt.Errorf("%s: %s", response.Status, reply)
	}
	return reply, err
}

// This app at version, signed in as the api's device, holding whatever daemon this computer has.
func (self *testingUrComputer) open(version string, settings *SidecarDaemonSettings) *testingSidecarDaemon {
	self.t.Helper()
	test := self.newApp(version, settings, self.api.ByClientJwt)
	test.hold.start()
	return test
}

// Asks the daemon that runs to pair with the other member's device, past every check of the app's.
func (self *testingUrComputer) pairAsOther() error {
	self.t.Helper()
	app := self.newApp(testingUrOldVersion, &SidecarDaemonSettings{NoStart: true}, self.api.OtherByClientJwt)
	defer app.hold.Close()
	identity, reason := app.hold.identity()
	if reason != "" {
		self.t.Fatalf("the other member's sign-in: %s", reason)
	}
	owner, backend, err := app.hold.open(identity)
	if err != nil {
		self.t.Fatal(err)
	}
	defer owner.Close()
	ctx, cancel := context.WithTimeout(self.t.Context(), testSidecarTimeout)
	defer cancel()
	_, err = owner.pairWithDeviceJwt(ctx, backend, app.api, self.api.OtherByClientJwt)
	return err
}

func (self *testingUrComputer) newApp(version string, settings *SidecarDaemonSettings, byJwt string) *testingSidecarDaemon {
	self.t.Helper()
	api := newApi(self.t.Context(), nil, self.api.Url)
	self.t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testSidecarTimeout)
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			self.t.Errorf("close the api: %v", err)
		}
	})
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		return testingUrHttp(ctx, http.MethodPost, requestUrl, body, byJwt)
	})
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		return testingUrHttp(ctx, http.MethodGet, requestUrl, nil, byJwt)
	})
	api.SetByJwt(byJwt)
	tuning := defaultSidecarDaemonTuning()
	tuning.LookMinInterval, tuning.LookMaxInterval = 20*time.Millisecond, 100*time.Millisecond
	host := &testingSidecarDaemonRealHost{appVersion: version, note: self.note}
	socketPath := filepath.Join(self.root, "run", "ur", "default.sock")
	hold := newSidecarDaemon(api, nil, nil, settings, tuning, host, sidecarDaemonSocketDial(socketPath, version))
	test := &testingSidecarDaemon{t: self.t, api: api, hold: hold, changes: make(testingSidecarDaemonListener, 1)}
	hold.AddListener(test.changes)
	hold.AddListener(&testingUrNotes{computer: self, hold: hold})
	return test
}

const (
	testingUrOldVersion = "2026.12.20+1"
	testingUrNewVersion = "2026.12.21+1"

	// How often the end-to-end test kills the daemon under the app: with its first start, as many starts as an app makes
	// in a row (StartMaxCount).
	testingUrCrashCount = 2

	// The moments of a daemon's start at which one is killed.
	testingUrStartKillCount = 40
	testingUrStartKillStep  = 25 * time.Millisecond
)

// Whether the attached Sidecar's daemon answers it now.
func (self *testingSidecarDaemon) sessionStands() bool {
	self.hold.stateLock.Lock()
	defer self.hold.stateLock.Unlock()
	return self.hold.attached != nil && self.hold.attached.backend.eventsCarry()
}

// The states and reasons an app was shown, in order.
type testingSidecarDaemonReasons struct {
	hold *SidecarDaemon

	stateLock sync.Mutex
	shown     []string
}

func (self *testingSidecarDaemonReasons) OnSidecarDaemonChanged() {
	snapshot := self.hold.GetSnapshot()
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.shown = append(self.shown, snapshot.State+" "+snapshot.Reason)
}

func (self *testingSidecarDaemonReasons) list() []string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return slices.Clone(self.shown)
}

func TestSidecarDaemonEndToEnd(t *testing.T) {
	computer := newTestingUrComputer(t)
	path := filepath.Join(computer.root, "ur")

	// before anything is installed; installing it is seen without a press
	app := computer.open(testingUrOldVersion, &SidecarDaemonSettings{UrPath: path})
	app.untilReason(SidecarDaemonReasonNotInstalled, SidecarDaemonActionInstall)
	computer.installUr("ur", testingUrOldVersion)

	// the daemon is started, holds nothing yet, and is set up with one press
	app.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	if pids := computer.daemonPids(); len(pids) != 1 {
		t.Fatalf("%d daemons run", len(pids))
	}
	app.hold.Pair()
	snapshot := app.untilState(SidecarDaemonStateReady)
	if snapshot.ActionError != "" || snapshot.DaemonVersion != testingUrOldVersion {
		t.Fatalf("paired: %+v", snapshot)
	}
	owner := app.hold.GetSidecar()
	if owner == nil {
		t.Fatal("ready without a sidecar")
	}
	// ready says that the network is this sign-in's. The daemon names no parent: a pairing's token vouches for none.
	var enrollment sidecar.SidecarEnrollment
	if err := json.Unmarshal([]byte(owner.GetEnrollment()), &enrollment); err != nil {
		t.Fatal(err)
	}
	if !enrollment.Enrolled || enrollment.Generation != 1 || enrollment.ParentClientId != "" {
		t.Fatalf("the daemon's enrollment: %+v", enrollment)
	}
	if person, ok := sidecarPersonOf(computer.api.ByClientJwt); !ok || enrollment.MemberId != person.memberId.String() {
		t.Fatalf("the daemon's enrollment names another member: %+v", enrollment)
	}
	sidecarId := owner.GetSidecarId().String()

	// another member of the team signs in on this computer: the first one's sidecar is not theirs, and not to pair either
	app.api.SetByJwt(computer.api.OtherByClientJwt)
	if app.hold.GetSidecar() != nil {
		t.Fatal("the next person got the first one's Sidecar")
	}
	app.untilReason(SidecarDaemonReasonOtherSignIn, "")
	app.hold.Pair()
	if snapshot := app.hold.GetSnapshot(); snapshot.Busy != "" {
		t.Fatalf("a pairing over another person's sidecar runs: %+v", snapshot)
	}
	// and the daemon itself refuses it to an app that asks
	if err := computer.pairAsOther(); !errors.Is(err, errSidecarRemotePairOtherMember) {
		t.Fatalf("the daemon's answer to another member's pairing: %v", err)
	}
	app.api.SetByJwt(computer.api.ByClientJwt)
	snapshot = app.untilState(SidecarDaemonStateReady)
	owner = app.hold.GetSidecar()
	if owner == nil || owner.GetSidecarId().String() != sidecarId {
		t.Fatal("the first person's sidecar is another one")
	}

	// a crash: the same Sidecar, and a new daemon over the same store, which never says locked or not paired while it
	// starts. More than once, since the daemon's start and the app's look cross as they happen to
	for crash := range testingUrCrashCount {
		seen := &testingSidecarDaemonReasons{hold: app.hold}
		sub := app.hold.AddListener(seen)
		crashed := computer.daemonPids()
		computer.kill(syscall.SIGKILL)
		// a state shown before the app noticed says nothing: only a loss has it start another, and then that one answers
		app.eventually("a new daemon that answers", func() bool {
			pids := computer.daemonPids()
			return len(pids) == 1 && !slices.Contains(crashed, pids[0]) && app.sessionStands()
		})
		back := app.untilState(SidecarDaemonStateReady)
		sub.Close()
		if back.Generation != snapshot.Generation || app.hold.GetSidecar() != owner {
			t.Fatalf("after crash %d: %+v, was %+v, by way of %v", crash+1, back, snapshot, seen.list())
		}
		if pids := computer.daemonPids(); len(pids) != 1 || len(crashed) != 1 || pids[0] == crashed[0] {
			t.Fatalf("daemons after a crash: %v, was %v", pids, crashed)
		}
	}
	app.close()

	// closing the app leaves the daemon; the app's next release finds the old one, and a press restarts it
	computer.installUr("ur", testingUrNewVersion)
	updated := computer.open(testingUrNewVersion, &SidecarDaemonSettings{UrPath: path})
	skewed := updated.untilReason(SidecarDaemonReasonOtherVersion, SidecarDaemonActionRestart)
	if skewed.DaemonVersion != testingUrOldVersion || updated.hold.GetSidecar() != nil {
		t.Fatalf("another release's daemon: %+v", skewed)
	}
	updated.hold.Restart()
	// what the old release paired is there still
	if snapshot := updated.untilState(SidecarDaemonStateReady); snapshot.DaemonVersion != testingUrNewVersion || snapshot.ActionError != "" {
		t.Fatalf("restarted: %+v", snapshot)
	}
	if restarted := updated.hold.GetSidecar(); restarted == nil || restarted.GetSidecarId().String() != sidecarId {
		t.Fatal("the new release's daemon is another sidecar")
	}
	// the old one gave the instance's lock back before the new one opened the state, and is gone a moment later
	updated.eventually("the old release's daemon ends", func() bool { return len(computer.daemonPids()) == 1 })
	updated.close()

	// the older app never takes the newer daemon down, and starts none over the newer state
	computer.installUr("older", testingUrOldVersion)
	older := computer.open(testingUrOldVersion, &SidecarDaemonSettings{UrPath: filepath.Join(computer.root, "older")})
	defer older.close()
	older.untilReason(SidecarDaemonReasonOtherVersion, SidecarDaemonActionUpdateApp)
	computer.kill(syscall.SIGTERM)
	older.eventually("the newer daemon ends", func() bool { return len(computer.daemonPids()) == 0 })
	before := older.hold.GetSnapshot().Version
	older.hold.Retry()
	// its own ur was asked to start one, and has answered
	snapshot = older.until("the retry's answer", func(snapshot *SidecarDaemonSnapshot) bool {
		return before < snapshot.Version && snapshot.Busy == "" && snapshot.Reason != "" && snapshot.Reason != SidecarDaemonReasonNoDaemon
	})
	if snapshot.Reason != SidecarDaemonReasonOtherVersion || len(computer.daemonPids()) != 0 {
		t.Fatalf("an older app over a newer release's state: %+v, %v", snapshot, computer.daemonPids())
	}
}

// An older package put back at the newer one's path: a ur goes by its path, so this is the person's own word, and a restart
// brings the older release up over what the newer one has written.
func TestSidecarDaemonEndToEndOlderPutBack(t *testing.T) {
	computer := newTestingUrComputer(t)
	settings := &SidecarDaemonSettings{UrPath: computer.installUr("ur", testingUrNewVersion)}
	newer := computer.open(testingUrNewVersion, settings)
	newer.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	newer.hold.Pair()
	newer.untilState(SidecarDaemonStateReady)
	written := newer.hold.GetSidecar()
	sidecarId, enrollment := written.GetSidecarId().String(), written.GetEnrollment()
	newer.close()

	computer.installUr("ur", testingUrOldVersion)
	older := computer.open(testingUrOldVersion, settings)
	defer older.close()
	older.untilReason(SidecarDaemonReasonOtherVersion, SidecarDaemonActionRestart)
	older.hold.Restart()
	if snapshot := older.untilState(SidecarDaemonStateReady); snapshot.DaemonVersion != testingUrOldVersion || snapshot.ActionError != "" {
		t.Fatalf("restarted: %+v", snapshot)
	}
	read := older.hold.GetSidecar()
	if read == nil || read.GetSidecarId().String() != sidecarId || read.GetEnrollment() != enrollment {
		t.Fatalf("the older release reads another sidecar than %s, %s", sidecarId, enrollment)
	}
	// the newer one gave the instance's lock back before the older one opened the state, and is gone a moment later
	older.eventually("the newer release's daemon ends", func() bool { return len(computer.daemonPids()) == 1 })
}

// Daemons killed at every moment of their start leave a state that the next one takes up: the same sidecar, ready.
func TestSidecarDaemonEndToEndKilledWhileItStarts(t *testing.T) {
	computer := newTestingUrComputer(t)
	path := computer.installUr("ur", testingUrOldVersion)
	settings := &SidecarDaemonSettings{UrPath: path}
	app := computer.open(testingUrOldVersion, settings)
	app.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	app.hold.Pair()
	app.untilState(SidecarDaemonStateReady)
	sidecarId := app.hold.GetSidecar().GetSidecarId().String()
	app.close()
	computer.kill(syscall.SIGKILL)

	for kill := range testingUrStartKillCount {
		command := exec.Command(path, "daemon")
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Duration(kill) * testingUrStartKillStep)
		command.Process.Kill()
		command.Wait()
		computer.note("killed %d into its start", kill)
	}
	after := computer.open(testingUrOldVersion, settings)
	defer after.close()
	after.untilState(SidecarDaemonStateReady)
	if read := after.hold.GetSidecar(); read == nil || read.GetSidecarId().String() != sidecarId {
		t.Fatalf("the sidecar after the kills is not %s", sidecarId)
	}
}

// With a daemon of another release, and with a ur of another release and no daemon, an app at its own pace shows one state
// for two minutes. Two tests, each for a process of its own: a computer is its process's environment.
func TestSidecarDaemonStaysOverAnotherReleasesDaemon(t *testing.T) {
	computer := newTestingUrComputer(t)
	first := computer.open(testingUrOldVersion, &SidecarDaemonSettings{UrPath: computer.installUr("ur", testingUrOldVersion)})
	first.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	first.close()
	computer.staysForTwoMinutes()
	if pids := computer.daemonPids(); len(pids) != 1 {
		t.Fatalf("daemons beside another release's: %v", pids)
	}
}

func TestSidecarDaemonStaysOverAnotherReleasesUr(t *testing.T) {
	computer := newTestingUrComputer(t)
	computer.installUr("ur", testingUrOldVersion)
	computer.staysForTwoMinutes()
	if pids := computer.daemonPids(); len(pids) != 0 {
		t.Fatalf("a ur of another release started %v", pids)
	}
}

// The app of the next release, looking as often as a released one, over this computer's ur of the last.
func (self *testingUrComputer) staysForTwoMinutes() {
	self.t.Helper()
	app := self.newApp(testingUrNewVersion, &SidecarDaemonSettings{UrPath: filepath.Join(self.root, "ur")}, self.api.ByClientJwt)
	defer app.close()
	app.hold.tuning = defaultSidecarDaemonTuning()
	app.hold.start()
	shown := app.untilReason(SidecarDaemonReasonOtherVersion, SidecarDaemonActionUpdateUr)
	seen := &testingSidecarDaemonReasons{hold: app.hold}
	defer app.hold.AddListener(seen).Close()
	select {
	case <-time.After(2 * time.Minute):
	case <-self.t.Context().Done():
	}
	if now := app.hold.GetSnapshot(); now.Version != shown.Version || len(seen.list()) != 0 {
		self.t.Fatalf("%+v became %+v by way of %v", shown, now, seen.list())
	}
	self.t.Logf("two minutes: %+v", shown)
}

// ur lock is the person's: the app says locked, opens nothing by itself, and a press opens the same sidecar again.
func TestSidecarDaemonEndToEndUnlock(t *testing.T) {
	computer := newTestingUrComputer(t)
	path := computer.installUr("ur", testingUrOldVersion)
	app := computer.open(testingUrOldVersion, &SidecarDaemonSettings{UrPath: path})
	defer app.close()
	app.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	app.hold.Pair()
	app.untilState(SidecarDaemonStateReady)
	sidecarId := app.hold.GetSidecar().GetSidecarId().String()

	if output, err := exec.Command(path, "lock").CombinedOutput(); err != nil {
		t.Fatalf("ur lock: %v: %s", err, output)
	}
	app.hold.Retry()
	app.untilReason(SidecarDaemonReasonLocked, SidecarDaemonActionUnlock)
	app.hold.Retry()
	if snapshot := app.untilReason(SidecarDaemonReasonLocked, SidecarDaemonActionUnlock); snapshot.PassNeeded {
		t.Fatalf("a pass nobody set: %+v", snapshot)
	}
	app.hold.Unlock("")
	app.untilState(SidecarDaemonStateReady)
	if owner := app.hold.GetSidecar(); owner == nil || owner.GetSidecarId().String() != sidecarId {
		t.Fatalf("the sidecar after an unlock is not %s", sidecarId)
	}
}

// Look only starts nothing, and finds the daemon a person started.
func TestSidecarDaemonEndToEndNoStart(t *testing.T) {
	computer := newTestingUrComputer(t)
	path := computer.installUr("ur", testingUrOldVersion)
	app := computer.open(testingUrOldVersion, &SidecarDaemonSettings{UrPath: path, NoStart: true})
	defer app.close()
	app.untilReason(SidecarDaemonReasonNoDaemon, SidecarDaemonActionRetry)
	if pids := computer.daemonPids(); len(pids) != 0 {
		t.Fatalf("look only started %v", pids)
	}
	command := exec.Command(path, "daemon")
	command.Stdout, command.Stderr = io.Discard, os.Stderr
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		command.Process.Signal(syscall.SIGTERM)
		if err := command.Wait(); err != nil {
			t.Errorf("the daemon's own end: %v", err)
		}
	}()
	app.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
}

// The app of a release over the ur that is installed on this system, in a container whose script installs, upgrades,
// kills and removes between runs. URNETWORK_TEST_INSTALLED_UR_WANT is what this app of URNETWORK_TEST_INSTALLED_UR_APP
// finds, <reason>:<action>; with URNETWORK_TEST_INSTALLED_UR_RESTART it then presses Restart and finds a daemon of its
// own release. URNETWORK_TEST_INSTALLED_UR_BACKGROUND turns "Keep running in the background" on or off, or reads it:
// on, off, is_on, is_off, is_own_ur or is_none.
func TestSidecarDaemonOfAnInstalledPackage(t *testing.T) {
	version := os.Getenv("URNETWORK_TEST_INSTALLED_UR_APP")
	if version == "" {
		t.Skip("needs a container with a daemon package of the app's")
	}
	reason, action, _ := strings.Cut(os.Getenv("URNETWORK_TEST_INSTALLED_UR_WANT"), ":")
	socketPath := filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), "ur", "default.sock")
	api := testingSidecarDaemonApi(t)
	hold := newSidecarDaemon(api, nil, nil, nil, defaultSidecarDaemonTuning(), &testingSidecarDaemonRealHost{appVersion: version},
		sidecarDaemonSocketDial(socketPath, version))
	app := &testingSidecarDaemon{t: t, api: api, hold: hold, changes: make(testingSidecarDaemonListener, 1)}
	hold.AddListener(app.changes)
	defer app.close()
	hold.start()
	t.Logf("%+v", app.untilReason(reason, action))
	if background := os.Getenv("URNETWORK_TEST_INSTALLED_UR_BACKGROUND"); background != "" {
		testingInstalledBackground(t, hold, background)
	}
	if os.Getenv("URNETWORK_TEST_INSTALLED_UR_RESTART") == "" {
		return
	}
	hold.Restart()
	snapshot := app.untilReason(SidecarDaemonReasonNotPaired, SidecarDaemonActionPair)
	if snapshot.DaemonVersion != version {
		t.Fatalf("restarted: %+v", snapshot)
	}
	t.Logf("%+v", snapshot)
}

// The switch's two calls, over a session of the opener's own. The hold itself has none: the daemon here is paired with
// nothing, and an app draws the switch only once it is.
func testingInstalledBackground(t *testing.T, hold *SidecarDaemon, background string) {
	t.Helper()
	identity, _ := hold.identity()
	owner, backend, err := hold.open(identity)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	ctx, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	want, read := strings.CutPrefix(background, "is_")
	if read {
		if want == "none" {
			want = SidecarDaemonBackgroundNone
		}
		if state := hold.lookBackground(ctx, backend); state == nil || *state != want {
			t.Fatalf("the switch is %v, not %q", state, want)
		}
		return
	}
	path, _ := hold.host.findUr("")
	reply := &sidecarDaemonBackgroundReply{}
	if err := backend.call(ctx, sidecarControlMethodBackgroundSet, &sidecarDaemonBackgroundParams{AppUr: path, On: background == "on"}, true, reply); err != nil {
		t.Fatal(err)
	}
	if reply.State != want || reply.Refusal != "" {
		t.Fatalf("turned %s: %+v", background, reply)
	}
}

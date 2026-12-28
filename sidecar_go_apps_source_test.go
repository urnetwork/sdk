//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Go apps a test holds, and what the controllers asked of them. It stands in
// for the core (sidecar_go_apps_source_core.go). What it answers
// is immutable: a test puts new values in place of old ones. Safe for concurrent
// use.
type testGoAppsSource struct {
	stateLock  sync.Mutex
	pages      []*sidecarGoAppPage
	heldReview *sidecarGoAppReview
	heldPlaces *sidecarGoAppPlaces
	left       bool
	err        error
	// how long a read and an action take, and what an action answers
	delay    time.Duration
	actDelay time.Duration
	actErr   error
	// what the core does with an action that went through
	did func(source *testGoAppsSource, act string)
	// the log of each device, "" for this one
	logCounts map[string]int
	logErr    error
	// a device that is off left its log behind then
	logAsOfMillis int64

	readCount     int
	reviewCount   int
	placeCount    int
	logReadCount  int
	logGivenCount int
	openCount     int
	prepareCount  int
	keptReadCount int
	keptByteCount int64
	acts          []string
	nextFollow    int
	follows       map[int]func(key string, logOnly bool)
}

func newTestGoAppsSource(apps ...*sidecarGoApp) *testGoAppsSource {
	self := &testGoAppsSource{
		logCounts: map[string]int{},
		follows:   map[int]func(key string, logOnly bool){},
	}
	for _, app := range apps {
		self.pages = append(self.pages, testGoAppPageOf(app))
	}
	return self
}

func testGoAppKey(i int) string {
	return fmt.Sprintf("goapp-%06d", i)
}

func testGoAppSha256(i int) string {
	return fmt.Sprintf("%064x", i)
}

// Go app i, built and never run.
func testGoApp(i int, name string) *sidecarGoApp {
	return &sidecarGoApp{
		key: testGoAppKey(i), name: name, folder: "ur://files.example/apps/" + name,
		file: &sidecarGoAppFile{sha256: testGoAppSha256(i), byteCount: 1650000, goVersion: "go1.99.1", builtAtMillis: int64(i)},
	}
}

// How it runs, or ran, on device: "" is this one.
func testGoAppRun(device string, stateId string) *sidecarGoAppRun {
	run := &sidecarGoAppRun{
		deviceId: device, deviceName: device, placeId: SidecarGoAppPlaceDevice, thisDevice: device == "", online: true,
		stateId: stateId, startedAtMillis: 1000,
	}
	if stateId != SidecarGoAppStateRunning {
		run.endedAtMillis = 2000
	}
	return run
}

func testGoAppPageOf(app *sidecarGoApp) *sidecarGoAppPage {
	return &sidecarGoAppPage{
		app: app,
		files: []*sidecarGoAppSource{
			{path: "go.mod", address: app.folder + "/go.mod", byteCount: 40},
			{path: "main.go", address: app.folder + "/main.go", byteCount: 900},
		},
		build: &sidecarGoAppBuild{},
	}
}

func (self *testGoAppsSource) change(change func(source *testGoAppsSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

// Puts another page in the place of the first one's, made of it by change.
func (self *testGoAppsSource) turn(change func(page *sidecarGoAppPage, app *sidecarGoApp)) {
	self.change(func(source *testGoAppsSource) { source.turnWithLock(change) })
}

func (self *testGoAppsSource) turnWithLock(change func(page *sidecarGoAppPage, app *sidecarGoApp)) {
	page, app := *self.pages[0], *self.pages[0].app
	page.app = &app
	change(&page, &app)
	self.pages[0] = &page
}

func (self *testGoAppsSource) current() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.left
}

// Tells of a change, as the core does.
func (self *testGoAppsSource) tell(key string, logOnly bool) {
	follows := func() []func(key string, logOnly bool) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		follows := []func(key string, logOnly bool){}
		for _, follow := range self.follows {
			follows = append(follows, follow)
		}
		return follows
	}()
	for _, follow := range follows {
		follow(key, logOnly)
	}
}

func (self *testGoAppsSource) follow(changed func(key string, logOnly bool)) Sub {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	id := self.nextFollow
	self.nextFollow += 1
	self.openCount += 1
	self.follows[id] = changed
	return newSub(func() {
		self.change(func(source *testGoAppsSource) {
			source.openCount -= 1
			delete(source.follows, id)
		})
	})
}

func (self *testGoAppsSource) apps(ctx context.Context) ([]*sidecarGoApp, error) {
	apps, delay, err := func() ([]*sidecarGoApp, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readCount += 1
		apps := []*sidecarGoApp{}
		for _, page := range self.pages {
			apps = append(apps, page.app)
		}
		return apps, self.delay, self.err
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return apps, err
}

func (self *testGoAppsSource) makeApp(ctx context.Context, name string) (string, error) {
	if err := self.act(ctx, "make "+name); err != nil {
		return "", err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	app := testGoApp(len(self.pages)+1, name)
	app.file = nil
	self.pages = append(self.pages, testGoAppPageOf(app))
	return app.key, nil
}

func (self *testGoAppsSource) page(ctx context.Context, key string) (*sidecarGoAppPage, error) {
	page, delay, err := func() (*sidecarGoAppPage, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.readCount += 1
		for _, page := range self.pages {
			if page.app.key == key || page.app.folder == key {
				return page, self.delay, self.err
			}
		}
		return nil, self.delay, &sidecarReadError{state: SidecarReadUnavailable}
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return page, err
}

func testGoAppLogText(i int) string {
	return fmt.Sprintf("line %06d of the log", i)
}

func (self *testGoAppsSource) logPage(ctx context.Context, key string, deviceId string, search string, request *sidecarPageRequest[SidecarGoAppLogRow]) (*sidecarPage[SidecarGoAppLogRow], error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.logReadCount += 1
	if self.logErr != nil {
		return nil, self.logErr
	}
	source := &sidecarCountingSource[SidecarGoAppLogRow]{
		rowAt: func(i int) *SidecarGoAppLogRow {
			return &SidecarGoAppLogRow{
				Key: fmt.Sprintf("%s#%d", deviceId, i), Number: int64(i), AtMillis: int64(i), StreamId: SidecarGoAppLogOut, Text: testGoAppLogText(i),
			}
		},
		placeOf:  func(row *SidecarGoAppLogRow) int { return int(row.Number) },
		rowCount: self.logCounts[deviceId],
	}
	if search != "" {
		// the lines that hold it, by their place among those
		places := []int{}
		for i := range self.logCounts[deviceId] {
			if strings.Contains(testGoAppLogText(i), search) {
				places = append(places, i)
			}
		}
		rowAt := source.rowAt
		source.rowAt = func(i int) *SidecarGoAppLogRow { return rowAt(places[i]) }
		source.placeOf = func(row *SidecarGoAppLogRow) int {
			at, _ := slices.BinarySearch(places, int(row.Number))
			return at
		}
		source.rowCount = len(places)
	}
	page, err := source.readPage(ctx, request)
	if page != nil {
		self.logGivenCount += len(page.rows)
		page.facts = self.logAsOfMillis
	}
	return page, err
}

func (self *testGoAppsSource) act(ctx context.Context, act string) error {
	delay := func() time.Duration {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.acts = append(self.acts, act)
		return self.actDelay
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return waitErr
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.actErr == nil && self.did != nil {
		self.did(self, act)
	}
	return self.actErr
}

// The actions asked for so far, one a line.
func (self *testGoAppsSource) asked() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return strings.Join(self.acts, "\n")
}

func (self *testGoAppsSource) build(ctx context.Context, key string, addModules bool) error {
	if addModules {
		return self.act(ctx, "build with modules")
	}
	return self.act(ctx, "build")
}

func (self *testGoAppsSource) cancelBuild(ctx context.Context, key string) error {
	return self.act(ctx, "cancel build")
}

func (self *testGoAppsSource) prepare(ctx context.Context, key string) error {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.prepareCount += 1
	return self.err
}

func (self *testGoAppsSource) compilerKept(ctx context.Context) (int64, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.keptReadCount += 1
	return self.keptByteCount, self.err
}

func (self *testGoAppsSource) removeCompilerKept(ctx context.Context) error {
	return self.act(ctx, "remove compiler")
}

func (self *testGoAppsSource) review(ctx context.Context, key string) (*sidecarGoAppReview, error) {
	review, delay, err := func() (*sidecarGoAppReview, time.Duration, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.reviewCount += 1
		return self.heldReview, self.delay, self.err
	}()
	if waitErr := sidecarViewWait(ctx, delay); waitErr != nil {
		return nil, waitErr
	}
	return review, err
}

func (self *testGoAppsSource) run(ctx context.Context, key string, digest string, permissionKeys []string) error {
	return self.act(ctx, fmt.Sprintf("run %s %v", digest, permissionKeys))
}

func (self *testGoAppsSource) answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecarGoAppAnswer) error {
	if answer.audienceId != "" {
		return self.act(ctx, fmt.Sprintf("answer %s %s %s %s %d", questionKey, digest, answer.accessId, answer.audienceId, answer.durationMillis))
	}
	return self.act(ctx, fmt.Sprintf("answer %s %s %s", questionKey, digest, answer.accessId))
}

func (self *testGoAppsSource) stop(ctx context.Context, key string, deviceId string) error {
	return self.act(ctx, fmt.Sprintf("stop %q", deviceId))
}

func (self *testGoAppsSource) keep(ctx context.Context, key string, deviceId string) error {
	return self.act(ctx, fmt.Sprintf("keep %q", deviceId))
}

func (self *testGoAppsSource) withdraw(ctx context.Context, key string, permissionKey string) error {
	return self.act(ctx, "withdraw "+permissionKey)
}

func (self *testGoAppsSource) setDayBudget(ctx context.Context, key string, nanoUsd int64) error {
	return self.act(ctx, fmt.Sprintf("budget %d", nanoUsd))
}

func (self *testGoAppsSource) places(ctx context.Context, key string) (*sidecarGoAppPlaces, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.placeCount += 1
	return self.heldPlaces, self.err
}

func (self *testGoAppsSource) runOn(ctx context.Context, key string, deviceId string, digest string, permissionKeys []string) error {
	return self.act(ctx, strings.TrimSpace("run on "+deviceId+" "+digest+" "+strings.Join(permissionKeys, " ")))
}

// An app that shows the list of Go apps, with the rows it holds.
type testGoAppsApp struct {
	*sidecarTestApp[SidecarGoAppsSnapshot]
	vc     *SidecarGoAppsViewController
	holder *sidecarTestHolder[SidecarGoAppRow]
}

func newTestGoAppsApp(t *testing.T, ownerCtx context.Context, source *testGoAppsSource) *testGoAppsApp {
	t.Helper()
	vc := newSidecarGoAppsViewController(ownerCtx, source, defaultSidecarViewSettings(), defaultSidecarListSettings())
	self := &testGoAppsApp{vc: vc, holder: &sidecarTestHolder[SidecarGoAppRow]{}}
	self.sidecarTestApp = &sidecarTestApp[SidecarGoAppsSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarGoAppsSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarGoAppsSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	vc.AddListener(self)
	return self
}

func (self *testGoAppsApp) GoAppsChanged() {
	self.changed()
}

func (self *testGoAppsApp) settle() *SidecarGoAppsSnapshot {
	self.t.Helper()
	return settleTestGoApp(self.sidecarTestApp)
}

// The rows held, each with its group and its state.
func (self *testGoAppsApp) shown() string {
	self.lock.Lock()
	defer self.lock.Unlock()
	rows := []string{}
	for _, row := range self.holder.rows {
		rows = append(rows, row.GroupId+":"+row.Name+":"+row.StateId)
	}
	return strings.Join(rows, " ")
}

// An app that shows the pages of one Go app, with the faults it holds.
type testGoAppApp struct {
	*sidecarTestApp[SidecarGoAppSnapshot]
	vc     *SidecarGoAppViewController
	holder *sidecarTestHolder[SidecarGoAppFault]
}

func newTestGoAppApp(t *testing.T, ownerCtx context.Context, source *testGoAppsSource) *testGoAppApp {
	t.Helper()
	vc := newSidecarGoAppViewController(ownerCtx, source, testGoAppKey(1), defaultSidecarViewSettings(), defaultSidecarGoAppSettings())
	self := &testGoAppApp{vc: vc, holder: &sidecarTestHolder[SidecarGoAppFault]{}}
	self.sidecarTestApp = &sidecarTestApp[SidecarGoAppSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarGoAppSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarGoAppSnapshot) {
			self.holder.apply(t, snapshot.Faults.List, snapshot.Faults.Rows.getAll(), nil)
		},
	}
	vc.AddListener(self)
	return self
}

func (self *testGoAppApp) GoAppChanged() {
	self.changed()
}

func (self *testGoAppApp) settle() *SidecarGoAppSnapshot {
	self.t.Helper()
	return settleTestGoApp(self.sidecarTestApp)
}

// An app that shows a Go app's log, with the lines it holds.
type testGoAppLogApp struct {
	*sidecarTestApp[SidecarGoAppLogSnapshot]
	vc     *SidecarGoAppLogViewController
	holder *sidecarTestHolder[SidecarGoAppLogRow]
}

func newTestGoAppLogApp(t *testing.T, ownerCtx context.Context, source *testGoAppsSource) *testGoAppLogApp {
	t.Helper()
	vc := newSidecarGoAppLogViewController(ownerCtx, source, testGoAppKey(1), defaultSidecarViewSettings(), defaultSidecarListSettings())
	self := &testGoAppLogApp{vc: vc, holder: &sidecarTestHolder[SidecarGoAppLogRow]{}}
	self.sidecarTestApp = &sidecarTestApp[SidecarGoAppLogSnapshot]{
		t:         t,
		since:     vc.GetSnapshotSince,
		versionOf: func(snapshot *SidecarGoAppLogSnapshot) int64 { return snapshot.Version },
		apply: func(snapshot *SidecarGoAppLogSnapshot) {
			self.holder.apply(t, snapshot.List, snapshot.Rows.getAll(), nil)
		},
	}
	vc.AddListener(self)
	return self
}

func (self *testGoAppLogApp) GoAppLogChanged() {
	self.changed()
}

func (self *testGoAppLogApp) settle() *SidecarGoAppLogSnapshot {
	self.t.Helper()
	return settleTestGoApp(self.sidecarTestApp)
}

// The first and the last line held, and how many.
func (self *testGoAppLogApp) held() (first int64, last int64, count int) {
	self.lock.Lock()
	defer self.lock.Unlock()
	if count = len(self.holder.rows); count == 0 {
		return -1, -1, 0
	}
	return self.holder.rows[0].Number, self.holder.rows[count-1].Number, count
}

// Lets everything settle, and gives what the app then holds.
func settleTestGoApp[P any](app *sidecarTestApp[P]) *P {
	app.t.Helper()
	sidecarViewSettle()
	snapshot, _ := app.lastSnapshot()
	if snapshot == nil {
		snapshot = app.read()
	}
	app.checkGiven()
	return snapshot
}

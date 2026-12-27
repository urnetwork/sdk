//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/urnetwork/sidecar"
	"github.com/urnetwork/sidecar/protocol/bridge"

	"github.com/urnetwork/connect"
)

// A core with one Go app and its log. It keeps what it was asked.
type testGoAppsCore struct {
	page    *sidecar.GoAppPage
	review  *sidecar.GoAppReview
	lines   []*sidecar.GoAppLogLine
	err     error
	asked   []string
	checked bool

	logReadCount int
	// when a device that is off left the log behind, 0 for never
	logLeftMillis int64
	followed      func(key string, logOnly bool)
}

func (self *testGoAppsCore) act(format string, args ...any) error {
	self.asked = append(self.asked, fmt.Sprintf(format, args...))
	return self.err
}

func testGoAppDevice(id *sidecar.Id) string {
	if id == nil {
		return "-"
	}
	return fmt.Sprintf("%x", id[0])
}

func (self *testGoAppsCore) List(ctx context.Context) ([]*sidecar.GoApp, error) {
	return []*sidecar.GoApp{self.page.App}, self.err
}

func (self *testGoAppsCore) Follow(changed func(key string, logOnly bool)) func() {
	self.followed = changed
	return func() { self.followed = nil }
}

func (self *testGoAppsCore) Resolve(ctx context.Context, address string) (string, error) {
	return self.page.App.Key, self.act("resolve %s", address)
}

func (self *testGoAppsCore) Page(ctx context.Context, key string) (*sidecar.GoAppPage, error) {
	return self.page, self.act("page %s", key)
}

// As the core's own: before a line, at most limit, the oldest first.
func (self *testGoAppsCore) LogPage(ctx context.Context, args *sidecar.GoAppLogArgs) (*sidecar.GoAppLogPage, error) {
	self.logReadCount += 1
	page := &sidecar.GoAppLogPage{Lines: []*sidecar.GoAppLogLine{}}
	if args.DeviceId != nil {
		if self.logLeftMillis == 0 {
			return nil, sidecar.ErrGoAppLogAway
		}
		page.AsOfMillis = self.logLeftMillis
	}
	for _, line := range slices.Backward(self.lines) {
		if args.BeforeSeq != 0 && args.BeforeSeq <= line.Seq || !strings.Contains(line.Text, args.Search) {
			continue
		}
		if len(page.Lines) == args.Limit {
			page.More = true
			break
		}
		page.Lines = append(page.Lines, line)
	}
	slices.Reverse(page.Lines)
	return page, self.err
}

func (self *testGoAppsCore) New(ctx context.Context, name string) (string, error) {
	return "repo:" + name, self.act("new %s", name)
}

func (self *testGoAppsCore) Build(ctx context.Context, key string, addModules bool, agent *sidecar.GoAppAgentRun) error {
	return self.act("build %s %t %t", key, addModules, agent == nil)
}

func (self *testGoAppsCore) CancelBuild(ctx context.Context, key string) error {
	return self.act("cancel %s", key)
}

func (self *testGoAppsCore) PrepareBuild(ctx context.Context, key string) error {
	return self.act("prepare %s", key)
}

func (self *testGoAppsCore) CompilerKeptByteCount(ctx context.Context) (int64, error) {
	return 179, self.act("kept")
}

func (self *testGoAppsCore) RemoveCompilerKept(ctx context.Context) error {
	return self.act("remove kept")
}

func (self *testGoAppsCore) Review(ctx context.Context, key string) (*sidecar.GoAppReview, error) {
	return self.review, self.act("review %s", key)
}

func (self *testGoAppsCore) Run(ctx context.Context, key string, digest string, permissionKeys []string) error {
	return self.act("run %s %s %s", key, digest, permissionKeys)
}

func (self *testGoAppsCore) Answer(ctx context.Context, key string, questionKey string, digest string, answer *sidecar.GoAppAnswer) error {
	return self.act("answer %s %s %s %s %s %d", key, questionKey, digest, answer.Access, answer.Audience, answer.DurationMillis)
}

func (self *testGoAppsCore) Stop(ctx context.Context, key string, deviceId *sidecar.Id) error {
	return self.act("stop %s %s", key, testGoAppDevice(deviceId))
}

func (self *testGoAppsCore) Needed(ctx context.Context, key string, deviceId *sidecar.Id) error {
	return self.act("needed %s %s", key, testGoAppDevice(deviceId))
}

func (self *testGoAppsCore) Withdraw(ctx context.Context, key string, permissionKey string) error {
	return self.act("withdraw %s %s", key, permissionKey)
}

func (self *testGoAppsCore) SetDayBudget(ctx context.Context, key string, nanoUsd int64) error {
	return self.act("budget %s %d", key, nanoUsd)
}

func (self *testGoAppsCore) Places(ctx context.Context, key string) (*sidecar.GoAppPlaces, error) {
	return &sidecar.GoAppPlaces{
		Digest: "places",
		Places: []*sidecar.GoAppPlace{{DeviceId: sidecar.Id{2}, DeviceName: "nas", Online: true}, {DeviceId: sidecar.Id{3}, DeviceName: "studio", Running: true}},
		Names:  []*sidecar.GoAppName{{Host: "notes.dana.example"}},
	}, self.act("places %s", key)
}

func (self *testGoAppsCore) RunOn(ctx context.Context, key string, deviceId sidecar.Id, digest string, permissionKeys []string, check sidecar.SidecarPresenceCheck) error {
	self.checked = check != nil
	return self.act("run on %s %s %s %s", key, testGoAppDevice(&deviceId), digest, permissionKeys)
}

func newTestGoAppsCore() *testGoAppsCore {
	phone, nas := sidecar.Id{1}, sidecar.Id{2}
	approvalId := sidecar.Id{9}
	question := &sidecar.GoAppQuestion{
		Key: "q1", Digest: "asked", Kind: sidecar.GoAppAskUse, DeviceId: phone, DeviceName: "phone", Area: "evs", Thing: "data",
		Accesses: []string{sidecar.GoAppAccessReadWrite, sidecar.GoAppAccessRead, sidecar.GoAppAccessDeny},
	}
	publish := &sidecar.GoAppQuestion{
		Key: "q2", Digest: "published", Kind: sidecar.GoAppAskPublish, DeviceId: nas, DeviceName: "nas", Area: "tls", Thing: "notes",
		Host: "notes.dana.example", Audiences: []string{"members", "public"}, DurationMillis: 1000, LongestMillis: 2000, ApprovalId: &approvalId,
	}
	return &testGoAppsCore{
		page: &sidecar.GoAppPage{
			App: &sidecar.GoApp{
				Key: "repo:apps/notes", Name: "notes", Folder: "apps/notes", Address: "ur://evs/repo/apps/notes",
				File: &sidecar.GoAppFile{Sha256: "aa", ByteCount: 5, GoVersion: "go1.27.5", BuiltAtMillis: 7, Areas: []string{"tls", "evs"}, OlderGo: true},
				Runs: []*sidecar.GoAppRunView{
					{DeviceId: phone, DeviceName: "phone", ThisDevice: true, State: sidecar.GoAppStateRunning, FileSha256: "aa", StartedAtMillis: 8, EndsWithApp: true, Slow: true,
						Names: []*sidecar.GoAppName{{Host: "notes.dana.example", Url: "https://notes.dana.example", Audience: "members", ExpiresMillis: 11}}},
					{DeviceId: nas, DeviceName: "nas", State: sidecar.GoAppStateFailed, ErrorText: "exit status 2", EndedAtMillis: 10, SeenAtMillis: 12},
				},
				Questions: []*sidecar.GoAppQuestion{question, publish},
			},
			Source: []*sidecar.GoAppSourceFile{{Path: "go.mod", ByteCount: 3}, {Path: "main.go", ByteCount: 4}},
			Build: &sidecar.GoAppBuild{Faults: []*sidecar.GoAppFault{
				{Path: "main.go", Line: 4, Column: 2, Message: "undefined: x"},
				{Path: "mod.example/a@v1.0.0/a.go", InModule: true, Line: 1, Message: "bad"},
				{Message: "no package", MissingImport: "mod.example/b"},
			}, ToolsByteCount: 6, CannotBuild: sidecar.GoAppCannotBuildTools, SourceMoved: true},
			Permissions: []*sidecar.GoAppPermission{
				{Key: "p1", Area: "evs", Thing: "repo:apps/notes/data", Name: "data", Access: sidecar.GoAppAccessRead},
				{Key: "p2", Area: "tls", Name: "notes.dana.example", Access: sidecar.GoAppAccessAllow, DeviceId: &nas, DeviceName: "nas", ExpiresMillis: 13},
				{Key: "p3", Area: "tls", Name: "old.dana.example", Access: sidecar.GoAppAccessAllow, DeviceId: &approvalId},
			},
			DayBudgetNanoUsd: 14, SpentTodayNanoUsd: 15,
			Acts:     []*sidecar.GoAppAct{{Key: "a1", AtMillis: 16, Area: "mail", Call: "mail.send", Thing: "sam@example.com", Outcome: sidecar.GoAppActUncertain}},
			MoreActs: true, DataHere: true, CanMoveData: true, PublisherNames: []string{"nas"},
		},
		review: &sidecar.GoAppReview{
			Digest: "reviewed", Rebuilt: true, Areas: []string{"tls"},
			Changes: []*sidecar.GoAppChange{{Path: "main.go", Kind: sidecar.GoAppChangeChanged, Before: "a", After: "b"}},
		},
	}
}

func newTestGoAppsCoreSource(core *testGoAppsCore) *sidecarGoAppsCoreSource {
	return &sidecarGoAppsCoreSource{core: core}
}

// The words and ids that the core and the screens share are the same ones.
func TestGoAppsSourceSpeaksTheCoresIds(t *testing.T) {
	for _, pair := range [][2]string{
		{SidecarGoAppStateRunning, sidecar.GoAppStateRunning}, {SidecarGoAppStateWaiting, sidecar.GoAppStateWaiting},
		{SidecarGoAppStateStopped, sidecar.GoAppStateStopped}, {SidecarGoAppStateFinished, sidecar.GoAppStateFinished},
		{SidecarGoAppStateFailed, sidecar.GoAppStateFailed},
		{SidecarGoAppPhaseTools, sidecar.GoAppPhaseTools}, {SidecarGoAppPhaseModules, sidecar.GoAppPhaseModules}, {SidecarGoAppPhaseCompile, sidecar.GoAppPhaseCompile},
		{SidecarGoAppPhasePrepare, sidecar.GoAppPhasePrepare}, {SidecarGoAppPhaseNone, ""},
		{SidecarGoAppAccessReadWrite, sidecar.GoAppAccessReadWrite}, {SidecarGoAppAccessRead, sidecar.GoAppAccessRead},
		{SidecarGoAppAccessAllow, sidecar.GoAppAccessAllow}, {SidecarGoAppAccessDeny, sidecar.GoAppAccessDeny},
		{SidecarGoAppAskUse, sidecar.GoAppAskUse}, {SidecarGoAppAskPublish, sidecar.GoAppAskPublish},
		{SidecarGoAppChangeAdded, sidecar.GoAppChangeAdded}, {SidecarGoAppChangeChanged, sidecar.GoAppChangeChanged}, {SidecarGoAppChangeRemoved, sidecar.GoAppChangeRemoved},
		{SidecarGoAppActDone, sidecar.GoAppActDone}, {SidecarGoAppActRefused, sidecar.GoAppActRefused}, {SidecarGoAppActWaiting, sidecar.GoAppActWaiting},
		{SidecarGoAppActFailed, sidecar.GoAppActFailed}, {SidecarGoAppActUncertain, sidecar.GoAppActUncertain},
		{SidecarGoAppErrorChanged, sidecar.GoAppRefusedChanged}, {SidecarGoAppErrorGone, sidecar.GoAppRefusedGone},
		{SidecarGoAppErrorDeviceOffline, sidecar.GoAppRefusedDeviceOffline}, {SidecarGoAppErrorNameTaken, sidecar.GoAppRefusedNameTaken},
		{SidecarGoAppErrorNotAllowed, sidecar.GoAppRefusedNotAllowed}, {SidecarGoAppErrorNewerApp, sidecar.GoAppRefusedNewerApp},
		{SidecarGoAppErrorFailed, sidecar.GoAppRefusedFailed},
		{SidecarGoAppErrorName, sidecar.GoAppRefusedName}, {SidecarGoAppErrorExists, sidecar.GoAppRefusedExists},
		{SidecarGoAppErrorFull, sidecar.GoAppRefusedFull}, {SidecarGoAppErrorTeamNotReady, sidecar.GoAppRefusedTeamNotReady},
		{SidecarStaleOffline, sidecar.GoAppRefusedOffline},
	} {
		connect.AssertEqual(t, pair[1], pair[0])
	}
}

func TestGoAppsSourceReadsThePage(t *testing.T) {
	core := newTestGoAppsCore()
	source := newTestGoAppsCoreSource(core)
	page, err := source.page(t.Context(), "repo:apps/notes/main.go")
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, []string{"resolve repo:apps/notes/main.go", "page repo:apps/notes"}, core.asked)

	app := page.app
	connect.AssertEqual(t, "repo:apps/notes", app.key)
	connect.AssertEqual(t, true, app.file.isOlderGo)
	connect.AssertEqual(t, 2, len(app.runs))
	here, there := app.runs[0], app.runs[1]
	connect.AssertEqual(t, true, here.thisDevice && here.online && here.endsWithApp && here.slow)
	connect.AssertEqual(t, "https://notes.dana.example", here.names[0].url)
	connect.AssertEqual(t, false, there.thisDevice || there.online)
	connect.AssertEqual(t, "exit status 2", there.errorText)
	connect.AssertEqual(t, int64(12), there.seenAtMillis)
	// asked here, and on the other device with its approval out
	connect.AssertEqual(t, true, app.questions[0].thisDevice)
	connect.AssertEqual(t, "", app.questions[0].approvalId)
	connect.AssertEqual(t, false, app.questions[1].thisDevice)
	connect.AssertEqual(t, sidecar.Id{9}.String(), app.questions[1].approvalId)
	connect.AssertEqual(t, int64(2000), app.questions[1].longestDurationMillis)

	connect.AssertEqual(t, 2, len(page.files))
	connect.AssertEqual(t, true, page.build.sourceMoved)
	connect.AssertEqual(t, int64(6), page.build.toolsByteCount)
	connect.AssertEqual(t, SidecarGoAppCannotBuildTools, page.build.cannotBuildId)
	connect.AssertEqual(t, 3, len(page.build.faults))
	// a file of the folder opens, and one of a module does not
	connect.AssertEqual(t, "ur://evs/repo/apps/notes", app.folder)
	connect.AssertEqual(t, "ur://evs/repo/apps/notes/main.go", page.files[1].address)
	connect.AssertEqual(t, "ur://evs/repo/apps/notes/main.go", page.build.faults[0].address)
	connect.AssertEqual(t, "", page.build.faults[1].address)
	core.page.App.Address = ""
	connect.AssertEqual(t, "", sidecarGoAppAddressOf(core.page.App, "main.go"))
	connect.AssertEqual(t, []string{"mod.example/b"}, page.build.missingImports())
	// for all devices, for one with a name, and for one whose name nobody knows
	connect.AssertEqual(t, "", page.permissions[0].deviceName)
	connect.AssertEqual(t, "nas", page.permissions[1].deviceName)
	connect.AssertEqual(t, sidecar.Id{9}.String(), page.permissions[2].deviceName)
	connect.AssertEqual(t, SidecarGoAppActUncertain, page.acts[0].outcomeId)
	connect.AssertEqual(t, true, page.hasMoreActs && page.dataHere && page.canMoveData)
	connect.AssertEqual(t, int64(14), page.dayBudgetNanoUsd)

	apps, err := source.apps(t.Context())
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, "notes", apps[0].name)
}

func TestGoAppsSourceAsksTheCore(t *testing.T) {
	core := newTestGoAppsCore()
	source := newTestGoAppsCoreSource(core)
	ctx, nas := t.Context(), sidecar.Id{2}.String()
	review, err := source.review(ctx, "k")
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, "b", review.changes[0].after)
	places, err := source.places(ctx, "k")
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, []string{"notes.dana.example"}, places.hosts)
	connect.AssertEqual(t, true, places.places[1].running)
	source.check = func(countersignedBytes []byte) (*bridge.WebAuthnEvidence, error) { return nil, nil }
	made, err := source.makeApp(ctx, "notes")
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, "repo:notes", made)
	kept, err := source.compilerKept(ctx)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, int64(179), kept)
	for _, err := range []error{
		source.prepare(ctx, "k"), source.removeCompilerKept(ctx),
		source.build(ctx, "k", true), source.cancelBuild(ctx, "k"), source.run(ctx, "k", "reviewed", []string{"p1"}),
		source.answer(ctx, "k", "q2", "published", &sidecarGoAppAnswer{accessId: SidecarGoAppAccessAllow, audienceId: "members", durationMillis: 3}),
		source.stop(ctx, "k", ""), source.stop(ctx, "k", nas), source.keep(ctx, "k", ""), source.withdraw(ctx, "k", "p1"),
		source.setDayBudget(ctx, "k", 4), source.runOn(ctx, "k", nas, "places", []string{"p1"}),
	} {
		connect.AssertEqual(t, nil, err)
	}
	connect.AssertEqual(t, true, core.checked)
	connect.AssertEqual(t, []string{
		"review k", "places k", "new notes", "kept", "prepare k", "remove kept", "build k true true", "cancel k", "run k reviewed [p1]", "answer k q2 published allow members 3",
		"stop k -", "stop k 2", "needed k -", "withdraw k p1", "budget k 4", "run on k 2 places [p1]",
	}, core.asked)

	// no device has that name, and an act for none is refused before the core
	core.asked = nil
	for _, err := range []error{source.stop(ctx, "k", "nas"), source.keep(ctx, "k", "nas"), source.runOn(ctx, "k", "nas", "places", nil), source.runOn(ctx, "k", "", "places", nil)} {
		id, _ := sidecarGoAppErrorOf(err)
		connect.AssertEqual(t, SidecarGoAppErrorGone, id)
	}
	connect.AssertEqual(t, 0, len(core.asked))

	told := ""
	sub := source.follow(func(key string, logOnly bool) { told += fmt.Sprintf("%s %t;", key, logOnly) })
	core.followed("k", true)
	sub.Close()
	connect.AssertEqual(t, "k true;", told)
	connect.AssertEqual(t, true, core.followed == nil)
}

func TestGoAppsSourceTellsErrorsApart(t *testing.T) {
	core := newTestGoAppsCore()
	source := newTestGoAppsCoreSource(core)
	for _, c := range []struct {
		err     error
		state   string
		readId  string
		actId   string
		actText string
	}{
		{err: fmt.Errorf("%w: closed", sidecar.ErrGoAppUnavailable), state: SidecarReadLocked, actId: SidecarGoAppErrorFailed},
		{err: sidecar.ErrGoAppUnknown, state: SidecarReadUnavailable, actId: SidecarGoAppErrorGone},
		{err: sidecar.ErrGoAppNoEngine, state: SidecarReadUnavailable, readId: SidecarViewNotBuilt, actId: SidecarViewNotBuilt},
		{err: &sidecar.GoAppRefusal{Id: sidecar.GoAppRefusedNameTaken, Text: "another has it"}, actId: SidecarGoAppErrorNameTaken, actText: "another has it"},
		{err: errors.New("the disk is full"), actId: SidecarGoAppErrorFailed},
		// the browser's key, for an address and for more money in a day
		{err: fmt.Errorf("%w: %w", sidecar.ErrSidecarActPresence, errSidecarPresenceNoSigner), actId: SidecarSaveNoKey},
		{err: fmt.Errorf("%w: the window was closed", sidecar.ErrSidecarActPresence), actId: SidecarSaveNotConfirmed},
	} {
		core.err = c.err
		_, err := source.page(t.Context(), "k")
		var readError *sidecarReadError
		if errors.As(err, &readError) != (c.state != "") || readError != nil && (readError.state != c.state || readError.id != c.readId) {
			t.Errorf("a read with %v says %v", c.err, err)
		}
		if err == nil {
			t.Errorf("a read with %v went through", c.err)
		}
		id, text := sidecarGoAppErrorOf(source.build(t.Context(), "k", false))
		connect.AssertEqual(t, c.actId, id)
		connect.AssertEqual(t, c.actText, text)
	}
}

// The core reads its log toward older lines alone, and the list both ways: each
// page is the one that a plain list of the lines gives.
func TestGoAppsSourcePagesTheLog(t *testing.T) {
	core := newTestGoAppsCore()
	source := newTestGoAppsCoreSource(core)
	for i := range 1700 {
		// the numbers begin where older lines were let go
		line := &sidecar.GoAppLogLine{Seq: uint64(i + 301), AtMillis: int64(i), Text: fmt.Sprintf("line %d", i), App: i%50 == 0}
		core.lines = append(core.lines, line)
	}
	compare := func(a *SidecarGoAppLogRow, b *SidecarGoAppLogRow) int { return int(a.Number - b.Number) }
	numbers := func(rows []*SidecarGoAppLogRow) string {
		words := []string{}
		for _, row := range rows {
			words = append(words, row.Key)
		}
		return strings.Join(words, " ")
	}
	for _, search := range []string{"", "7", "line 16", "none of them"} {
		lines := slices.DeleteFunc(slices.Clone(core.lines), func(line *sidecar.GoAppLogLine) bool { return !strings.Contains(line.Text, search) })
		for _, number := range []int64{0, 1, 301, 302, 900, 1487, 1999, 2000, 2001} {
			for _, older := range []bool{true, false} {
				for _, inclusive := range []bool{true, false} {
					for _, rowCount := range []int{1, 100, 600, 5000} {
						request := &sidecarPageRequest[SidecarGoAppLogRow]{older: older, inclusive: inclusive, rowCount: rowCount}
						if number != 0 {
							request.from = &SidecarGoAppLogRow{Key: fmt.Sprint(number), Number: number}
						}
						want := sidecarPageOf(sidecarGoAppLogRowsOf(lines), request, compare)
						page, err := source.logPage(t.Context(), "k", "", search, request)
						if err != nil {
							t.Fatal(err)
						}
						slices.SortFunc(page.rows, compare)
						slices.SortFunc(want.rows, compare)
						if numbers(page.rows) != numbers(want.rows) || page.more != want.more {
							t.Fatalf("%q from %d older %t inclusive %t of %d: %d rows more %t, want %d more %t",
								search, number, older, inclusive, rowCount, len(page.rows), page.more, len(want.rows), want.more)
						}
					}
				}
			}
		}
	}

	// news at the end of a long log takes one read
	core.logReadCount = 0
	page, err := source.logPage(t.Context(), "k", "", "", &sidecarPageRequest[SidecarGoAppLogRow]{from: &SidecarGoAppLogRow{Number: 1950}, rowCount: 100})
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, 50, len(page.rows))
	connect.AssertEqual(t, 1, core.logReadCount)
	connect.AssertEqual(t, SidecarGoAppLogApp, page.rows[0].StreamId)
	connect.AssertEqual(t, SidecarGoAppLogOut, page.rows[1].StreamId)

	_, err = source.logPage(t.Context(), "k", sidecar.Id{2}.String(), "", &sidecarPageRequest[SidecarGoAppLogRow]{older: true, rowCount: 1})
	var readError *sidecarReadError
	connect.AssertEqual(t, true, errors.As(err, &readError) && readError.state == SidecarReadUnavailable)
	// what a device that is off left behind says when
	core.logLeftMillis = 77
	page, err = source.logPage(t.Context(), "k", sidecar.Id{2}.String(), "", &sidecarPageRequest[SidecarGoAppLogRow]{older: true, rowCount: 1})
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, any(int64(77)), page.facts)
}

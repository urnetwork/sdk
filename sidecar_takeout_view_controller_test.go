//go:build !ios_extension && !sidecar_http && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// A copy as a test says it, noting what is asked. Safe for concurrent use.
type testTakeoutSource struct {
	stateLock sync.Mutex
	calls     []string
	changed   func()
	where     sidecarTakeoutHost
	stands    sidecar.TakeoutStanding
	free      int64
	roomErr   error
	actErr    error
	// runs in a begin or a goOn that isn't refused
	acting func(source *testTakeoutSource)
	stays  bool
	file   *SidecarTakeoutFile
}

func (self *testTakeoutSource) set(change func(source *testTakeoutSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

// Notes a call, where it isn't "", and answers with what is under the lock.
func testTakeoutAnswer[T any](self *testTakeoutSource, call string, answer func() T) T {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if call != "" {
		self.calls = append(self.calls, call)
	}
	return answer()
}

func (self *testTakeoutSource) take() string {
	return testTakeoutAnswer(self, "", func() string {
		calls := strings.Join(self.calls, ", ")
		self.calls = nil
		return calls
	})
}

func (self *testTakeoutSource) host() sidecarTakeoutHost {
	return testTakeoutAnswer(self, "", func() sidecarTakeoutHost { return self.where })
}

func (self *testTakeoutSource) follow(ctx context.Context, changed func()) {
	self.set(func(source *testTakeoutSource) { source.changed = changed })
}

func (self *testTakeoutSource) standing(ctx context.Context) (*sidecar.TakeoutStanding, error) {
	return testTakeoutAnswer(self, "", func() *sidecar.TakeoutStanding {
		standing := self.stands
		return &standing
	}), nil
}

func (self *testTakeoutSource) measure(ctx context.Context) error {
	return testTakeoutAnswer(self, "measure", func() error {
		if self.stands.State == sidecar.TakeoutIdle {
			self.stands.State = sidecar.TakeoutReady
		}
		return nil
	})
}

func (self *testTakeoutSource) room(ctx context.Context, ask *sidecarTakeoutAsk) (*sidecar.TakeoutRoom, error) {
	var err error
	room := testTakeoutAnswer(self, fmt.Sprintf("room %s %t", ask.place, ask.logins), func() *sidecar.TakeoutRoom {
		if err = self.roomErr; err != nil {
			return nil
		}
		return &sidecar.TakeoutRoom{NeedByteCount: 100, FreeByteCount: self.free}
	})
	return room, err
}

func (self *testTakeoutSource) acts(call string) error {
	return testTakeoutAnswer(self, call, func() error {
		if self.actErr == nil && self.acting != nil {
			self.acting(self)
		}
		return self.actErr
	})
}

func (self *testTakeoutSource) begin(ctx context.Context, ask *sidecarTakeoutAsk) error {
	return self.acts(fmt.Sprintf("begin %s|%s %t %q %t", ask.place, ask.placeName, ask.logins, ask.word, ask.cannotUnlock))
}

func (self *testTakeoutSource) goOn(ctx context.Context, ask *sidecarTakeoutAsk) error {
	return self.acts(fmt.Sprintf("go on %s|%s %q", ask.place, ask.placeName, ask.word))
}

func (self *testTakeoutSource) cancel(ctx context.Context) error {
	return testTakeoutAnswer(self, "cancel", func() error {
		self.stands.State = sidecar.TakeoutStopped
		return nil
	})
}

func (self *testTakeoutSource) clearStopped(ctx context.Context) error {
	return testTakeoutAnswer(self, "clear stopped", func() error {
		self.stands.State, self.stands.Copy = sidecar.TakeoutReady, nil
		return nil
	})
}

func (self *testTakeoutSource) clearDone(ctx context.Context) error {
	return testTakeoutAnswer(self, "clear done", func() error {
		self.stands.State, self.stands.Finished = sidecar.TakeoutReady, nil
		return nil
	})
}

func (self *testTakeoutSource) canGoOn(copy *sidecar.TakeoutCopy) bool {
	return testTakeoutAnswer(self, "", func() bool { return !self.stays })
}

func (self *testTakeoutSource) waiting() *SidecarTakeoutFile {
	return testTakeoutAnswer(self, "", func() *SidecarTakeoutFile { return self.file })
}

func (self *testTakeoutSource) saved(key string) {
	testTakeoutAnswer(self, "saved "+key, func() bool {
		self.file = nil
		return true
	})
}

type testTakeoutScreen struct {
	*SidecarTakeoutViewController
	t      *testing.T
	source *testTakeoutSource
}

// A page that isn't started, of a network with files and saved logins.
func openTestTakeout(t *testing.T, ownerCtx context.Context) *testTakeoutScreen {
	self := &testTakeoutScreen{t: t, source: &testTakeoutSource{
		free: 1000,
		stands: sidecar.TakeoutStanding{
			State: sidecar.TakeoutIdle, CanLogins: true, LoginCount: 4,
			Parts: []*sidecar.TakeoutPart{
				{Kind: sidecar.TakeoutPartFiles, Count: 3, ByteCount: 70}, {Kind: sidecar.TakeoutPartMail, Count: 2, ByteCount: 20, About: true},
				{Kind: sidecar.TakeoutPartLogins, Count: 4, ByteCount: 10}, {Kind: sidecar.TakeoutPartPrograms},
			},
			Left: []*sidecar.TakeoutLeft{{Kind: sidecar.TakeoutLeftOldVersions, Count: 8}, {Kind: sidecar.TakeoutLeftLogins}},
		},
		acting: func(source *testTakeoutSource) {
			source.stands.State = sidecar.TakeoutRunning
			source.stands.Copy = &sidecar.TakeoutCopy{PlaceName: "/disk", PartKind: sidecar.TakeoutPartFiles, DoneByteCount: 30, TotalByteCount: 90}
		},
	}}
	self.SidecarTakeoutViewController = newSidecarTakeoutViewController(ownerCtx, self.source, &testSessionsMember{}, defaultSidecarTakeoutSettings())
	return self
}

// Fails unless the source was asked calls.
func (self *testTakeoutScreen) shows(calls string) *SidecarTakeoutSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	return self.GetSnapshot()
}

func testTakeoutParts(snapshot *SidecarTakeoutSnapshot) string {
	parts := []string{}
	for i := range snapshot.Parts.Len() {
		parts = append(parts, snapshot.Parts.Get(i).PartId)
	}
	for i := range snapshot.Left.Len() {
		parts = append(parts, "-"+snapshot.Left.Get(i).LeftId)
	}
	return strings.Join(parts, " ")
}

// Storage's row counts nothing. The page counts, reads the room of the folder that was picked, and begins with what the
// person sees; after that nothing of their choice stands.
func TestSidecarTakeoutBegins(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTakeout(t, ownerCtx)
		screen.Start()
		if snapshot := screen.shows(""); snapshot.StateId != SidecarTakeoutStateIdle || snapshot.CanBegin || snapshot.FreeByteCount != -1 || !snapshot.HasRoom {
			t.Fatalf("the row's is %+v", snapshot)
		}
		screen.Measure()
		snapshot := screen.shows("measure")
		connect.AssertEqual(t, testTakeoutParts(snapshot), "files mail -old_versions -logins")
		if snapshot.StateId != SidecarTakeoutStateReady || snapshot.ByteCount != 90 || !snapshot.About || !snapshot.CanLogins || snapshot.Logins ||
			snapshot.LoginCount != 4 || snapshot.CanBegin || snapshot.AsksDeviceUnlock || snapshot.AsksWord != "" {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.Begin("")
		screen.shows("")

		screen.ChoosePlace("/disk", "")
		if snapshot = screen.shows("room /disk false"); !snapshot.CanBegin || snapshot.PlaceName != "/disk" || snapshot.NeedByteCount != 100 || snapshot.FreeByteCount != 1000 {
			t.Fatalf("chosen it is %+v", snapshot)
		}
		screen.SetLogins(true)
		snapshot = screen.shows("room /disk true")
		connect.AssertEqual(t, testTakeoutParts(snapshot), "files mail logins -old_versions")
		connect.AssertEqual(t, snapshot.ByteCount, int64(100))

		screen.source.set(func(source *testTakeoutSource) { source.free = 99 })
		screen.ChoosePlace("/small", "")
		if snapshot = screen.shows("room /small true"); snapshot.CanBegin || snapshot.HasRoom {
			t.Fatalf("too small it is %+v", snapshot)
		}
		screen.source.set(func(source *testTakeoutSource) {
			source.roomErr = &sidecarTakeoutRefusal{id: SidecarTakeoutErrorFolder}
		})
		screen.ChoosePlace("/closed", "")
		if snapshot = screen.shows("room /closed true"); snapshot.CanBegin || snapshot.ErrorId != SidecarTakeoutErrorFolder || snapshot.Place != "/closed" {
			t.Fatalf("not writable it is %+v", snapshot)
		}
		screen.source.set(func(source *testTakeoutSource) { source.free, source.roomErr = -1, nil })
		screen.ChoosePlace("/disk", "")
		if snapshot = screen.shows("room /disk true"); !snapshot.CanBegin || snapshot.ErrorId != "" {
			t.Fatalf("where nobody can say it is %+v", snapshot)
		}

		screen.Begin("")
		screen.Begin("")
		snapshot = screen.shows(`begin /disk|/disk true "" false`)
		if snapshot.StateId != SidecarTakeoutStateRunning || !snapshot.CanCancel || snapshot.CanBegin || snapshot.Logins || snapshot.Place != "/disk" ||
			snapshot.RunningPartId != SidecarTakeoutPartFiles || snapshot.DoneByteCount != 30 || snapshot.TotalByteCount != 90 || snapshot.WaitingFile != nil {
			t.Fatalf("begun it is %+v", snapshot)
		}

		screen.source.set(func(source *testTakeoutSource) {
			source.stands.State, source.stands.Copy = sidecar.TakeoutDone, nil
			source.stands.Finished = &sidecar.TakeoutFinished{PlaceName: "/disk", Path: "/disk/ur-takeout", ByteCount: 90, FileCount: 5, UnreadCount: 1, EndedMillis: 7}
		})
		screen.source.changed()
		snapshot = screen.shows("")
		if snapshot.StateId != SidecarTakeoutStateDone || snapshot.Done == nil {
			t.Fatalf("done it is %+v", snapshot)
		}
		connect.AssertEqual(t, *snapshot.Done, SidecarTakeoutDone{PlaceName: "/disk", Folder: "/disk/ur-takeout", ByteCount: 90, FileCount: 5, UnreadCount: 1, AtMillis: 7})
		screen.ClearStopped()
		screen.ClearDone()
		if snapshot = screen.shows("clear done"); snapshot.Done != nil || snapshot.StateId != SidecarTakeoutStateReady || snapshot.CanBegin {
			t.Fatalf("cleared it is %+v", snapshot)
		}
	})
}

// What can't be read whole is named before a copy begins and after it ended, the logins only where the copy would have them.
func TestSidecarTakeoutIsNotWhole(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTakeout(t, ownerCtx)
		screen.Start()
		screen.shows("")
		screen.source.set(func(source *testTakeoutSource) {
			source.stands.Missing = []*sidecar.TakeoutMissing{
				{PartKind: sidecar.TakeoutPartMail, Count: 40, ByteCount: 4000}, {PartKind: sidecar.TakeoutPartLogins}, {PartKind: sidecar.TakeoutPartFiles, Name: "Kitchen", Count: 3},
			}
		})
		missing := func(snapshot *SidecarTakeoutSnapshot) string {
			lines := []string{}
			for i := range snapshot.Missing.Len() {
				one := snapshot.Missing.Get(i)
				lines = append(lines, fmt.Sprintf("%s/%s %d %d", one.PartId, one.Name, one.Count, one.ByteCount))
			}
			return fmt.Sprintf("%s of %d", strings.Join(lines, ", "), snapshot.MissingCount)
		}
		screen.Measure()
		connect.AssertEqual(t, missing(screen.shows("measure")), "mail/ 40 4000, files/Kitchen 3 0 of 2")
		screen.SetLogins(true)
		connect.AssertEqual(t, missing(screen.shows("")), "mail/ 40 4000, logins/ 0 0, files/Kitchen 3 0 of 3")

		screen.source.set(func(source *testTakeoutSource) {
			source.stands.State = sidecar.TakeoutDone
			source.stands.Finished = &sidecar.TakeoutFinished{
				PlaceName: "/disk", Missing: []*sidecar.TakeoutMissing{{PartKind: sidecar.TakeoutPartRepositories, Name: "kitchen"}}, MissingCount: 9,
			}
		})
		screen.source.changed()
		if snapshot := screen.shows(""); snapshot.StateId != SidecarTakeoutStateDone || missing(snapshot) != "repositories/kitchen 0 0 of 9" {
			t.Fatalf("done it is %+v without %s", snapshot, missing(snapshot))
		}
	})
}

// A computer that can't ask for its unlock says so at the first press: nothing was done, nothing failed, the folder stays,
// and the typed word goes with the next one. No logins from then on (owner decision 1500).
func TestSidecarTakeoutByTheWord(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTakeout(t, ownerCtx)
		screen.Start()
		screen.Measure()
		screen.shows("measure")
		screen.ChoosePlace("/disk", "")
		screen.shows("room /disk false")
		screen.SetLogins(true)
		screen.shows("room /disk true")
		screen.source.set(func(source *testTakeoutSource) {
			source.actErr = errSidecarTakeoutAsksWord
			source.stands.AsksWord, source.stands.CanLogins = sidecar.TakeoutWord, false
		})
		screen.Begin("")
		snapshot := screen.shows(`begin /disk|/disk true "" false`)
		if snapshot.ErrorId != "" || snapshot.AsksWord != "takeout" || snapshot.CanLogins || snapshot.Logins || snapshot.Place != "/disk" || !snapshot.CanBegin {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.SetLogins(true)
		screen.source.set(func(source *testTakeoutSource) { source.actErr = &sidecarTakeoutRefusal{id: SidecarTakeoutErrorTyped} })
		screen.Begin("yes")
		if snapshot = screen.shows(`begin /disk|/disk false "yes" false`); snapshot.ErrorId != SidecarTakeoutErrorTyped || !snapshot.CanBegin {
			t.Fatalf("another word: %+v", snapshot)
		}
		screen.source.set(func(source *testTakeoutSource) { source.actErr = nil })
		screen.Begin("takeout")
		if snapshot = screen.shows(`begin /disk|/disk false "takeout" false`); snapshot.StateId != SidecarTakeoutStateRunning || snapshot.ErrorId != "" {
			t.Fatalf("the word: %+v", snapshot)
		}
	})
}

// A phone's app asks for the unlock, or says that there is none to ask for. The system's picker hides the page, which keeps
// what was chosen; a new page begins without logins.
func TestSidecarTakeoutOnAPhone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTakeout(t, ownerCtx)
		screen.source.set(func(source *testTakeoutSource) {
			source.where = sidecarTakeoutHost{partByteCount: 1000, appUnlocks: true}
		})
		// before the page is there
		screen.SetLogins(false)
		screen.Measure()
		screen.shows("")
		screen.Start()
		snapshot := screen.shows("measure")
		if !snapshot.AsksDeviceUnlock || snapshot.AsksWord != "" || snapshot.PartByteCount != 1000 || snapshot.StateId != SidecarTakeoutStateReady {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.SetLogins(true)
		screen.Stop()
		screen.ChoosePlace("content://tree/7", "Card")
		sidecarViewSettle()
		screen.Start()
		sidecarViewSettle()
		if snapshot = screen.GetSnapshot(); !snapshot.Logins || snapshot.Place != "content://tree/7" || snapshot.PlaceName != "Card" || !snapshot.CanBegin {
			t.Fatalf("back from the picker it is %+v", snapshot)
		}
		screen.source.take()

		screen.CannotUnlock()
		snapshot = screen.shows("room content://tree/7 false")
		if snapshot.AsksDeviceUnlock || snapshot.AsksWord != "takeout" || snapshot.CanLogins || snapshot.Logins {
			t.Fatalf("without an unlock it is %+v", snapshot)
		}
		screen.Begin("takeout")
		screen.shows(`begin content://tree/7|Card false "takeout" true`)
	})
}

// A stopped copy goes on where it is or in the folder that was picked for it, and says why it stopped. One that can't go on
// from here is only let go of.
func TestSidecarTakeoutGoesOn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTakeout(t, ownerCtx)
		screen.source.set(func(source *testTakeoutSource) {
			source.acting(source)
			source.stands.State, source.stands.Problem = sidecar.TakeoutStopped, sidecar.TakeoutProblemFolderGone
			source.stands.Copy.Logins = true
		})
		screen.Start()
		snapshot := screen.shows("")
		if snapshot.StateId != SidecarTakeoutStateStopped || !snapshot.CanGoOn || snapshot.CanBegin || snapshot.ErrorId != SidecarTakeoutErrorFolderGone || snapshot.Place != "/disk" {
			t.Fatalf("it is %+v", snapshot)
		}
		connect.AssertEqual(t, testTakeoutParts(snapshot), "files mail logins -old_versions")
		screen.GoOn("/again", "", "")
		if snapshot = screen.shows(`go on /again| ""`); snapshot.StateId != SidecarTakeoutStateRunning || snapshot.CanGoOn {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.GoOn("", "", "")
		screen.Cancel()
		if snapshot = screen.shows("cancel"); snapshot.StateId != SidecarTakeoutStateStopped || !snapshot.CanGoOn {
			t.Fatalf("cancelled it is %+v", snapshot)
		}

		screen.source.set(func(source *testTakeoutSource) { source.stays = true })
		screen.source.changed()
		if snapshot = screen.shows(""); snapshot.CanGoOn {
			t.Fatalf("a page's of another Worker is %+v", snapshot)
		}
		screen.GoOn("", "", "")
		screen.ClearDone()
		screen.ClearStopped()
		if snapshot = screen.shows("clear stopped"); snapshot.StateId != SidecarTakeoutStateReady || snapshot.ErrorId != "" {
			t.Fatalf("let go of it is %+v", snapshot)
		}
	})
}

// ur.io's page is told of the file that waits, and says that it saved it. It never has the logins, whatever the core says.
func TestSidecarTakeoutOfAPage(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestTakeout(t, ownerCtx)
		screen.source.set(func(source *testTakeoutSource) { source.where = sidecarTakeoutHost{partByteCount: 256, noLogins: true} })
		screen.Start()
		screen.Measure()
		// the count and the folder's room are two reads, and the person picks once the page has read
		screen.shows("measure")
		screen.ChoosePlace("picked", "Copies")
		screen.SetLogins(true)
		if snapshot := screen.shows("room picked false"); snapshot.CanLogins || snapshot.Logins || snapshot.PlaceName != "Copies" {
			t.Fatalf("it is %+v", snapshot)
		}
		screen.Begin("")
		if snapshot := screen.shows(`begin picked|Copies false "" false`); snapshot.Place != "" {
			t.Fatalf("a page's copy is at %q", snapshot.Place)
		}
		screen.source.set(func(source *testTakeoutSource) {
			source.file = &SidecarTakeoutFile{Key: "page-file-1", Path: "ur-takeout/ur-takeout-001.zip", Number: 1, ByteCount: 200}
		})
		screen.source.changed()
		snapshot := screen.shows("")
		if snapshot.WaitingFile == nil {
			t.Fatalf("it is %+v", snapshot)
		}
		connect.AssertEqual(t, *snapshot.WaitingFile, SidecarTakeoutFile{Key: "page-file-1", Path: "ur-takeout/ur-takeout-001.zip", Number: 1, ByteCount: 200})
		screen.FileSaved("page-file-1")
		if snapshot = screen.shows("saved page-file-1"); snapshot.WaitingFile != nil {
			t.Fatalf("saved it still waits: %+v", snapshot.WaitingFile)
		}
	})
}

// Every reason of the core is one that the page knows, and no failure is silent.
func TestSidecarTakeoutErrors(t *testing.T) {
	for problem, want := range map[sidecar.TakeoutProblem]string{
		sidecar.TakeoutProblemNone: "", sidecar.TakeoutProblemWord: "", sidecar.TakeoutProblemFolder: SidecarTakeoutErrorFolder,
		sidecar.TakeoutProblemFolderGone: SidecarTakeoutErrorFolderGone, sidecar.TakeoutProblemFolderOther: SidecarTakeoutErrorFolderOther,
		sidecar.TakeoutProblemNoRoom: SidecarTakeoutErrorNoRoom, sidecar.TakeoutProblemNetwork: SidecarTakeoutErrorNetwork,
		sidecar.TakeoutProblemLocked: SidecarTakeoutErrorLocked, sidecar.TakeoutProblemBusy: SidecarTakeoutErrorBusy,
		sidecar.TakeoutProblemTyped: SidecarTakeoutErrorTyped, sidecar.TakeoutProblemUnlock: SidecarTakeoutErrorUnlock,
		sidecar.TakeoutProblemPersonOnly: SidecarTakeoutErrorPersonOnly, sidecar.TakeoutProblemUnavailable: SidecarTakeoutErrorUnavailable,
		sidecar.TakeoutProblemFailed: SidecarTakeoutErrorFailed, "a later one": SidecarTakeoutErrorFailed,
	} {
		if got := sidecarTakeoutErrorOfProblem(problem); got != want {
			t.Errorf("%q is %q, want %q", problem, got, want)
		}
	}
	for err, want := range map[error]string{
		errors.New("no answer"): SidecarTakeoutErrorFailed, errSidecarViewUnavailable: SidecarTakeoutErrorUnavailable, errSidecarTakeoutAsksWord: "",
		sidecarTakeoutRefusalOf(&sidecar.TakeoutError{Problem: sidecar.TakeoutProblemBusy}): SidecarTakeoutErrorBusy,
		sidecarTakeoutRefusalOf(&sidecar.TakeoutError{Problem: sidecar.TakeoutProblemWord}): "",
	} {
		if got := sidecarTakeoutErrorOf(err); got != want {
			t.Errorf("%v is %q, want %q", err, got, want)
		}
	}
	for word, want := range map[string]error{"": errSidecarTakeoutAsksWord, " Takeout ": nil, "takeout": nil} {
		consent, err := sidecarTakeoutTyped(word)
		if !errors.Is(err, want) || want == nil && consent != sidecar.TakeoutConsentWord {
			t.Errorf("%q is %q, %v", word, consent, err)
		}
	}
	if _, err := sidecarTakeoutTyped("yes"); sidecarTakeoutErrorOf(err) != SidecarTakeoutErrorTyped {
		t.Errorf("another word: %v", err)
	}
}

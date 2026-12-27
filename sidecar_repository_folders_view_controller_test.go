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

// A repository's rules as a test says them, counting what is asked. Safe for concurrent use.
type testFoldersSource struct {
	stateLock sync.Mutex
	calls     []string
	reading   sidecarFoldersReading
	readErr   error
	names     map[string][]string
	actErr    error
	actDelay  time.Duration
	left      int
	changed   func()
}

func (self *testFoldersSource) set(change func(source *testFoldersSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testFoldersSource) take() string {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	calls := strings.Join(self.calls, ", ")
	self.calls = nil
	return calls
}

func (self *testFoldersSource) tell() {
	self.stateLock.Lock()
	changed := self.changed
	self.stateLock.Unlock()
	if changed != nil {
		changed()
	}
}

func (self *testFoldersSource) follow(changed func()) Sub {
	self.set(func(source *testFoldersSource) { source.changed = changed })
	return newSub(func() { self.set(func(source *testFoldersSource) { source.changed = nil }) })
}

func (self *testFoldersSource) read(ctx context.Context, repoId string) (*sidecarFoldersReading, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.readErr != nil {
		return nil, self.readErr
	}
	reading := self.reading
	return &reading, nil
}

func (self *testFoldersSource) folders(ctx context.Context, repoId string, path string) (*sidecarFoldersListing, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if self.names == nil {
		return nil, errSidecarViewUnavailable
	}
	return &sidecarFoldersListing{names: slices.Clone(self.names[path])}, nil
}

func (self *testFoldersSource) act(ctx context.Context, call string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, call)
	delay, err := self.actDelay, self.actErr
	self.stateLock.Unlock()
	if 0 < delay {
		if err := sidecarViewWait(ctx, delay); err != nil {
			return err
		}
	}
	return err
}

func (self *testFoldersSource) save(ctx context.Context, saving sidecarFoldersSaving) error {
	return self.act(ctx, strings.TrimSpace(fmt.Sprintf("%s %s at %d %s", saving.actId, saving.whoKey, saving.at, strings.Join(saving.folders, " "))))
}

func (self *testFoldersSource) putBack(ctx context.Context, repoId string) (int, int, error) {
	return 2, self.left, self.act(ctx, "put back")
}

func (self *testFoldersSource) reset(ctx context.Context, repoId string, branchKey string) error {
	return self.act(ctx, "reset "+branchKey)
}

type testFoldersListener struct {
	changed func()
}

func (self *testFoldersListener) RepositoryFoldersChanged() {
	self.changed()
}

type testFoldersScreen struct {
	*SidecarRepositoryFoldersViewController
	t      *testing.T
	source *testFoldersSource
	app    *sidecarTestApp[SidecarRepositoryFoldersSnapshot]
}

func testFoldersPerson(key string, writesId string, whyId string, folders ...string) *SidecarFoldersPerson {
	list := NewStringList()
	list.addAll(folders...)
	return &SidecarFoldersPerson{Key: key, Name: key + "@example.com", WritesId: writesId, WhyId: whyId, Folders: list}
}

func testFoldersRule(kindId string, key string, folders ...string) *SidecarFoldersRule {
	list := NewStringList()
	list.addAll(folders...)
	return &SidecarFoldersRule{Key: key, Who: &SidecarFoldersWho{Key: key, KindId: kindId, Name: key}, Everywhere: len(folders) == 0, Folders: list}
}

// Ana may change design alone, Ben everything, and Cleo only reads; an admin's device sees it.
func testFoldersHeld() sidecarFoldersReading {
	return sidecarFoldersReading{
		stateId: SidecarFoldersHeld, canChange: true, at: 7, othersWrite: true, canMakeRepository: true,
		rules: []*SidecarFoldersRule{testFoldersRule(SidecarFoldersWhoPerson, "ana", "design/icons", "notes"), testFoldersRule(SidecarFoldersWhoTag, "ci", "build")},
		people: []*SidecarFoldersPerson{
			testFoldersPerson("ana", SidecarFoldersWritesSome, SidecarFoldersWhyRule, "design/icons", "notes"),
			testFoldersPerson("ben", SidecarFoldersWritesAll, SidecarFoldersWhyOthers),
			testFoldersPerson("cleo", SidecarFoldersWritesNone, SidecarFoldersWhyReads),
		},
		choices: []*SidecarFoldersWho{
			{Key: "ana", KindId: SidecarFoldersWhoPerson, Name: "ana"}, {Key: "ben", KindId: SidecarFoldersWhoPerson, Name: "ben"},
			{Key: "design", KindId: SidecarFoldersWhoRole, Name: "Design", PeopleCount: 2},
			{Key: "owner", KindId: SidecarFoldersWhoRole, RoleId: "owner", CanChangeRules: true},
		},
	}
}

func openTestFolders(t *testing.T, ownerCtx context.Context, reading sidecarFoldersReading) *testFoldersScreen {
	source := &testFoldersSource{reading: reading, names: map[string][]string{"": {"build", "design", "notes"}, "design": {"icons", "photos"}}}
	self := &testFoldersScreen{
		SidecarRepositoryFoldersViewController: newSidecarRepositoryFoldersViewController(ownerCtx, source, &testSessionsMember{}, defaultSidecarRepositoryFoldersSettings()),
		t:                                      t,
		source:                                 source,
	}
	self.app = &sidecarTestApp[SidecarRepositoryFoldersSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarRepositoryFoldersSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarRepositoryFoldersSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testFoldersListener{changed: self.app.changed})
	self.app.read()
	self.OpenPage("repo", "Website")
	self.Start()
	return self
}

// Fails unless the source was asked calls.
func (self *testFoldersScreen) shows(calls string) *SidecarRepositoryFoldersSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	if asked := self.source.take(); asked != calls {
		self.t.Fatalf("the source was asked %q, not %q", asked, calls)
	}
	return self.app.read()
}

// In every state that shows rules, and in the sheet, the first sentence is that whoever has access reads all of it.
func TestSidecarRepositoryFoldersSayThatEverybodyReads(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		free := testFoldersHeld()
		free.stateId, free.at, free.rules = SidecarFoldersFree, 0, nil
		for _, reading := range []sidecarFoldersReading{free, testFoldersHeld()} {
			for _, othersWrite := range []bool{true, false} {
				reading.othersWrite = othersWrite
				screen := openTestFolders(t, ownerCtx, reading)
				if notes := screen.shows("").NoteIds; notes.Len() == 0 || notes.Get(0) != SidecarFoldersNoteReadsAll {
					t.Errorf("%s says %v", reading.stateId, notes.getAll())
				}
				screen.StartRule()
				sheet := screen.shows("").Sheet
				if sheet == nil || sheet.NoteIds.Get(0) != SidecarFoldersNoteReadsAll {
					t.Fatalf("%s: the sheet is %+v", reading.stateId, sheet)
				}
				for whoKey, want := range map[string][]string{
					"ana":    {SidecarFoldersNoteReadsAll, SidecarFoldersNoteAgents, SidecarFoldersNoteServers},
					"design": {SidecarFoldersNoteReadsAll, SidecarFoldersNoteRoleFollows, SidecarFoldersNoteAgents, SidecarFoldersNoteServers},
					"owner":  {SidecarFoldersNoteReadsAll, SidecarFoldersNoteRoleFollows, SidecarFoldersNoteAgents, SidecarFoldersNoteServers, SidecarFoldersNoteChangesRules},
				} {
					screen.SetWho(sheet.Id, whoKey)
					want = append(want, sidecarFoldersOthersNote(othersWrite))
					if notes := screen.shows("").Sheet.NoteIds.getAll(); !slices.Equal(notes, want) {
						t.Errorf("about %s the sheet says %v, not %v", whoKey, notes, want)
					}
				}
			}
		}
	})
}

// Before the rules were read, and where the read fails, the page says it too.
func TestSidecarRepositoryFoldersSayItBeforeTheRead(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestFolders(t, ownerCtx, testFoldersHeld())
		says := func(when string, read string) {
			t.Helper()
			snapshot := screen.GetSnapshot()
			if notes := snapshot.NoteIds.getAll(); snapshot.Read.State != read || !slices.Equal(notes, []string{SidecarFoldersNoteReadsAll}) {
				t.Errorf("%s, %s: %v", when, snapshot.Read.State, notes)
			}
		}
		says("before the read", SidecarReadLoading)
		screen.shows("")
		screen.source.set(func(source *testFoldersSource) { source.readErr = &sidecarReadError{state: SidecarReadUnavailable} })
		screen.OpenPage("other", "Shop")
		screen.shows("")
		says("after a failed read", SidecarReadUnavailable)
	})
}

// A rule is made from a picked and a written folder, sent once however often they press, on the rules that the person saw.
func TestSidecarRepositoryFoldersMakeARule(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestFolders(t, ownerCtx, testFoldersHeld())
		if snapshot := screen.shows(""); !snapshot.CanStart || snapshot.Rules.Len() != 2 || !snapshot.OffersRepository || snapshot.PersonCount != 3 {
			t.Fatalf("the page is %+v", snapshot)
		}
		screen.StartRuleFor("/design/")
		snapshot := screen.shows("")
		sheet := snapshot.Sheet
		if sheet == nil || !sheet.IsNew || sheet.CanSave || snapshot.CanStart || !slices.Equal(sheet.Folders.getAll(), []string{"design"}) ||
			!slices.Equal(sheet.Browse.Names.getAll(), []string{"build", "design", "notes"}) || sheet.Choices.Len() != 4 {
			t.Fatalf("the sheet is %+v", sheet)
		}
		screen.SetWhoQuery(sheet.Id, "BE")
		screen.BrowseTo(sheet.Id, "design")
		sheet = screen.shows("").Sheet
		if sheet.Choices.Len() != 1 || sheet.Browse.Path != "design" || !slices.Equal(sheet.Browse.Names.getAll(), []string{"icons", "photos"}) {
			t.Fatalf("looking for somebody and into a folder: %+v, %+v", sheet.Choices.getAll(), sheet.Browse)
		}
		screen.SetWho(sheet.Id, "ben")
		for path, errorId := range map[string]string{
			"design/icons": SidecarFoldersPathTwice, "": SidecarFoldersPathName, "a//b": SidecarFoldersPathName, "a/../b": SidecarFoldersPathName,
			strings.Repeat("a/", 33): SidecarFoldersPathDeep,
		} {
			screen.AddFolder(sheet.Id, path)
			if sheet := screen.shows("").Sheet; sheet.PathErrorId != errorId || sheet.Folders.Len() != 1 {
				t.Errorf("%q: %q, not %q, and %v", path, sheet.PathErrorId, errorId, sheet.Folders.getAll())
			}
		}
		screen.AddFolder(sheet.Id, " new/place/ ")
		if sheet := screen.shows("").Sheet; !sheet.CanSave || sheet.PathErrorId != "" || !slices.Equal(sheet.Folders.getAll(), []string{"design", "new/place"}) {
			t.Fatalf("with a folder that isn't there: %+v", sheet)
		}
		// somebody else changes the rules while the sheet is open
		screen.source.set(func(source *testFoldersSource) { source.reading.at, source.actDelay = 8, 10*time.Second })
		screen.source.tell()
		screen.shows("")
		screen.SaveRule(sheet.Id)
		screen.SaveRule(sheet.Id)
		screen.CloseSheet()
		time.Sleep(time.Second)
		if snapshot := screen.GetSnapshot(); snapshot.Sheet == nil || snapshot.Sheet.StateId != SidecarTeamStepSending || snapshot.Sheet.CanSave || snapshot.CanLift {
			t.Fatalf("while it is sent: %+v", snapshot.Sheet)
		}
		snapshot = screen.shows("save ben at 7 design new/place")
		if snapshot.Sheet != nil || snapshot.Notice == nil || snapshot.Notice.ActId != SidecarFoldersActSave || snapshot.Notice.ErrorId != "" || snapshot.Notice.Who.Key != "ben" {
			t.Fatalf("once it was sent: %+v, %+v", snapshot.Sheet, snapshot.Notice)
		}
	})
}

// A change of somebody else's since the sheet opened is told, and the next press is built on the rules that show then.
// Without an answer the sheet closes, so that nothing is sent twice.
func TestSidecarRepositoryFoldersTellWhatDidNotWork(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestFolders(t, ownerCtx, testFoldersHeld())
		screen.shows("")
		screen.EditRule("ana")
		sheet := screen.shows("").Sheet
		if sheet == nil || sheet.IsNew || sheet.CanSave || sheet.Choices.Len() != 0 {
			t.Fatalf("a rule to change: %+v", sheet)
		}
		screen.RemoveFolder(sheet.Id, "notes")
		screen.source.set(func(source *testFoldersSource) {
			source.reading.at, source.actErr = 8, &sidecarFoldersError{id: SidecarFoldersErrorMoved}
		})
		screen.SaveRule(sheet.Id)
		if sheet := screen.shows("save ana at 7 design/icons").Sheet; sheet == nil || sheet.StateId != SidecarTeamStepFailed || sheet.ErrorId != SidecarFoldersErrorMoved || !sheet.CanSave {
			t.Fatalf("after somebody else's change: %+v", sheet)
		}
		screen.source.set(func(source *testFoldersSource) { source.actErr = &sidecarFoldersError{id: SidecarFoldersErrorUnsure} })
		screen.SaveRule(sheet.Id)
		if snapshot := screen.shows("save ana at 8 design/icons"); snapshot.Sheet != nil || snapshot.Notice == nil || snapshot.Notice.ErrorId != SidecarFoldersErrorUnsure {
			t.Fatalf("without an answer: %+v, %+v", snapshot.Sheet, snapshot.Notice)
		}
		screen.DismissNotice()
		if snapshot := screen.shows(""); snapshot.Notice != nil {
			t.Fatalf("the notice stays: %+v", snapshot.Notice)
		}
	})
}

// What takes something away asks first, does it once, and answers a no with nothing.
func TestSidecarRepositoryFoldersAskFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		reading := testFoldersHeld()
		reading.branches = []*SidecarFoldersBranch{
			{Key: "main", Name: "main", StateId: SidecarFoldersBranchStopped, CanReset: true}, {Key: "theirs", Name: "theirs", StateId: SidecarFoldersBranchStopped},
			{Key: "fine", Name: "fine", StateId: SidecarFoldersBranchHeld},
		}
		screen := openTestFolders(t, ownerCtx, reading)
		screen.shows("")
		for actId, act := range map[string]struct {
			ask   func()
			calls string
		}{
			SidecarFoldersActRemove:    {func() { screen.AskRemove("ana") }, "remove ana at 7"},
			SidecarFoldersActLift:      {func() { screen.AskLift() }, "lift  at 7"},
			SidecarFoldersActOthersOff: {func() { screen.AskOthersWrite(false) }, "others_off  at 7"},
			SidecarFoldersActReset:     {func() { screen.AskReset("main") }, "reset main"},
		} {
			act.ask()
			snapshot := screen.shows("")
			if snapshot.Question == nil || snapshot.Question.ActId != actId || snapshot.CanStart || !snapshot.OthersWrite {
				t.Fatalf("%s asks %+v", actId, snapshot.Question)
			}
			screen.CancelQuestion()
			screen.ConfirmQuestion(snapshot.Question.Id)
			if snapshot := screen.shows(""); snapshot.Question != nil {
				t.Fatalf("%s after a no: %+v", actId, snapshot.Question)
			}
			act.ask()
			questionId := screen.shows("").Question.Id
			screen.ConfirmQuestion(questionId - 1)
			screen.ConfirmQuestion(questionId)
			screen.ConfirmQuestion(questionId)
			if snapshot := screen.shows(act.calls); snapshot.Notice == nil || snapshot.Notice.ActId != actId || snapshot.Notice.ErrorId != "" {
				t.Fatalf("%s says %+v", actId, snapshot.Notice)
			}
		}
		// nothing to ask: it is on, it isn't stopped, this person can't, nobody has that rule
		for _, ask := range []func(){
			func() { screen.AskOthersWrite(true) }, func() { screen.AskReset("fine") }, func() { screen.AskReset("theirs") }, func() { screen.AskRemove("ben") },
		} {
			ask()
			if snapshot := screen.shows(""); snapshot.Question != nil {
				t.Errorf("it asks %+v", snapshot.Question)
			}
		}
	})
}

// A branch that this person can set back never says that somebody else has to, also while another act runs.
func TestSidecarRepositoryFoldersWhileAnActRuns(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		reading := testFoldersHeld()
		reading.breachCount, reading.canPutBack = 2, true
		reading.branches = []*SidecarFoldersBranch{
			{Key: "main", StateId: SidecarFoldersBranchStopped, CanReset: true}, {Key: "theirs", StateId: SidecarFoldersBranchStopped},
		}
		screen := openTestFolders(t, ownerCtx, reading)
		screen.shows("")
		screen.source.set(func(source *testFoldersSource) { source.actDelay, source.left = 10*time.Second, 1 })
		screen.PutBack()
		screen.PutBack()
		time.Sleep(time.Second)
		snapshot := screen.GetSnapshot()
		if main, theirs := snapshot.Branches.Get(0), snapshot.Branches.Get(1); main.CanReset || main.ResetElsewhere || theirs.CanReset || !theirs.ResetElsewhere {
			t.Errorf("while files are put back: %+v, %+v", main, theirs)
		}
		if !snapshot.IsPuttingBack || snapshot.CanPutBack || snapshot.CanStart || snapshot.CanLift || snapshot.CanSetOthers {
			t.Errorf("while files are put back: %+v", snapshot)
		}
		snapshot = screen.shows("put back")
		if !snapshot.Branches.Get(0).CanReset || snapshot.Notice == nil || snapshot.Notice.Count != 2 || snapshot.Notice.LeftCount != 1 {
			t.Errorf("after it: %+v, %+v", snapshot.Branches.Get(0), snapshot.Notice)
		}
	})
}

// A folder's page says who may change all of it, who a part, and what holds for servers.
func TestSidecarRepositoryFoldersOneFolder(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		screen := openTestFolders(t, ownerCtx, testFoldersHeld())
		screen.shows("")
		names := func(people *SidecarFoldersPersonList) string {
			keys := []string{}
			for _, person := range people.getAll() {
				keys = append(keys, strings.TrimSpace(person.Key+" "+strings.Join(person.Folders.getAll(), " ")))
			}
			return strings.Join(keys, ", ")
		}
		for path, want := range map[string][3]string{
			"":             {"ben", "ana design/icons notes", "ci"},
			"design":       {"ben", "ana design/icons", ""},
			"design/icons": {"ana design/icons notes, ben", "", ""},
			"build/linux":  {"ben", "", "ci"},
		} {
			screen.OpenFolder(path)
			folder := screen.shows("").Folder
			if folder == nil || folder.Path != path || folder.Everybody != (path == "design/icons") || names(folder.Writers) != want[0] || names(folder.Partly) != want[1] {
				t.Errorf("%q: %+v, %s; %s", path, folder, names(folder.Writers), names(folder.Partly))
			}
			if rules := folder.Rules; rules.Len() != 0 && rules.Get(0).Key != want[2] || (rules.Len() == 0) != (want[2] == "") {
				t.Errorf("%q: %d rules", path, rules.Len())
			}
		}
		screen.source.set(func(source *testFoldersSource) { source.names = nil })
		screen.OpenFolder("notes")
		if folder := screen.shows("").Folder; folder.Browse.ReadId != SidecarReadUnavailable {
			t.Errorf("folders that can't be listed: %+v", folder.Browse)
		}
		screen.CloseFolder()
		if snapshot := screen.shows(""); snapshot.Folder != nil {
			t.Errorf("the folder stays open: %+v", snapshot.Folder)
		}
	})
}

// Rules that this device can't read, a person who can't change them, and rules that are used up offer nothing.
func TestSidecarRepositoryFoldersOfferNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		for name, change := range map[string]func(reading *sidecarFoldersReading){
			"waiting":  func(reading *sidecarFoldersReading) { reading.stateId = SidecarFoldersWaiting },
			"update":   func(reading *sidecarFoldersReading) { reading.stateId = SidecarFoldersUpdate },
			"no admin": func(reading *sidecarFoldersReading) { reading.canChange = false },
			"full":     func(reading *sidecarFoldersReading) { reading.full = true },
		} {
			reading := testFoldersHeld()
			change(&reading)
			screen := openTestFolders(t, ownerCtx, reading)
			screen.shows("")
			screen.StartRule()
			screen.EditRule("ana")
			screen.AskLift()
			screen.UpdateRoles()
			if snapshot := screen.shows(""); snapshot.CanStart || snapshot.CanLift || snapshot.CanSetOthers || snapshot.Sheet != nil || snapshot.Question != nil {
				t.Errorf("%s: %+v", name, snapshot)
			}
		}
	})
}

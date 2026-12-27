//go:build !ios_extension && (!js || sidecar_page)

package sdk

import (
	"context"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The changes that weren't sent as a test says them. Safe for concurrent use.
type testUnsentSource struct {
	stateLock sync.Mutex
	calls     []string
	entries   []*sidecarUnsentEntry
	stands    sidecarUnsentStanding
	noContent bool
	content   string
	files     []string
	taken     *sidecarUnsentTaken
	// what the next read, save and choice fail with
	err     error
	delay   time.Duration
	changed func()
}

func (self *testUnsentSource) set(change func(source *testUnsentSource)) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change(self)
}

func (self *testUnsentSource) call(ctx context.Context, words ...string) error {
	self.stateLock.Lock()
	self.calls = append(self.calls, strings.Join(words, " "))
	delay := self.delay
	self.stateLock.Unlock()
	if err := sidecarViewWait(ctx, delay); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.err
}

func (self *testUnsentSource) follow(ctx context.Context, changed func()) {
	self.set(func(source *testUnsentSource) { source.changed = changed })
	changed()
}

func (self *testUnsentSource) standing() sidecarUnsentStanding {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.stands
}

func (self *testUnsentSource) list(ctx context.Context) ([]*sidecarUnsentEntry, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.calls = append(self.calls, "list")
	return slices.Clone(self.entries), nil
}

func (self *testUnsentSource) repositoryNames(ctx context.Context) map[string]string {
	return map[string]string{"repo": "letters"}
}

func (self *testUnsentSource) agentNames(ctx context.Context) map[string]string {
	return map[string]string{"agent": "fix"}
}

func (self *testUnsentSource) canRead() bool {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return !self.noContent
}

func (self *testUnsentSource) read(ctx context.Context, key string, sideId string, version uint64, maxByteCount int64, out io.Writer) error {
	if err := self.call(ctx, "read", key, sideId, strconv.FormatUint(version, 10)); err != nil {
		return err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	if maxByteCount != 0 && maxByteCount < int64(len(self.content)) {
		return errSidecarUnsentTooLarge
	}
	_, err := io.WriteString(out, self.content)
	return err
}

func (self *testUnsentSource) saveTo(ctx context.Context, key string, directory string) ([]string, error) {
	if err := self.call(ctx, "save", key, directory); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.files, nil
}

func (self *testUnsentSource) take(ctx context.Context, key string, takeId string, version *uint64) (*sidecarUnsentTaken, error) {
	shown := "none"
	if version != nil {
		shown = strconv.FormatUint(*version, 10)
	}
	if err := self.call(ctx, "take", key, takeId, shown); err != nil {
		return nil, err
	}
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	// the core's row goes with the choice
	self.entries = slices.DeleteFunc(slices.Clone(self.entries), func(entry *sidecarUnsentEntry) bool { return entry.key == key })
	return self.taken, nil
}

// A file changed on both sides.
func testUnsentChanged(key string) *sidecarUnsentEntry {
	return &sidecarUnsentEntry{
		key: key, repositoryId: "repo", path: "letters/kim.txt", reason: SidecarUnsentReasonChanged, code: "PATH_CONFLICT",
		choices: []string{SidecarUnsentTakeMine, SidecarUnsentTakeTheirs, SidecarUnsentTakeBoth}, madeMillis: 5, byteCount: 4,
		theirs: &sidecarUnsentTheirs{version: 12, timeMillis: 7, deviceName: "nas"},
	}
}

// One that the storage refused for good.
func testUnsentRefused(key string, reason string) *sidecarUnsentEntry {
	return &sidecarUnsentEntry{
		key: key, repositoryId: "other", path: "plan.md", reason: reason, code: "SCOPE", choices: []string{SidecarUnsentTakeDelete}, madeMillis: 6,
		byteCount: 9, agentId: "agent",
	}
}

type testUnsentListener struct {
	changed func()
}

func (self *testUnsentListener) UnsentChangesChanged() {
	self.changed()
}

type testUnsentScreen struct {
	*SidecarUnsentChangesViewController
	t      *testing.T
	source *testUnsentSource
	app    *sidecarTestApp[SidecarUnsentChangesSnapshot]
}

func openTestUnsent(t *testing.T, ownerCtx context.Context, source *testUnsentSource) *testUnsentScreen {
	self := &testUnsentScreen{t: t, source: source}
	settings := defaultSidecarUnsentChangesSettings()
	settings.PageCount, settings.PreviewMaxByteCount = 2, 16
	self.SidecarUnsentChangesViewController = newSidecarUnsentChangesViewController(ownerCtx, &testSessionsMember{}, source, settings)
	self.app = &sidecarTestApp[SidecarUnsentChangesSnapshot]{
		t:         t,
		since:     func(version int64) *SidecarUnsentChangesSnapshot { return self.GetSnapshot() },
		versionOf: func(snapshot *SidecarUnsentChangesSnapshot) int64 { return snapshot.Version },
	}
	self.AddListener(&testUnsentListener{changed: self.app.changed})
	self.app.read()
	self.Start()
	return self
}

// The list now, once the source was asked exactly these, in this order.
func (self *testUnsentScreen) asked(expected ...string) *SidecarUnsentChangesSnapshot {
	self.t.Helper()
	sidecarViewSettle()
	self.app.checkGiven()
	self.source.set(func(source *testUnsentSource) {
		if !slices.Equal(source.calls, expected) {
			self.t.Errorf("the core was asked %q, not %q", source.calls, expected)
		}
		source.calls = nil
	})
	snapshot, _ := self.app.lastSnapshot()
	return snapshot
}

func (self *testUnsentScreen) row(snapshot *SidecarUnsentChangesSnapshot, key string) *SidecarUnsentChange {
	self.t.Helper()
	for _, row := range snapshot.Rows.getAll() {
		if row.Key == key {
			return row
		}
	}
	self.t.Fatalf("no row %s: %s", key, sidecarTestJson(self.t, snapshot))
	return nil
}

// Each choice of a row as "take name ask", with "!" where it loses something.
func testUnsentChoices(row *SidecarUnsentChange) string {
	choices := []string{}
	for _, choice := range row.Choices.getAll() {
		loses := ""
		if choice.Loses {
			loses = "!"
		}
		choices = append(choices, choice.TakeId+" "+choice.NameId+" "+choice.AskId+loses)
	}
	return strings.Join(choices, ", ")
}

func TestSidecarUnsentChangesOfferTheCoresChoicesAlone(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		changed := func(change func(entry *sidecarUnsentEntry)) *sidecarUnsentEntry {
			entry := testUnsentChanged("file")
			change(entry)
			return entry
		}
		for _, each := range []struct {
			entry   *sidecarUnsentEntry
			choices string
		}{
			{testUnsentChanged("file"), "mine keep_mine theirs_kept, theirs take_theirs mine_lost!, both save_copy "},
			{changed(func(entry *sidecarUnsentEntry) { entry.theirs.versionless = true }), "mine keep_mine theirs_lost!, theirs take_theirs mine_lost!, both save_copy "},
			{changed(func(entry *sidecarUnsentEntry) { entry.theirs.removed = true }), "mine put_back put_back, theirs leave_deleted mine_lost!, both save_copy "},
			{changed(func(entry *sidecarUnsentEntry) { entry.removed, entry.choices = true, entry.choices[:2] }), "mine delete_file theirs_kept, theirs keep_file "},
			{changed(func(entry *sidecarUnsentEntry) { entry.theirs, entry.choices = nil, entry.choices[1:] }), "theirs take_theirs mine_lost_unseen!, both save_copy "},
			// a choice that this build doesn't know isn't offered
			{changed(func(entry *sidecarUnsentEntry) { entry.choices = []string{"merged", SidecarUnsentTakeTheirs} }), "theirs take_theirs mine_lost!"},
			{changed(func(entry *sidecarUnsentEntry) { entry.choices = nil }), ""},
			{testUnsentRefused("file", SidecarUnsentReasonNotAllowed), "delete delete mine_lost!"},
			{&sidecarUnsentEntry{key: "file", path: "a", reason: SidecarUnsentReasonNoRoom, choices: []string{SidecarUnsentTakeDelete}, removed: true}, "delete forget "},
		} {
			screen := openTestUnsent(t, ownerCtx, &testUnsentSource{entries: []*sidecarUnsentEntry{each.entry}})
			if choices := testUnsentChoices(screen.row(screen.asked("list"), "file")); choices != each.choices {
				t.Errorf("%+v, %+v: %q, not %q", each.entry, each.entry.theirs, choices, each.choices)
			}
			screen.Close()
		}
	})
}

func TestSidecarUnsentChangesShowWhatStands(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		away := testUnsentChanged("away")
		away.theirs, away.holderOffline = nil, true
		source := &testUnsentSource{entries: []*sidecarUnsentEntry{testUnsentChanged("both"), testUnsentRefused("late", "NEW_REASON"), away}, stands: sidecarUnsentStanding{count: 3}}
		screen := openTestUnsent(t, ownerCtx, source)
		snapshot := screen.asked("list")
		if snapshot.Read.State != SidecarReadContent || snapshot.List.Count != 2 || snapshot.List.TotalCount != 3 || !snapshot.List.HasOlder {
			t.Errorf("the first rows: %s", sidecarTestJson(t, snapshot))
		}
		both, late := screen.row(snapshot, "both"), screen.row(snapshot, "late")
		if both.FileName != "kim.txt" || both.FolderName != "letters" || both.RepositoryName != "letters" || both.Mine.ForAgent || !both.Mine.CanPreview ||
			both.Mine.ByteCount != 4 || both.Theirs == nil || both.Theirs.DeviceName != "nas" || both.Theirs.ByteCount != -1 || !both.Theirs.CanPreview ||
			!both.CanSave || both.Task != nil {
			t.Errorf("a file that changed there too: %s", sidecarTestJson(t, both))
		}
		if late.FolderName != "" || late.RepositoryName != "" || late.RepositoryId != "other" || late.ReasonId != SidecarUnsentReasonRefused || late.Code != "SCOPE" ||
			!late.Mine.ForAgent || late.Mine.AgentName != "fix" || late.Theirs != nil || late.TheirsMissingId != "" {
			t.Errorf("one refused for a reason that this build doesn't know: %s", sidecarTestJson(t, late))
		}
		screen.LoadMore()
		if row := screen.row(screen.asked(), "away"); row.Theirs != nil || row.TheirsMissingId != SidecarUnsentTheirsOffline {
			t.Errorf("one whose other version is away: %s", sidecarTestJson(t, row))
		}

		// the storage's other news ask nothing; its device's return does
		source.changed()
		screen.asked()
		source.set(func(source *testUnsentSource) { source.stands.holderReachable = true })
		source.changed()
		screen.asked("list")
		// over the daemon no version can be seen
		source.set(func(source *testUnsentSource) { source.noContent, source.entries = true, source.entries[:1] })
		screen.Refresh()
		if row := screen.row(screen.asked("list"), "both"); row.Mine.CanPreview || row.Theirs.CanPreview || !row.CanSave {
			t.Errorf("over the daemon: %s", sidecarTestJson(t, row))
		}
		screen.Preview("both", SidecarUnsentSideMine)
		if snapshot = screen.asked(); snapshot.Preview != nil {
			t.Errorf("a preview over the daemon: %s", sidecarTestJson(t, snapshot))
		}
		screen.Close()
	})
}

func TestSidecarUnsentChangeIsDecidedOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testUnsentSource{entries: []*sidecarUnsentEntry{testUnsentChanged("one"), testUnsentRefused("two", SidecarUnsentReasonNoRoom)},
			taken: &sidecarUnsentTaken{path: "letters/kim (copy).txt", queued: true}}
		screen := openTestUnsent(t, ownerCtx, source)
		shown := screen.row(screen.asked("list"), "one").Shown

		// what they were asked about is a version that isn't there any more
		source.set(func(source *testUnsentSource) {
			moved := testUnsentChanged("one")
			moved.theirs.version = 13
			source.entries = []*sidecarUnsentEntry{moved, source.entries[1]}
		})
		screen.Refresh()
		screen.asked("list")
		screen.Take("one", shown, SidecarUnsentTakeMine)
		row := screen.row(screen.asked(), "one")
		if row.Task == nil || row.Task.State != SidecarUnsentTaskRefused || row.Task.ErrorId != SidecarUnsentErrorMoved || row.Choices.Len() != 3 || row.Shown == shown {
			t.Errorf("a choice on an older version: %s", sidecarTestJson(t, row))
		}
		// and neither a choice that the row doesn't have nor a row that isn't there is made
		screen.Take("one", row.Shown, SidecarUnsentTakeDelete)
		screen.Take("none", row.Shown, SidecarUnsentTakeMine)
		screen.asked()

		for err, expected := range map[error]string{
			&sidecarUnsentRefusal{code: SidecarUnsentErrorMoved}:                                   "refused STORAGE_CONFLICT_MOVED",
			&sidecarUnsentRefusal{code: SidecarUnsentErrorWaits}:                                   "refused STORAGE_CONFLICT_WAITS",
			&sidecarUnsentRefusal{code: SidecarUnsentErrorOffline}:                                 "refused STORAGE_HOLDER_OFFLINE",
			&sidecarUnsentRefusal{code: "NEW_CODE"}:                                                "refused STORAGE_REFUSED",
			errors.New("the disk is full"):                                                         "refused STORAGE_REFUSED",
			errors.Join(errSidecarUnsentUnsure, context.DeadlineExceeded):                          "unknown ",
			errors.Join(errors.New("elsewhere"), &sidecarUnsentRefusal{sidecarUnsentErrorSettled}): "",
		} {
			source.set(func(source *testUnsentSource) { source.err = err })
			screen.Take("one", row.Shown, SidecarUnsentTakeTheirs)
			snapshot := screen.asked("take one theirs 13", "list")
			told := ""
			if task := screen.row(snapshot, "one").Task; task != nil {
				told = task.State + " " + task.ErrorId
			}
			if told != expected || snapshot.Answer != nil {
				t.Errorf("after %v: %q, %s", err, told, sidecarTestJson(t, snapshot))
			}
		}

		source.set(func(source *testUnsentSource) { source.err, source.delay = nil, 2*time.Minute })
		screen.Take("one", row.Shown, SidecarUnsentTakeBoth)
		// a second tap, and a save meanwhile, do nothing
		screen.Take("one", row.Shown, SidecarUnsentTakeTheirs)
		screen.SaveTo("one", "/tmp/here")
		if row = screen.row(screen.asked("take one both 13"), "one"); row.Task == nil || row.Task.State != SidecarUnsentTaskRunning || row.Choices.Len() != 0 {
			t.Errorf("while it runs: %s", sidecarTestJson(t, row))
		}
		time.Sleep(2 * time.Minute)
		snapshot := screen.asked("list")
		if snapshot.List.Count != 1 || snapshot.Answer == nil || snapshot.Answer.NameId != SidecarUnsentNameSaveCopy || snapshot.Answer.FileName != "kim.txt" ||
			snapshot.Answer.CopyName != "kim (copy).txt" || !snapshot.Answer.Waits {
			t.Errorf("once it is done: %s", sidecarTestJson(t, snapshot))
		}
		source.set(func(source *testUnsentSource) { source.delay, source.taken = 0, &sidecarUnsentTaken{} })
		// a refused change has no other version to name
		screen.Take("two", screen.row(snapshot, "two").Shown, SidecarUnsentTakeDelete)
		if snapshot = screen.asked("take two delete none", "list"); snapshot.Read.State != SidecarReadEmpty || snapshot.Answer.CopyName != "" || snapshot.Answer.Waits {
			t.Errorf("after the last: %s", sidecarTestJson(t, snapshot))
		}
		screen.DismissAnswer()
		if snapshot = screen.asked(); snapshot.Answer != nil {
			t.Errorf("an answer that was read: %s", sidecarTestJson(t, snapshot))
		}
		screen.Close()
	})
}

func TestSidecarUnsentChangeIsSavedAndSeen(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		removed := testUnsentRefused("removed", SidecarUnsentReasonFailed)
		removed.removed = true
		source := &testUnsentSource{entries: []*sidecarUnsentEntry{testUnsentChanged("one"), removed}, files: []string{"/there/kim (this device).txt", "/there/kim (storage).txt"}}
		screen := openTestUnsent(t, ownerCtx, source)
		if row := screen.row(screen.asked("list"), "removed"); row.CanSave || row.Mine.CanPreview {
			t.Errorf("a refused deletion: %s", sidecarTestJson(t, row))
		}
		screen.SaveTo("removed", "/there")
		screen.asked()
		screen.SaveTo("one", "/there")
		row := screen.row(screen.asked("save one /there"), "one")
		if row.Task == nil || row.Task.ActId != SidecarUnsentActSave || row.Task.State != SidecarUnsentTaskDone || !slices.Equal(row.Task.Files.getAll(), source.files) ||
			row.Choices.Len() != 3 {
			t.Errorf("a save, after which the choice is still to be made: %s", sidecarTestJson(t, row))
		}
		source.set(func(source *testUnsentSource) { source.err = &sidecarUnsentRefusal{code: SidecarUnsentErrorFolder} })
		screen.SaveTo("one", "/there")
		if row = screen.row(screen.asked("save one /there", "list"), "one"); row.Task == nil || row.Task.ErrorId != SidecarUnsentErrorFolder || row.Task.Files.Len() != 0 {
			t.Errorf("a folder that isn't there: %s", sidecarTestJson(t, row))
		}
		source.set(func(source *testUnsentSource) { source.err = nil })

		for content, expected := range map[string]string{
			"Dear \u202eKim\n": "text Dear Kim\n", "": "text ", "\x89PNG\x00": "other ", "a\xff": "other ", strings.Repeat("a", 17): "too_large ",
		} {
			source.set(func(source *testUnsentSource) { source.content = content })
			screen.Preview("one", SidecarUnsentSideTheirs)
			if preview := screen.asked("read one theirs 12").Preview; preview == nil || preview.State+" "+preview.Text != expected ||
				preview.Key != "one" || preview.SideId != SidecarUnsentSideTheirs || preview.ErrorId != "" {
				t.Errorf("a preview of %q: %s", content, sidecarTestJson(t, preview))
			}
		}
		screen.Preview("removed", SidecarUnsentSideMine)
		screen.asked()
		source.set(func(source *testUnsentSource) { source.err = &sidecarUnsentRefusal{code: SidecarUnsentErrorOffline} })
		screen.Preview("one", SidecarUnsentSideTheirs)
		if preview := screen.asked("read one theirs 12", "list").Preview; preview == nil || preview.State != SidecarUnsentPreviewFailed || preview.ErrorId != SidecarUnsentErrorOffline {
			t.Errorf("a version that is away: %s", sidecarTestJson(t, preview))
		}
		source.set(func(source *testUnsentSource) { source.err, source.content = nil, "Dear Kim" })
		screen.Preview("one", SidecarUnsentSideMine)
		if preview := screen.asked("read one mine 0").Preview; preview == nil || preview.Text != "Dear Kim" {
			t.Errorf("this device's own: %s", sidecarTestJson(t, preview))
		}
		// it goes with the version that it was of, and with the screen
		source.set(func(source *testUnsentSource) {
			moved := testUnsentChanged("one")
			moved.theirs.version = 13
			source.entries = []*sidecarUnsentEntry{moved}
		})
		screen.Refresh()
		if snapshot := screen.asked("list"); snapshot.Preview != nil {
			t.Errorf("a preview beside a newer version: %s", sidecarTestJson(t, snapshot))
		}
		screen.Preview("one", SidecarUnsentSideMine)
		screen.asked("read one mine 0")
		screen.Stop()
		if snapshot := screen.GetSnapshot(); snapshot.Preview != nil {
			t.Errorf("a preview past its screen: %s", sidecarTestJson(t, snapshot))
		}
		screen.Close()
	})
}

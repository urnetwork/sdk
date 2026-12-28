//go:build !ios_extension && (!js || sidecar_page)

package sdk

// "Restore from an export" over a store that stands in.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// The code of all zeros, which nobody has.
const testStorageRestoreWords = "abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon abandon about"

type testStorageRestoreSource struct {
	stateLock sync.Mutex
	changed   func()
	value     sidecarStorageRestoreReading
	export    *SidecarStorageRestoreExport
	// what an act answers after a second, and what it leaves
	err  error
	then func()
	// what was asked, how often a page's files and its own export were let go of, and how often what ran was cancelled
	acts    []string
	closes  int
	letGoes int
	cancels int
	// ends the act that reads the files
	stop context.CancelFunc
	// the export stays while the page is hidden, and a restore goes on when it closes, as in an app
	goesOn bool
	// a device that our servers refuse the end by until it is signed out, the zero value for none, and why that fails
	other   SidecarStorageOtherHolder
	lostErr error
	// how long a reading takes
	readWait time.Duration
}

func (self *testStorageRestoreSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testStorageRestoreSource) follow(ctx context.Context, changed func()) {
	self.set(func() { self.changed = changed })
}

func (self *testStorageRestoreSource) reading(ctx context.Context) (reading *sidecarStorageRestoreReading, err error) {
	wait := time.Duration(0)
	self.set(func() { wait = self.readWait })
	if err := sidecarViewWait(ctx, wait); err != nil {
		return nil, err
	}
	self.set(func() {
		value := self.value
		reading = &value
	})
	return
}

func (self *testStorageRestoreSource) act(ctx context.Context, act string) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	self.set(func() {
		self.acts = append(self.acts, act)
		self.stop = cancel
	})
	if err := sidecarViewWait(ctx, time.Second); err != nil {
		return err
	}
	self.set(func() {
		err = self.err
		if self.then != nil {
			self.then()
		}
	})
	return
}

func (self *testStorageRestoreSource) check(ctx context.Context, file string) (export *SidecarStorageRestoreExport, err error) {
	if err := self.act(ctx, "check "+file); err != nil {
		return nil, err
	}
	self.set(func() { export, self.value.export = self.export, self.export })
	return
}

func (self *testStorageRestoreSource) restore(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	return self.act(ctx, "restore")
}

func (self *testStorageRestoreSource) goOn(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	if _, err := code.Words(); err != nil {
		return err
	}
	if err := self.act(ctx, "go on"); err != nil {
		return err
	}
	if other, _ := self.otherHolder(ctx); other.Key != "" {
		return errors.New(SidecarStorageRestoreErrorOtherHolder)
	}
	return nil
}

func (self *testStorageRestoreSource) otherHolder(ctx context.Context) (other SidecarStorageOtherHolder, err error) {
	self.set(func() { other = self.other })
	return
}

func (self *testStorageRestoreSource) holderLost(ctx context.Context, key string) (err error) {
	self.set(func() {
		self.acts = append(self.acts, "lost "+key)
		if err = self.lostErr; err == nil {
			self.other = SidecarStorageOtherHolder{}
		}
	})
	return
}

// What runs in reading ends after a second, and answers as an act does.
func (self *testStorageRestoreSource) await(ctx context.Context) error {
	return self.act(ctx, "await")
}

func (self *testStorageRestoreSource) giveUp(ctx context.Context) error {
	return self.act(ctx, "give up")
}

func (self *testStorageRestoreSource) cancel() {
	self.set(func() {
		self.cancels += 1
		if self.stop != nil {
			self.stop()
		}
	})
}

func (self *testStorageRestoreSource) leave(closed bool, holds bool) (kept bool) {
	self.set(func() {
		if kept = self.goesOn && !closed; kept {
			return
		}
		if self.closes += 1; !holds {
			return
		}
		self.letGoes += 1
		self.value.export = nil
		if self.stop != nil && !self.goesOn {
			self.stop()
		}
	})
	return
}

func (self *testStorageRestoreSource) errorId(err error) string {
	switch {
	case err == nil, errors.Is(err, context.Canceled):
		return SidecarStorageRestoreErrorNone
	}
	return err.Error()
}

type testStorageRestorePage struct {
	*SidecarStorageRestoreViewController
	source *testStorageRestoreSource
}

func (self *testStorageRestorePage) settled() *SidecarStorageRestoreSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func (self *testStorageRestorePage) asked() (acts []string) {
	self.source.set(func() { acts = slices.Clone(self.source.acts) })
	return
}

func testStorageRestoreShown(t *testing.T, stateId string, test func(t *testing.T, page *testStorageRestorePage)) {
	t.Helper()
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		page := &testStorageRestorePage{source: &testStorageRestoreSource{
			value: sidecarStorageRestoreReading{stateId: stateId},
			export: &SidecarStorageRestoreExport{
				TimeMillis: 1700000000000, Devices: NewSidecarStorageRestoreDeviceList(), MemberCount: 1, HasCode: true,
				ByteCount: 4096, NeedByteCount: 5000, FreeByteCount: 1 << 30, HasRoom: true,
			},
		}}
		page.SidecarStorageRestoreViewController = newSidecarStorageRestoreViewController(
			ownerCtx, &testShownMember{}, page.source, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
		// the page takes an export, or the words, once it knows where the restore stands
		page.settled()
		test(t, page)
	})
}

// The order a person meets: the export is looked at, restored with the words, waited for, and gone on with by the words
// again. Nothing is done out of that order.
func TestSidecarStorageRestoreGoesInOrder(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.Restore(testStorageRestoreWords)
		page.GoOn(testStorageRestoreWords)
		if now := page.settled(); now.StateId != SidecarStorageRestoreReady || len(page.asked()) != 0 {
			t.Fatalf("with nothing checked: %+v, asked %q", now, page.asked())
		}
		page.Check("page-file-1")
		now := page.settled()
		if now.Export == nil || now.Export.TimeMillis != 1700000000000 || now.ActId != "" || now.ErrorId != "" {
			t.Fatalf("after the check: %+v", now)
		}
		admitsAt := time.Now().Add(72 * time.Hour)
		page.source.set(func() {
			page.source.then = func() {
				page.source.value = sidecarStorageRestoreReading{
					stateId: SidecarStorageRestoreWaiting, admitsAt: admitsAt, lapsesAt: admitsAt.Add(4 * 24 * time.Hour),
				}
			}
		})
		page.Restore(testStorageRestoreWords)
		// a second press while it runs
		page.Restore(testStorageRestoreWords)
		now = page.settled()
		if now.StateId != SidecarStorageRestoreWaiting || now.AdmitsAtMillis != admitsAt.UnixMilli() ||
			now.LapsesAtMillis != admitsAt.Add(4*24*time.Hour).UnixMilli() {
			t.Fatalf("after the restore: %+v", now)
		}
		page.GoOn(testStorageRestoreWords)
		page.Check("page-file-2")
		page.settled()
		if want := []string{"check page-file-1", "restore"}; !slices.Equal(page.asked(), want) {
			t.Fatalf("while it waits: asked %q", page.asked())
		}
		var changed func()
		page.source.set(func() {
			page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreAdmitted}
			page.source.then = func() {
				page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}
			}
			changed = page.source.changed
		})
		changed()
		if now := page.settled(); now.StateId != SidecarStorageRestoreAdmitted || now.AdmitsAtMillis != 0 {
			t.Fatalf("once let in: %+v", now)
		}
		page.GoOn(testStorageRestoreWords)
		if now := page.settled(); now.StateId != SidecarStorageRestoreNone || now.ErrorId != "" {
			t.Fatalf("after going on: %+v", now)
		}
	})
}

// What is no recovery code is said at once, for the person to mend, and nothing begins.
func TestSidecarStorageRestoreSaysAtOnceWhatIsNoCode(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.Check("page-file-1")
		page.settled()
		slip := strings.TrimSuffix(testStorageRestoreWords, "about") + "above"
		for _, words := range []string{"", "abandon about", slip, testStorageRestoreWords + " about"} {
			if page.Restore(words) || page.GoOn(words) {
				t.Errorf("%q was taken for a recovery code", words)
			}
		}
		if now := page.settled(); now.ErrorId != "" || !slices.Equal(page.asked(), []string{"check page-file-1"}) {
			t.Fatalf("after a slip: %+v, asked %q", now, page.asked())
		}
		if !page.Restore(testStorageRestoreWords) {
			t.Fatal("the mended words were refused")
		}
		page.settled()
		if want := []string{"check page-file-1", "restore"}; !slices.Equal(page.asked(), want) {
			t.Fatalf("after the mended words: asked %q", page.asked())
		}
	})
}

// A refusal says which act it was and why, and its words are in no snapshot. The checked export stays, for other words.
func TestSidecarStorageRestoreRefusedKeepsTheExport(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.Check("page-file-1")
		page.settled()
		page.source.set(func() { page.source.err = errors.New(SidecarStorageRestoreErrorWordsOther) })
		page.Restore(testStorageRestoreWords)
		now := page.settled()
		if now.ErrorId != SidecarStorageRestoreErrorWordsOther || now.ErrorActId != SidecarStorageRestoreActRestore || now.Export == nil || now.ActId != "" {
			t.Fatalf("after the refusal: %+v", now)
		}
		encoded, err := json.Marshal(now)
		if err != nil || strings.Contains(string(encoded), "abandon") {
			t.Fatalf("the snapshot has the words, or no text: %v", err)
		}
		page.source.set(func() { page.source.err = nil })
		page.Restore(testStorageRestoreWords)
		if now := page.settled(); now.ErrorId != "" || now.ErrorActId != "" {
			t.Fatalf("after the second try: %+v", now)
		}
	})
}

// The words go on wherever they start or end a wait: with no request filed, once one ran out, and once let in.
func TestSidecarStorageRestoreTakesTheWordsAgain(t *testing.T) {
	for _, stateId := range []string{SidecarStorageRestoreUnfiled, SidecarStorageRestoreLapsed, SidecarStorageRestoreAdmitted} {
		testStorageRestoreShown(t, stateId, func(t *testing.T, page *testStorageRestorePage) {
			page.GoOn(testStorageRestoreWords)
			if now := page.settled(); now.ErrorId != "" || !slices.Equal(page.asked(), []string{"go on"}) {
				t.Fatalf("%s: %+v, asked %q", stateId, now, page.asked())
			}
		})
	}
}

// Where a new recovery code is what is left, the 12 words are asked no more, and the restore isn't over.
func TestSidecarStorageRestoreEndsWithANewCode(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreNewCode, func(t *testing.T, page *testStorageRestorePage) {
		if now := page.settled(); now.StateId != SidecarStorageRestoreNewCode || !now.Begun || now.Offered || now.CanGiveUp {
			t.Fatalf("shown as %+v", now)
		}
		page.GoOn(testStorageRestoreWords)
		if now := page.settled(); now.ActId != "" || len(page.asked()) != 0 {
			t.Fatalf("the words went on: %+v, asked %q", now, page.asked())
		}
		// the new code closes the request, and the storage is as any other
		page.source.set(func() { page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone} })
		page.Refresh()
		if now := page.settled(); now.StateId != SidecarStorageRestoreNone || now.Begun {
			t.Fatalf("after the new code: %+v", now)
		}
	})
}

// A page that is hidden lets go of the files: a check or a restore that reads them stops, and the export is picked again.
func TestSidecarStorageRestoreLetsTheFilesGoWithThePage(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreStopped, func(t *testing.T, page *testStorageRestorePage) {
		page.Check("page-file-1")
		if now := page.settled(); now.Export == nil {
			t.Fatalf("after the check: %+v", now)
		}
		page.source.set(func() {
			page.source.then = func() { t.Error("the restore read on") }
		})
		page.Restore(testStorageRestoreWords)
		time.Sleep(time.Second / 2)
		page.Stop()
		now := page.settled()
		if now.Export != nil || now.ActId != "" || page.source.closes != 1 {
			t.Fatalf("hidden: %+v, the files let go of %d times", now, page.source.closes)
		}
		page.Start()
		page.Restore(testStorageRestoreWords)
		if now := page.settled(); now.StateId != SidecarStorageRestoreStopped || len(page.asked()) != 2 {
			t.Fatalf("shown again: %+v, asked %q", now, page.asked())
		}
	})
}

// An app's page that is hidden, as while the person looks up their words, keeps the export and lets a check go on. The export
// goes as the page closes.
func TestSidecarStorageRestoreKeepsTheExportWhileHidden(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.source.set(func() { page.source.goesOn = true })
		page.Check("a-folder")
		page.settled()
		page.Stop()
		if now := page.settled(); now.Export == nil || !now.HoldsFolder {
			t.Fatalf("hidden: %+v", now)
		}
		page.Start()
		if now := page.settled(); now.Export == nil || !now.HoldsFolder || now.ActId != "" {
			t.Fatalf("shown again: %+v", now)
		}

		page.Check("another-folder")
		time.Sleep(time.Second / 2)
		page.source.set(func() {
			page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, actId: SidecarStorageRestoreActCheck}
			page.source.then = func() {
				page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, export: page.source.export}
			}
		})
		page.Stop()
		// the core reads the folder on, so the page holds it
		if now := page.settled(); now.ActId != SidecarStorageRestoreActCheck || !now.HoldsFolder {
			t.Fatalf("hidden while it is checked: %+v", now)
		}
		page.Start()
		if now := page.settled(); now.Export == nil || now.ActId != "" {
			t.Fatalf("after a check that went on: %+v", now)
		}
		if want := []string{"check a-folder", "check another-folder", "await"}; !slices.Equal(page.asked(), want) || page.source.letGoes != 0 {
			t.Fatalf("asked %q, let go of %d times", page.asked(), page.source.letGoes)
		}
		page.Close()
		sidecarViewSettle()
		if page.source.letGoes != 1 {
			t.Fatalf("closed: let go of %d times", page.source.letGoes)
		}
	})
}

// A phone's picker lies over the page, so its answer can come while the page is hidden, or before it knows where the restore
// stands: the export is checked once it does.
func TestSidecarStorageRestoreChecksWhatWasPickedWhileHidden(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.source.set(func() { page.source.goesOn = true })
		page.Stop()
		page.Check("a-folder")
		if now := page.settled(); now.ActId != "" || len(page.asked()) != 0 {
			t.Fatalf("hidden: %+v, asked %q", now, page.asked())
		}
		page.Start()
		if now := page.settled(); now.Export == nil || now.ActId != "" || !slices.Equal(page.asked(), []string{"check a-folder"}) {
			t.Fatalf("shown again: %+v, asked %q", now, page.asked())
		}
		page.Stop()
		page.Start()
		page.Check("another-folder")
		if now := page.settled(); now.Export == nil || now.ActId != "" || !slices.Equal(page.asked(), []string{"check a-folder", "check another-folder"}) {
			t.Fatalf("picked before the page read: %+v, asked %q", now, page.asked())
		}
	})
	// a restore that goes on takes none
	testStorageRestoreShown(t, SidecarStorageRestoreWaiting, func(t *testing.T, page *testStorageRestorePage) {
		page.Stop()
		page.Check("a-folder")
		page.Start()
		if now := page.settled(); now.ActId != "" || len(page.asked()) != 0 {
			t.Fatalf("while it waits: %+v, asked %q", now, page.asked())
		}
	})
}

// A check that ended while an app's page was hidden shows its export, or why there is none, and one that was cancelled
// lets go of the folder.
func TestSidecarStorageRestoreCheckEndedWhileHidden(t *testing.T) {
	for _, test := range []struct {
		name  string
		err   error
		found bool
	}{
		{name: "checked", found: true},
		{name: "refused", err: errors.New(SidecarStorageRestoreErrorNoRoom)},
		{name: "cancelled"},
	} {
		testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
			page.source.set(func() { page.source.goesOn = true })
			page.settled()
			page.Check("a-folder")
			time.Sleep(time.Second / 2)
			page.Stop()
			page.settled()
			page.source.set(func() {
				page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, err: test.err}
				if test.found {
					page.source.value.export = page.source.export
				}
				if test.err != nil {
					page.source.value.errActId = SidecarStorageRestoreActCheck
				}
			})
			page.Start()
			now := page.settled()
			if now.ActId != "" || (now.Export != nil) != test.found || now.HoldsFolder != test.found || (now.ErrorId != "") != (test.err != nil) {
				t.Fatalf("%s: %+v", test.name, now)
			}
			page.Check("another-folder")
			if now := page.settled(); now.Export == nil || now.ActId != "" || !slices.Equal(page.asked(), []string{"check a-folder", "check another-folder"}) {
				t.Fatalf("%s, checked again: %+v, asked %q", test.name, now, page.asked())
			}
		})
	}
}

// A page that only offers the way in, as the first set-up page does, never lets go of the export that another page checked.
func TestSidecarStorageRestoreOfferedLeavesTheExportAlone(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.source.set(func() { page.source.goesOn = true })
		page.settled()
		page.source.set(func() { page.source.value.export = page.source.export })
		page.Refresh()
		if now := page.settled(); !now.Offered || now.Export != nil {
			t.Fatalf("offered: %+v", now)
		}
		page.Stop()
		page.settled()
		page.Close()
		sidecarViewSettle()
		if page.source.closes != 1 || page.source.letGoes != 0 {
			t.Fatalf("closed %d times, let go of %d times", page.source.closes, page.source.letGoes)
		}
	})
}

// An app's page that closes leaves the restore running. One that opens again shows how far it is, and its end.
func TestSidecarStorageRestoreGoesOnWithoutItsPage(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.source.set(func() { page.source.goesOn = true })
		page.Check("a-folder")
		if now := page.settled(); !now.Offered || now.Begun || !now.HoldsFolder {
			t.Fatalf("after the check: %+v", now)
		}
		admitsAt := time.Now().Add(72 * time.Hour)
		page.source.set(func() {
			page.source.then = func() {
				page.source.value = sidecarStorageRestoreReading{
					stateId: SidecarStorageRestoreWaiting, admitsAt: admitsAt, lapsesAt: admitsAt.Add(4 * 24 * time.Hour),
				}
			}
		})
		page.Restore(testStorageRestoreWords)
		time.Sleep(time.Second / 2)
		if now := page.GetSnapshot(); !now.Begun || !now.CanCancel || now.CanGiveUp || !now.HoldsFolder {
			t.Fatalf("while it runs: %+v", now)
		}
		page.Stop()
		if now := page.settled(); now.Export == nil || page.source.letGoes != 0 {
			t.Fatalf("hidden: %+v, let go of %d times", now, page.source.letGoes)
		}
		page.Start()
		now := page.settled()
		if now.StateId != SidecarStorageRestoreWaiting || !now.Begun || now.ActId != "" || now.ErrorId != "" || now.CanCancel || now.HoldsFolder {
			t.Fatalf("opened again: %+v", now)
		}
	})
}

// A page that opens while a restore runs, for a page before it, follows that one: its size, how far it is, and its end.
func TestSidecarStorageRestoreFollowsWhatRunsAlready(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testStorageRestoreSource{
			value: sidecarStorageRestoreReading{
				stateId: SidecarStorageRestoreReady, actId: SidecarStorageRestoreActRestore, doneByteCount: 300, totalByteCount: 1000,
			},
			err:  errors.New(SidecarStorageRestoreErrorNoRoom),
			then: func() {},
		}
		page := &testStorageRestorePage{source: source}
		page.SidecarStorageRestoreViewController = newSidecarStorageRestoreViewController(
			ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
		time.Sleep(time.Second / 2)
		if now := page.GetSnapshot(); now.ActId != SidecarStorageRestoreActRestore || now.DoneByteCount != 300 || now.TotalByteCount != 1000 || !now.Begun {
			t.Fatalf("while it runs: %+v", now)
		}
		source.set(func() {
			source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped, stoppedByteCount: 700}
		})
		now := page.settled()
		if now.ActId != "" || now.ErrorId != SidecarStorageRestoreErrorNoRoom || now.StoppedByteCount != 700 || !now.CanGiveUp {
			t.Fatalf("after its end: %+v", now)
		}
		if want := []string{"await"}; !slices.Equal(page.asked(), want) {
			t.Fatalf("asked %q", page.asked())
		}
	})
}

// A core that tells how far it is more often than it answers still shows it.
func TestSidecarStorageRestoreShowsProgressOfASlowCore(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.settled()
		page.source.set(func() {
			page.source.readWait = time.Second
			page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped}
		})
		for i := range 50 {
			var changed func()
			page.source.set(func() {
				page.source.value.stoppedByteCount = int64(i)
				changed = page.source.changed
			})
			changed()
			time.Sleep(200 * time.Millisecond)
		}
		if now := page.GetSnapshot(); now.StateId != SidecarStorageRestoreStopped || now.StoppedByteCount < 30 {
			t.Fatalf("while it tells: %+v", now)
		}
		if now := page.settled(); now.StoppedByteCount != 49 {
			t.Fatalf("at its end: %+v", now)
		}
	})
}

// A cancelled restore says no error, and the same export goes on with it.
func TestSidecarStorageRestoreCancelled(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.Cancel()
		page.Check("a-folder")
		page.settled()
		page.Restore(testStorageRestoreWords)
		time.Sleep(time.Second / 2)
		page.source.set(func() {
			page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped, stoppedByteCount: 4096, export: page.source.export}
		})
		page.Cancel()
		now := page.settled()
		if now.ErrorId != "" || now.ActId != "" || now.StateId != SidecarStorageRestoreStopped || now.Export == nil || page.source.cancels != 1 {
			t.Fatalf("cancelled: %+v, %d times", now, page.source.cancels)
		}
		page.Restore(testStorageRestoreWords)
		page.settled()
		if want := []string{"check a-folder", "restore", "restore"}; !slices.Equal(page.asked(), want) {
			t.Fatalf("asked %q", page.asked())
		}
	})
}

// Only a restore that stopped is given up, and once.
func TestSidecarStorageRestoreGivenUp(t *testing.T) {
	for _, stateId := range []string{
		SidecarStorageRestoreNone, SidecarStorageRestoreReady, SidecarStorageRestoreUnfiled, SidecarStorageRestoreLapsed,
		SidecarStorageRestoreWaiting, SidecarStorageRestoreAdmitted,
	} {
		testStorageRestoreShown(t, stateId, func(t *testing.T, page *testStorageRestorePage) {
			page.settled()
			page.GiveUp()
			if now := page.settled(); now.CanGiveUp || len(page.asked()) != 0 {
				t.Fatalf("%s: %+v, asked %q", stateId, now, page.asked())
			}
		})
	}
	testStorageRestoreShown(t, SidecarStorageRestoreStopped, func(t *testing.T, page *testStorageRestorePage) {
		page.source.set(func() {
			page.source.then = func() { page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady} }
		})
		if now := page.settled(); !now.CanGiveUp || !now.Begun || now.Offered {
			t.Fatalf("stopped: %+v", now)
		}
		page.GiveUp()
		page.GiveUp()
		now := page.settled()
		if now.CanGiveUp || !now.Offered || now.Begun || now.ErrorId != "" || !slices.Equal(page.asked(), []string{"give up"}) {
			t.Fatalf("given up: %+v, asked %q", now, page.asked())
		}
	})
}

// The export that is shown stays over a give-up, which may have made its room, and is restored then.
func TestSidecarStorageRestoreGivenUpForTheExportShown(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreStopped, func(t *testing.T, page *testStorageRestorePage) {
		page.Check("a-folder")
		if now := page.settled(); now.Export == nil || !now.HoldsFolder {
			t.Fatalf("checked: %+v", now)
		}
		page.source.set(func() {
			page.source.then = func() {
				renewed := *page.source.export
				renewed.NeedByteCount = 4321
				page.source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, export: &renewed}
			}
		})
		page.GiveUp()
		if now := page.settled(); now.Export == nil || now.Export.NeedByteCount != 4321 || !now.HoldsFolder || !now.Offered {
			t.Fatalf("given up: %+v", now)
		}
		page.Restore(testStorageRestoreWords)
		page.settled()
		if want := []string{"check a-folder", "give up", "restore"}; !slices.Equal(page.asked(), want) {
			t.Fatalf("asked %q", page.asked())
		}
	})
}

// An export with no room for it is shown with its size, and is not restored.
func TestSidecarStorageRestoreWithoutRoom(t *testing.T) {
	testStorageRestoreShown(t, SidecarStorageRestoreReady, func(t *testing.T, page *testStorageRestorePage) {
		page.source.set(func() {
			page.source.export.HasRoom, page.source.export.FreeByteCount = false, 100
		})
		page.Check("a-folder")
		if now := page.settled(); now.Export == nil || now.Export.HasRoom || now.Export.NeedByteCount != 5000 {
			t.Fatalf("after the check: %+v", now)
		}
		page.Restore(testStorageRestoreWords)
		page.settled()
		if want := []string{"check a-folder"}; !slices.Equal(page.asked(), want) {
			t.Fatalf("asked %q", page.asked())
		}
	})
}

// The page looks again when the days are over, though nobody tells it.
func TestSidecarStorageRestoreLooksAgainAfterTheWait(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		admitsAt := time.Now().Add(72 * time.Hour)
		source := &testStorageRestoreSource{value: sidecarStorageRestoreReading{
			stateId: SidecarStorageRestoreWaiting, admitsAt: admitsAt, lapsesAt: admitsAt.Add(4 * 24 * time.Hour),
		}}
		page := &testStorageRestorePage{source: source}
		page.SidecarStorageRestoreViewController = newSidecarStorageRestoreViewController(
			ownerCtx, &testShownMember{}, source, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
		page.settled()
		source.set(func() { source.value = sidecarStorageRestoreReading{stateId: SidecarStorageRestoreAdmitted} })
		time.Sleep(time.Until(admitsAt) + time.Minute)
		if now := page.settled(); now.StateId != SidecarStorageRestoreAdmitted {
			t.Fatalf("after the wait: %+v", now)
		}
	})
}

// What the app host says of a restore: whether there is something to do.
func TestSidecarStorageRestoreWaitOfTheAppHost(t *testing.T) {
	for _, c := range []struct {
		reading sidecarStorageRestoreReading
		want    string
	}{
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNone}, ""},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady}, ""},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, actId: SidecarStorageRestoreActCheck}, ""},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreReady, actId: SidecarStorageRestoreActRestore}, SidecarWaitingRestore},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped, actId: SidecarStorageRestoreActRestore}, SidecarWaitingRestore},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreWaiting}, SidecarWaitingRestore},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreStopped}, SidecarWaitingRestoreWords},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreUnfiled}, SidecarWaitingRestoreWords},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreLapsed}, SidecarWaitingRestoreWords},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreAdmitted}, SidecarWaitingRestoreWords},
		{sidecarStorageRestoreReading{stateId: SidecarStorageRestoreNewCode}, SidecarWaitingRestoreWords},
	} {
		if got := sidecarStorageRestoreWaitOf(&c.reading); got != c.want {
			t.Errorf("%s %q: %q, not %q", c.reading.stateId, c.reading.actId, got, c.want)
		}
	}
}

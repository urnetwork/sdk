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
	// what was asked, and how often the files were let go of
	acts   []string
	closes int
	// ends the act that reads the files
	stop context.CancelFunc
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
	self.set(func() { export = self.export })
	return
}

func (self *testStorageRestoreSource) restore(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	return self.act(ctx, "restore")
}

func (self *testStorageRestoreSource) goOn(ctx context.Context, code *sidecar.RecoveryCode) error {
	defer code.Erase()
	return self.act(ctx, "go on")
}

func (self *testStorageRestoreSource) close() {
	self.set(func() {
		self.closes += 1
		if self.stop != nil {
			self.stop()
		}
	})
}

func (self *testStorageRestoreSource) errorId(err error) string {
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
			},
		}}
		page.SidecarStorageRestoreViewController = newSidecarStorageRestoreViewController(
			ownerCtx, &testShownMember{}, page.source, defaultSidecarViewSettings())
		defer page.Close()
		page.Start()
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

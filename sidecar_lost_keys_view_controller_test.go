//go:build !ios_extension && !sidecar_http && !js

package sdk

// sidecar_lost_keys_view_controller_test.go -- the page of a device that lost its
// keys, over calls a test answers: when each way back is offered, that a typing
// mistake is no try, that one press is one act, and that no snapshot has the code.

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type testLostKeysSource struct {
	stateLock    sync.Mutex
	answer       *sidecarLostKeysAnswer
	asked        int
	admitted     *sidecar.SidecarStartOverAdmission
	admissionErr error
	tried        []string
	unlockEnd    *sidecarLostKeysEnd
	started      int
	startEnd     *sidecarLostKeysEnd
	changed      func()
	delay        time.Duration
	noCodePage   bool
}

func (self *testLostKeysSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testLostKeysSource) lost(ctx context.Context) (*sidecarLostKeysAnswer, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.answer, nil
}

func (self *testLostKeysSource) admission(ctx context.Context) (*sidecar.SidecarStartOverAdmission, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.asked += 1
	return self.admitted, self.admissionErr
}

func (self *testLostKeysSource) unlock(ctx context.Context, words *sidecarTeamSecret) *sidecarLostKeysEnd {
	self.set(func() { self.tried = append(self.tried, words.text()) })
	_ = sidecarViewWait(ctx, self.delay)
	return self.unlockEnd
}

func (self *testLostKeysSource) unlockWithPass(ctx context.Context, pass *sidecarTeamSecret) *sidecarLostKeysEnd {
	self.set(func() { self.tried = append(self.tried, "pass "+pass.text()) })
	_ = sidecarViewWait(ctx, self.delay)
	return self.unlockEnd
}

func (self *testLostKeysSource) startNew(ctx context.Context) *sidecarLostKeysEnd {
	self.set(func() { self.started += 1 })
	_ = sidecarViewWait(ctx, self.delay)
	return self.startEnd
}

func (self *testLostKeysSource) watch(changed func()) Sub {
	self.set(func() { self.changed = changed })
	return newSub(func() {
		self.set(func() { self.changed = nil })
	})
}

type testLostKeysListener func()

func (self testLostKeysListener) LostKeysChanged() {
	self()
}

type testLostKeysView struct {
	*SidecarLostKeysViewController
	member *testTeamMember
}

func openTestLostKeysView(t *testing.T, ownerCtx context.Context, source *testLostKeysSource) *testLostKeysView {
	t.Helper()
	self := &testLostKeysView{member: &testTeamMember{}}
	self.SidecarLostKeysViewController = newSidecarLostKeysViewController(ownerCtx, source, self.member, !source.noCodePage)
	self.AddListener(testLostKeysListener(func() {}))
	self.Start()
	return self
}

func (self *testLostKeysView) shown() *SidecarLostKeysSnapshot {
	sidecarViewSettle()
	return self.GetSnapshot()
}

func testRecoveryWords(t *testing.T, value byte) string {
	t.Helper()
	code, err := sidecar.NewRecoveryCode(bytes.NewReader(slices.Repeat([]byte{value}, 16)))
	if err != nil {
		t.Fatal(err)
	}
	words, err := code.Words()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(words, " ")
}

// Starting new is offered for each answer but "nobody", and never while the phone has
// no network.
func TestSidecarLostKeysOffersStartingNewWhereSomebodyCanLetItIn(t *testing.T) {
	window := 72 * time.Hour
	for _, test := range []struct {
		name        string
		admission   *sidecar.SidecarStartOverAdmission
		admitterId  string
		canStartNew bool
		waitSeconds int64
	}{
		{"nobody", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterNobody}, SidecarLostKeysAdmitterNobody, false, 0},
		{"itself", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterItself}, SidecarLostKeysAdmitterItself, true, 0},
		{"device", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice, CodeWait: window}, SidecarLostKeysAdmitterDevice, true, 0},
		{"admin and the code", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterAdmin, CodeNeeded: true, CodeWait: window}, SidecarLostKeysAdmitterAdmin, true, 259200},
		{"code", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterCode, Code: true, CodeWait: window}, SidecarLostKeysAdmitterCode, true, 259200},
		{"unknown", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterUnknown}, SidecarLostKeysAdmitterUnknown, true, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := &testLostKeysSource{answer: &sidecarLostKeysAnswer{}, admitted: test.admission}
				view := openTestLostKeysView(t, ownerCtx, source)
				view.SetOffline(true)
				if snapshot := view.shown(); snapshot.CanStartNew || !snapshot.Offline || snapshot.HasCodeField {
					t.Fatalf("offline is %s", sidecarTestJson(t, snapshot))
				}
				view.StartNew()
				view.SetOffline(false)
				snapshot := view.shown()
				if snapshot.AdmitterId != test.admitterId || snapshot.CanStartNew != test.canStartNew || snapshot.CodeWaitSeconds != test.waitSeconds || source.started != 0 ||
					snapshot.OffersStartNew != (test.admitterId != SidecarLostKeysAdmitterNobody) {
					t.Fatalf("shows %s", sidecarTestJson(t, snapshot))
				}
				view.Close()
			})
		})
	}
}

// An app without the page where a new device takes the recovery code sends nobody to it.
// Where the code alone would let the device in, or has to be there too, starting new is
// not offered.
func TestSidecarLostKeysNamesTheCodeOnlyWhereThereIsAPageForIt(t *testing.T) {
	window := 72 * time.Hour
	for _, test := range []struct {
		name        string
		admission   *sidecar.SidecarStartOverAdmission
		admitterId  string
		canStartNew bool
	}{
		{"code", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterCode, Code: true, CodeWait: window}, SidecarLostKeysAdmitterNoCodePage, false},
		{"admin and the code", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterAdmin, CodeNeeded: true, CodeWait: window}, SidecarLostKeysAdmitterNoCodePage, false},
		{"device or the code", &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice, Code: true, CodeWait: window}, SidecarLostKeysAdmitterDevice, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
				source := &testLostKeysSource{answer: &sidecarLostKeysAnswer{}, admitted: test.admission, startEnd: &sidecarLostKeysEnd{ok: true}, noCodePage: true}
				view := openTestLostKeysView(t, ownerCtx, source)
				snapshot := view.shown()
				if snapshot.AdmitterId != test.admitterId || snapshot.CanStartNew != test.canStartNew || snapshot.CodeAdmits || snapshot.CodeNeeded || snapshot.CodeWaitSeconds != 0 {
					t.Fatalf("shows %s", sidecarTestJson(t, snapshot))
				}
				view.StartNew()
				if view.shown(); (source.started == 1) != test.canStartNew {
					t.Fatalf("started %d times", source.started)
				}
				view.Close()
			})
		})
	}
}

// While the server can't be reached starting new is held back, and comes by itself.
func TestSidecarLostKeysAsksUntilTheServerAnswers(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{answer: &sidecarLostKeysAnswer{}, admissionErr: errors.New("no route")}
		view := openTestLostKeysView(t, ownerCtx, source)
		snapshot := view.shown()
		view.StartNew()
		if !snapshot.Offline || snapshot.CanStartNew || snapshot.AdmitterId != "" || source.asked < 2 || source.started != 0 {
			t.Fatalf("after %d asks %s", source.asked, sidecarTestJson(t, snapshot))
		}
		source.set(func() {
			source.admitted, source.admissionErr = &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice}, nil
		})
		if snapshot = view.shown(); snapshot.Offline || !snapshot.CanStartNew {
			t.Fatalf("once it answers %s", sidecarTestJson(t, snapshot))
		}
		asked := source.asked
		if view.shown(); source.asked != asked {
			t.Fatal("asks on after an answer")
		}
		view.Close()
	})
}

// The server is asked again at the press. Without its answer, and with another one than
// the page showed, nothing is set aside. The new answer is shown, and a press on that
// one starts.
func TestSidecarLostKeysStartsNewOnlyAsTheServerAnswersThen(t *testing.T) {
	device := &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice}
	code := &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterCode, Code: true, CodeWait: 72 * time.Hour}
	nobody := &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterNobody}
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{answer: &sidecarLostKeysAnswer{}, admitted: device, startEnd: &sidecarLostKeysEnd{ok: true, value: "old"}}
		view := openTestLostKeysView(t, ownerCtx, source)
		view.shown()

		source.set(func() { source.admissionErr = errors.New("no route") })
		view.StartNew()
		if snapshot := view.shown(); source.started != 0 || snapshot.StartErrorId != SidecarCodeStartOverUnreachable || snapshot.CanStartNew || !snapshot.Offline ||
			snapshot.StateId != SidecarLostKeysChoose {
			t.Fatalf("without an answer %s", sidecarTestJson(t, snapshot))
		}
		source.set(func() { source.admissionErr = nil })
		if snapshot := view.shown(); !snapshot.CanStartNew {
			t.Fatalf("with one again %s", sidecarTestJson(t, snapshot))
		}

		source.set(func() { source.admitted = code })
		view.StartNew()
		if snapshot := view.shown(); source.started != 0 || snapshot.StartErrorId != SidecarCodeStartOverChanged || !snapshot.CanStartNew ||
			snapshot.AdmitterId != SidecarLostKeysAdmitterCode || snapshot.CodeWaitSeconds != 259200 {
			t.Fatalf("with another one %s", sidecarTestJson(t, snapshot))
		}
		source.set(func() { source.admitted = nobody })
		view.StartNew()
		if snapshot := view.shown(); source.started != 0 || snapshot.StartErrorId != SidecarCodeStartOverChanged || snapshot.CanStartNew ||
			snapshot.AdmitterId != SidecarLostKeysAdmitterNobody {
			t.Fatalf("with nobody %s", sidecarTestJson(t, snapshot))
		}

		source.set(func() { source.admitted = code })
		view.Refresh()
		view.shown()
		view.StartNew()
		if snapshot := view.shown(); source.started != 1 || snapshot.StateId != SidecarLostKeysStarted || snapshot.StartErrorId != "" {
			t.Fatalf("as shown %s", sidecarTestJson(t, snapshot))
		}
		view.Close()
	})
}

// With the tries used up the page says how long to wait and takes no code, not the right
// one either. Starting new stays, and the field comes back by itself.
func TestSidecarLostKeysWaitsOnceTheTriesAreUsedUp(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{
			answer:    &sidecarLostKeysAnswer{hasCodeField: true},
			admitted:  &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice},
			unlockEnd: &sidecarLostKeysEnd{code: SidecarCodeRecoveryUnlockWrongCode},
		}
		view := openTestLostKeysView(t, ownerCtx, source)
		words := testRecoveryWords(t, 7)
		view.shown()
		source.set(func() { source.answer = &sidecarLostKeysAnswer{hasCodeField: true, nextTryIn: 10 * time.Minute} })
		view.Unlock([]byte(words))
		view.shown()
		view.Unlock([]byte(words))
		snapshot := view.shown()
		if len(source.tried) != 1 || snapshot.RetryAfterSeconds != 600 || snapshot.CanUnlock || !snapshot.HasCodeField || !snapshot.CanStartNew {
			t.Fatalf("after %d tries %s", len(source.tried), sidecarTestJson(t, snapshot))
		}
		source.set(func() { source.answer = &sidecarLostKeysAnswer{hasCodeField: true} })
		time.Sleep(10 * time.Minute)
		if snapshot = view.shown(); snapshot.RetryAfterSeconds != 0 || !snapshot.CanUnlock {
			t.Fatalf("after the wait %s", sidecarTestJson(t, snapshot))
		}
		view.Close()
	})
}

// An answer that was held is asked for again as the person asks, and one that comes
// back with a network is not asked for twice.
func TestSidecarLostKeysAsksAgainWhoLetsItIn(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{
			answer:   &sidecarLostKeysAnswer{},
			admitted: &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterNobody},
		}
		view := openTestLostKeysView(t, ownerCtx, source)
		view.shown()
		view.SetOffline(true)
		view.SetOffline(false)
		if view.shown(); source.asked != 1 {
			t.Fatalf("asked %d times", source.asked)
		}
		source.set(func() { source.admitted = &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice} })
		view.Refresh()
		if snapshot := view.shown(); source.asked != 2 || !snapshot.CanStartNew {
			t.Fatalf("after %d asks %s", source.asked, sidecarTestJson(t, snapshot))
		}
		view.Close()
	})
}

// A typing mistake is said with its place and is no try. A wrong code is one try for
// one press, and the right one opens. No snapshot has a word of it.
func TestSidecarLostKeysTriesACodeOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{
			answer:    &sidecarLostKeysAnswer{hasCodeField: true},
			admitted:  &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterNobody},
			unlockEnd: &sidecarLostKeysEnd{code: SidecarCodeRecoveryUnlockWrongCode},
			delay:     time.Second,
		}
		view := openTestLostKeysView(t, ownerCtx, source)
		words := testRecoveryWords(t, 7)
		if snapshot := view.shown(); !snapshot.HasCodeField || snapshot.HasPassField || !snapshot.CanUnlock || !snapshot.CanComeBack || snapshot.Read.State != SidecarReadContent {
			t.Fatalf("opens as %s", sidecarTestJson(t, snapshot))
		}
		view.UnlockWithPass([]byte("a pass"))
		view.Unlock([]byte("one two"))
		if snapshot := view.shown(); snapshot.CodeErrorId != SidecarCodeRecoveryWords || snapshot.CodeWordPosition != 0 || len(source.tried) != 0 {
			t.Fatalf("two words are %s", sidecarTestJson(t, snapshot))
		}

		mistyped := strings.Fields(words)
		mistyped[3] = "zzzz"
		view.Unlock([]byte(strings.Join(mistyped, " ")))
		if snapshot := view.shown(); snapshot.CodeErrorId != SidecarCodeRecoveryWords || snapshot.CodeWordPosition != 4 || len(source.tried) != 0 || snapshot.StateId != SidecarLostKeysChoose {
			t.Fatalf("a mistyped word is %s", sidecarTestJson(t, snapshot))
		}

		view.Unlock([]byte(words))
		view.Unlock([]byte(words))
		snapshot := view.shown()
		if !slices.Equal(source.tried, []string{words}) || snapshot.CodeErrorId != SidecarCodeRecoveryUnlockWrongCode || snapshot.StateId != SidecarLostKeysChoose || !snapshot.CanUnlock {
			t.Fatalf("tried %d times: %s", len(source.tried), sidecarTestJson(t, snapshot))
		}

		source.set(func() { source.unlockEnd = &sidecarLostKeysEnd{ok: true} })
		view.Unlock([]byte(words))
		if snapshot = view.shown(); snapshot.StateId != SidecarLostKeysOpened || snapshot.CodeErrorId != "" || snapshot.CanStartNew {
			t.Fatalf("the right code is %s", sidecarTestJson(t, snapshot))
		}
		for _, word := range strings.Fields(words) {
			if strings.Contains(sidecarTestJson(t, snapshot), `"`+word) {
				t.Fatal("a snapshot has a word of the code")
			}
		}
		view.Close()
	})
}

// One press starts new once and gives the old device. A refusal leaves the page as
// it was, with its reason. Keys that came back empty the page.
func TestSidecarLostKeysStartsNewOnce(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{
			answer:   &sidecarLostKeysAnswer{hasCodeField: true},
			admitted: &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice},
			startEnd: &sidecarLostKeysEnd{code: SidecarCodeStartOverLocked},
			delay:    time.Second,
		}
		view := openTestLostKeysView(t, ownerCtx, source)
		view.shown()
		view.StartNew()
		if snapshot := view.shown(); snapshot.StateId != SidecarLostKeysChoose || snapshot.StartErrorId != SidecarCodeStartOverLocked || !snapshot.CanStartNew || source.started != 1 {
			t.Fatalf("a refusal is %s", sidecarTestJson(t, snapshot))
		}
		source.set(func() { source.startEnd = &sidecarLostKeysEnd{ok: true, value: "the old device"} })
		view.StartNew()
		view.StartNew()
		if snapshot := view.shown(); snapshot.StateId != SidecarLostKeysStarted || snapshot.OldSidecarId != "the old device" || snapshot.StartErrorId != "" || source.started != 2 {
			t.Fatalf("started %d times: %s", source.started, sidecarTestJson(t, snapshot))
		}
		source.set(func() { source.answer = nil })
		source.changed()
		if snapshot := view.shown(); snapshot.Read.State != SidecarReadEmpty || snapshot.HasCodeField || snapshot.CanStartNew {
			t.Fatalf("nothing lost is %s", sidecarTestJson(t, snapshot))
		}
		view.Close()
	})
}

// The pass that was set opens the keys as the code does, and each says its own mistake.
func TestSidecarLostKeysOpensWithItsPass(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testLostKeysSource{
			answer:    &sidecarLostKeysAnswer{hasPassField: true},
			admitted:  &sidecar.SidecarStartOverAdmission{By: sidecar.SidecarAdmitterDevice},
			unlockEnd: &sidecarLostKeysEnd{code: SidecarCodeLostKeysWrongPass},
		}
		view := openTestLostKeysView(t, ownerCtx, source)
		if snapshot := view.shown(); !snapshot.HasPassField || snapshot.HasCodeField || !snapshot.CanUnlock || !snapshot.CanComeBack {
			t.Fatalf("opens as %s", sidecarTestJson(t, snapshot))
		}
		view.UnlockWithPass(nil)
		view.Unlock([]byte(testRecoveryWords(t, 7)))
		view.UnlockWithPass([]byte("another"))
		if snapshot := view.shown(); snapshot.PassErrorId != SidecarCodeLostKeysWrongPass || snapshot.CodeErrorId != "" || snapshot.StateId != SidecarLostKeysChoose {
			t.Fatalf("a wrong pass is %s", sidecarTestJson(t, snapshot))
		}
		source.set(func() { source.unlockEnd = &sidecarLostKeysEnd{ok: true} })
		view.UnlockWithPass([]byte("the pass"))
		if snapshot := view.shown(); snapshot.PassErrorId != "" || snapshot.StateId != SidecarLostKeysOpened {
			t.Fatalf("the pass is %s", sidecarTestJson(t, snapshot))
		}
		if !slices.Equal(source.tried, []string{"pass another", "pass the pass"}) {
			t.Fatalf("tried %d times", len(source.tried))
		}
		view.Close()
	})
}

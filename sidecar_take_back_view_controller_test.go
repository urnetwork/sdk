//go:build !ios_extension && !sidecar_http && !js

package sdk

// The way back to a kept device, over a source a test answers for: the page says what stays before anything can be
// pressed, one press is one try, and no secret stays in it.

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// Safe for concurrent use.
type testTakeBackSource struct {
	stateLock sync.Mutex
	read      *sidecarTakeBackRead
	result    *SidecarResult
	tried     []string
	changed   func()
}

func (self *testTakeBackSource) set(change func()) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	change()
}

func (self *testTakeBackSource) kept(ctx context.Context) (*sidecarTakeBackRead, error) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.read, nil
}

func (self *testTakeBackSource) takeBack(ctx context.Context, secret *sidecarTakeBackSecret) *SidecarResult {
	tried := "yes"
	switch {
	case secret.words != nil:
		tried = "code " + string(secret.words)
	case secret.pass != nil:
		tried = "pass " + string(secret.pass)
	}
	if secret.oldSidecarId != (sidecar.Id{}) {
		tried += " for " + secret.oldSidecarId.String()
	}
	self.set(func() { self.tried = append(self.tried, tried) })
	_ = sidecarViewWait(ctx, time.Second)
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.result
}

func (self *testTakeBackSource) watch(changed func()) Sub {
	self.set(func() { self.changed = changed })
	return newSub(func() { self.set(func() { self.changed = nil }) })
}

func openTestTakeBackView(ownerCtx context.Context, source *testTakeBackSource) *SidecarTakeBackViewController {
	view := newSidecarTakeBackViewController(ownerCtx, source, &testTeamMember{})
	view.Start()
	sidecarViewSettle()
	return view
}

func TestSidecarTakeBackSaysWhatStaysFirst(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		words := testRecoveryWords(t, 7)
		source := &testTakeBackSource{
			read:   &sidecarTakeBackRead{devices: []sidecarTakeBackDevice{{id: sidecar.NewId(), atMillis: 1000, codeOpens: true}}, staysSince: true},
			result: &SidecarResult{Ok: true, Value: "the old device"},
		}
		view := openTestTakeBackView(ownerCtx, source)
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.StartedAtMillis, int64(1000))
		connect.AssertEqual(t, []bool{snapshot.StaysSince, snapshot.NeedsNothing}, []bool{true, false})
		connect.AssertEqual(t, snapshot.RefusalId, "")
		connect.AssertEqual(t, []bool{snapshot.HasPassField, snapshot.HasCodeField, snapshot.CanTakeBack}, []bool{false, true, true})

		// no field for a pass, so none is tried, and the button alone is not enough
		view.TakeBackWithPass([]byte("a pass"))
		view.TakeBack()
		typed := []byte(words)
		view.TakeBackWithCode(typed)
		clear(typed)
		view.TakeBackWithCode([]byte(words))
		time.Sleep(500 * time.Millisecond)
		connect.AssertEqual(t, view.GetSnapshot().StateId, SidecarTakeBackReturning)
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.StateId, SidecarTakeBackReturned)
		connect.AssertEqual(t, source.tried, []string{"code " + words})
		shown := sidecarTestJson(t, snapshot)
		connect.AssertEqual(t, slices.ContainsFunc(strings.Fields(words), func(word string) bool { return strings.Contains(shown, `"`+word) }), false)
		view.Close()
	})
}

// What stands in the way whatever is typed stands in place of the fields, also where it came in under the page.
func TestSidecarTakeBackSaysWhatStandsInTheWay(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		words := []byte(testRecoveryWords(t, 7))
		source := &testTakeBackSource{result: &SidecarResult{Code: SidecarCodeTakeBackShared}}
		devices := []sidecarTakeBackDevice{{id: sidecar.NewId(), atMillis: 1000, codeOpens: true}}
		refuse := func(refusalId string) {
			source.set(func() { source.read = &sidecarTakeBackRead{devices: devices, refusalId: refusalId} })
		}
		refuse(SidecarCodeTakeBackMachines)
		view := openTestTakeBackView(ownerCtx, source)
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.RefusalId, SidecarCodeTakeBackMachines)
		connect.AssertEqual(t, snapshot.CanTakeBack, false)
		connect.AssertEqual(t, snapshot.StartedAtMillis, int64(1000))
		view.TakeBackWithCode(words)
		sidecarViewSettle()
		connect.AssertEqual(t, len(source.tried), 0)

		// the cloud computer is gone, and then another device joins the storage before the act
		refuse("")
		view.Refresh()
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().CanTakeBack, true)
		view.TakeBackWithCode(words)
		refuse(SidecarCodeTakeBackShared)
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, len(source.tried), 1)
		connect.AssertEqual(t, snapshot.StateId, SidecarTakeBackChoose)
		connect.AssertEqual(t, snapshot.RefusalId, SidecarCodeTakeBackShared)
		connect.AssertEqual(t, snapshot.CanTakeBack, false)
		connect.AssertEqual(t, snapshot.ErrorId, "")
		view.Close()
	})
}

// The act asks the network first and the look doesn't, so the look that follows a refused press can see nothing in the way.
// The page still says why the press changed nothing, and the next one is allowed.
func TestSidecarTakeBackSaysWhyWhereTheLookSeesNothing(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTakeBackSource{
			read:   &sidecarTakeBackRead{devices: []sidecarTakeBackDevice{{id: sidecar.NewId(), atMillis: 1000, passOpens: true}}},
			result: &SidecarResult{Code: SidecarCodeTakeBackUnchecked},
		}
		view := openTestTakeBackView(ownerCtx, source)
		view.TakeBackWithPass([]byte("a pass"))
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.StateId, SidecarTakeBackChoose)
		connect.AssertEqual(t, []string{snapshot.RefusalId, snapshot.ErrorId}, []string{"", SidecarCodeTakeBackUnchecked})
		connect.AssertEqual(t, snapshot.CanTakeBack, true)

		// something else stands there now, which is said alone
		source.set(func() { source.read.refusalId = SidecarCodeTakeBackMachines })
		view.Refresh()
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, []string{snapshot.RefusalId, snapshot.ErrorId}, []string{SidecarCodeTakeBackMachines, ""})
		view.Close()
	})
}

// A device that was set aside opens by the button alone. The row of an older one leads to that one, with its own fields.
func TestSidecarTakeBackIsForTheChosenDevice(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		asideId, lostId := sidecar.NewId(), sidecar.NewId()
		source := &testTakeBackSource{
			read: &sidecarTakeBackRead{devices: []sidecarTakeBackDevice{
				{id: asideId, atMillis: 2000, opens: true}, {id: lostId, atMillis: 1000, passOpens: true},
			}},
			result: &SidecarResult{Code: SidecarCodeStartOverRetry},
		}
		view := openTestTakeBackView(ownerCtx, source)
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, []bool{snapshot.HasPassField, snapshot.HasCodeField, snapshot.NeedsNothing}, []bool{false, false, true})
		view.TakeBack()
		sidecarViewSettle()

		view.Choose(lostId.String())
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, []bool{snapshot.HasPassField, snapshot.HasCodeField, snapshot.NeedsNothing}, []bool{true, false, false})
		// the one in place came after the last that left
		connect.AssertEqual(t, snapshot.StartedAtMillis, int64(2000))
		connect.AssertEqual(t, snapshot.ErrorId, "")
		view.TakeBack()
		view.TakeBackWithPass([]byte("a pass"))
		sidecarViewSettle()
		connect.AssertEqual(t, source.tried, []string{"yes for " + asideId.String(), "pass a pass for " + lostId.String()})

		// it was deleted meanwhile, and no other takes its place on the page
		view.Choose(sidecar.NewId().String())
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, snapshot.CanTakeBack, false)
		view.Close()
	})
}

func TestSidecarTakeBackThatIsRefused(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		source := &testTakeBackSource{
			read:   &sidecarTakeBackRead{devices: []sidecarTakeBackDevice{{id: sidecar.NewId(), codeOpens: true, passOpens: true}}},
			result: &SidecarResult{Code: SidecarCodeTakeBackWrongPass},
		}
		view := openTestTakeBackView(ownerCtx, source)
		// a word that isn't on the list is said by its place, and is no try
		mistyped := strings.Fields(testRecoveryWords(t, 7))
		mistyped[3] = "zzzz"
		view.TakeBackWithCode([]byte(strings.Join(mistyped, " ")))
		sidecarViewSettle()
		snapshot := view.GetSnapshot()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarCodeRecoveryWords)
		connect.AssertEqual(t, snapshot.CodeWordPosition, int64(4))
		connect.AssertEqual(t, len(source.tried), 0)
		connect.AssertEqual(t, snapshot.TryCount, 0)

		// the last try for now
		byPass := []sidecarTakeBackDevice{{id: sidecar.NewId(), passOpens: true}}
		source.set(func() { source.read = &sidecarTakeBackRead{devices: byPass, nextTryIn: 10 * time.Minute} })
		view.TakeBackWithPass([]byte("a pass"))
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.ErrorId, SidecarCodeTakeBackWrongPass)
		connect.AssertEqual(t, snapshot.CodeWordPosition, int64(0))
		connect.AssertEqual(t, snapshot.RetryAfterSeconds, int64(600))
		connect.AssertEqual(t, snapshot.TryCount, 1)
		view.TakeBackWithPass([]byte("a pass"))
		sidecarViewSettle()
		connect.AssertEqual(t, source.tried, []string{"pass a pass"})
		source.set(func() {
			source.read = &sidecarTakeBackRead{devices: byPass}
			source.result = &SidecarResult{Code: SidecarCodeTakeBackAdmitted}
		})
		time.Sleep(10 * time.Minute)
		sidecarViewSettle()
		connect.AssertEqual(t, view.GetSnapshot().CanTakeBack, true)

		// the network let the new device in meanwhile: the way is gone, and the page still says why
		view.TakeBackWithPass([]byte("a pass"))
		source.set(func() { source.read = nil })
		sidecarViewSettle()
		snapshot = view.GetSnapshot()
		connect.AssertEqual(t, snapshot.Read.State, SidecarReadEmpty)
		connect.AssertEqual(t, snapshot.CanTakeBack, false)
		connect.AssertEqual(t, snapshot.ErrorId, SidecarCodeTakeBackAdmitted)
		view.Close()
	})
}

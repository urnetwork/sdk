//go:build !js && !ios && !android && !sdk_mobile_bind && !sidecar_http && !ios_extension && !windows

package sdk

// "Restore from an export" over the app's own services (sidecar_storage_restore_view_source_daemon.go), against a fake ur:
// each act names what the person was shown and says that they asked, the words cross once and only with their act, what runs
// is followed to its end, and a person's own ur is asked for nothing.

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

type testRestoreUr struct {
	*testRecoveryUr
	source *sidecarStorageRestoreDaemonSource
	inApp  bool
	// under the daemon's stateLock: what the next answers have, the last one for good
	states []*sidecar.DaemonStorageRestoreStatus
	// what an act is refused with, "" for none
	refusal string
}

func newTestRestoreUr(t *testing.T, states ...*sidecar.DaemonStorageRestoreStatus) *testRestoreUr {
	t.Helper()
	self := &testRestoreUr{testRecoveryUr: newTestRecoveryUr(t), inApp: true, states: states}
	other := self.answer
	self.stateLock.Lock()
	self.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if !strings.HasPrefix(request.Method, "storage.restore.") {
			return other(request)
		}
		if request.UrConfirmed != (request.Method != sidecar.DaemonMethodStorageRestoreStatus) {
			return nil, &sidecar.DaemonRpcError{Code: sidecar.DaemonRpcConfirmationRequired, Message: "no"}, true
		}
		reply := &sidecar.DaemonStorageRestoreReply{Restore: self.states[0]}
		if request.Method != sidecar.DaemonMethodStorageRestoreStatus && self.refusal != "" {
			reply.Refusal = &sidecar.DaemonStorageRefusal{Code: self.refusal}
		} else if 1 < len(self.states) {
			self.states = self.states[1:]
		}
		return reply, nil, true
	}
	self.stateLock.Unlock()
	_, remote := self.app.backends()
	self.source = newSidecarStorageRestoreDaemonSource(self.app, remote, func() bool { return self.inApp })
	self.source.pollInterval = time.Millisecond
	return self
}

// The restore's acts so far, without the looks.
func (self *testRestoreUr) acts() []string {
	acts := []string{}
	for _, request := range self.seen() {
		if name, ok := strings.CutPrefix(request.Method, "storage.restore."); ok && name != "status" {
			acts = append(acts, name)
		}
	}
	return acts
}

func (self *testRestoreUr) paramsOf(t *testing.T, method string, params any) {
	t.Helper()
	for _, request := range self.seen() {
		if request.Method == method {
			if err := json.Unmarshal(request.Params, params); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("%s wasn't asked", method)
}

func testRestoreUrExport() *sidecar.DaemonStorageRestoreExport {
	return &sidecar.DaemonStorageRestoreExport{
		ExportId: sidecar.NewId(), TimeMs: 1_790_000_000_000, ByteCount: 900, MemberCount: 1, HasCode: true, NeedByteCount: 700, FreeByteCount: 800,
		Devices:    []*sidecar.DaemonStorageRestoreDevice{{SidecarId: sidecar.NewId(), AdmittedMs: 1_780_000_000_000}},
		AdmitsAtMs: 1_790_259_200_000, LapsesAtMs: 1_790_604_800_000,
	}
}

func TestAStorageRestoreOverTheAppsOwnServices(t *testing.T) {
	export := testRestoreUrExport()
	ready := &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneReady}
	checking := &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneReady, Act: sidecar.StorageRestoreAloneActCheck, TotalByteCount: 900}
	checked := &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneReady, Export: export}
	restoring := &sidecar.DaemonStorageRestoreStatus{
		Phase: sidecar.StorageRestoreAloneReady, Act: sidecar.StorageRestoreAloneActRestore, DoneByteCount: 5, TotalByteCount: 700, Export: export,
	}
	waiting := &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneLocked, AdmitsAtMs: export.AdmitsAtMs, LapsesAtMs: export.LapsesAtMs}
	ur := newTestRestoreUr(t, ready, checking, checking, checked, restoring, restoring, restoring, waiting)
	ctx := t.Context()

	reading, err := ur.source.reading(ctx)
	if err != nil || reading.stateId != SidecarStorageRestoreReady || reading.actId != "" {
		t.Fatalf("at first %+v, %v", reading, err)
	}
	shown, err := ur.source.check(ctx, "/media/stick/export")
	if err != nil || shown == nil || shown.TimeMillis != export.TimeMs || !shown.HasRoom || shown.Devices.Len() != 1 || shown.AdmitsAtMillis != export.AdmitsAtMs {
		t.Fatalf("checked as %+v, %v", shown, err)
	}
	folder := &sidecarControlStorageRestoreCheckParams{}
	ur.paramsOf(t, sidecar.DaemonMethodStorageRestoreCheck, folder)
	if folder.Dir != "/media/stick/export" {
		t.Errorf("the folder crossed as %q", folder.Dir)
	}

	code, err := sidecar.ParseRecoveryCode(testStorageRestoreWords)
	if err != nil {
		t.Fatal(err)
	}
	if err := ur.source.restore(ctx, code); err != nil {
		t.Fatal(err)
	}
	if _, err := code.Words(); err == nil {
		t.Error("the code outlives its act")
	}
	words := &sidecar.DaemonStorageRestoreWordsParams{}
	ur.paramsOf(t, sidecar.DaemonMethodStorageRestoreStart, words)
	if words.ExportId == nil || *words.ExportId != export.ExportId || string(words.Words) != testStorageRestoreWords {
		t.Errorf("the restore names %v", words.ExportId)
	}
	reading, err = ur.source.reading(ctx)
	if err != nil || reading.stateId != SidecarStorageRestoreWaiting || reading.admitsAt.UnixMilli() != export.AdmitsAtMs {
		t.Fatalf("restored as %+v, %v", reading, err)
	}
	if acts := ur.acts(); !slices.Equal(acts, []string{"check", "start"}) {
		t.Errorf("asked for %v", acts)
	}
}

// What an act was refused with, and what one that ran ended with, is the page's own id for it.
// Where a restored storage stands once this device is let in, as the core says it here and over the app's own services.
func TestAStorageRestoreSaysWhatIsLeft(t *testing.T) {
	for _, c := range []struct {
		admitted, needsNewCode bool
		want                   string
	}{
		{admitted: true, want: SidecarStorageRestoreAdmitted},
		{admitted: true, needsNewCode: true, want: SidecarStorageRestoreNewCode},
		{want: SidecarStorageRestoreUnfiled},
	} {
		t.Run(c.want, func(t *testing.T) {
			here := sidecarStorageRestoreStateOf(sidecar.StorageRestoreAloneLocked,
				&sidecar.StorageAloneStatus{Locked: true, Admitted: c.admitted, NeedsNewCode: c.needsNewCode})
			ur := newTestRestoreUr(t, &sidecar.DaemonStorageRestoreStatus{
				Phase: sidecar.StorageRestoreAloneLocked, Admitted: c.admitted, NeedsNewCode: c.needsNewCode,
			})
			there, err := ur.source.reading(t.Context())
			if err != nil || here != c.want || there.stateId != c.want {
				t.Errorf("%q here and %+v over the services, %v", here, there, err)
			}
		})
	}
}

func TestAStorageRestoreOverTheAppsOwnServicesThatFails(t *testing.T) {
	ready := &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneReady}
	ctx := t.Context()
	for refusal, want := range map[string]string{
		sidecar.StorageRestoreAloneReasonWordsOther:  SidecarStorageRestoreErrorWordsOther,
		sidecar.StorageRestoreAloneReasonNoRoom:      SidecarStorageRestoreErrorNoRoom,
		sidecar.StorageRestoreAloneReasonIndexer:     SidecarStorageRestoreErrorIndexer,
		sidecar.StorageRestoreAloneReasonElsewhere:   SidecarStorageRestoreErrorElsewhere,
		sidecar.StorageRestoreAloneReasonSignedIn:    SidecarStorageRestoreErrorSignedIn,
		sidecar.StorageRestoreAloneReasonOtherHolder: SidecarStorageRestoreErrorOtherHolder,
		sidecar.DaemonStorageRestoreUnchecked:        SidecarStorageRestoreErrorRetry,
	} {
		ur := newTestRestoreUr(t, ready)
		ur.refusal = refusal
		code, err := sidecar.ParseRecoveryCode(testStorageRestoreWords)
		if err != nil {
			t.Fatal(err)
		}
		if got := ur.source.errorId(ur.source.restore(ctx, code)); got != want {
			t.Errorf("a start refused with %s says %q", refusal, got)
		}
		if got := ur.source.errorId(ur.source.giveUp(ctx)); got != want {
			t.Errorf("a give-up refused with %s says %q", refusal, got)
		}
	}
	// what a computer hears that came by ur login, after the yes about the device with the newer storage
	stands := &sidecar.DaemonStoragePageReply{Refusal: &sidecar.DaemonStorageRefusal{Code: sidecar.StorageRefusalOtherHolderStands, Message: "synthetic"}}
	if got := newTestRestoreUr(t, ready).source.errorId(stands.Err()); got != SidecarStorageRestoreErrorSignedIn {
		t.Errorf("a yes that our servers refuse says %q", got)
	}
	ur := newTestRestoreUr(t, ready, &sidecar.DaemonStorageRestoreStatus{
		Phase: sidecar.StorageRestoreAloneReady, Reason: sidecar.StorageRestoreAloneReasonFiles, ReasonAct: sidecar.StorageRestoreAloneActCheck,
	})
	if _, err := ur.source.check(ctx, "/export"); ur.source.errorId(err) != SidecarStorageRestoreErrorFiles {
		t.Errorf("a damaged export says %v", err)
	}
	if reading, err := ur.source.reading(ctx); err != nil || reading.errActId != SidecarStorageRestoreActCheck {
		t.Errorf("and the page after it reads %+v, %v", reading, err)
	}
}

// A store that nobody has read yet is no answer, one that is in use is none to restore into, and a closed page lets go of
// what it had checked.
func TestAStorageRestoreOverTheAppsOwnServicesAtItsEdges(t *testing.T) {
	ctx := t.Context()
	unread := newTestRestoreUr(t, &sidecar.DaemonStorageRestoreStatus{})
	if _, err := unread.source.reading(ctx); !errors.Is(err, sidecar.ErrStorageStoreUnreachable) {
		t.Errorf("a store that isn't open yet reads %v", err)
	}
	inUse := newTestRestoreUr(t, &sidecar.DaemonStorageRestoreStatus{InUse: true})
	if reading, err := inUse.source.reading(ctx); err != nil || reading.stateId != SidecarStorageRestoreNone {
		t.Errorf("one in use reads %+v, %v", reading, err)
	}
	if !inUse.source.leave(false, true) || inUse.source.leave(true, false) || inUse.source.leave(true, true) {
		t.Error("the export stays while its page is hidden, and only then")
	}
	inUse.source.cancel()
	for deadline := time.Now().Add(testSidecarTimeout); len(inUse.acts()) < 2; time.Sleep(time.Millisecond) {
		if deadline.Before(time.Now()) {
			t.Fatalf("asked for %v", inUse.acts())
		}
	}
	if acts := inUse.acts(); !slices.Contains(acts, "let_go") || !slices.Contains(acts, "cancel") {
		t.Errorf("asked for %v", acts)
	}
}

// Where the person's own ur has the store, this page has nothing to restore into and asks it for nothing.
func TestAPersonsOwnUrIsAskedForNoRestore(t *testing.T) {
	ur := newTestRestoreUr(t, &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneReady})
	ur.inApp = false
	reading, err := ur.source.reading(t.Context())
	if err != nil || reading.stateId != SidecarStorageRestoreNone {
		t.Fatalf("reads %+v, %v", reading, err)
	}
	if _, err := ur.source.check(t.Context(), "/export"); err == nil {
		t.Error("it checked an export")
	}
	if ur.source.giveUp(t.Context()) == nil {
		t.Error("it gave a restore up")
	}
	for _, request := range ur.seen() {
		if strings.HasPrefix(request.Method, "storage.restore.") {
			t.Errorf("asked for %s", request.Method)
		}
	}
	remote := ur.source.remote
	source := newSidecarSetUpDaemonSource(ur.app, &sidecarSetUpAppHost{owner: ur.app}, remote)
	for _, inApp := range []bool{true, false} {
		source.host.isInApp = func() bool { return inApp }
		if source.restoresExport() != inApp {
			t.Errorf("the set-up page's way in, own services %v", inApp)
		}
	}
}

// The app shows the restore's page in place of the set-up page from the restore's start to its end.
func TestTheHoldTellsOfARestoreInTheApp(t *testing.T) {
	standing := &sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneStopped, StoppedByteCount: 5}
	test, _ := newTestingInApp(t, func(test *testingSidecarDaemon, host *testingInAppHost) error { return host.serve(test.daemon) })
	defer test.close()
	test.daemon.answer = func(request testRemoteDaemonRequest) (any, *sidecar.DaemonRpcError, bool) {
		if request.Method == sidecar.DaemonMethodStorageRestoreStatus {
			return &sidecar.DaemonStorageRestoreReply{Restore: standing}, nil, true
		}
		return testingEmptyEvents(request)
	}
	test.hold.start()
	waits := func(waitId string) {
		t.Helper()
		for deadline := time.Now().Add(testSidecarTimeout); ; time.Sleep(time.Millisecond) {
			snapshot := test.hold.GetSnapshot()
			if snapshot.State == SidecarDaemonStateReady && snapshot.Waiting == (waitId != "") && snapshot.WaitingBy == waitId {
				return
			}
			if deadline.Before(time.Now()) {
				t.Fatalf("wants %q: %+v", waitId, snapshot)
			}
		}
	}
	waits(SidecarWaitingRestoreWords)
	turn := func(next *sidecar.DaemonStorageRestoreStatus) {
		test.daemon.stateLock.Lock()
		standing = next
		test.daemon.stateLock.Unlock()
		test.hold.stateLock.Lock()
		restore := test.hold.attached.restore
		test.hold.stateLock.Unlock()
		restore.ask()
	}
	now := time.Now().UnixMilli()
	turn(&sidecar.DaemonStorageRestoreStatus{Phase: sidecar.StorageRestoreAloneLocked, AdmitsAtMs: now + 3_600_000, LapsesAtMs: now + 7_200_000})
	waits(SidecarWaitingRestore)
	turn(&sidecar.DaemonStorageRestoreStatus{InUse: true})
	waits("")
}

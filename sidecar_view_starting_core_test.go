//go:build !ios_extension && !js && !ios && !android

package sdk

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect"
	"github.com/urnetwork/sidecar"
)

// The person's storage is told of as soon as the device stands, and not as one that can't be read before that. What a
// device that stands can't read is said, and a part's own refusal waits for no start.
func TestSidecarStorageLoadsWhileTheDeviceStarts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		start := newTestDeviceStart(sidecarStartRuns)
		backend := newTestStorageBackend()
		notReady := errors.Join(sidecar.ErrRecordVaultNotReady, errors.New("nothing is routed"))
		for _, part := range []string{"status", "migrations", "pairings"} {
			backend.setErr(part, notReady)
		}
		storage := newSidecarStorage(start.in(ownerCtx), backend, nil, defaultSidecarStorageSettings())
		defer storage.close()
		storage.Refresh()
		for range 5 {
			time.Sleep(time.Second)
			synctest.Wait()
			if view := storage.view(); view.Status != nil || len(view.Unavailable) != 0 {
				t.Fatalf("a device that starts tells %+v of its storage", view)
			}
		}
		backend.setErr("status", nil)
		backend.setErr("migrations", nil)
		backend.setErr("pairings", &sidecarStorageRefusal{code: sidecarStorageRefused, message: "a hosted network pairs no islands"})
		start.set(sidecarStartNone)
		synctest.Wait()
		if view := storage.view(); view.Status == nil || len(view.Unavailable) != 1 || !view.Unavailable[0].isAnswer() {
			t.Fatalf("a device that stands tells %+v of its storage", view)
		}

		// held up, it says so, and reads again by itself
		backend.setErr("status", notReady)
		start.set(sidecarStartWaits)
		storage.Refresh()
		time.Sleep(time.Second)
		synctest.Wait()
		if view := storage.view(); view.readError(sidecarStoragePartStatus) == nil {
			t.Fatal("a start that is held up is not told")
		}
		backend.setErr("status", nil)
		start.set(sidecarStartNone)
		time.Sleep(time.Second)
		synctest.Wait()
		if err := storage.view().readError(sidecarStoragePartStatus); err != nil {
			t.Fatalf("once it stands: %v", err)
		}
	})
}

// A list of calendars waits for the device, whose member and store are not known before: the one app that reads it asks
// off its own screen's thread, and showed that it was refused.
func TestSidecarCalendarLinksWaitForTheStart(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		start := newTestDeviceStart(sidecarStartRuns)
		calendar := newSidecarCalendar(&sidecarComputeArgs{ctx: start.in(ownerCtx), local: &sidecar.Sidecar{}}, nil)
		answers := make(chan string, 1)
		go func() {
			answer, err := calendar.LinksForMember(sidecar.NewId().String())
			answers <- answer + errorTextOf(err)
		}()
		time.Sleep(5 * time.Second)
		synctest.Wait()
		select {
		case answer := <-answers:
			t.Fatalf("a device that starts answers %q", answer)
		default:
		}
		start.set(sidecarStartNone)
		synctest.Wait()
		select {
		case answer := <-answers:
			if answer != `{"refusal":{"code":"refused"}}` {
				t.Fatalf("a device that stands answers %q", answer)
			}
		default:
			t.Fatal("a device that stands doesn't answer")
		}
	})
}

func errorTextOf(err error) string {
	if err == nil {
		return ""
	}
	return " " + err.Error()
}

// A daemon that starts, as one that attached to it hears it.
type testStartingDaemon struct {
	sidecarControlChannel
	answer func() *sidecar.DaemonRpcErrorData
	calls  int
}

func (self *testStartingDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	self.calls += 1
	if data := self.answer(); data != nil {
		return newSidecarControlError(&sidecar.DaemonRpcError{Code: sidecar.DaemonRpcFailed, Message: "mail: not bound", Data: data})
	}
	return nil
}

func (self *testStartingDaemon) close() {}

// An app on a daemon that starts loads as one with its own core does, also where the source hides the daemon's error, and
// shows the failure once the daemon says that the start is held up, or names none, as an older one.
func TestSidecarViewLoadsWhileItsDaemonStarts(t *testing.T) {
	sidecarViewTest(t, func(t *testing.T, ownerCtx context.Context) {
		var data atomic.Pointer[sidecar.DaemonRpcErrorData]
		set := data.Store
		set(&sidecar.DaemonRpcErrorData{Reason: sidecar.RecordVaultWaitingNotReady, Start: sidecar.DaemonStartRuns})
		daemon := &testStartingDaemon{answer: data.Load}
		remote := newSidecarRemoteBackend(ownerCtx, func(ctx context.Context) (sidecarControlChannel, error) { return daemon, nil },
			defaultSidecarRemoteSettings(), nil, nil)
		var reader *sidecarReader[sidecarTestState, int]
		view := newSidecarTestView(withSidecarStorageFailure(ownerCtx, nil, nil), sidecarViewHooks[sidecarTestState]{start: func() { reader.ask(false) }})
		defer view.Close()
		reader = &sidecarReader[sidecarTestState, int]{
			view:   view,
			readOf: func(state *sidecarTestState) *sidecarRead { return &state.read },
			read: func(ctx context.Context) (int, error) {
				if remote.call(ctx, "mail.book", nil, false, nil) != nil {
					return 0, errors.New("a source's own words")
				}
				return daemon.calls, nil
			},
			set: func(state *sidecarTestState, answer int) bool {
				state.count = answer
				return false
			},
		}
		require := func(step string, want string, stale string) {
			t.Helper()
			time.Sleep(sidecarViewStartInterval + time.Millisecond)
			synctest.Wait()
			if read := view.current().read.snapshot(); read.State != want || read.Stale != stale || read.Refreshing {
				t.Fatalf("%s: it is %+v after %d calls", step, read, daemon.calls)
			}
		}
		view.Start()
		require("the daemon starts", SidecarReadLoading, SidecarStaleNone)
		require("the daemon still starts", SidecarReadLoading, SidecarStaleNone)
		set(&sidecar.DaemonRpcErrorData{Start: sidecar.DaemonStartWaits})
		require("its start is held up", SidecarReadFailed, SidecarStaleNone)
		set(nil)
		time.Sleep(sidecarViewStartWaitsInterval)
		require("it stands", SidecarReadContent, SidecarStaleNone)
		set(&sidecar.DaemonRpcErrorData{Reason: sidecar.RecordVaultWaitingNotReady})
		view.do(func() { reader.ask(true) })
		// what is shown stays through a failure
		require("an older daemon, or one that stands", SidecarReadContent, SidecarStaleRefreshFailed)
	})
}

// A server's refusal is one, however far the device is.
func TestSidecarStartChangesNoServersAnswer(t *testing.T) {
	for _, err := range []error{&ComputeApiError{StatusCode: 402}, fmt.Errorf("the balance: %w", &ComputeApiError{StatusCode: 503})} {
		start := newSidecarViewStart(newTestDeviceStart(sidecarStartRuns).in(t.Context()))
		if start.note(err); start.state() != sidecarStartNone {
			t.Errorf("%v is told as %q", err, start.state())
		}
	}
}

// The names on the wire are the core's.
func TestSidecarStartNamesAreTheCores(t *testing.T) {
	connect.AssertEqual(t, []string{sidecar.DaemonStartRuns, sidecar.DaemonStartWaits}, []string{sidecarStartRuns, sidecarStartWaits})
}

// This device's own core tells a read of its start: one that is enrolled and doesn't follow its network's log yet starts,
// and one with no network doesn't.
func TestSidecarViewKnowsItsCoresStart(t *testing.T) {
	met := func(local *Sidecar) string {
		start := newSidecarViewStart(local.ctx)
		if start.core == nil {
			t.Fatal("a read of an own core knows nothing of its start")
		}
		start.note(sidecar.ErrMailUnbound)
		return start.state()
	}
	world := newTestSidecarWorld(t)
	if state := met(world.open(t)); state != sidecarStartNone {
		t.Errorf("with no network it is %q", state)
	}
}

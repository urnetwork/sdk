//go:build !ios_extension && !js

package sdk

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/sidecar"
)

func TestAttachedRunAppActions(t *testing.T) {
	const run = "0123456789abcdef0123456789abcdef"
	const answer = `{"run":"0123456789abcdef0123456789abcdef","prompt":"123456789abcdef0123456789abcdef0","allow":false}`
	daemon := newTestModelsDaemon(map[string][]any{
		"runs.offers": {[]string{}}, "runs.list": {[]string{}}, "runs.start": {map[string]string{"run": run}},
		"runs.steer": {true}, "runs.stop": {true}, "runs.answer": {true},
	})
	owner := &Sidecar{ctx: t.Context(), remote: daemon}
	runs := owner.HarnessRuns()
	defer runs.close()
	if offers, err := runs.Offers(); err != nil || offers != "[]" {
		t.Fatal(offers, err)
	}
	if list, err := runs.List(); err != nil || list != "[]" {
		t.Fatal(list, err)
	}
	if result, err := runs.Start(`{"offer":"id","task":"read"}`); err != nil || result != `{"run":"`+run+`"}` {
		t.Fatal(result, err)
	}
	if err := runs.Steer(`{"run":"` + run + `","text":"wait"}`); err != nil {
		t.Fatal(err)
	}
	if err := runs.Stop(run); err != nil {
		t.Fatal(err)
	}
	if err := runs.Answer(answer); err != nil {
		t.Fatal(err)
	}
	if runs.Answer(`{"allow":false,"allow":true}`) == nil || runs.Stop(`"},"allow":true`) == nil {
		t.Fatal("ambiguous input reached the daemon")
	}
	for _, method := range []string{"runs.offers", "runs.list", "runs.start", "runs.steer", "runs.stop", "runs.answer"} {
		calls := daemon.taken(method)
		if len(calls) != 1 {
			t.Fatalf("%s called %d times", method, len(calls))
		}
		var params sidecarControlRunsParams
		changed := method != "runs.offers" && method != "runs.list"
		if err := json.Unmarshal(calls[0].params, &params); err != nil || params.Network != daemon.network() || calls[0].confirmed != changed ||
			(len(params.Request) > 0) != changed || method == "runs.answer" && string(params.Request) != answer {
			t.Errorf("%s, wrong network, confirmation or request", method)
		}
	}
}

type testAttachedListener struct{ changes atomic.Int32 }

func (self *testAttachedListener) HarnessRunsChanged() { self.changes.Add(1) }

func TestAttachedRunListener(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		daemon := newTestModelsDaemon(map[string][]any{"runs.offers": {[]string{}}, "runs.list": {[]string{}, []string{}, []string{"changed"}}})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runs := newSidecarHarnessRuns(&sidecarComputeArgs{ctx: ctx, remote: daemon})
		defer runs.close()
		listener := &testAttachedListener{}
		sub := runs.AddListener(listener)
		synctest.Wait()
		for _, expected := range []int32{1, 2} {
			time.Sleep(runs.settings.RefreshInterval)
			synctest.Wait()
			if actual := listener.changes.Load(); actual != expected {
				t.Fatalf("got %d, wanted %d invalidations", actual, expected)
			}
		}
		sub.Close()
		synctest.Wait()
		time.Sleep(runs.settings.RefreshInterval)
		synctest.Wait()
		if len(daemon.taken("runs.list")) != 3 {
			t.Fatal("read after last listener closed")
		}
		cancel()
		if _, err := runs.List(); err == nil {
			t.Fatal("read after close")
		}
	})
}

// A daemon that tells the reads somebody waits for (sidecar.HolderWaited) from the others.
type testWaitedRunsDaemon struct {
	*testModelsDaemon
	waited, unwaited atomic.Int32
}

func (self *testWaitedRunsDaemon) call(ctx context.Context, method string, params any, confirmed bool, result any) error {
	if sidecar.HolderWaited(ctx) {
		self.waited.Add(1)
	} else {
		self.unwaited.Add(1)
	}
	return self.testModelsDaemon.call(ctx, method, params, confirmed, result)
}

// The page's first read is its person's, as is the one after the person's own act; those that follow by the page's clock
// have no absent holder redialed soon for as long as the page stands (DESIGN 9.9's away row).
func TestAttachedRunsOpenPageAsksUnwaited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		daemon := &testWaitedRunsDaemon{testModelsDaemon: newTestModelsDaemon(map[string][]any{
			"runs.offers": {[]string{}}, "runs.list": {[]string{}}, "runs.stop": {true},
		})}
		ctx, cancel := context.WithCancel(sidecar.WithHolderWait(t.Context()))
		defer cancel()
		runs := newSidecarHarnessRuns(&sidecarComputeArgs{ctx: ctx, remote: daemon})
		defer runs.close()
		sub := runs.AddListener(&testAttachedListener{})
		defer sub.Close()
		expect := func(when string, waited int32, unwaited int32) {
			t.Helper()
			synctest.Wait()
			if daemon.waited.Load() != waited || daemon.unwaited.Load() != unwaited {
				t.Fatalf("%s: %d calls somebody waits for and %d nobody does, not %d and %d", when,
					daemon.waited.Load(), daemon.unwaited.Load(), waited, unwaited)
			}
		}
		expect("as the page opens", 2, 0)
		for i := range int32(2) {
			time.Sleep(runs.settings.RefreshInterval)
			expect("by the page's clock", 2, 2*(i+1))
		}
		if err := runs.Stop("0123456789abcdef0123456789abcdef"); err != nil {
			t.Fatal(err)
		}
		// the stop itself and the read it wakes
		expect("after the person's act", 5, 4)
		time.Sleep(runs.settings.RefreshInterval)
		expect("by the page's clock again", 5, 6)
	})
}

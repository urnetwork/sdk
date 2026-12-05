//go:build !ios_extension && !js

// Native connection reads through the SDK owner, including the interval before core teardown.

package sdk

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/urnetwork/sidecar"
)

// A native SDK call passes through the core's identity check. The test opens an unenrolled Sidecar.
func TestSidecarConnectionsListRequiresLocalIdentity(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	if data, err := local.Connections().List(); data != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Errorf("an unenrolled Sidecar got %q, %v", data, err)
	}
}

// An unavailable backend answers a typed error without sending a method to the daemon.
func TestSidecarConnectionsListRequiresLocalBackend(t *testing.T) {
	daemon := newTestComputeDaemon(nil)
	for _, sdk := range []*Sidecar{{}, {remote: daemon}} {
		if data, err := sdk.Connections().List(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Errorf("a Sidecar without a local core got %q, %v", data, err)
		}
	}
	if calls := daemon.taken(); len(calls) != 0 {
		t.Errorf("unexpected connection list calls: %+v", calls)
	}
}

// One list result sent by a fixture's reader.
type testSidecarConnectionsReply struct {
	data string
	err  error
}

// Leaves the first public Close in event removal and joins the second while the core still answers.
func holdTestSidecarConnectionsClose(t *testing.T, local *Sidecar) func() {
	t.Helper()
	removing, releaseRemoval := make(chan struct{}), make(chan struct{})
	unblockRemoval := sync.OnceFunc(func() { close(releaseRemoval) })
	t.Cleanup(unblockRemoval)
	local.stateLock.Lock()
	remove := local.removeEventCallback
	if remove != nil {
		local.removeEventCallback = func() {
			close(removing)
			<-releaseRemoval
			remove()
		}
	}
	local.stateLock.Unlock()
	if remove == nil {
		t.Fatal("the local Sidecar installed no event removal callback")
	}

	firstReturned, secondReturned := make(chan struct{}), make(chan struct{})
	go func() {
		local.Close()
		close(firstReturned)
	}()
	awaitTestSidecarCloseValue(t, removing)
	go func() {
		local.Close()
		close(secondReturned)
	}()
	awaitTestSidecarCloseValue(t, secondReturned)
	if err := local.ctx.Err(); err != nil {
		t.Fatalf("the parked closer already canceled the SDK context: %v", err)
	}
	if _, err := local.Core().ConnectionStatuses(local.ctx); !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Fatalf("the core no longer gave its live no-identity answer: %v", err)
	}
	return func() {
		unblockRemoval()
		awaitTestSidecarCloseValue(t, firstReturned)
	}
}

// The second public Close fences cached and first-access wrappers before the core finishes closing.
func TestSidecarConnectionsListFencesPublicClose(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	connections := local.Connections()
	if connections.owner != local || connections.args.local != local.Core() || connections.args.ctx != local.ctx {
		t.Fatal("Connections did not capture the local Sidecar, core, and context")
	}
	if data, err := connections.List(); data != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Fatalf("the open wrapper answered %q, %v", data, err)
	}

	readStarted := make(chan struct{}, 2)
	releaseRead := make(chan struct{})
	unblockRead := sync.OnceFunc(func() { close(releaseRead) })
	defer unblockRead()
	read := func(statuses []sidecar.ConnectionStatus, readErr error) <-chan testSidecarConnectionsReply {
		result := make(chan testSidecarConnectionsReply, 1)
		go func() {
			data, err := connections.listWithRead(func(context.Context) ([]sidecar.ConnectionStatus, error) {
				readStarted <- struct{}{}
				<-releaseRead
				return statuses, readErr
			})
			result <- testSidecarConnectionsReply{data: data, err: err}
		}()
		return result
	}
	storageErr := errors.New("the connection read failed")
	rowsResult := read([]sidecar.ConnectionStatus{{Label: "Former account"}}, nil)
	errorResult := read(nil, storageErr)
	awaitTestSidecarCloseValue(t, readStarted)
	awaitTestSidecarCloseValue(t, readStarted)

	finishClose := holdTestSidecarConnectionsClose(t, local)
	if data, err := connections.List(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("the retained public wrapper answered %q, %v", data, err)
	}
	called := false
	if data, err := connections.listWithRead(func(context.Context) ([]sidecar.ConnectionStatus, error) {
		called = true
		return nil, storageErr
	}); called || data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("the closed owner answered %q, %v and read was called: %t", data, err, called)
	}

	unblockRead()
	for _, result := range []<-chan testSidecarConnectionsReply{rowsResult, errorResult} {
		reply := awaitTestSidecarCloseValue(t, result)
		if reply.data != "" || !errors.Is(reply.err, sidecar.ErrSidecarClosed) || errors.Is(reply.err, storageErr) {
			t.Errorf("an in-flight list returned %q, %v", reply.data, reply.err)
		}
	}
	finishClose()

	lateLocal := newTestSidecarWorld(t).open(t)
	finishLateClose := holdTestSidecarConnectionsClose(t, lateLocal)
	lateLocal.stateLock.Lock()
	cached := lateLocal.connections
	lateLocal.stateLock.Unlock()
	if cached != nil {
		t.Fatal("the second Sidecar had already made a connections wrapper")
	}
	lateConnections := lateLocal.Connections()
	if lateConnections.owner != lateLocal || lateConnections.args.local != lateLocal.Core() ||
		lateConnections.args.ctx != lateLocal.ctx {
		t.Fatal("first access after Close did not capture that Sidecar")
	}
	if data, err := lateConnections.List(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("first access after Close answered %q, %v", data, err)
	}
	finishLateClose()
}

// Returns a fixture reply while the owner lock is held and observes the reader waiting on that lock.
func holdTestSidecarConnectionsReply(t *testing.T, local *Sidecar, reply func(), result <-chan testSidecarConnectionsReply) {
	t.Helper()
	local.stateLock.Lock()
	defer local.stateLock.Unlock()
	reply()
	wait, cancel := context.WithTimeout(t.Context(), testSidecarTimeout)
	defer cancel()
	probe := time.NewTicker(10 * time.Millisecond)
	defer probe.Stop()
	for {
		for stack := range captureGoroutineStacks() {
			if strings.Contains(stack, "(*SidecarConnections).listWithRead") &&
				strings.Contains(stack, "(*Mutex).lockSlow") &&
				strings.Contains(stack, "TestSidecarConnectionsListResamplesAfterOwnerContention.func") {
				return
			}
		}
		select {
		case answer := <-result:
			t.Fatalf("the list bypassed the held owner lock: %q, %v", answer.data, answer.err)
		case <-wait.Done():
			t.Fatal("the list did not reach the held owner lock")
		case <-probe.C:
		}
	}
}

// The owner check can require a fresh list, with at most two reads per call.
func TestSidecarConnectionsListResamplesAfterOwnerContention(t *testing.T) {
	for _, holdSecondReply := range []bool{false, true} {
		world := newTestSidecarWorld(t)
		local := world.open(t)
		connections := local.Connections()
		readStarted := make(chan int, 2)
		firstReply, secondReply := make(chan struct{}), make(chan struct{})
		allowFirstReply := sync.OnceFunc(func() { close(firstReply) })
		allowSecondReply := sync.OnceFunc(func() { close(secondReply) })
		t.Cleanup(allowFirstReply)
		t.Cleanup(allowSecondReply)
		result := make(chan testSidecarConnectionsReply, 1)
		var reads atomic.Int32
		go func() {
			data, err := connections.listWithRead(func(context.Context) ([]sidecar.ConnectionStatus, error) {
				switch read := int(reads.Add(1)); read {
				case 1:
					readStarted <- read
					<-firstReply
					return []sidecar.ConnectionStatus{{Label: "Former account"}}, nil
				case 2:
					readStarted <- read
					<-secondReply
					return []sidecar.ConnectionStatus{{Label: "Current account"}}, nil
				default:
					return nil, errors.New("the connection list tried a third read")
				}
			})
			result <- testSidecarConnectionsReply{data: data, err: err}
		}()

		if read := awaitTestSidecarCloseValue(t, readStarted); read != 1 {
			t.Fatalf("the first read had index %d", read)
		}
		holdTestSidecarConnectionsReply(t, local, allowFirstReply, result)
		if read := awaitTestSidecarCloseValue(t, readStarted); read != 2 {
			t.Fatalf("the refreshed read had index %d", read)
		}
		if holdSecondReply {
			holdTestSidecarConnectionsReply(t, local, allowSecondReply, result)
		} else {
			allowSecondReply()
		}
		answer := awaitTestSidecarCloseValue(t, result)
		if holdSecondReply {
			if answer.data != "" || !errors.Is(answer.err, sidecar.ErrConnectionRefused) {
				t.Errorf("the second contended read answered %q, %v", answer.data, answer.err)
			}
		} else {
			want := `[{"label":"Current account","service":"","account":"","state":"","features":null,"scopes":null}]`
			if answer.data != want || answer.err != nil {
				t.Errorf("the fresh read answered %q, %v", answer.data, answer.err)
			}
		}
		if count := reads.Load(); count != 2 {
			t.Errorf("held second reply %t: made %d reads, want 2", holdSecondReply, count)
		}
		world.close(t, local)
	}
}

// While the SDK owner stays open, the read preserves the metadata JSON and the original error.
func TestSidecarConnectionsListKeepsOpenResults(t *testing.T) {
	local := newTestSidecarWorld(t).open(t)
	connections := local.Connections()
	storageErr := errors.New("the connection store is unavailable")
	for _, check := range []struct {
		statuses []sidecar.ConnectionStatus
		readErr  error
		want     string
	}{
		{statuses: []sidecar.ConnectionStatus{}, want: "[]"},
		{statuses: []sidecar.ConnectionStatus{{
			Label:    "Personal calendar",
			Service:  "calendar",
			Account:  "Personal",
			State:    sidecar.ConnectionStateActive,
			Features: []sidecar.ConnectionFeature{{Name: "events", On: true}},
			Scopes:   []string{"events.read"},
		}}, want: `[{"label":"Personal calendar","service":"calendar","account":"Personal","state":"active","features":[{"name":"events","on":true}],"scopes":["events.read"]}]`},
		{readErr: storageErr},
	} {
		data, err := connections.listWithRead(func(ctx context.Context) ([]sidecar.ConnectionStatus, error) {
			if ctx != local.ctx {
				t.Error("the list substituted another context")
			}
			return check.statuses, check.readErr
		})
		if data != check.want || !errors.Is(err, check.readErr) {
			t.Errorf("the open owner answered %q, %v, want %q, %v", data, err, check.want, check.readErr)
		}
	}

	if data, err := connections.listWithRead(func(context.Context) ([]sidecar.ConnectionStatus, error) {
		local.cancel()
		return []sidecar.ConnectionStatus{{Label: "Canceled account"}}, nil
	}); data != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("a read that lost its context returned %q, %v", data, err)
	}
	called := false
	if data, err := connections.listWithRead(func(context.Context) ([]sidecar.ConnectionStatus, error) {
		called = true
		return nil, storageErr
	}); called || data != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("the canceled owner answered %q, %v and read was called: %t", data, err, called)
	}
}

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

// With no backend a read answers that the part is not built. Over a daemon each read sends its own method unconfirmed:
// one that does not serve it answers unsupported, a refusal is the core's error, and rows come back as they were sent.
func TestSidecarConnectionsReadsOverADaemon(t *testing.T) {
	reads := func(owner *Sidecar) map[string]func() (string, error) {
		connections := owner.Connections()
		return map[string]func() (string, error){
			sidecar.DaemonMethodConnectionsStatuses: connections.List,
			sidecar.DaemonMethodConnectionsServices: connections.Services,
			sidecar.DaemonMethodConnectionsServicesShown: func() (string, error) {
				return connections.ServicesWithDisclosures("fr")
			},
		}
	}
	for method, read := range reads(&Sidecar{}) {
		if data, err := read(); data != "" || !errors.Is(err, ErrSidecarComputeNotBuilt) {
			t.Errorf("%s with no backend got %q, %v", method, data, err)
		}
	}
	for method := range reads(&Sidecar{}) {
		older := newTestComputeDaemon(nil)
		if data, err := reads(&Sidecar{remote: older})[method](); data != "" || !errors.Is(err, errSidecarRemoteNoMethod) {
			t.Errorf("%s of an older daemon got %q, %v", method, data, err)
		}
		if calls := older.taken(); len(calls) != 1 || calls[0].method != method || calls[0].confirmed {
			t.Errorf("%s sent %+v", method, calls)
		}
		daemon := newTestComputeDaemon(map[string]any{method: []map[string]any{}})
		if data, err := reads(&Sidecar{remote: daemon})[method](); data != "[]" || err != nil {
			t.Errorf("%s of a member with none got %q, %v", method, data, err)
		}
	}
	for code, want := range map[string]error{
		sidecar.DaemonConnectionCodeNotEnrolled:  sidecar.ErrSidecarNoIdentity,
		sidecar.DaemonConnectionCodePolicyUnread: sidecar.ErrComputePolicyUnread,
		sidecar.DaemonConnectionCodeRefused:      sidecar.ErrConnectionRefused,
		"a code of a later daemon":               sidecar.ErrConnectionRefused,
	} {
		daemon := newTestComputeDaemon(map[string]any{sidecar.DaemonMethodConnectionsServices: &sidecar.DaemonConnectionRefusalReply{
			Refusal: &sidecar.DaemonConnectionRefusal{Code: code}}})
		if data, err := (&Sidecar{remote: daemon}).Connections().Services(); data != "" || !errors.Is(err, want) {
			t.Errorf("the refusal %s got %q, %v", code, data, err)
		}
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
			if strings.Contains(stack, "readSidecarConnectionMetadata") &&
				strings.Contains(stack, "(*Mutex).lockSlow") &&
				strings.Contains(stack, t.Name()+".func") {
				return
			}
		}
		select {
		case answer := <-result:
			t.Fatalf("the read bypassed the held owner lock: %q, %v", answer.data, answer.err)
		case <-wait.Done():
			t.Fatal("the read did not reach the held owner lock")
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

// A local SDK owner with no enrolled network, host credential scan, or attestation fetch source.
func openTestSidecarConnectionServices(t *testing.T) *Sidecar {
	t.Helper()
	return newTestSidecarWorld(t).openWith(t, DefaultSidecarSettings(), &sidecarLocalOptions{
		adjustCoreSettings: func(settings *sidecar.SidecarSettings) {
			settings.Attest = sidecar.DefaultAttestSettings()
			settings.Attest.FetchBaseUrls = []string{}
		},
		hostCredentialStores: func() []sidecar.SidecarHostCredentialStore { return nil },
	})
}

// The new public method calls the real local core and never dispatches a remote daemon method.
func TestSidecarConnectionsServicesRequiresLocalIdentity(t *testing.T) {
	local := openTestSidecarConnectionServices(t)
	if data, err := local.Connections().Services(); data != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Fatalf("the unenrolled owner gave %q, %v", data, err)
	}
}

// Browsing for disclosure text checks local enrollment without opening the SDK's disclosure state.
func TestSidecarConnectionsServicesWithDisclosuresRequiresLocalIdentity(t *testing.T) {
	local := openTestSidecarConnectionServices(t)
	if data, err := local.Connections().ServicesWithDisclosures("fr-CA"); data != "" || !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Fatalf("the unenrolled owner gave %q, %v", data, err)
	}
	local.stateLock.Lock()
	memory := local.disclosures
	local.stateLock.Unlock()
	if memory != nil {
		t.Fatal("the browse initialized the SDK's shown-disclosure state")
	}
}

// An owner with neither a core nor a daemon has nothing to browse with, and a daemon too old to serve the browse answers
// the id a screen shows.
func TestSidecarConnectionsServicesNeedABackend(t *testing.T) {
	for want, owner := range map[error]*Sidecar{ErrSidecarComputeNotBuilt: {}, errSidecarRemoteNoMethod: {remote: newTestComputeDaemon(nil)}} {
		if data, err := owner.Connections().Services(); data != "" || !errors.Is(err, want) {
			t.Errorf("the services: %q, %v, want %v", data, err, want)
		}
		if data, err := owner.Connections().ServicesWithDisclosures("fr-CA"); data != "" || !errors.Is(err, want) {
			t.Errorf("the services with disclosures: %q, %v, want %v", data, err, want)
		}
	}
}

// The public owner dominates a result or error after two closers, including a first access after close.
func TestSidecarConnectionsServicesFencesPublicClose(t *testing.T) {
	local := openTestSidecarConnectionServices(t)
	connections := local.Connections()
	readStarted := make(chan struct{}, 3)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	read := func(services []*sidecar.ServiceListedService, readErr error) <-chan testSidecarConnectionsReply {
		result := make(chan testSidecarConnectionsReply, 1)
		go func() {
			data, err := readSidecarConnectionMetadata(connections, func(context.Context) ([]*sidecar.ServiceListedService, error) {
				readStarted <- struct{}{}
				<-release
				return services, readErr
			})
			result <- testSidecarConnectionsReply{data: data, err: err}
		}()
		return result
	}
	parseErr := errors.New("the earlier service catalogue could not be read")
	rows := read([]*sidecar.ServiceListedService{{Id: "former"}}, nil)
	failure := read(nil, parseErr)
	disclosures := make(chan testSidecarConnectionsReply, 1)
	go func() {
		data, err := readSidecarConnectionMetadata(connections, func(context.Context) ([]*sidecar.ConnectionServiceWithDisclosure, error) {
			readStarted <- struct{}{}
			<-release
			return []*sidecar.ConnectionServiceWithDisclosure{{
				ServiceListedService: &sidecar.ServiceListedService{Id: "former"},
				PolicyVersion:        4,
				Disclosure: sidecar.ConnectionServiceDisclosure{
					Id: "connect:former", Version: 1, Locale: "en", Summary: "Former service",
				},
			}}, nil
		})
		disclosures <- testSidecarConnectionsReply{data: data, err: err}
	}()
	awaitTestSidecarCloseValue(t, readStarted)
	awaitTestSidecarCloseValue(t, readStarted)
	awaitTestSidecarCloseValue(t, readStarted)

	finish := holdTestSidecarConnectionsClose(t, local)
	if _, err := local.Core().ConnectionServices(local.ctx); !errors.Is(err, sidecar.ErrSidecarNoIdentity) {
		t.Errorf("the core no longer gave its live no-identity reply: %v", err)
	}
	if data, err := connections.Services(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("a retained wrapper after close gave %q, %v", data, err)
	}
	if data, err := connections.ServicesWithDisclosures("fr-CA"); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("a retained wrapper after close gave %q, %v for disclosures", data, err)
	}
	called := false
	if data, err := readSidecarConnectionMetadata(connections, func(context.Context) ([]*sidecar.ServiceListedService, error) {
		called = true
		return nil, parseErr
	}); called || data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("a closed owner gave %q, %v with read called %t", data, err, called)
	}
	unblock()
	for _, result := range []<-chan testSidecarConnectionsReply{rows, failure, disclosures} {
		reply := awaitTestSidecarCloseValue(t, result)
		if reply.data != "" || !errors.Is(reply.err, sidecar.ErrSidecarClosed) || errors.Is(reply.err, parseErr) {
			t.Errorf("an in-flight Browse gave %q, %v", reply.data, reply.err)
		}
	}
	finish()

	late := openTestSidecarConnectionServices(t)
	finishLate := holdTestSidecarConnectionsClose(t, late)
	late.stateLock.Lock()
	cached := late.connections
	late.stateLock.Unlock()
	if cached != nil {
		t.Fatal("the second owner already held a Connections wrapper")
	}
	if data, err := late.Connections().Services(); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("the first access after close gave %q, %v", data, err)
	}
	if data, err := late.Connections().ServicesWithDisclosures("fr-CA"); data != "" || !errors.Is(err, sidecar.ErrSidecarClosed) {
		t.Errorf("the first access after close gave %q, %v for disclosures", data, err)
	}
	finishLate()
}

// A second owner-lock collision withholds both snapshots without calling the service reader a third time.
func TestSidecarConnectionsServicesResamplesAfterOwnerContention(t *testing.T) {
	local := openTestSidecarConnectionServices(t)
	connections := local.Connections()
	start := make(chan int32, 2)
	first, second := make(chan struct{}), make(chan struct{})
	finishFirst := sync.OnceFunc(func() { close(first) })
	finishSecond := sync.OnceFunc(func() { close(second) })
	t.Cleanup(finishFirst)
	t.Cleanup(finishSecond)
	result := make(chan testSidecarConnectionsReply, 1)
	var reads atomic.Int32
	go func() {
		data, err := readSidecarConnectionMetadata(connections, func(context.Context) ([]*sidecar.ServiceListedService, error) {
			switch index := reads.Add(1); index {
			case 1:
				start <- index
				<-first
				return []*sidecar.ServiceListedService{{Id: "former"}}, nil
			case 2:
				start <- index
				<-second
				return []*sidecar.ServiceListedService{{Id: "latest"}}, nil
			default:
				return nil, errors.New("a third catalogue read was attempted")
			}
		})
		result <- testSidecarConnectionsReply{data: data, err: err}
	}()
	if index := awaitTestSidecarCloseValue(t, start); index != 1 {
		t.Fatalf("the first catalogue read had index %d", index)
	}
	holdTestSidecarConnectionsReply(t, local, finishFirst, result)
	if index := awaitTestSidecarCloseValue(t, start); index != 2 {
		t.Fatalf("the new catalogue read had index %d", index)
	}
	holdTestSidecarConnectionsReply(t, local, finishSecond, result)
	reply := awaitTestSidecarCloseValue(t, result)
	if reply.data != "" || !errors.Is(reply.err, sidecar.ErrConnectionRefused) || reads.Load() != 2 {
		t.Fatalf("two collisions gave %q, %v after %d reads", reply.data, reply.err, reads.Load())
	}
}

// The same owner guard preserves exact metadata, authorized empty arrays and errors, with cancellation last.
func TestSidecarConnectionsServicesKeepsOpenResults(t *testing.T) {
	local := openTestSidecarConnectionServices(t)
	connections := local.Connections()
	parseErr := errors.New("the service catalogue is unavailable")
	for _, check := range []struct {
		services []*sidecar.ServiceListedService
		err      error
		want     string
	}{
		{services: []*sidecar.ServiceListedService{}, want: "[]"},
		{services: []*sidecar.ServiceListedService{{Id: "notes", Name: "Notes", Features: []*sidecar.ServiceListedWords{{Name: "read", Words: "Read notes"}}}},
			want: `[{"id":"notes","name":"Notes","features":[{"name":"read","words":"Read notes"}]}]`},
		{err: parseErr},
	} {
		data, err := readSidecarConnectionMetadata(connections, func(ctx context.Context) ([]*sidecar.ServiceListedService, error) {
			if ctx != local.ctx {
				t.Error("the service read substituted another context")
			}
			return check.services, check.err
		})
		if data != check.want || !errors.Is(err, check.err) {
			t.Errorf("the open service read gave %q, %v, want %q, %v", data, err, check.want, check.err)
		}
	}
	if data, err := readSidecarConnectionMetadata(connections, func(context.Context) ([]*sidecar.ServiceListedService, error) {
		local.cancel()
		return []*sidecar.ServiceListedService{{Id: "earlier"}}, nil
	}); data != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("the canceled owner gave %q, %v", data, err)
	}
	called := false
	if data, err := readSidecarConnectionMetadata(connections, func(context.Context) ([]*sidecar.ServiceListedService, error) {
		called = true
		return nil, parseErr
	}); called || data != "" || !errors.Is(err, context.Canceled) {
		t.Errorf("the canceled owner gave %q, %v with read called %t", data, err, called)
	}
}

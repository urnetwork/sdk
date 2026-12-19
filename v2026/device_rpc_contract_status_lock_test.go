package sdk

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/rpc"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The real net/rpc stream accepts HTTP methods while one status method is
// parked. No production endpoint, device identity, or network credential is used.
// The getter's read runs in the background (device_remote_getter_read.go): the
// first status call parks until released, and a later one, a read that asks
// again after a change overtook the parked one, answers the status at once.
type pickerBlockedStatusRpc struct {
	entered    chan struct{}
	release    chan struct{}
	requests   chan *DeviceRemoteHttpRequest
	stateLock  sync.Mutex
	parked     bool
	status     *ContractStatus
	err        error
	statusCall func() (*ContractStatus, error)
}

func (s *pickerBlockedStatusRpc) GetContractStatus(_ RpcNoArg, result **DeviceRemoteContractStatus) error {
	if s.statusCall != nil {
		status, err := s.statusCall()
		*result = &DeviceRemoteContractStatus{ContractStatus: status}
		return err
	}
	park := func() bool {
		s.stateLock.Lock()
		defer s.stateLock.Unlock()
		park := !s.parked
		s.parked = true
		return park
	}()
	if park {
		close(s.entered)
		<-s.release
	}
	s.stateLock.Lock()
	defer s.stateLock.Unlock()
	*result = &DeviceRemoteContractStatus{ContractStatus: s.status}
	return s.err
}

// What the device answers from now on.
func (s *pickerBlockedStatusRpc) setStatus(status *ContractStatus) {
	s.stateLock.Lock()
	defer s.stateLock.Unlock()
	s.status = status
}

// What GetContractStatus answers now, without starting a read.
func pickerKnownContractStatus(remote *DeviceRemote) *ContractStatus {
	remote.stateLock.Lock()
	defer remote.stateLock.Unlock()
	return remote.contractStatusWithLock()
}

func (s *pickerBlockedStatusRpc) HttpGetRaw(request *DeviceRemoteHttpRequest, _ RpcVoid) error {
	s.requests <- request
	return nil
}

func (s *pickerBlockedStatusRpc) HttpPostRaw(request *DeviceRemoteHttpRequest, _ RpcVoid) error {
	s.requests <- request
	return nil
}

func newPickerStatusRpc(t *testing.T) (*DeviceRemote, *pickerBlockedStatusRpc, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	clientConn, serverConn := net.Pipe()
	backend := &pickerBlockedStatusRpc{
		entered: make(chan struct{}), release: make(chan struct{}),
		requests: make(chan *DeviceRemoteHttpRequest, 2), status: &ContractStatus{Premium: true},
	}
	server := rpc.NewServer()
	if err := server.RegisterName("DeviceLocalRpc", backend); err != nil {
		t.Fatal(err)
	}
	go server.ServeConn(serverConn)
	service := &rpcClientWithTimeout{ctx: ctx, log: connect.NewNoopLogger(), timeout: time.Minute,
		closeClient: clientConn.Close, client: newDeviceRpcClient(clientConn)}
	settings := defaultDeviceRpcSettings()
	settings.RequireRemoteApi = true
	remote := &DeviceRemote{ctx: ctx, settings: settings, service: service, remoteConnected: true,
		httpResponseChannels:          map[connect.Id]chan *DeviceRemoteHttpResponse{},
		contractStatusChangeListeners: map[connect.Id]ContractStatusChangeListener{}}
	var once sync.Once
	release := func() { once.Do(func() { close(backend.release) }) }
	t.Cleanup(func() { release(); cancel(); service.Close(); serverConn.Close() })
	return remote, backend, release
}

func requirePickerStatusUnlocked(t *testing.T, remote *DeviceRemote) {
	t.Helper()
	// A mutex waiter is not durably blocked to synctest. Fail before Wait on
	// the regressed implementation instead of hanging the entire test bubble.
	if !remote.stateLock.TryLock() {
		t.Fatal("blocked status RPC holds the shared lock needed by initial GET, city POST, and their responses")
	}
	remote.stateLock.Unlock()
}

func TestDeviceRemotePickerHttpDoesNotWaitForContractStatus(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		remote, backend, release := newPickerStatusRpc(t)
		ended := deviceRemoteBackgroundRuns(remote, "DeviceLocalRpc.GetContractStatus")
		// the getter answers at once, what the remote knew; its read in the
		// background is the status call the device parks
		if got := remote.GetContractStatus(); got != nil {
			t.Fatalf("the getter answered %+v before any status landed", got)
		}
		<-backend.entered
		requirePickerStatusUnlocked(t, remote)
		type result struct {
			method, body string
			err          error
		}
		completed := make(chan result, 2)
		go func() {
			body, err := remote.httpGetRaw(t.Context(), "https://picker.invalid/network/provider-locations", "")
			completed <- result{"GET", string(body), err}
		}()
		go func() {
			body, err := remote.httpPostRaw(t.Context(), "https://picker.invalid/network/find-provider-locations", []byte(`{"query":"Test City"}`), "")
			completed <- result{"POST", string(body), err}
		}()
		synctest.Wait()
		if len(backend.requests) != 2 {
			t.Fatalf("initial GET and city POST parked behind status RPC: reached=%d, want 2", len(backend.requests))
		}
		// Return the two real bridge responses in reverse order. The old status
		// call remains blocked throughout both request and response delivery.
		first, second := <-backend.requests, <-backend.requests
		for _, request := range []*DeviceRemoteHttpRequest{second, first} {
			method := "GET"
			if len(request.RequestBodyBytes) > 0 {
				method = "POST"
			}
			remote.httpResponse(newDeviceRemoteHttpResponseWithLimit(request.RequestId, []byte(method), nil, 1024))
		}
		for range 2 {
			got := <-completed
			if got.err != nil || got.body != got.method {
				t.Fatalf("response pairing: %+v", got)
			}
		}
		release()
		<-ended
		if got := pickerKnownContractStatus(remote); got == nil || !got.Premium {
			t.Fatalf("status after its read landed=%+v", got)
		}
		remote.stateLock.Lock()
		defer remote.stateLock.Unlock()
		if len(remote.httpResponseChannels) != 0 {
			t.Fatal("HTTP response registration leaked")
		}
	})
}

func TestDeviceRemoteHttpKeepsResponseReceivedBeforeWait(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				remote, backend, _ := newPickerStatusRpc(t)
				remote.log = connect.NewNoopLogger()
				reverse := newDeviceRemoteRpc(t.Context(), remote)
				defer func() {
					reverse.Close()
					<-reverse.done
				}()
				server := rpc.NewServer()
				if err := server.RegisterName("DeviceRemoteRpc", reverse); err != nil {
					t.Fatal(err)
				}
				clientConn, serverConn := net.Pipe()
				go server.ServeConn(serverConn)
				client := newDeviceRpcClient(clientConn)
				defer client.Close()

				registered := make(chan connect.Id, 1)
				receive := make(chan struct{})
				defer close(receive)
				remote.testingBeforeHttpResponseWait = func(id connect.Id) {
					registered <- id
					<-receive
				}

				const url = "https://reply.invalid/refresh"
				requestBody := ""
				if method == http.MethodPost {
					requestBody = "synthetic request"
				}
				type result struct {
					body []byte
					err  error
				}
				start := func(ctx context.Context) (connect.Id, <-chan result) {
					t.Helper()
					completed := make(chan result, 1)
					go func() {
						if method == http.MethodGet {
							body, err := remote.httpGetRaw(ctx, url, "")
							completed <- result{body, err}
						} else {
							body, err := remote.httpPostRaw(ctx, url, []byte(requestBody), "")
							completed <- result{body, err}
						}
					}()
					select {
					case id := <-registered:
						request := <-backend.requests
						if request.RequestId != id || request.RequestUrl != url || string(request.RequestBodyBytes) != requestBody {
							t.Fatalf("forward request does not match the registered %s request", method)
						}
						return id, completed
					case got := <-completed:
						t.Fatalf("%s completed before registering: %v", method, got.err)
						return connect.Id{}, nil
					}
				}
				requirePending := func(id connect.Id, want bool) {
					t.Helper()
					remote.stateLock.Lock()
					_, pending := remote.httpResponseChannels[id]
					remote.stateLock.Unlock()
					if pending != want {
						t.Fatalf("request %v registered = %t, want %t", id, pending, want)
					}
				}
				reply := func(response *DeviceRemoteHttpResponse) {
					t.Helper()
					var void RpcVoid
					if err := client.Call("DeviceRemoteRpc.HttpResponse", response, &void); err != nil {
						t.Fatal(err)
					}
					dispatched := make(chan struct{})
					reverse.dispatch(func() { close(dispatched) })
					synctest.Wait()
					select {
					case <-dispatched:
					default:
						t.Fatal("reverse HTTP response blocked the callback dispatcher")
					}
				}

				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				canceledId, canceled := start(ctx)
				requirePending(canceledId, true)
				cancel()
				receive <- struct{}{}
				if got := <-canceled; len(got.body) != 0 || got.err == nil || got.err.Error() != "Done" {
					t.Fatalf("canceled request returned body %q and error %v", got.body, got.err)
				}
				requirePending(canceledId, false)

				id, completed := start(t.Context())
				reply(newDeviceRemoteHttpResponse(canceledId, []byte("late canceled reply"), nil))
				requirePending(id, true)

				want := &connect.HttpStatusError{
					StatusCode: http.StatusUnauthorized,
					Status:     "401 Unauthorized",
					Body:       []byte("{\"code\":\"session_revoked\"}"),
				}
				// Finish dispatch of the typed reply and a duplicate while the
				// caller is still paused outside its receive select.
				reply(newDeviceRemoteHttpResponse(id, nil, want))
				reply(newDeviceRemoteHttpResponse(id, []byte("duplicate reply"), nil))
				requirePending(id, false)
				receive <- struct{}{}

				got := <-completed
				var status *connect.HttpStatusError
				if len(got.body) != 0 || !errors.As(got.err, &status) || status.StatusCode != want.StatusCode ||
					status.Status != want.Status || string(status.Body) != string(want.Body) {
					t.Fatalf("early %s reply returned body %q and error %v, want HTTP %s with body %q", method, got.body, got.err, want.Status, want.Body)
				}
			})
		})
	}
}

func TestDeviceRemoteContractStatusKeepsNewerNotification(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		remote, backend, release := newPickerStatusRpc(t)
		ended := deviceRemoteBackgroundRuns(remote, "DeviceLocalRpc.GetContractStatus")
		remote.GetContractStatus()
		<-backend.entered
		requirePickerStatusUnlocked(t, remote)
		notified := make(chan struct{})
		latest := &ContractStatus{NoPermission: true}
		// the device changed its status and reports it; the parked answer
		// predates the change
		backend.setStatus(latest)
		go func() { remote.contractStatusChanged(latest); close(notified) }()
		synctest.Wait()
		select {
		case <-notified:
		default:
			t.Fatal("status notification waited behind status RPC")
		}
		if got := pickerKnownContractStatus(remote); got != latest {
			t.Fatalf("the getter does not answer the newer notification: %+v", got)
		}
		release()
		<-ended
		if got := pickerKnownContractStatus(remote); got == nil || !got.NoPermission || got.Premium {
			t.Fatalf("old RPC replaced newer notification: %+v", got)
		}
	})
}

// The old generation's status read answers late, with a status or an error,
// after a replacement generation took the service.
func TestDeviceRemoteContractStatusOldGenerationCannotCloseReplacement(t *testing.T) {
	for _, fail := range []bool{false, true} {
		lateAnswer := map[bool]string{false: "late success", true: "late error"}[fail]
		synctest.Test(t, func(t *testing.T) {
			remote, backend, release := newPickerStatusRpc(t)
			ended := deviceRemoteBackgroundRuns(remote, "DeviceLocalRpc.GetContractStatus")
			if fail {
				backend.err = errors.New("synthetic old status error")
			}
			remote.GetContractStatus()
			<-backend.entered
			requirePickerStatusUnlocked(t, remote)
			replaced := make(chan struct{})
			latest := &ContractStatus{InsufficientBalance: true}
			// the replacement generation's device, which a read that asks
			// again after the old answer reaches, and which answers the
			// status the replacement brought
			replacementBackend := &pickerBlockedStatusRpc{parked: true, status: latest}
			replacementServer := rpc.NewServer()
			if err := replacementServer.RegisterName("DeviceLocalRpc", replacementBackend); err != nil {
				t.Fatalf("%s: %v", lateAnswer, err)
			}
			replacementClientConn, replacementServerConn := net.Pipe()
			go replacementServer.ServeConn(replacementServerConn)
			replacement := &rpcClientWithTimeout{ctx: t.Context(), log: connect.NewNoopLogger(), timeout: time.Minute,
				closeClient: replacementClientConn.Close, client: newDeviceRpcClient(replacementClientConn)}
			defer func() {
				replacement.Close()
				replacementServerConn.Close()
			}()
			go func() {
				remote.stateLock.Lock()
				remote.service = replacement
				remote.lastKnownState.ContractStatus.Set(latest)
				remote.stateLock.Unlock()
				close(replaced)
			}()
			synctest.Wait()
			select {
			case <-replaced:
			default:
				t.Fatalf("%s: service replacement waited behind status RPC", lateAnswer)
			}
			release()
			<-ended
			if got := pickerKnownContractStatus(remote); got == nil || !got.InsufficientBalance || got.Premium {
				t.Fatalf("%s: stale generation published status: %+v", lateAnswer, got)
			}
			if remote.getService() != replacement || !remote.GetRemoteConnected() {
				t.Fatalf("%s: old status error closed replacement", lateAnswer)
			}
		})
	}
}

// A getter called while its read is out answers at once and starts no
// concurrent read: it shares the read out and the one that follows it, which
// starts after the call, so an older answer never lands after a newer one.
func TestDeviceRemoteContractStatusReadsDoNotOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		remote, backend, release := newPickerStatusRpc(t)
		ended := deviceRemoteBackgroundRuns(remote, "DeviceLocalRpc.GetContractStatus")
		var calls atomic.Int32
		backend.statusCall = func() (*ContractStatus, error) {
			if calls.Add(1) == 1 {
				close(backend.entered)
				<-backend.release
				return &ContractStatus{Premium: true}, nil
			}
			return &ContractStatus{NoPermission: true}, nil
		}
		remote.GetContractStatus()
		<-backend.entered
		requirePickerStatusUnlocked(t, remote)
		if got := remote.GetContractStatus(); got != nil {
			t.Fatalf("the call made while the read was out answered %+v, want what the remote knew", got)
		}
		synctest.Wait()
		if n := calls.Load(); n != 1 {
			t.Fatalf("%d status calls while the first was out, want 1", n)
		}
		release()
		<-ended
		if n := calls.Load(); n != 2 {
			t.Fatalf("%d status calls, want the first and the one after it", n)
		}
		if got := pickerKnownContractStatus(remote); got == nil || !got.NoPermission || got.Premium {
			t.Fatalf("the read after the call did not stand: %+v", got)
		}
	})
}

// The status read fails, by an error from the device or by its call timeout,
// while the remote holds a cached status.
func TestDeviceRemoteContractStatusFailureRetainsCache(t *testing.T) {
	for _, timeout := range []bool{false, true} {
		failure := map[bool]string{false: "server error", true: "rpc timeout"}[timeout]
		synctest.Test(t, func(t *testing.T) {
			remote, backend, release := newPickerStatusRpc(t)
			cached := &ContractStatus{InsufficientBalance: true}
			remote.lastKnownState.ContractStatus.Set(cached)
			if timeout {
				remote.service.timeout = 50 * time.Millisecond
			} else {
				backend.err = errors.New("synthetic current status error")
			}
			ended := deviceRemoteBackgroundRuns(remote, "DeviceLocalRpc.GetContractStatus")
			if got := remote.GetContractStatus(); got != cached {
				t.Fatalf("%s: the getter did not answer the cache: %+v", failure, got)
			}
			<-backend.entered
			requirePickerStatusUnlocked(t, remote)
			if !timeout {
				release()
			}
			// the read fails: an error from the device, or its call timeout
			<-ended
			if got := pickerKnownContractStatus(remote); got != cached {
				t.Fatalf("%s: status failure discarded cache: %+v", failure, got)
			}
			if remote.getService() != nil || remote.GetRemoteConnected() {
				t.Fatalf("%s: failed current service stayed connected", failure)
			}
		})
	}
}

func TestDeviceRemoteContractStatusWithoutNativeServiceUsesCache(t *testing.T) {
	remote := &DeviceRemote{settings: defaultDeviceRpcSettings()}
	if got := remote.GetContractStatus(); got != nil {
		t.Fatalf("empty status=%+v", got)
	}
	cached := &ContractStatus{Premium: true}
	remote.lastKnownState.ContractStatus.Set(cached)
	// Browser services cannot be synchronously called; they retain the same
	// cache-only behavior as an ordinary disconnected native remote.
	remote.browserService = &rpcClientWithTimeout{}
	if got := remote.GetContractStatus(); got != cached {
		t.Fatalf("disconnected/browser status=%+v", got)
	}
}

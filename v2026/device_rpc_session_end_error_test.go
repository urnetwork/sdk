package sdk

// What a call reads as when the device rpc session ends before its answer: a
// request that is safe to repeat is tried again, and a sign-in is only when its
// request reached nobody.

import (
	"bytes"
	"context"
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// The client's end of a connection whose peer sends answer, once ready closes,
// and then ends it.
type testingRpcAnswerConn struct {
	ready  chan struct{}
	answer *bytes.Reader
}

func (self *testingRpcAnswerConn) Read(p []byte) (int, error) {
	<-self.ready
	return self.answer.Read(p)
}

func (self *testingRpcAnswerConn) Write(p []byte) (int, error) { return len(p), nil }
func (self *testingRpcAnswerConn) Close() error                { return nil }

// The errors of two calls in flight on a connection that ends keepByteCount
// into the body of the first one's answer.
func testingRpcErrorsOfAnAnswerCut(t *testing.T, response *deviceRpcResponse, body any, keepByteCount int) (first error, second error) {
	t.Helper()
	answer := &bytes.Buffer{}
	encoder := gob.NewEncoder(answer)
	if err := encoder.Encode(response); err != nil {
		t.Fatal(err)
	}
	headerByteCount := answer.Len()
	if err := encoder.Encode(body); err != nil {
		t.Fatal(err)
	}
	if answer.Len() <= headerByteCount+keepByteCount {
		t.Fatalf("a body of %d bytes is not cut after %d", answer.Len()-headerByteCount, keepByteCount)
	}
	conn := &testingRpcAnswerConn{
		ready:  make(chan struct{}),
		answer: bytes.NewReader(answer.Bytes()[:headerByteCount+keepByteCount]),
	}
	client := newDeviceRpcClient(conn)
	defer client.Close()
	firstCall := client.Go("Test.Get", 0, new([]byte), nil)
	secondCall := client.Go("Test.Get", 0, new([]byte), nil)
	close(conn.ready)
	return (<-firstCall.Done).Error, (<-secondCall.Done).Error
}

// The api's refresh, renewal and registration, each of a request that failed
// with callError: all are unavailable, and none is a verdict on the credential.
func testingRequireClientControlUnavailable(t *testing.T, name string, callError error) {
	t.Helper()
	if !transientClientControlRequestError(callError) {
		t.Errorf("%s: %v reads as a verdict on the request", name, callError)
	}
	ctx, api := newTestApi(t, http.NotFoundHandler())
	api.SetByJwt("synthetic-network-credential")
	api.setHttpGetRaw(func(context.Context, string, string) ([]byte, error) { return nil, callError })
	api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) { return nil, callError })

	_, err := api.RefreshJwtSyncWithContext(ctx)
	var unavailable *ClientControlUnavailableError
	if !errors.As(err, &unavailable) || !errors.Is(err, callError) {
		t.Errorf("%s: the refresh failed with %v, want it unavailable for its cause", name, err)
	}
	_, err = api.NetworkRefreshSyncWithContextAndJwt(ctx, "synthetic-network-credential")
	unavailable = nil
	if !errors.As(err, &unavailable) || !errors.Is(err, callError) {
		t.Errorf("%s: the renewal failed with %v, want it unavailable for its cause", name, err)
	}
	_, err = api.RegisterNetworkClientSyncWithContext(ctx, networkClientRegistrationTestArgs())
	var registrationUnavailable *NetworkClientRegistrationUnavailableError
	if !errors.As(err, &registrationUnavailable) || !errors.Is(err, callError) {
		t.Errorf("%s: the registration failed with %v, want it unavailable for its cause", name, err)
	}
}

// An answer that the connection's end cuts in its body, or right before it,
// fails its call for that cause, with the text it had, and so does the cut body
// of a refusal for the other call in flight. The refusal itself is an answer.
func TestDeviceRpcAnswerCutInItsBodyIsUnavailable(t *testing.T) {
	payload := bytes.Repeat([]byte{7}, 1024)
	for _, c := range []struct {
		name          string
		keepByteCount int
		want          string
	}{
		{name: "cut in the body", keepByteCount: 512, want: "reading body unexpected EOF"},
		{name: "cut before the body", keepByteCount: 0, want: "reading body EOF"},
	} {
		err, _ := testingRpcErrorsOfAnAnswerCut(t, &deviceRpcResponse{ServiceMethod: "Test.Get"}, payload, c.keepByteCount)
		if err == nil || err.Error() != c.want {
			t.Errorf("%s: the call failed with %v, want %q", c.name, err, c.want)
		}
		testingRequireClientControlUnavailable(t, c.name, err)
	}

	refusal, other := testingRpcErrorsOfAnAnswerCut(t, &deviceRpcResponse{ServiceMethod: "Test.Get", Error: "refused"}, payload, 512)
	var serverError deviceRpcServerError
	if !errors.As(refusal, &serverError) || transientClientControlRequestError(refusal) {
		t.Errorf("the refused call failed with %v, want its refusal", refusal)
	}
	if want := "reading error body: unexpected EOF"; other == nil || other.Error() != want {
		t.Errorf("the other call in flight failed with %v, want %q", other, want)
	}
	testingRequireClientControlUnavailable(t, "cut in a refusal's body", other)
}

// The error of a request an app's remote relays, by its method, whose session
// ends while the remote waits for the answer.
func testingRelayedRequestErrorOfASessionEnd(t *testing.T, method string) error {
	t.Helper()
	asked := make(chan struct{})
	ask := sync.OnceFunc(func() { close(asked) })
	api, remote, dialer := newTestingRelay(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/held" {
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		ask()
		// the device process ends its request with its session
		<-r.Context().Done()
	})
	result := make(chan error, 1)
	go func() {
		var err error
		if method == http.MethodGet {
			_, err = remote.httpGetRaw(t.Context(), api.apiUrl+"/held", "")
		} else {
			_, err = remote.httpPostRaw(t.Context(), api.apiUrl+"/held", []byte("{}"), "")
		}
		result <- err
	}()
	select {
	case <-asked:
	case err := <-result:
		t.Fatalf("the %s ended before the api had it: %v", method, err)
	case <-time.After(30 * time.Second):
		t.Fatalf("the api did not get the %s", method)
	}
	testingRequireForwarded(t, remote)
	dialer.closeSessions()
	select {
	case err := <-result:
		return err
	case <-time.After(30 * time.Second):
		t.Fatalf("the %s did not end with its session", method)
		return nil
	}
}

// Returns once no rpc of the remote's session is without its answer, so the
// device process has taken a request the api has by now, and the remote only
// waits for what the api answers.
func testingRequireForwarded(t *testing.T, remote *DeviceRemote) {
	t.Helper()
	service := remote.getHttpService()
	if service == nil {
		t.Fatal("the remote has no session")
	}
	if !testing_waitFor(30*time.Second, func() bool {
		service.client.stateLock.Lock()
		defer service.client.stateLock.Unlock()
		return len(service.client.pendingSeqCalls) == 0
	}) {
		t.Fatal("the device process did not answer the remote's rpcs")
	}
}

// A request the device process relays, whose session ends while the remote waits
// for its answer, got none. A token refresh, a renewal and a registration are
// safe to repeat, so each is unavailable, to be tried again.
func TestRelayedClientControlRequestWhoseSessionEndsIsUnavailable(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		callError := testingRelayedRequestErrorOfASessionEnd(t, method)
		if callError == nil || callError.Error() != "Done" {
			t.Errorf("%s: the request failed with %v, want Done", method, callError)
		}
		testingRequireClientControlUnavailable(t, method, callError)
	}
	// the connection closed under the request, and a session that had ended
	for _, cause := range []error{io.ErrClosedPipe, errDeviceRpcShutdown} {
		callError := deviceRemoteHttpForwardError(cause)
		if callError.Error() != cause.Error() {
			t.Errorf("%v reads as %v", cause, callError)
		}
		testingRequireClientControlUnavailable(t, cause.Error(), callError)
	}
	// an answer of the device process, and a request that could not be encoded,
	// stay what they are
	for _, cause := range []error{deviceRpcServerError("refused"), errors.New("gob: type not registered")} {
		if callError := deviceRemoteHttpForwardError(cause); callError != cause || transientClientControlRequestError(callError) {
			t.Errorf("%v reads as unavailable", cause)
		}
	}
}

// A context that runs onRead once, at the first value read from it that is not
// the context package's own: the relay reads the call's client info from it,
// after it chose the session and before it checks that session.
type testingRelayedCallContext struct {
	context.Context
	onRead func()
}

func (self *testingRelayedCallContext) Value(key any) any {
	if _, ok := key.(*int); !ok {
		self.onRead()
	}
	return self.Context.Value(key)
}

// The errors of a request of each method that no session took: none is up, and
// the one it chose ended before it went out.
func testingRelayedRequestErrorsOfNoSession(t *testing.T) map[string]error {
	t.Helper()
	settings := defaultDeviceRpcSettings()
	settings.RequireRemoteApi = true
	nameErrs := map[string]error{}
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		request := func(remote *DeviceRemote, ctx context.Context) error {
			var err error
			if method == http.MethodGet {
				_, err = remote.httpGetRaw(ctx, "https://api.example/held", "")
			} else {
				_, err = remote.httpPostRaw(ctx, "https://api.example/held", []byte("{}"), "")
			}
			return err
		}
		nameErrs[method+" with no session"] = request(&DeviceRemote{ctx: t.Context(), settings: settings}, t.Context())

		remote := &DeviceRemote{
			ctx:                  t.Context(),
			settings:             settings,
			service:              &rpcClient{},
			httpResponseChannels: map[connect.Id]chan *DeviceRemoteHttpResponse{},
		}
		nameErrs[method+" whose session ended"] = request(remote, &testingRelayedCallContext{
			Context: t.Context(),
			onRead: sync.OnceFunc(func() {
				remote.stateLock.Lock()
				defer remote.stateLock.Unlock()
				remote.service = nil
			}),
		})
		if err := nameErrs[method+" whose session ended"]; err == nil || err.Error() != "rpc service is down" {
			t.Errorf("%s: a request whose session ended before it went out failed with %v", method, err)
		}
	}
	return nameErrs
}

// A sign-in call that no session took reached nobody, so its proof is unspent:
// it reads as not reachable, on the verify step too, and a refresh, a renewal
// and a registration as unavailable.
func TestRelayedSignInCallThatReachedNobodyIsUnreachable(t *testing.T) {
	for name, callError := range testingRelayedRequestErrorsOfNoSession(t) {
		if callError == nil {
			t.Fatalf("%s: the request got an answer", name)
		}
		if got := SignInFailureKindForError(callError); got != SignInFailureKindUnreachable {
			t.Errorf("%s: SignInFailureKindForError(%v) = %q, want %q", name, callError, got, SignInFailureKindUnreachable)
		}
		if got := VerifyRefusalKindForError(callError, false, "", ""); got != VerifyRefusalKindUnreachable {
			t.Errorf("%s: VerifyRefusalKindForError(%v) = %q, want %q", name, callError, got, VerifyRefusalKindUnreachable)
		}
		testingRequireClientControlUnavailable(t, name, callError)
	}
}

// A sign-in call the device process had when its session ended may have run, and
// its proof may be spent: it does not read as one that reached nobody. Nor does
// the end of a call under a key, whose earlier requests may have run; its
// outcome is unknown.
func TestRelayedSignInCallThatMayHaveRunIsNotUnreachable(t *testing.T) {
	callError := testingRelayedRequestErrorOfASessionEnd(t, http.MethodPost)
	if got := SignInFailureKindForError(callError); got != SignInFailureKindFailed {
		t.Errorf("SignInFailureKindForError(%v) = %q, want %q", callError, got, SignInFailureKindFailed)
	}
	if got := VerifyRefusalKindForError(callError, false, "", ""); got != VerifyRefusalKindFailed {
		t.Errorf("VerifyRefusalKindForError(%v) = %q, want %q", callError, got, VerifyRefusalKindFailed)
	}
	callErrors := testingRelayedRequestErrorsOfNoSession(t)
	callErrors["a session that ended"] = callError
	for name, lastError := range callErrors {
		err := fmt.Errorf("%w: %w", connect.ErrIdempotentOperationFailed, lastError)
		if got := SignInFailureKindForError(err); got != SignInFailureKindFailed {
			t.Errorf("%s: SignInFailureKindForError(%v) = %q, want %q", name, err, got, SignInFailureKindFailed)
		}
		if got := ApiErrorKindFor(err); got != ApiErrorKindOutcomeUnknown {
			t.Errorf("%s: ApiErrorKindFor(%v) = %q, want %q", name, err, got, ApiErrorKindOutcomeUnknown)
		}
	}
}

// A sign-in call under a key, whose session ends while the remote waits, asks
// again by itself with the same key over the next session, and signs in: the
// server answers the key once, so nothing runs twice.
func TestRelayedSignInAsksAgainUnderItsKeyOverTheNextSession(t *testing.T) {
	asked := make(chan struct{})
	ask := sync.OnceFunc(func() { close(asked) })
	ending := make(chan struct{})
	var stateLock sync.Mutex
	keys := []string{}
	api, remote, dialer := newTestingRelay(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/login-with-password" {
			http.NotFound(w, r)
			return
		}
		io.Copy(io.Discard, r.Body)
		stateLock.Lock()
		keys = append(keys, r.Header.Get(connect.UrIdempotencyKeyHeader))
		stateLock.Unlock()
		select {
		case <-ending:
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"network":{"by_jwt":"synthetic-signed-in"}}`)
		default:
			ask()
			<-r.Context().Done()
		}
	})
	api.idempotentOperationSettings.RetryInterval = 10 * time.Millisecond
	type signIn struct {
		result *AuthLoginWithPasswordResult
		err    error
	}
	ended := make(chan signIn, 1)
	go func() {
		result, err := api.AuthLoginWithPasswordSyncWithContext(t.Context(), &AuthLoginWithPasswordArgs{
			UserAuth: "person@mail.example",
			Password: "synthetic-password",
		})
		ended <- signIn{result: result, err: err}
	}()
	select {
	case <-asked:
	case <-time.After(30 * time.Second):
		t.Fatal("the api did not get the sign-in")
	}
	testingRequireForwarded(t, remote)
	close(ending)
	dialer.closeSessions()
	select {
	case got := <-ended:
		if got.err != nil || got.result == nil || got.result.Network == nil || got.result.Network.ByJwt != "synthetic-signed-in" {
			t.Errorf("the sign-in ended with %+v, %v", got.result, got.err)
		}
	case <-time.After(60 * time.Second):
		t.Fatal("the sign-in did not end")
	}
	stateLock.Lock()
	defer stateLock.Unlock()
	if len(keys) < 2 || keys[0] == "" {
		t.Errorf("the api got the keys %q, want one key again", keys)
	}
	for _, key := range keys {
		if key != keys[0] {
			t.Errorf("the api got the keys %q, want one key", keys)
			break
		}
	}
}

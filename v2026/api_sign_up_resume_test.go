package sdk

// A sign-up whose answer was lost resumes with its key (api_sign_up_resume.go)
// against a stand-in for the server's network create, which keeps each
// copy's answer under its key and its body, as the server's Postgres record
// does: the person's retry is answered with the network the first copy made,
// a seedphrase sign-up's phrase included, after a restart too.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// What the stand-in does with a request before its record is read.
const (
	// run the sign-up and keep its answer, then lose the answer (the
	// connection closes)
	testingSignUpLose = "lose"
	// answer that another copy is in progress, retry in an hour
	testingSignUpInProgress = "in_progress"
)

// One request the stand-in received.
type testingSignUpRequest struct {
	key  string
	body string
}

// A stand-in for POST /auth/network-create. A request whose key and body it
// keeps an answer for is answered with it and never runs again. One that runs
// makes a network: a seedphrase sign-up always makes another, with another
// phrase; a sign-up with an email or a sign-in provider's token whose sign-in
// has a network is refused, as the name is taken (server model
// NetworkCreate), and makes none.
type testingSignUpServer struct {
	stateLock sync.Mutex
	// the steps of the next requests, in order (testingSignUp*)
	script []string
	// the answers kept, by key and body
	records map[string]string
	// the sign-ins that have a network
	signIns      map[string]bool
	networkCount int
	requests     []testingSignUpRequest
}

func newTestingSignUpServer(script ...string) *testingSignUpServer {
	return &testingSignUpServer{
		script:  script,
		records: map[string]string{},
		signIns: map[string]bool{},
	}
}

func (self *testingSignUpServer) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/auth/network-create" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	key := r.Header.Get(apiIdempotencyTestKeyHeader)
	step, answer := func() (string, string) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.requests = append(self.requests, testingSignUpRequest{key: key, body: string(body)})
		step := ""
		if 0 < len(self.script) {
			step = self.script[0]
			self.script = self.script[1:]
		}
		if step == testingSignUpInProgress {
			return step, ""
		}
		recordKey := key + "\n" + string(body)
		answer, ok := self.records[recordKey]
		if !ok {
			answer = self.runWithLock(body)
			self.records[recordKey] = answer
		}
		return step, answer
	}()
	switch step {
	case testingSignUpInProgress:
		w.Header().Set("Retry-After", "3600")
		apiIdempotencyMessageTestInProgress(w)
	case testingSignUpLose:
		if connection, _, err := w.(http.Hijacker).Hijack(); err == nil {
			connection.Close()
		}
	default:
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, answer)
	}
}

// Runs the sign-up body asks for, and answers it. Caller holds stateLock.
func (self *testingSignUpServer) runWithLock(body []byte) string {
	var args struct {
		UserAuth    string          `json:"user_auth"`
		AuthJwt     string          `json:"auth_jwt"`
		WalletAuth  json.RawMessage `json:"wallet_auth"`
		NetworkName string          `json:"network_name"`
	}
	if err := json.Unmarshal(body, &args); err != nil {
		return `{"error":{"message":"synthetic unreadable request"}}`
	}
	signIn := args.UserAuth + args.AuthJwt
	if signIn != "" && self.signIns[signIn] {
		return `{"error":{"message":"Network name not available."}}`
	}
	self.networkCount += 1
	n := self.networkCount
	if signIn == "" {
		return fmt.Sprintf(`{"network":{"by_jwt":"synthetic-jwt-%d","network_name":"synthetic-name-%d"},"seedphrase":"synthetic phrase %d"}`, n, n, n)
	}
	self.signIns[signIn] = true
	if args.UserAuth != "" {
		return fmt.Sprintf(`{"network":{"by_jwt":"synthetic-jwt-%d","network_name":%q},"verification_required":{"user_auth":%q}}`, n, args.NetworkName, args.UserAuth)
	}
	return fmt.Sprintf(`{"network":{"by_jwt":"synthetic-jwt-%d","network_name":%q}}`, n, args.NetworkName)
}

func (self *testingSignUpServer) received() ([]testingSignUpRequest, int) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]testingSignUpRequest{}, self.requests...), self.networkCount
}

// The stand-in's url, with the api's /hello.
func (self *testingSignUpServer) start(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(testApiHandler(http.HandlerFunc(self.serve)))
	t.Cleanup(server.Close)
	return server.URL
}

// An api on the stand-in whose keyed calls retry a lost answer at once.
func newTestingSignUpApi(t *testing.T, serverUrl string) (context.Context, *Api) {
	t.Helper()
	ctx, api := newTestApiForURL(t, serverUrl)
	api.idempotentOperationSettings.RetryInterval = 10 * time.Millisecond
	return ctx, api
}

// Makes one sign-up call and waits for its end.
func testingNetworkCreate(t *testing.T, ctx context.Context, api *Api, args *NetworkCreateArgs) (*NetworkCreateResult, error) {
	t.Helper()
	callback, results := connect.NewBlockingApiCallback[*NetworkCreateResult](ctx)
	api.NetworkCreate(args, callback)
	select {
	case result := <-results:
		return result.Result, result.Error
	case <-time.After(time.Minute):
		t.Fatal("the sign-up never called back")
		return nil, nil
	}
}

// A seedphrase sign-up's call, with the placeholder name Android sends, new
// on each tap (the server draws the name itself).
func testingSeedphraseSignUp(placeholder string) *NetworkCreateArgs {
	return &NetworkCreateArgs{NetworkName: placeholder, Terms: true}
}

// Checks that a request resent the first request: its key and its body.
func testingSignUpResent(t *testing.T, requests []testingSignUpRequest, first int, resent int) {
	t.Helper()
	if len(requests) <= resent {
		t.Fatalf("%d requests, want the resend at %d", len(requests), resent)
	}
	if requests[first].key == "" || requests[resent].key != requests[first].key {
		t.Errorf("the retry's key %q, want the first request's %q", requests[resent].key, requests[first].key)
	}
	if requests[resent].body != requests[first].body {
		t.Errorf("the retry sent %s, want the first request again: %s", requests[resent].body, requests[first].body)
	}
}

// The root cause of SDK-6: a seedphrase sign-up whose first copy made the
// network, and whose answer, the only copy of its recovery phrase, was lost,
// ends with its outcome unknown. The person's retry, with a new placeholder
// name as Android sends, made a second network under a new key, and the
// first network and its phrase were lost. The retry now resends the first
// request with its key, and the server's record answers it with the first
// network and its phrase.
func TestApiSeedphraseSignUpResumesWithItsKeyAfterItsAnswerWasLost(t *testing.T) {
	server := newTestingSignUpServer(testingSignUpLose, testingSignUpInProgress)
	ctx, api := newTestingSignUpApi(t, server.start(t))

	if _, err := testingNetworkCreate(t, ctx, api, testingSeedphraseSignUp("guest-synthetic-1")); err == nil {
		t.Fatal("the sign-up whose answer was lost succeeded")
	}
	result, err := testingNetworkCreate(t, ctx, api, testingSeedphraseSignUp("guest-synthetic-2"))
	if err != nil || result == nil || result.Error != nil {
		t.Fatalf("the retry ended with %+v, %v", result, err)
	}
	if result.Seedphrase != "synthetic phrase 1" || result.Network == nil || result.Network.ByJwt != "synthetic-jwt-1" {
		t.Errorf("the retry got phrase %q and network %+v, want the first network's", result.Seedphrase, result.Network)
	}
	requests, networkCount := server.received()
	if networkCount != 1 {
		t.Errorf("%d networks made, want the one the first copy made", networkCount)
	}
	testingSignUpResent(t, requests, 0, 2)
}

// The same after a restart: the app's process ended while the answer was
// lost, and a new api on the network space's storage resumes the sign-up
// with its key and gets the phrase.
func TestApiSeedphraseSignUpResumesAfterARestart(t *testing.T) {
	server := newTestingSignUpServer(testingSignUpLose, testingSignUpInProgress)
	serverUrl := server.start(t)
	localState := newLocalState(context.Background(), t.TempDir())
	t.Cleanup(localState.Close)

	ctx, api := newTestingSignUpApi(t, serverUrl)
	api.setSignUpStore(localState)
	if _, err := testingNetworkCreate(t, ctx, api, testingSeedphraseSignUp("guest-synthetic-1")); err == nil {
		t.Fatal("the sign-up whose answer was lost succeeded")
	}
	api.Close()

	restartedCtx, restarted := newTestingSignUpApi(t, serverUrl)
	restarted.setSignUpStore(localState)
	result, err := testingNetworkCreate(t, restartedCtx, restarted, testingSeedphraseSignUp("guest-synthetic-2"))
	if err != nil || result == nil || result.Error != nil {
		t.Fatalf("the retry after the restart ended with %+v, %v", result, err)
	}
	if result.Seedphrase != "synthetic phrase 1" {
		t.Errorf("the retry after the restart got phrase %q, want the first network's", result.Seedphrase)
	}
	requests, networkCount := server.received()
	if networkCount != 1 {
		t.Errorf("%d networks made, want the one the first copy made", networkCount)
	}
	testingSignUpResent(t, requests, 0, 2)
}

// The root cause of the sign-up retry (android audit AND-2): a sign-up with
// an email or a sign-in provider whose first copy made the network, and whose
// answer was lost, ends with its outcome unknown. The person's retry was a
// new key, refused because the name was taken, by the person's own new
// network. The retry now resends with the first key and gets the network.
func TestApiSignUpRetryAfterALostAnswerGetsItsNetwork(t *testing.T) {
	cases := []struct {
		name string
		args func() *NetworkCreateArgs
	}{
		{
			name: "email",
			args: func() *NetworkCreateArgs {
				return &NetworkCreateArgs{UserAuth: "person@example.com", Password: "synthetic-password", NetworkName: "synthetic", Terms: true}
			},
		},
		{
			name: "sign-in provider",
			args: func() *NetworkCreateArgs {
				return &NetworkCreateArgs{AuthJwt: "synthetic.provider.token", AuthJwtType: "google", NetworkName: "synthetic", Terms: true}
			},
		},
	}
	for _, c := range cases {
		func() {
			server := newTestingSignUpServer(testingSignUpLose, testingSignUpInProgress)
			ctx, api := newTestingSignUpApi(t, server.start(t))

			if _, err := testingNetworkCreate(t, ctx, api, c.args()); err == nil {
				t.Errorf("%s: the sign-up whose answer was lost succeeded", c.name)
				return
			}
			result, err := testingNetworkCreate(t, ctx, api, c.args())
			if err != nil || result == nil || result.Error != nil || result.Network == nil || result.Network.ByJwt != "synthetic-jwt-1" {
				t.Errorf("%s: the retry ended with %+v, %v, want the first copy's network", c.name, result, err)
				return
			}
			requests, networkCount := server.received()
			if networkCount != 1 {
				t.Errorf("%s: %d networks made, want one", c.name, networkCount)
			}
			testingSignUpResent(t, requests, 0, 2)
		}()
	}
}

// A definitive answer ends the sign-up: the network, for a seedphrase sign-up
// once the app hands over its token, or the server's refusal. The person's
// next sign-up is a new one, with a new key.
func TestApiSignUpEndsWithADefinitiveAnswer(t *testing.T) {
	server := newTestingSignUpServer()
	ctx, api := newTestingSignUpApi(t, server.start(t))
	email := &NetworkCreateArgs{UserAuth: "person@example.com", Password: "synthetic-password", NetworkName: "synthetic", Terms: true}

	// answered with the network, then refused: the name is taken
	for range 3 {
		if _, err := testingNetworkCreate(t, ctx, api, email); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		result, err := testingNetworkCreate(t, ctx, api, testingSeedphraseSignUp("guest-synthetic-1"))
		if err != nil {
			t.Fatal(err)
		}
		api.SetByJwt(result.Network.ByJwt)
	}

	requests, networkCount := server.received()
	keys := map[string]bool{}
	for _, request := range requests {
		keys[request.key] = true
	}
	if len(requests) != 5 || len(keys) != 5 {
		t.Errorf("%d requests with %d keys, want a new key for each sign-up after a definitive answer", len(requests), len(keys))
	}
	if networkCount != 3 {
		t.Errorf("%d networks made, want the email's and two seedphrase sign-ups'", networkCount)
	}
}

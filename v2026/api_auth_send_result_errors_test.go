package sdk

// A password reset or a verification code whose send failed is answered with
// a coded refusal, which the server keeps for the request's idempotency key,
// only when the request asks for one (`result_errors`). Without it the server
// answers 502, which it does not keep, so a retry under the key runs again
// and sends another code: after an answer lost on the way back, the call's
// own retry mailed a second code. AuthPasswordReset and AuthVerifySend ask
// for the coded refusal on every request, and give it to a caller that did not
// ask for it as the call's error (owner 2026-12-11). These tests run a server
// that keeps answers as the server's record of keys does: a final answer is
// kept for its key and given to a repeat, a 5xx is not.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// A server for one send route whose every send fails. It runs a request once
// per key while the answer it kept for the key lives, and loses the answer of
// the first request it reads.
type apiAuthSendTestServer struct {
	stateLock   sync.Mutex
	path        string
	keptAnswers map[string]string
	keys        []string
	bodies      []map[string]any
	sendCount   int
}

func newApiAuthSendTestServer(path string) *apiAuthSendTestServer {
	return &apiAuthSendTestServer{
		path:        path,
		keptAnswers: map[string]string{},
	}
}

func (self *apiAuthSendTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || r.URL.Path != self.path {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var args map[string]any
	if err := json.Unmarshal(body, &args); err != nil {
		http.Error(w, "malformed", http.StatusBadRequest)
		return
	}
	key := r.Header.Get(connect.UrIdempotencyKeyHeader)
	answer, requestIndex := func() (string, int) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		self.keys = append(self.keys, key)
		self.bodies = append(self.bodies, args)
		if kept, ok := self.keptAnswers[key]; ok && key != "" {
			return kept, len(self.keys)
		}
		// the request runs: its code is made and its send fails
		self.sendCount += 1
		if args["result_errors"] != true {
			// 502, kept for no key
			return "", len(self.keys)
		}
		answer := `{"user_auth":"synthetic@example.com","error":{"code":"verify_send_failed","message":"The code could not be sent. Please try again."}}`
		if key != "" {
			self.keptAnswers[key] = answer
		}
		return answer, len(self.keys)
	}()
	if requestIndex == 1 {
		// it ran, and its answer is lost on the way back
		connection, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			connection.Close()
		}
		return
	}
	if answer == "" {
		http.Error(w, "The code could not be sent. Please try again.", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	fmt.Fprint(w, answer)
}

func (self *apiAuthSendTestServer) seen() (sends int, keys []string, bodies []map[string]any) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return self.sendCount, append([]string{}, self.keys...), append([]map[string]any{}, self.bodies...)
}

// The result's refusal and the call's error, of a call within a minute.
func apiAuthSendTestAwait[R any](t *testing.T, results chan connect.ApiCallbackResult[R]) (R, error) {
	t.Helper()
	select {
	case result := <-results:
		return result.Result, result.Error
	case <-time.After(time.Minute):
		t.Fatal("the api call never called back")
		var empty R
		return empty, nil
	}
}

// A password reset or a verification call, with or without ResultErrors: the
// refusal in its result, and its error.
type apiAuthSendTestCall struct {
	path string
	call func(ctx context.Context, t *testing.T, api *Api, resultErrors bool) (*AuthVerifySendError, error)
}

func apiAuthSendTestCalls() []*apiAuthSendTestCall {
	return []*apiAuthSendTestCall{
		{
			path: "/auth/password-reset",
			call: func(ctx context.Context, t *testing.T, api *Api, resultErrors bool) (*AuthVerifySendError, error) {
				args := &AuthPasswordResetArgs{UserAuth: "synthetic@example.com", ResultErrors: resultErrors}
				callback, results := connect.NewBlockingApiCallback[*AuthPasswordResetResult](ctx)
				api.AuthPasswordReset(args, callback)
				result, err := apiAuthSendTestAwait(t, results)
				if args.ResultErrors != resultErrors {
					t.Errorf("the call changed the caller's ResultErrors")
				}
				if result == nil {
					return nil, err
				}
				return result.Error, err
			},
		},
		{
			path: "/auth/verify-send",
			call: func(ctx context.Context, t *testing.T, api *Api, resultErrors bool) (*AuthVerifySendError, error) {
				args := &AuthVerifySendArgs{UserAuth: "synthetic@example.com", ResultErrors: resultErrors}
				callback, results := connect.NewBlockingApiCallback[*AuthVerifySendResult](ctx)
				api.AuthVerifySend(args, callback)
				result, err := apiAuthSendTestAwait(t, results)
				if args.ResultErrors != resultErrors {
					t.Errorf("the call changed the caller's ResultErrors")
				}
				if result == nil {
					return nil, err
				}
				return result.Error, err
			},
		},
	}
}

// The root cause: a password reset, or a verification code, whose send
// failed and whose answer was then lost is retried by the call with its key,
// and the retry gets the kept refusal: one send. Before, a caller that did not
// set ResultErrors sent no `result_errors`, the server answered the failed
// send 502 and kept nothing, and the call's retry ran again and sent a second
// code. A caller that did not set ResultErrors gets the refusal as the call's
// error, as it got the 502 before; one that did gets it in the result.
func TestApiAuthSendFailedSendIsKeptForTheCallsKey(t *testing.T) {
	for _, c := range apiAuthSendTestCalls() {
		for _, resultErrors := range []bool{false, true} {
			sendServer := newApiAuthSendTestServer(c.path)
			ctx, api := newTestApi(t, sendServer)

			refusal, err := c.call(ctx, t, api, resultErrors)

			sends, keys, bodies := sendServer.seen()
			if sends != 1 {
				t.Errorf("%s (ResultErrors %t): a failed send whose answer was lost was sent %d times, want once (keys %q)", c.path, resultErrors, sends, keys)
			}
			if len(keys) != 2 || keys[0] == "" || keys[1] != keys[0] {
				t.Errorf("%s (ResultErrors %t): keys %q, want the call's retry to repeat its key", c.path, resultErrors, keys)
			}
			for _, body := range bodies {
				if body["result_errors"] != true || body["user_auth"] != "synthetic@example.com" {
					t.Errorf("%s (ResultErrors %t): sent %v, want the caller's args with result_errors", c.path, resultErrors, body)
				}
			}
			if resultErrors {
				if err != nil || refusal == nil || refusal.Code != AuthVerifySendErrorCodeSendFailed {
					t.Errorf("%s: a caller that asked for the refusal in the result got %+v, %v", c.path, refusal, err)
				}
				continue
			}
			var sendError *connect.AuthVerifySendError
			if !errors.As(err, &sendError) || sendError.Code != AuthVerifySendErrorCodeSendFailed || sendError.Message == "" {
				t.Errorf("%s: the call returned %v, want the code the server did not send as its error", c.path, err)
			}
		}
	}
}

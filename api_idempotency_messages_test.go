// The idempotency keys of the api's message and code calls (the server's
// group A routes), seen from the server's side of the wire. The tests name the
// header themselves (api_idempotency_test.go), so they also run against an sdk
// without keys, and against one that infers an operation from a request's url
// and body, where they fail.
package sdk

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// A call of the api, with the path it posts to and an answer of its route.
type apiIdempotencyMessageTestCall struct {
	name   string
	path   string
	answer string
	call   func(ctx context.Context, api *Api) error
	// a sign-up, whose key the call made again resumes while its outcome is
	// unknown (api_sign_up_resume.go)
	resumesItsKey bool
}

// A test api whose server answers the call's path with answer, and every
// other path 404; the account routes send the network credential, which the
// api holds once signed in.
func newApiIdempotencyMessageTestApi(t *testing.T, path string, answer func(w http.ResponseWriter, r *http.Request)) (context.Context, *Api) {
	ctx, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		io.Copy(io.Discard, r.Body)
		answer(w, r)
	}))
	api.SetByJwt(credentialTestNetworkJwt(t, credentialTestNetworkId))
	return ctx, api
}

// Answers that another copy of the request is in progress.
func apiIdempotencyMessageTestInProgress(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusConflict)
	fmt.Fprint(w, `{"error":"synthetic","code":"idempotency_in_progress"}`)
}

// The error of an asynchronous api call's callback. A minute bounds a call to
// a local server, whose retries inside the call wait a second each
// (connect.DefaultIdempotentOperationSettings).
func apiIdempotencyMessageTestAwait[R any](t *testing.T, results chan connect.ApiCallbackResult[R]) error {
	t.Helper()
	select {
	case result := <-results:
		return result.Error
	case <-time.After(time.Minute):
		t.Fatal("the api call never called back")
		return nil
	}
}

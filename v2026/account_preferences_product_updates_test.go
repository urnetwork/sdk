//go:build !ios_extension

package sdk

// The account preferences view controller's product-updates row when a
// change's call fails (productUpdatesChangeFailed), against a stand-in server
// at the api's transport. Every wait is on a listener's event, never on time;
// the timeouts only bound a broken run.

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect/v2026"
)

// Answers GET /preferences from the preferences it holds, and a change
// (POST /preferences/set-preferences) with a failure, after setting the
// preferences the change leaves, as a first copy that committed before its
// answer was lost does.
type testingProductUpdatesServer struct {
	stateLock sync.Mutex
	// the preferences a read answers, as the server sends them
	preferences string
	// the preferences a change leaves, "" to change nothing
	changed string
	// what a change fails with
	setErr error
}

func (self *testingProductUpdatesServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch {
		case strings.HasSuffix(requestUrl, "/preferences"):
			return []byte(self.preferences), nil
		case strings.HasSuffix(requestUrl, "/preferences/epoch-earnings-email"):
			// a server that predates the earnings email setting
			return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found"}
		default:
			t.Errorf("unexpected get %s", requestUrl)
			return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found"}
		}
	})
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		if !strings.HasSuffix(requestUrl, "/preferences/set-preferences") {
			t.Errorf("unexpected post %s", requestUrl)
			return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: "404 Not Found"}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.changed != "" {
			self.preferences = self.changed
		}
		return nil, self.setErr
	})
}

// One row the row's listener heard, with its error.
type testingProductUpdatesEvent struct {
	view      ProductUpdatesView
	errorCode string
}

// Hears the row and the plain tick.
type testingProductUpdatesListener struct {
	views chan testingProductUpdatesEvent
	ticks chan bool
}

func (self *testingProductUpdatesListener) ProductUpdatesViewChanged(view *ProductUpdatesView, errorCode string) {
	self.views <- testingProductUpdatesEvent{view: *view, errorCode: errorCode}
}

func (self *testingProductUpdatesListener) StateChanged(allow bool) {
	self.ticks <- allow
}

func (self *testingProductUpdatesListener) nextView(t *testing.T) testingProductUpdatesEvent {
	t.Helper()
	select {
	case event := <-self.views:
		return event
	case <-time.After(30 * time.Second):
		t.Fatal("the row's listener heard nothing")
		return testingProductUpdatesEvent{}
	}
}

func (self *testingProductUpdatesListener) nextTick(t *testing.T) bool {
	t.Helper()
	select {
	case allow := <-self.ticks:
		return allow
	case <-time.After(30 * time.Second):
		t.Fatal("the plain tick's listener heard nothing")
		return false
	}
}

// A started controller over the server on an api with the network
// credential, after its first read.
func newTestingProductUpdates(t *testing.T, server *testingProductUpdatesServer) (*AccountPreferencesViewController, *testingProductUpdatesListener) {
	t.Helper()
	api := newApi(t.Context(), nil, "https://product-updates.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close product updates API: %v", err)
		}
	})
	api.SetByJwt(testingEarningsEmailNetworkJwt)
	server.install(t, api)
	vc := api.OpenAccountPreferencesViewController()
	t.Cleanup(vc.Close)
	listener := &testingProductUpdatesListener{
		views: make(chan testingProductUpdatesEvent, 16),
		ticks: make(chan bool, 16),
	}
	vc.AddProductUpdatesViewListener(listener)
	vc.AddAllowProductUpdatesListener(listener)
	vc.Start()
	listener.nextView(t)
	listener.nextTick(t)
	return vc, listener
}

// The server's answer that a copy of the change ended without an answer, as
// the change's operation ends with it.
func testingProductUpdatesOutcomeUnknown() error {
	return &connect.HttpStatusError{
		StatusCode: http.StatusConflict,
		Status:     "409 Conflict",
		Body:       []byte(`{"error":"synthetic","code":"idempotency_outcome_unknown"}`),
	}
}

// The preferences of a network with no email login: the tick off and no
// address, and the tick on with an address waiting for its confirmation.
const (
	testingProductUpdatesOff = `{"product_updates":false,"product_updates_email":{}}`
	testingProductUpdatesOn  = `{"product_updates":true,"product_updates_email":{"email":"person@example.com","confirm_sent_at":"2026-12-14T12:00:00Z"}}`
)

// The root cause of SDK-4 in the product-updates row: a change whose call
// ended with its outcome unknown was reported failed ("Couldn't save"), with
// the row as it was, though the change may have taken effect: the tick on and
// a confirmation mailed. The row is read again: here it shows the change, so
// the row shows it with no error.
func TestProductUpdatesChangeWithAnUnknownOutcomeShowsWhatTheServerKeeps(t *testing.T) {
	server := &testingProductUpdatesServer{
		preferences: testingProductUpdatesOff,
		changed:     testingProductUpdatesOn,
		setErr:      testingProductUpdatesOutcomeUnknown(),
	}
	vc, listener := newTestingProductUpdates(t, server)

	vc.UpdateProductUpdates(true, "person@example.com", ProductUpdatesSurfaceSettings)
	event := listener.nextView(t)
	if event.errorCode != "" || !event.view.Checked || event.view.Email != "person@example.com" || !event.view.PendingConfirmation {
		t.Fatalf("the row after the change is %+v with error %q, want the tick on, waiting for its confirmation, with no error", event.view, event.errorCode)
	}
	if !listener.nextTick(t) {
		t.Error("the plain tick's listener heard the tick off")
	}
}

// A change whose outcome is unknown and that the read does not show reports
// that it could not be confirmed, with the row as the server keeps it; every
// other failure is its own kind, and changed nothing. Before, each was
// "failed".
func TestProductUpdatesChangeReportsItsFailureByKind(t *testing.T) {
	cases := []struct {
		name      string
		setErr    error
		errorCode string
	}{
		{name: "lost", setErr: testingProductUpdatesOutcomeUnknown(), errorCode: ProductUpdatesEmailErrorOutcomeUnknown},
		{
			name:      "busy",
			setErr:    &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: []byte(`{"error":"synthetic","code":"idempotency_unavailable"}`)},
			errorCode: ProductUpdatesEmailErrorRetryShortly,
		},
		{
			name:      "not sent",
			setErr:    &connect.RequestNotSentError{Err: fmt.Errorf("%w: POST /preferences/set-preferences", ErrNetworkCredentialRequired)},
			errorCode: ProductUpdatesEmailErrorNotSent,
		},
		{
			name:      "refused",
			setErr:    &connect.HttpStatusError{StatusCode: http.StatusBadRequest, Status: "400 Bad Request", Body: []byte(`{"error":"synthetic"}`)},
			errorCode: ProductUpdatesEmailErrorFailed,
		},
	}
	for _, c := range cases {
		server := &testingProductUpdatesServer{preferences: testingProductUpdatesOff, setErr: c.setErr}
		vc, listener := newTestingProductUpdates(t, server)
		vc.UpdateProductUpdates(true, "person@example.com", ProductUpdatesSurfaceSettings)
		event := listener.nextView(t)
		if event.errorCode != c.errorCode || event.view.Checked {
			t.Errorf("%s: the row is %+v with error %q, want the tick off with %q", c.name, event.view, event.errorCode, c.errorCode)
		}
	}
}

// The root cause of SDK-4 in the plain tick: a change whose call failed was
// logged and dropped, so no listener heard it and an app's switch stayed where
// the person put it. Both listeners now hear the end: the tick as it stands,
// and the row with the failure's kind.
func TestAllowProductUpdatesChangeThatFailedIsHeard(t *testing.T) {
	server := &testingProductUpdatesServer{
		preferences: `{"product_updates":false,"product_updates_email":{"email_login":true}}`,
		setErr:      &connect.HttpStatusError{StatusCode: http.StatusServiceUnavailable, Status: "503 Service Unavailable", Body: []byte(`{"error":"synthetic","code":"idempotency_unavailable"}`)},
	}
	vc, listener := newTestingProductUpdates(t, server)

	vc.UpdateAllowProductUpdates(true)
	event := listener.nextView(t)
	if event.errorCode != ProductUpdatesEmailErrorRetryShortly || event.view.Checked {
		t.Errorf("the row after the failed change is %+v with error %q, want the tick off with %q", event.view, event.errorCode, ProductUpdatesEmailErrorRetryShortly)
	}
	if listener.nextTick(t) {
		t.Error("the plain tick's listener heard the tick on after the change failed")
	}
	if vc.GetProductUpdatesError() != ProductUpdatesEmailErrorRetryShortly {
		t.Errorf("the row's error is %q", vc.GetProductUpdatesError())
	}
}

// A plain tick change whose outcome is unknown is read again, and shows what
// the server keeps: here the change took effect.
func TestAllowProductUpdatesChangeWithAnUnknownOutcomeShowsWhatTheServerKeeps(t *testing.T) {
	server := &testingProductUpdatesServer{
		preferences: `{"product_updates":false,"product_updates_email":{"email_login":true}}`,
		changed:     `{"product_updates":true,"product_updates_email":{"email_login":true}}`,
		setErr:      testingProductUpdatesOutcomeUnknown(),
	}
	vc, listener := newTestingProductUpdates(t, server)

	vc.UpdateAllowProductUpdates(true)
	event := listener.nextView(t)
	if event.errorCode != "" || !event.view.Checked {
		t.Errorf("the row after the change is %+v with error %q, want the tick on with no error", event.view, event.errorCode)
	}
	if !listener.nextTick(t) {
		t.Error("the plain tick's listener heard the tick off")
	}
}

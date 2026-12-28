//go:build !ios_extension

package sdk

// The account preferences view controller's earnings email row against a
// stand-in server at the api's transport: the reads and changes it sends with
// the network credential, the views its listeners hear, a change that fails,
// a refusal, a read that lands during a change, and a server that predates
// the setting. Every wait is on an event the controller sends (a listener or
// the read's end), never on time; the timeouts only bound a broken run.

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

// the network credential the tests' api holds, as an app stores it at sign-in
var testingEarningsEmailNetworkJwt = testingNetworkAdminJwt("00000000-0000-0000-0000-0000000000e1")

// Answers GET /preferences, GET /preferences/epoch-earnings-email and
// POST /preferences/set-epoch-earnings-email from the setting it holds, as
// the server does, and records each change and the credential it carried.
type testingEarningsEmailServer struct {
	stateLock sync.Mutex
	// the setting
	emailLogin bool
	on         bool
	// a status to answer the earnings email read with, 0 for 200
	getStatus int
	// a status to answer a change with, 0 for 200
	setStatus int
	// when set, a change waits for it before it answers
	setGate chan struct{}
	// when set, a change answers this body instead of the setting
	setBody string
	// the bodies of the changes, and the credential of each
	sets           []string
	setCredentials []string
}

func (self *testingEarningsEmailServer) install(t *testing.T, api *Api) {
	api.setHttpGetRaw(func(ctx context.Context, requestUrl string, byJwt string) ([]byte, error) {
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		switch {
		case strings.HasSuffix(requestUrl, "/preferences/epoch-earnings-email"):
			if self.getStatus != 0 {
				return nil, &connect.HttpStatusError{StatusCode: self.getStatus, Status: http.StatusText(self.getStatus)}
			}
			return []byte(fmt.Sprintf(`{"email_login":%t,"epoch_earnings_email":%t}`, self.emailLogin, self.emailLogin && self.on)), nil
		case strings.HasSuffix(requestUrl, "/preferences"):
			return []byte(`{"product_updates":false}`), nil
		default:
			t.Errorf("unexpected get %s", requestUrl)
			return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: http.StatusText(http.StatusNotFound)}
		}
	})
	api.setHttpPostRaw(func(ctx context.Context, requestUrl string, body []byte, byJwt string) ([]byte, error) {
		if !strings.HasSuffix(requestUrl, "/preferences/set-epoch-earnings-email") {
			t.Errorf("unexpected post %s", requestUrl)
			return nil, &connect.HttpStatusError{StatusCode: http.StatusNotFound, Status: http.StatusText(http.StatusNotFound)}
		}
		gate := func() chan struct{} {
			self.stateLock.Lock()
			defer self.stateLock.Unlock()
			self.sets = append(self.sets, string(body))
			self.setCredentials = append(self.setCredentials, byJwt)
			return self.setGate
		}()
		if gate != nil {
			select {
			case <-gate:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		self.stateLock.Lock()
		defer self.stateLock.Unlock()
		if self.setStatus != 0 {
			return nil, &connect.HttpStatusError{StatusCode: self.setStatus, Status: http.StatusText(self.setStatus)}
		}
		if self.setBody != "" {
			return []byte(self.setBody), nil
		}
		if !self.emailLogin {
			return []byte(`{"email_login":false,"epoch_earnings_email":false,"error":{"code":"no_email_login"}}`), nil
		}
		self.on = strings.Contains(string(body), `"epoch_earnings_email":true`)
		return []byte(fmt.Sprintf(`{"email_login":true,"epoch_earnings_email":%t}`, self.on)), nil
	})
}

func (self *testingEarningsEmailServer) sentSets() ([]string, []string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]string{}, self.sets...), append([]string{}, self.setCredentials...)
}

// One view a listener heard, with its error.
type testingEarningsEmailEvent struct {
	view      EarningsEmailView
	errorCode string
}

// Records every view the row's listeners hear.
type testingEarningsEmailListener struct {
	events chan testingEarningsEmailEvent
}

func (self *testingEarningsEmailListener) EarningsEmailViewChanged(view *EarningsEmailView, errorCode string) {
	self.events <- testingEarningsEmailEvent{view: *view, errorCode: errorCode}
}

// Waits for the next view, which must be want with errorCode.
func (self *testingEarningsEmailListener) next(t *testing.T, want EarningsEmailView, errorCode string) {
	t.Helper()
	select {
	case event := <-self.events:
		if event.view != want || event.errorCode != errorCode {
			t.Fatalf("view %+v with error %q, want %+v with error %q", event.view, event.errorCode, want, errorCode)
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("no view; want %+v with error %q", want, errorCode)
	}
}

// Requires that no view was heard.
func (self *testingEarningsEmailListener) none(t *testing.T) {
	t.Helper()
	select {
	case event := <-self.events:
		t.Fatalf("view %+v with error %q, want none", event.view, event.errorCode)
	default:
	}
}

// A controller over the server on an api with the network credential, its
// listener, and the ends of its earnings email reads.
type testingEarningsEmail struct {
	vc       *AccountPreferencesViewController
	server   *testingEarningsEmailServer
	listener *testingEarningsEmailListener
	fetched  chan struct{}
}

func newTestingEarningsEmail(t *testing.T, server *testingEarningsEmailServer) *testingEarningsEmail {
	t.Helper()
	api := newApi(t.Context(), nil, "https://earnings-email.example")
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := api.CloseAndWait(ctx); err != nil {
			t.Errorf("close earnings email API: %v", err)
		}
	})
	api.SetByJwt(testingEarningsEmailNetworkJwt)
	server.install(t, api)
	// opened on the api, as the desktop apps open it, connected or not
	vc := api.OpenAccountPreferencesViewController()
	t.Cleanup(vc.Close)
	fetched := make(chan struct{}, 16)
	vc.testingEarningsEmailFetchEnded = func() {
		fetched <- struct{}{}
	}
	listener := &testingEarningsEmailListener{events: make(chan testingEarningsEmailEvent, 64)}
	vc.AddEarningsEmailViewListener(listener)
	return &testingEarningsEmail{vc: vc, server: server, listener: listener, fetched: fetched}
}

// Waits until a read of the setting ended.
func (self *testingEarningsEmail) waitFetched(t *testing.T) {
	t.Helper()
	select {
	case <-self.fetched:
	case <-time.After(30 * time.Second):
		t.Fatal("the earnings email read did not end")
	}
}

// The root cause from the app's side: an address that stopped the earnings
// email with its one-click link sees the switch off, turns it on, and the row
// waits for the server, then shows it on; the change carried the network
// credential, and a second change while the first was on its way sent
// nothing. Off works the same way.
func TestAccountPreferencesEarningsEmailTurnsBackOn(t *testing.T) {
	server := &testingEarningsEmailServer{emailLogin: true, on: false}
	fixture := newTestingEarningsEmail(t, server)
	if view := fixture.vc.GetEarningsEmailView(); *view != (EarningsEmailView{}) {
		t.Fatalf("view before the first read %+v, want the row not drawn", view)
	}
	fixture.vc.Start()
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false}, "")
	fixture.waitFetched(t)

	gate := make(chan struct{})
	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.setGate = gate
	}()
	fixture.vc.UpdateEarningsEmail(true)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false, Updating: true}, "")
	// one change at a time
	fixture.vc.UpdateEarningsEmail(false)
	fixture.listener.none(t)
	close(gate)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: true}, "")
	if view := fixture.vc.GetEarningsEmailView(); *view != (EarningsEmailView{Shown: true, Checked: true}) {
		t.Fatalf("view after turning it on %+v", view)
	}
	sets, credentials := server.sentSets()
	if len(sets) != 1 || sets[0] != `{"epoch_earnings_email":true}` || credentials[0] != testingEarningsEmailNetworkJwt {
		t.Fatalf("changes %v with credentials %v, want one turning it on with the network credential", sets, credentials)
	}

	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.setGate = nil
	}()
	fixture.vc.UpdateEarningsEmail(false)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: true, Updating: true}, "")
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false}, "")
	if sets, _ := server.sentSets(); len(sets) != 2 || sets[1] != `{"epoch_earnings_email":false}` {
		t.Fatalf("changes %v, want the second turning it off", sets)
	}
}

// A change that does not reach the server leaves the switch where it was,
// says failed, and the next read clears the error.
func TestAccountPreferencesEarningsEmailFailedChangeLeavesTheSwitch(t *testing.T) {
	server := &testingEarningsEmailServer{emailLogin: true, on: false, setStatus: http.StatusServiceUnavailable}
	fixture := newTestingEarningsEmail(t, server)
	fixture.vc.Start()
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false}, "")
	fixture.waitFetched(t)

	fixture.vc.UpdateEarningsEmail(true)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false, Updating: true}, "")
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false}, EarningsEmailErrorFailed)
	if code := fixture.vc.GetEarningsEmailError(); code != EarningsEmailErrorFailed {
		t.Fatalf("error %q, want %q", code, EarningsEmailErrorFailed)
	}

	fixture.vc.Refresh()
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false}, "")
	if code := fixture.vc.GetEarningsEmailError(); code != "" {
		t.Fatalf("error after a read %q, want none", code)
	}
}

// A network with no email login gets no earnings email: the row is never
// drawn, and a change sends nothing.
func TestAccountPreferencesEarningsEmailIsNotDrawnWithoutAnEmailLogin(t *testing.T) {
	server := &testingEarningsEmailServer{emailLogin: false}
	fixture := newTestingEarningsEmail(t, server)
	fixture.vc.Start()
	fixture.listener.next(t, EarningsEmailView{}, "")
	fixture.waitFetched(t)

	fixture.vc.UpdateEarningsEmail(true)
	fixture.listener.none(t)
	if sets, _ := server.sentSets(); len(sets) != 0 {
		t.Fatalf("changes %v, want none", sets)
	}
}

// A server that predates the setting answers its read with 404: the row stays
// not drawn, and a change sends nothing.
func TestAccountPreferencesEarningsEmailOlderServerKeepsTheRowHidden(t *testing.T) {
	server := &testingEarningsEmailServer{emailLogin: true, on: true, getStatus: http.StatusNotFound}
	fixture := newTestingEarningsEmail(t, server)
	fixture.vc.Start()
	fixture.waitFetched(t)
	fixture.listener.none(t)
	if view := fixture.vc.GetEarningsEmailView(); *view != (EarningsEmailView{}) {
		t.Fatalf("view %+v, want the row not drawn", view)
	}

	fixture.vc.UpdateEarningsEmail(false)
	fixture.listener.none(t)
	if sets, _ := server.sentSets(); len(sets) != 0 {
		t.Fatalf("changes %v, want none", sets)
	}
}

// A network that lost its email login since the read is refused with
// no_email_login, and its row is no longer drawn.
func TestAccountPreferencesEarningsEmailRefusalHidesTheRow(t *testing.T) {
	server := &testingEarningsEmailServer{emailLogin: true, on: true}
	fixture := newTestingEarningsEmail(t, server)
	fixture.vc.Start()
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: true}, "")
	fixture.waitFetched(t)

	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.emailLogin = false
	}()
	fixture.vc.UpdateEarningsEmail(false)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: true, Updating: true}, "")
	fixture.listener.next(t, EarningsEmailView{}, EarningsEmailErrorNoEmailLogin)
}

// A read that lands while a change is on its way is dropped: it was read
// before the change, so it would draw the switch back for a moment.
func TestAccountPreferencesEarningsEmailReadDuringAChangeIsDropped(t *testing.T) {
	server := &testingEarningsEmailServer{emailLogin: true, on: false}
	fixture := newTestingEarningsEmail(t, server)
	fixture.vc.Start()
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false}, "")
	fixture.waitFetched(t)

	gate := make(chan struct{})
	func() {
		server.stateLock.Lock()
		defer server.stateLock.Unlock()
		server.setGate = gate
	}()
	fixture.vc.UpdateEarningsEmail(true)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: false, Updating: true}, "")
	// the server still holds the setting off while the change waits
	fixture.vc.Refresh()
	fixture.waitFetched(t)
	fixture.listener.none(t)
	if view := fixture.vc.GetEarningsEmailView(); *view != (EarningsEmailView{Shown: true, Checked: false, Updating: true}) {
		t.Fatalf("view after a read during the change %+v", view)
	}
	close(gate)
	fixture.listener.next(t, EarningsEmailView{Shown: true, Checked: true}, "")
}

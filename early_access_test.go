package sdk

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/urnetwork/connect"
)

// The beta's early access in the sdk (mmm/SIDECAR-BETA.md §2 steps 5 and 9,
// §4's beta build column, §10; handoff §4.1's field list and §4.3): the plan
// field's parse in every state, the snapshot an app reads, the request and
// leave calls against a local server, the guest refusal, and the four
// events. The controller test drives step() by hand against a synchronous
// fetch stub: no polling loop and no sleeps.

const earlyAccessTestTestflight = "https://testflight.example/join/test"
const earlyAccessTestPlay = "https://play.example/apps/testing/test"
const earlyAccessTestDesktop = "https://desktop.example/beta"

// Parse a plan with the supplied program object, or omit the field for an older server.
func earlyAccessTestPlan(t *testing.T, earlyAccess string) *SubscriptionBalanceResult {
	t.Helper()
	body := `{"balance_byte_count": 1, "update_time": "2026-12-17T12:00:00Z"`
	if earlyAccess != "" {
		body += `, "early_access": ` + earlyAccess
	}
	body += `}`
	var result SubscriptionBalanceResult
	connect.AssertEqual(t, nil, json.Unmarshal([]byte(body), &result))
	return &result
}

// A missing or unrelated program cannot open a beta surface.
func TestEarlyAccessPlanAbsentIsHidden(t *testing.T) {
	// an older server, or no program open (Q3): no card at all
	for _, earlyAccess := range []string{"", `null`, `{}`, `{"sidecar": null}`, `{"other": {"state": "admitted"}}`} {
		result := earlyAccessTestPlan(t, earlyAccess)
		connect.AssertEqual(t, true, result.EarlyAccessProgram(EarlyAccessProgramSidecar) == nil)
		for _, guest := range []bool{false, true} {
			snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, guest)
			connect.AssertEqual(t, EarlyAccessViewHidden, snapshot.View)
			connect.AssertEqual(t, false, snapshot.Offered)
			connect.AssertEqual(t, false, snapshot.CanRequest())
			connect.AssertEqual(t, false, snapshot.CanLeave())
			connect.AssertEqual(t, false, snapshot.IsAdmitted())
			connect.AssertEqual(t, false, snapshot.HasLinks())
			connect.AssertEqual(t, "", snapshot.LeftFrom())
		}
	}
	// no plan read yet
	snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, nil, false)
	connect.AssertEqual(t, EarlyAccessViewHidden, snapshot.View)
	connect.AssertEqual(t, EarlyAccessProgramSidecar, snapshot.Program)
}

// The default view offers a request only to an eligible account.
func TestEarlyAccessPlanNotOnTheList(t *testing.T) {
	result := earlyAccessTestPlan(t, `{"sidecar": {}}`)
	connect.AssertEqual(t, EarlyAccessProgramSidecar, result.EarlyAccessProgram(EarlyAccessProgramSidecar).Program)

	snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, false)
	connect.AssertEqual(t, EarlyAccessViewRequest, snapshot.View)
	connect.AssertEqual(t, true, snapshot.Offered)
	connect.AssertEqual(t, true, snapshot.CanRequest())
	connect.AssertEqual(t, false, snapshot.CanLeave())
	connect.AssertEqual(t, false, snapshot.HasPlace())
	connect.AssertEqual(t, "", snapshot.State)

	// a guest is asked to create an account and is never offered the request
	// (Q18)
	guest := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, true)
	connect.AssertEqual(t, EarlyAccessViewGuest, guest.View)
	connect.AssertEqual(t, true, guest.Guest)
	connect.AssertEqual(t, false, guest.CanRequest())

	// a state this sdk does not know is never admitted
	unknown := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "graduated", "links": {"testflight": "`+earlyAccessTestTestflight+`"}}}`), false)
	connect.AssertEqual(t, EarlyAccessViewRequest, unknown.View)
	connect.AssertEqual(t, "", unknown.State)
	connect.AssertEqual(t, false, unknown.IsAdmitted())
	connect.AssertEqual(t, "", unknown.TestflightUrl)
}

// Keep the request date and exact place, with no member links.
func TestEarlyAccessPlanWaitlisted(t *testing.T) {
	// links sent to a waitlisted account are dropped: only members see them
	result := earlyAccessTestPlan(t, `{"sidecar": {
		"state": "waitlisted", "request_time": "2026-12-16T15:04:05Z",
		"position": 12, "waiting": 340,
		"links": {"testflight": "`+earlyAccessTestTestflight+`", "play": "`+earlyAccessTestPlay+`"}
	}}`)
	entry := result.EarlyAccessProgram(EarlyAccessProgramSidecar)
	connect.AssertEqual(t, EarlyAccessStateWaitlisted, entry.State)
	connect.AssertEqual(t, int64(12), entry.Position)
	connect.AssertEqual(t, int64(340), entry.Waiting)

	snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, false)
	connect.AssertEqual(t, EarlyAccessViewWaiting, snapshot.View)
	connect.AssertEqual(t, true, snapshot.IsWaitlisted())
	connect.AssertEqual(t, false, snapshot.IsAdmitted())
	connect.AssertEqual(t, false, snapshot.CanRequest())
	connect.AssertEqual(t, true, snapshot.CanLeave())
	connect.AssertEqual(t, EarlyAccessLeftFromWaitlist, snapshot.LeftFrom())
	connect.AssertEqual(t, true, snapshot.HasPlace())
	connect.AssertEqual(t, int64(12), snapshot.Position)
	connect.AssertEqual(t, int64(340), snapshot.Waiting)
	connect.AssertEqual(t, false, snapshot.Paused)
	connect.AssertEqual(t, "2026-12-16T15:04:05Z", snapshot.RequestTime)
	connect.AssertEqual(t, time.Date(2026, 12, 16, 15, 4, 5, 0, time.UTC).UnixMilli(), snapshot.RequestTimeUnixMillis())
	connect.AssertEqual(t, false, snapshot.HasLinks())
	connect.AssertEqual(t, "", snapshot.TestflightUrl)
	connect.AssertEqual(t, "", snapshot.PlayUrl)
}

// Display a place only when the live position and cached size agree.
func TestEarlyAccessPlanPlaceShowsOnlyWhenItFits(t *testing.T) {
	cases := []struct {
		entry    string
		hasPlace bool
		position int64
		waiting  int64
	}{
		{entry: `{"state": "waitlisted", "position": 1, "waiting": 1}`, hasPlace: true, position: 1, waiting: 1},
		// counts missing
		{entry: `{"state": "waitlisted"}`, hasPlace: false, position: 0, waiting: 0},
		{entry: `{"state": "waitlisted", "position": 3}`, hasPlace: false, position: 3, waiting: 0},
		// a waiting count read before the network's own request reached it:
		// the sdk keeps both as sent and shows neither (G3)
		{entry: `{"state": "waitlisted", "position": 341, "waiting": 340}`, hasPlace: false, position: 341, waiting: 340},
		// negative counts are not counts
		{entry: `{"state": "waitlisted", "position": -1, "waiting": 10}`, hasPlace: false, position: 0, waiting: 10},
		// a place belongs to the waitlist only
		{entry: `{"state": "admitted", "position": 1, "waiting": 9}`, hasPlace: false, position: 0, waiting: 0},
	}
	for _, c := range cases {
		snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": `+c.entry+`}`), false)
		connect.AssertEqual(t, c.hasPlace, snapshot.HasPlace())
		connect.AssertEqual(t, c.position, snapshot.Position)
		connect.AssertEqual(t, c.waiting, snapshot.Waiting)
	}
}

// Only known pause reasons reach the apps.
func TestEarlyAccessPlanPaused(t *testing.T) {
	for _, reason := range []string{EarlyAccessPauseReasonCapacity, EarlyAccessPauseReasonFixing, EarlyAccessPauseReasonReview} {
		result := earlyAccessTestPlan(t, `{"sidecar": {"state": "waitlisted", "request_time": "2026-12-16T15:04:05Z", "paused": true, "pause_reason": "`+reason+`", "position": 2, "waiting": 5}}`)
		snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, false)
		connect.AssertEqual(t, EarlyAccessViewPaused, snapshot.View)
		connect.AssertEqual(t, true, snapshot.Paused)
		connect.AssertEqual(t, reason, snapshot.PauseReason)
		connect.AssertEqual(t, true, snapshot.IsWaitlisted())
		connect.AssertEqual(t, true, snapshot.HasPlace())
		connect.AssertEqual(t, true, snapshot.CanLeave())
	}

	// a reason outside the closed set is never shown: the paused line alone
	// (G13)
	snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "waitlisted", "paused": true, "pause_reason": "We are busy"}}`), false)
	connect.AssertEqual(t, EarlyAccessViewPaused, snapshot.View)
	connect.AssertEqual(t, true, snapshot.Paused)
	connect.AssertEqual(t, "", snapshot.PauseReason)

	// A pause applies to every state. It changes neither guest status nor a
	// member's access, including an admission without a prior request.
	for _, state := range []string{EarlyAccessStateOut, EarlyAccessStateGuest, EarlyAccessStateAdmitted} {
		plan := earlyAccessTestPlan(t, `{"sidecar":{"state":"`+state+`","paused":true,"pause_reason":"review"}}`)
		snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, plan, false)
		connect.AssertEqual(t, state, snapshot.State)
		connect.AssertEqual(t, true, snapshot.Paused)
		connect.AssertEqual(t, EarlyAccessPauseReasonReview, snapshot.PauseReason)
		connect.AssertEqual(t, state == EarlyAccessStateAdmitted, snapshot.IsAdmitted())
		connect.AssertEqual(t, state == EarlyAccessStateGuest, snapshot.Guest)
		connect.AssertEqual(t, "", snapshot.RequestTime)
	}

	// a reason without a pause is not shown
	snapshot = NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "waitlisted", "pause_reason": "capacity"}}`), false)
	connect.AssertEqual(t, EarlyAccessViewWaiting, snapshot.View)
	connect.AssertEqual(t, "", snapshot.PauseReason)

	// not on the list while paused: still the request card, with the pause
	snapshot = NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"paused": true, "pause_reason": "fixing"}}`), false)
	connect.AssertEqual(t, EarlyAccessViewRequest, snapshot.View)
	connect.AssertEqual(t, true, snapshot.Paused)
	connect.AssertEqual(t, EarlyAccessPauseReasonFixing, snapshot.PauseReason)
}

// Admission survives missing links, while unusable URLs stay hidden.
func TestEarlyAccessPlanAdmitted(t *testing.T) {
	result := earlyAccessTestPlan(t, `{"sidecar": {
		"state": "admitted", "request_time": "2026-12-01T09:00:00Z",
		"links": {"testflight": "`+earlyAccessTestTestflight+`", "play": "`+earlyAccessTestPlay+`", "desktop": "`+earlyAccessTestDesktop+`"}
	}}`)
	snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, false)
	connect.AssertEqual(t, EarlyAccessViewAdmitted, snapshot.View)
	connect.AssertEqual(t, true, snapshot.IsAdmitted())
	connect.AssertEqual(t, false, snapshot.IsWaitlisted())
	connect.AssertEqual(t, false, snapshot.CanRequest())
	connect.AssertEqual(t, true, snapshot.CanLeave())
	connect.AssertEqual(t, EarlyAccessLeftFromBeta, snapshot.LeftFrom())
	connect.AssertEqual(t, true, snapshot.HasLinks())
	connect.AssertEqual(t, earlyAccessTestTestflight, snapshot.TestflightUrl)
	connect.AssertEqual(t, earlyAccessTestPlay, snapshot.PlayUrl)
	connect.AssertEqual(t, earlyAccessTestDesktop, snapshot.DesktopUrl)
	connect.AssertEqual(t, false, snapshot.HasPlace())

	// only one platform's link (no desktop beta at first, Q12)
	snapshot = NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "admitted", "links": {"play": "`+earlyAccessTestPlay+`"}}}`), false)
	connect.AssertEqual(t, true, snapshot.HasLinks())
	connect.AssertEqual(t, "", snapshot.TestflightUrl)
	connect.AssertEqual(t, earlyAccessTestPlay, snapshot.PlayUrl)

	// admitted without links still turns Burner and Bot on
	snapshot = NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "admitted"}}`), false)
	connect.AssertEqual(t, true, snapshot.IsAdmitted())
	connect.AssertEqual(t, false, snapshot.HasLinks())

	// a link that is not an absolute https address is never shown
	for _, link := range []string{"https://:443/path", "http://testflight.example/join/test", "javascript:alert(1)", "https://user:secret@testflight.example/join", "//testflight.example/join", "https://", "testflight.example/join"} {
		snapshot = NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "admitted", "links": {"testflight": "`+link+`"}}}`), false)
		connect.AssertEqual(t, "", snapshot.TestflightUrl)
		connect.AssertEqual(t, false, snapshot.HasLinks())
		connect.AssertEqual(t, true, snapshot.IsAdmitted())
	}
}

// The configured admission count travels with every offered state, including
// guests. The app never substitutes a guessed quota for an older response.
func TestEarlyAccessDailyAdmitFollowsThePlan(t *testing.T) {
	for _, state := range []string{EarlyAccessStateOut, EarlyAccessStateGuest, EarlyAccessStateWaitlisted, EarlyAccessStateAdmitted} {
		plan := earlyAccessTestPlan(t, `{"sidecar":{"state":"`+state+`","daily_admit":37,"paused":false}}`)
		snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, plan, false)
		connect.AssertEqual(t, int64(37), snapshot.DailyAdmit)
		encoded, err := json.Marshal(plan)
		connect.AssertEqual(t, nil, err)
		connect.AssertEqual(t, true, strings.Contains(string(encoded), `"daily_admit":37`))
	}
	for _, entry := range []string{`{"state":"out"}`, `{"state":"out","daily_admit":0}`, `{"state":"out","daily_admit":-1}`} {
		plan := earlyAccessTestPlan(t, `{"sidecar":`+entry+`}`)
		connect.AssertEqual(t, int64(0), NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, plan, false).DailyAdmit)
	}
}

// JSON consumers see a program-keyed object and an explicit pause flag.
func TestEarlyAccessPlanRoundTrip(t *testing.T) {
	// the web reads the object keyed by program
	result := earlyAccessTestPlan(t, `{"sidecar": {"state": "waitlisted", "request_time": "2026-12-16T15:04:05Z", "position": 2, "waiting": 7}}`)
	out, err := json.Marshal(result)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, true, strings.Contains(string(out), `"early_access":{"sidecar":{"state":"waitlisted","daily_admit":0,"request_time":"2026-12-16T15:04:05Z","paused":false,"position":2,"waiting":7}}`))
	var back SubscriptionBalanceResult
	connect.AssertEqual(t, nil, json.Unmarshal(out, &back))
	connect.AssertEqual(t, *result.EarlyAccessProgram(EarlyAccessProgramSidecar), *back.EarlyAccessProgram(EarlyAccessProgramSidecar))

	// no field, no key
	out, err = json.Marshal(earlyAccessTestPlan(t, ""))
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, false, strings.Contains(string(out), "early_access"))
}

// A local server for the request and leave routes: it records each call and
// answers with the body set for the route.
type earlyAccessTestServer struct {
	stateLock sync.Mutex
	calls     []earlyAccessTestCall
	answers   map[string]string
}

// The method, resource and account seen by the local endpoint.
type earlyAccessTestCall struct {
	method        string
	path          string
	body          string
	authorization string
}

// Routes without a configured response fail the request.
func newEarlyAccessTestServer() *earlyAccessTestServer {
	return &earlyAccessTestServer{answers: map[string]string{}}
}

// Set the response offered to subsequent calls on one route.
func (self *earlyAccessTestServer) answer(path string, body string) {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	self.answers[path] = body
}

// Snapshot the calls without sharing their backing array.
func (self *earlyAccessTestServer) recorded() []earlyAccessTestCall {
	self.stateLock.Lock()
	defer self.stateLock.Unlock()
	return append([]earlyAccessTestCall(nil), self.calls...)
}

// Record the call before answering the route.
func (self *earlyAccessTestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	self.stateLock.Lock()
	self.calls = append(self.calls, earlyAccessTestCall{
		method:        r.Method,
		path:          r.URL.Path,
		body:          string(body),
		authorization: r.Header.Get("Authorization"),
	})
	answer, ok := self.answers[r.URL.Path]
	self.stateLock.Unlock()
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, answer)
}

// A callback carries a response or a failure.
type earlyAccessCallResult struct {
	result *EarlyAccessResult
	err    error
}

// Buffer a single response so even an immediate failure can finish.
func earlyAccessTestCallback() (EarlyAccessCallback, chan earlyAccessCallResult) {
	results := make(chan earlyAccessCallResult, 1)
	return connect.NewApiCallback[*EarlyAccessResult](func(result *EarlyAccessResult, err error) {
		results <- earlyAccessCallResult{result: result, err: err}
	}), results
}

// Fail a lost callback without waiting for the entire suite timeout.
func awaitEarlyAccessCall(t *testing.T, results chan earlyAccessCallResult) earlyAccessCallResult {
	t.Helper()
	select {
	case r := <-results:
		return r
	case <-time.After(testingScaled(10 * time.Second)):
		t.Fatal("early access call never answered")
		return earlyAccessCallResult{}
	}
}

// The two operations send only the trimmed program in the body.
func TestEarlyAccessRequestAndLeave(t *testing.T) {
	server := newEarlyAccessTestServer()
	server.answer("/early-access/request", `{}`)
	server.answer("/early-access/leave", `{}`)
	_, api := newTestApi(t, server)
	jwt := testSubscriptionJwt(t, false, false)
	api.SetByJwt(jwt)

	callback, results := earlyAccessTestCallback()
	api.EarlyAccessRequest(&EarlyAccessArgs{Program: " sidecar "}, callback)
	r := awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, nil, r.err)
	connect.AssertEqual(t, true, r.result != nil)
	connect.AssertEqual(t, true, r.result.Error == nil)
	connect.AssertEqual(t, false, r.result.IsGuestRefusal())

	callback, results = earlyAccessTestCallback()
	api.EarlyAccessLeave(&EarlyAccessArgs{Program: EarlyAccessProgramSidecar}, callback)
	r = awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, nil, r.err)
	connect.AssertEqual(t, true, r.result.Error == nil)

	calls := server.recorded()
	connect.AssertEqual(t, 2, len(calls))
	connect.AssertEqual(t, http.MethodPost, calls[0].method)
	connect.AssertEqual(t, "/early-access/request", calls[0].path)
	connect.AssertEqual(t, `{"program":"sidecar"}`, calls[0].body)
	connect.AssertEqual(t, "Bearer "+jwt, calls[0].authorization)
	connect.AssertEqual(t, http.MethodPost, calls[1].method)
	connect.AssertEqual(t, "/early-access/leave", calls[1].path)
	connect.AssertEqual(t, `{"program":"sidecar"}`, calls[1].body)
}

// Guest and closed are distinct application refusals.
func TestEarlyAccessGuestRefusal(t *testing.T) {
	server := newEarlyAccessTestServer()
	server.answer("/early-access/request", `{"error": {"code": "guest", "message": "Guest accounts can't join the beta."}}`)
	server.answer("/early-access/leave", `{"error": {"code":"closed","message": "Not on the list."}}`)
	_, api := newTestApi(t, server)
	api.SetByJwt(testSubscriptionJwt(t, false, true))

	callback, results := earlyAccessTestCallback()
	api.EarlyAccessRequest(&EarlyAccessArgs{Program: EarlyAccessProgramSidecar}, callback)
	r := awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, nil, r.err)
	connect.AssertEqual(t, true, r.result.IsGuestRefusal())
	connect.AssertEqual(t, EarlyAccessErrorGuest, r.result.Error.Code)
	connect.AssertEqual(t, true, r.result.Error.IsGuest())

	// any other refusal is a refusal, not the guest state
	callback, results = earlyAccessTestCallback()
	api.EarlyAccessLeave(&EarlyAccessArgs{Program: EarlyAccessProgramSidecar}, callback)
	r = awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, nil, r.err)
	connect.AssertEqual(t, true, r.result.Error != nil)
	connect.AssertEqual(t, false, r.result.IsGuestRefusal())
	connect.AssertEqual(t, EarlyAccessErrorClosed, r.result.Error.Code)
	connect.AssertEqual(t, "Not on the list.", r.result.Error.Message)
}

// No program means no transport call.
func TestEarlyAccessCallsRequireAProgram(t *testing.T) {
	server := newEarlyAccessTestServer()
	_, api := newTestApi(t, server)
	for _, args := range []*EarlyAccessArgs{nil, {}, {Program: "  "}} {
		callback, results := earlyAccessTestCallback()
		api.EarlyAccessRequest(args, callback)
		r := awaitEarlyAccessCall(t, results)
		connect.AssertEqual(t, ErrEarlyAccessProgramRequired, r.err)
		connect.AssertEqual(t, true, r.result == nil)

		callback, results = earlyAccessTestCallback()
		api.EarlyAccessLeave(args, callback)
		r = awaitEarlyAccessCall(t, results)
		connect.AssertEqual(t, ErrEarlyAccessProgramRequired, r.err)
	}
	connect.AssertEqual(t, 0, len(server.recorded()))
}

// A controller on a local server's api, driven by step() against a fetch
// stub.
func newEarlyAccessTestVc(t *testing.T, server http.Handler, stub *balanceFetchStub, guest bool) *SubscriptionBalanceViewController {
	t.Helper()
	ctx, api := newTestApi(t, server)
	api.SetByJwt(testSubscriptionJwt(t, false, guest))
	clock := &stepTestClock{now: time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)}
	vc := newSubscriptionBalanceViewControllerWithoutRun(ctx, api)
	vc.nowFunc = clock.Now
	vc.fetchFunc = stub.fetch
	vc.SetBackgroundPollIntervalMillis(30_000)
	t.Cleanup(vc.Close)
	return vc
}

// Accepted calls schedule a read. The returned plan owns the next snapshot.
func TestEarlyAccessSnapshotFollowsEachPlanRead(t *testing.T) {
	server := newEarlyAccessTestServer()
	server.answer("/early-access/request", `{}`)
	server.answer("/early-access/leave", `{}`)
	stub := newBalanceFetchStub(earlyAccessTestPlan(t, `{"sidecar": {"state":"out"}}`))
	vc := newEarlyAccessTestVc(t, server, stub, false)

	// before the first plan read: nothing shown
	connect.AssertEqual(t, EarlyAccessViewHidden, vc.GetEarlyAccess(EarlyAccessProgramSidecar).View)

	vc.Start()
	vc.step()
	connect.AssertEqual(t, 1, stub.fetchCount())
	initial := vc.GetEarlyAccess(EarlyAccessProgramSidecar)
	connect.AssertEqual(t, EarlyAccessStateOut, initial.State)
	connect.AssertEqual(t, EarlyAccessViewRequest, initial.View)
	connect.AssertEqual(t, initial.Version, vc.GetEarlyAccess(EarlyAccessProgramSidecar).Version)

	// a request the server takes reads the plan again; the snapshot follows
	// that read, not the call
	stub.set(earlyAccessTestPlan(t, `{"sidecar": {"state": "waitlisted", "request_time": "2026-12-17T12:00:00Z", "position": 40, "waiting": 40}}`), nil)
	callback, results := earlyAccessTestCallback()
	vc.RequestEarlyAccess(EarlyAccessProgramSidecar, callback)
	r := awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, nil, r.err)
	connect.AssertEqual(t, EarlyAccessViewRequest, vc.GetEarlyAccess(EarlyAccessProgramSidecar).View)
	vc.step()
	connect.AssertEqual(t, 2, stub.fetchCount())
	snapshot := vc.GetEarlyAccess(EarlyAccessProgramSidecar)
	connect.AssertEqual(t, true, initial.Version < snapshot.Version)
	connect.AssertEqual(t, EarlyAccessViewWaiting, snapshot.View)
	connect.AssertEqual(t, true, snapshot.HasPlace())
	connect.AssertEqual(t, int64(40), snapshot.Position)

	// admission arrives with a later plan read, never pushed (Q9)
	stub.set(earlyAccessTestPlan(t, `{"sidecar": {"state": "admitted", "links": {"testflight": "`+earlyAccessTestTestflight+`"}}}`), nil)
	vc.Refresh()
	vc.step()
	snapshot = vc.GetEarlyAccess(EarlyAccessProgramSidecar)
	connect.AssertEqual(t, true, snapshot.IsAdmitted())
	connect.AssertEqual(t, earlyAccessTestTestflight, snapshot.TestflightUrl)

	// leaving reads the plan again, and Burner and Bot are off
	stub.set(earlyAccessTestPlan(t, `{"sidecar": {}}`), nil)
	callback, results = earlyAccessTestCallback()
	vc.LeaveEarlyAccess(EarlyAccessProgramSidecar, callback)
	r = awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, nil, r.err)
	vc.step()
	connect.AssertEqual(t, 4, stub.fetchCount())
	snapshot = vc.GetEarlyAccess(EarlyAccessProgramSidecar)
	connect.AssertEqual(t, false, snapshot.IsAdmitted())
	connect.AssertEqual(t, EarlyAccessViewRequest, snapshot.View)
	connect.AssertEqual(t, "", snapshot.TestflightUrl)

	// a refusal reads nothing again
	server.answer("/early-access/request", `{"error": {"code": "guest", "message": "Guest accounts can't join the beta."}}`)
	callback, results = earlyAccessTestCallback()
	vc.RequestEarlyAccess(EarlyAccessProgramSidecar, callback)
	r = awaitEarlyAccessCall(t, results)
	connect.AssertEqual(t, true, r.result.IsGuestRefusal())
	vc.step()
	connect.AssertEqual(t, 4, stub.fetchCount())

	// logout clears it
	vc.Stop()
	connect.AssertEqual(t, EarlyAccessViewHidden, vc.GetEarlyAccess(EarlyAccessProgramSidecar).View)
}

// Either guest signal is sufficient to refuse an application.
func TestEarlyAccessSnapshotGuestFromTheController(t *testing.T) {
	// the jwt's guest claim alone makes the guest view
	stub := newBalanceFetchStub(earlyAccessTestPlan(t, `{"sidecar": {}}`))
	vc := newEarlyAccessTestVc(t, newEarlyAccessTestServer(), stub, true)
	vc.Start()
	vc.step()
	snapshot := vc.GetEarlyAccess(EarlyAccessProgramSidecar)
	connect.AssertEqual(t, EarlyAccessViewGuest, snapshot.View)
	connect.AssertEqual(t, false, snapshot.CanRequest())

	// and so does the server's guest, after a refresh cleared the claim
	plan := earlyAccessTestPlan(t, `{"sidecar": {}}`)
	plan.Guest = true
	stub = newBalanceFetchStub(plan)
	vc = newEarlyAccessTestVc(t, newEarlyAccessTestServer(), stub, false)
	vc.Start()
	vc.step()
	connect.AssertEqual(t, EarlyAccessViewGuest, vc.GetEarlyAccess(EarlyAccessProgramSidecar).View)
}

// Native and web events use the same closed fields and values.
func TestEarlyAccessEvents(t *testing.T) {
	cases := []struct {
		event *ClientEvent
		name  string
		props string
	}{
		{event: NewEarlyAccessCardShownEvent(EarlyAccessProgramSidecar, EarlyAccessSurfaceBuild), name: EventEarlyAccessCardShown, props: `{"program":"sidecar","surface":"build"}`},
		{event: NewEarlyAccessCardShownEvent(EarlyAccessProgramSidecar, EarlyAccessSurfaceInstall), name: EventEarlyAccessCardShown, props: `{"program":"sidecar","surface":"install"}`},
		{event: NewEarlyAccessRequestedEvent(EarlyAccessProgramSidecar, EarlyAccessSurfaceProducts), name: EventEarlyAccessRequested, props: `{"program":"sidecar","surface":"products"}`},
		{event: NewEarlyAccessRequestedEvent(EarlyAccessProgramSidecar, EarlyAccessSurfaceApp), name: EventEarlyAccessRequested, props: `{"program":"sidecar","surface":"app"}`},
		{event: NewEarlyAccessLeftEvent(EarlyAccessProgramSidecar, EarlyAccessLeftFromWaitlist), name: EventEarlyAccessLeft, props: `{"from":"waitlist","program":"sidecar"}`},
		{event: NewEarlyAccessLeftEvent(EarlyAccessProgramSidecar, EarlyAccessLeftFromBeta), name: EventEarlyAccessLeft, props: `{"from":"beta","program":"sidecar"}`},
		{event: NewEarlyAccessLinkTappedEvent(EarlyAccessProgramSidecar, EarlyAccessLinkPlatformIos), name: EventEarlyAccessLinkTapped, props: `{"platform":"ios","program":"sidecar"}`},
		{event: NewEarlyAccessLinkTappedEvent(EarlyAccessProgramSidecar, EarlyAccessLinkPlatformAndroid), name: EventEarlyAccessLinkTapped, props: `{"platform":"android","program":"sidecar"}`},
		{event: NewEarlyAccessLinkTappedEvent(EarlyAccessProgramSidecar, EarlyAccessLinkPlatformDesktop), name: EventEarlyAccessLinkTapped, props: `{"platform":"desktop","program":"sidecar"}`},
	}
	for _, c := range cases {
		connect.AssertEqual(t, true, c.event != nil)
		connect.AssertEqual(t, c.name, c.event.Name)
		connect.AssertEqual(t, c.props, c.event.PropsJson())
		connect.AssertEqual(t, nil, checkClientEvent(c.event))
		connect.AssertEqual(t, true, c.event.At != "")
	}

	// nothing outside the closed sets is made, so nothing is sent
	connect.AssertEqual(t, true, NewEarlyAccessCardShownEvent("other", EarlyAccessSurfaceBuild) == nil)
	connect.AssertEqual(t, true, NewEarlyAccessCardShownEvent(EarlyAccessProgramSidecar, "settings") == nil)
	connect.AssertEqual(t, true, NewEarlyAccessRequestedEvent("", EarlyAccessSurfaceApp) == nil)
	connect.AssertEqual(t, true, NewEarlyAccessRequestedEvent(EarlyAccessProgramSidecar, "") == nil)
	connect.AssertEqual(t, true, NewEarlyAccessLeftEvent(EarlyAccessProgramSidecar, "") == nil)
	connect.AssertEqual(t, true, NewEarlyAccessLeftEvent(EarlyAccessProgramSidecar, "account") == nil)
	connect.AssertEqual(t, true, NewEarlyAccessLinkTappedEvent(EarlyAccessProgramSidecar, "macos") == nil)
	connect.AssertEqual(t, true, NewEarlyAccessLinkTappedEvent(EarlyAccessProgramSidecar, "https://testflight.example/join/test") == nil)

	// the snapshot names what is being left
	waiting := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {"state": "waitlisted"}}`), false)
	connect.AssertEqual(t, `{"from":"waitlist","program":"sidecar"}`, NewEarlyAccessLeftEvent(EarlyAccessProgramSidecar, waiting.LeftFrom()).PropsJson())
	notListed := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, earlyAccessTestPlan(t, `{"sidecar": {}}`), false)
	connect.AssertEqual(t, true, NewEarlyAccessLeftEvent(EarlyAccessProgramSidecar, notListed.LeftFrom()) == nil)

	// the web's path takes the four names with their keys and nothing else
	list, err := ParseClientEventsJson(`[
		{"name": "early_access.card_shown", "props": {"program": "sidecar", "surface": "install"}},
		{"name": "early_access.requested", "props": {"program": "sidecar", "surface": "install"}},
		{"name": "early_access.left", "props": {"program": "sidecar", "from": "beta"}},
		{"name": "early_access.link_tapped", "props": {"program": "sidecar", "platform": "ios"}}
	]`)
	connect.AssertEqual(t, nil, err)
	connect.AssertEqual(t, 4, list.Len())
	_, err = ParseClientEventsJson(`[{"name": "early_access.requested", "props": {"program": "sidecar", "network_id": "x"}}]`)
	connect.AssertEqual(t, true, err != nil)
	_, err = ParseClientEventsJson(`[{"name": "early_access.admitted", "props": {"program": "sidecar"}}]`)
	connect.AssertEqual(t, true, err != nil)

	names := ClientEventNames()
	found := 0
	for i := 0; i < names.Len(); i += 1 {
		if strings.HasPrefix(names.Get(i), "early_access.") {
			found += 1
		}
	}
	connect.AssertEqual(t, 4, found)
}

// The server's guest state can arrive before the local guest claim. Conversely,
// a stale admission must never show member links to a guest.
func TestEarlyAccessGuestPrecedesAdmission(t *testing.T) {
	for _, test := range []struct {
		state       string
		jwtGuest    bool
		serverGuest bool
	}{
		{state: "guest"},
		{state: "admitted", jwtGuest: true},
		{state: "admitted", serverGuest: true},
		{state: "waitlisted", serverGuest: true},
	} {
		result := earlyAccessTestPlan(t, `{"sidecar":{"state":"`+test.state+`","position":2,"waiting":5,"links":{"play":"`+earlyAccessTestPlay+`"}}}`)
		result.Guest = test.serverGuest
		snapshot := NewEarlyAccessSnapshot(EarlyAccessProgramSidecar, result, test.jwtGuest)
		if !snapshot.Guest || snapshot.View != EarlyAccessViewGuest || snapshot.CanRequest() || snapshot.CanLeave() || snapshot.HasLinks() || snapshot.HasPlace() {
			t.Errorf("guest saw another view for %+v: %+v", test, snapshot)
		}
	}
}

// The web's generic event path must reject identifiers, free text and missing
// values just as the typed event constructors do.
func TestEarlyAccessWebEventValues(t *testing.T) {
	for _, event := range []string{
		`{"name":"early_access.card_shown","props":{"program":"other","surface":"install"}}`,
		`{"name":"early_access.requested","props":{"program":"sidecar","surface":"free text"}}`,
		`{"name":"early_access.left","props":{"program":"sidecar","from":1}}`,
		`{"name":"early_access.link_tapped","props":{"program":"sidecar","platform":"https://site.example/"}}`,
		`{"name":"early_access.requested","props":{"program":"sidecar"}}`,
		`{"name":"early_access.requested"}`,
	} {
		if _, err := ParseClientEventsJson("[" + event + "]"); err == nil {
			t.Errorf("accepted an event outside the schema: %s", event)
		}
	}
}

// A retry spends the same action budget. A later tap is a new operation.
func TestEarlyAccessActionKeys(t *testing.T) {
	for _, action := range []string{"request", "leave"} {
		keys := &apiIdempotencyTestKeys{}
		_, api := newTestApi(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/early-access/"+action {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if keys.add(r.Header.Get(apiIdempotencyTestKeyHeader)) == 1 {
				writeApiIdempotencyTestInProgress(w)
				return
			}
			io.WriteString(w, "{}")
		}))
		api.SetByJwt(testSubscriptionJwt(t, false, false))
		call := api.EarlyAccessRequest
		if action == "leave" {
			call = api.EarlyAccessLeave
		}
		for range 2 {
			callback, results := earlyAccessTestCallback()
			call(&EarlyAccessArgs{Program: EarlyAccessProgramSidecar}, callback)
			answer := awaitEarlyAccessCall(t, results)
			connect.AssertEqual(t, nil, answer.err)
		}
		requireApiIdempotencyTestRetryKeys(t, action, keys.seen())
	}
}

// A fresh sign-in supersedes a pending reply, even for the same account.
func TestEarlyAccessReplyBelongsToInvokingSignIn(t *testing.T) {
	for _, action := range []string{"request", "leave"} {
		t.Run(action, func(t *testing.T) {
			_, api := newTestApi(t, newEarlyAccessTestServer())
			jwt := testSubscriptionJwt(t, false, false)
			api.SetByJwt(jwt)
			api.setHttpPostRaw(func(context.Context, string, []byte, string) ([]byte, error) {
				api.SetByJwt(jwt)
				return []byte("{}"), nil
			})
			call := api.EarlyAccessRequest
			if action == "leave" {
				call = api.EarlyAccessLeave
			}
			callback, results := earlyAccessTestCallback()
			call(&EarlyAccessArgs{Program: EarlyAccessProgramSidecar}, callback)
			answer := awaitEarlyAccessCall(t, results)
			connect.AssertEqual(t, true, errors.Is(answer.err, ErrNetworkCredentialRequired))
			connect.AssertEqual(t, true, answer.result == nil)
		})
	}
}
